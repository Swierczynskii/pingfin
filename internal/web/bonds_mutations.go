package web

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	bondsPkg "pingfin/internal/bonds"
)

func (h *bondsHandlers) handleCreatePurchase(w http.ResponseWriter, r *http.Request) {
	form := parseURLForm(r)
	asOfRaw := bondsAsOfRaw(r, form)
	asOf, ok := parseAsOfOr400(w, asOfRaw)
	if !ok {
		return
	}
	isCRUD := bondsIsCRUDView(r, form)
	payload, err := bondsParsePurchaseForm(form)
	if err != nil {
		if isCRUD {
			h.renderCRUD(w, r, asOf, nil, []string{err.Error()}, form, nil, nil, true, false, false, http.StatusUnprocessableEntity)
			return
		}
		h.renderOverview(w, r, asOf, err.Error(), nil, http.StatusUnprocessableEntity)
		return
	}
	if _, err := bondsPkg.CreateBondPurchase(r.Context(), h.queries(), payload); err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	notice := &Banner{Level: "success", Title: "Bond lot added", Message: fmt.Sprintf("Recorded %d x %s.", payload.Quantity, payload.EmissionCode), Dismissible: true}
	h.finishCRUDOrOverview(w, r, isCRUD, false, asOf, asOfRaw, crudValsFromForm(form), notice, notice)
}

func (h *bondsHandlers) handleEditPurchase(w http.ResponseWriter, r *http.Request) {
	lotID, ok := pathID(r, "lot_id")
	if !ok {
		writeJSONDetail(w, http.StatusNotFound, "Bond lot not found")
		return
	}
	form := parseURLForm(r)
	asOfRaw := bondsAsOfRaw(r, form)
	asOf, ok := parseAsOfOr400(w, asOfRaw)
	if !ok {
		return
	}
	existing, err := bondsPkg.GetBondLot(r.Context(), h.queries(), lotID)
	if err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	if existing == nil {
		writeJSONDetail(w, http.StatusNotFound, "Bond lot not found")
		return
	}
	payload, err := bondsParsePurchaseForm(form)
	if err == nil {
		var redeemed int64
		for _, red := range existing.Redemptions {
			redeemed += red.Quantity
		}
		if payload.Quantity < redeemed {
			err = bondsValidationErrorf("Quantity (%d) cannot be less than already redeemed (%d).", payload.Quantity, redeemed)
		}
	}
	if err != nil {
		h.renderDetailFull(w, r, lotID, asOf, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	updated, err := bondsPkg.UpdateBondPurchase(r.Context(), h.queries(), lotID, payload)
	if err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !updated {
		writeJSONDetail(w, http.StatusNotFound, "Bond lot not found")
		return
	}
	http.Redirect(w, r, bondsRedirectURL(fmt.Sprintf("/bonds/%d", lotID), asOfRaw), http.StatusSeeOther)
}

func (h *bondsHandlers) handleDeletePurchase(w http.ResponseWriter, r *http.Request) {
	lotID, ok := pathID(r, "lot_id")
	if !ok {
		writeJSONDetail(w, http.StatusNotFound, "Bond lot not found")
		return
	}
	asOfRaw := r.URL.Query().Get("as_of")
	asOf, ok := parseAsOfOr400(w, asOfRaw)
	if !ok {
		return
	}
	isCRUD := bondsIsCRUDView(r, nil)
	deleted, err := bondsPkg.DeleteBondPurchase(r.Context(), h.queries(), lotID)
	if err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !deleted {
		writeJSONDetail(w, http.StatusNotFound, "Bond lot not found")
		return
	}
	notice := &Banner{Level: "info", Title: "Bond lot deleted", Message: fmt.Sprintf("Removed bond lot #%d.", lotID), Dismissible: true}
	h.finishCRUDOrOverview(w, r, isCRUD, false, asOf, asOfRaw, crudQueryVals(r.URL.Query()), notice, nil)
}

func (h *bondsHandlers) handleCreateRedemptionCRUD(w http.ResponseWriter, r *http.Request) {
	form := parseURLForm(r)
	asOfRaw := bondsAsOfRaw(r, form)
	asOf, ok := parseAsOfOr400(w, asOfRaw)
	if !ok {
		return
	}
	lotID, err := strconv.ParseInt(strings.TrimSpace(form.Get("lot_id")), 10, 64)
	var lot *bondsPkg.BondLot
	var quantity int64
	if err == nil {
		lot, err = bondsPkg.GetBondLot(r.Context(), h.queries(), lotID)
		if err == nil && lot == nil {
			err = bondsValidationErrorf("Selected bond lot was not found.")
		}
	} else {
		err = bondsValidationErrorf("Please select a bond lot to redeem.")
	}
	if err == nil {
		quantity, _, err = h.createRedemptionFromForm(r.Context(), *lot, form)
	}
	if err != nil {
		h.renderCRUD(w, r, asOf, nil, []string{err.Error()}, nil, form, nil, false, true, false, http.StatusUnprocessableEntity)
		return
	}
	if IsHtmxRequest(r) {
		notice := &Banner{Level: "success", Title: "Redemption recorded", Message: fmt.Sprintf("Recorded redemption of %d x %s.", quantity, lot.EmissionCode), Dismissible: true}
		h.renderCRUD(w, r, asOf, notice, nil, nil, nil, nil, false, false, false, http.StatusOK)
		return
	}
	http.Redirect(w, r, bondsRedirectPreserved("/transactions/bonds", asOfRaw, crudValsFromForm(form)), http.StatusSeeOther)
}

func (h *bondsHandlers) handleCreateRedemptionForLot(w http.ResponseWriter, r *http.Request) {
	lotID, ok := pathID(r, "lot_id")
	if !ok {
		writeJSONDetail(w, http.StatusNotFound, "Bond lot not found")
		return
	}
	form := parseURLForm(r)
	asOfRaw := bondsAsOfRaw(r, form)
	asOf, ok := parseAsOfOr400(w, asOfRaw)
	if !ok {
		return
	}
	isCRUD := bondsIsCRUDView(r, form)
	lot, err := bondsPkg.GetBondLot(r.Context(), h.queries(), lotID)
	if err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	if lot == nil {
		writeJSONDetail(w, http.StatusNotFound, "Bond lot not found")
		return
	}
	quantity, _, err := h.createRedemptionFromForm(r.Context(), *lot, form)
	if err != nil {
		if isCRUD {
			redValues := formValues{}
			for k, v := range form {
				redValues[k] = v
			}
			redValues["lot_id"] = strconv.FormatInt(lotID, 10)
			h.renderCRUD(w, r, asOf, nil, []string{err.Error()}, nil, redValues, nil, false, true, false, http.StatusUnprocessableEntity)
			return
		}
		h.renderDetailFull(w, r, lotID, asOf, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	if isCRUD {
		if IsHtmxRequest(r) {
			notice := &Banner{Level: "success", Title: "Redemption recorded", Message: fmt.Sprintf("Recorded redemption of %d x %s.", quantity, lot.EmissionCode), Dismissible: true}
			h.renderCRUD(w, r, asOf, notice, nil, nil, nil, nil, false, false, false, http.StatusOK)
			return
		}
		http.Redirect(w, r, bondsRedirectPreserved("/transactions/bonds", asOfRaw, crudValsFromForm(form)), http.StatusSeeOther)
		return
	}
	if IsHtmxRequest(r) {
		h.renderDetailPartial(w, r, lotID, asOf)
		return
	}
	http.Redirect(w, r, bondsRedirectURL(fmt.Sprintf("/bonds/%d", lotID), asOfRaw), http.StatusSeeOther)
}

func (h *bondsHandlers) handleDeleteRedemption(w http.ResponseWriter, r *http.Request) {
	redemptionID, ok := pathID(r, "redemption_id")
	if !ok {
		writeJSONDetail(w, http.StatusNotFound, "Bond redemption not found")
		return
	}
	asOfRaw := r.URL.Query().Get("as_of")
	asOf, ok := parseAsOfOr400(w, asOfRaw)
	if !ok {
		return
	}
	isCRUD := bondsIsCRUDView(r, nil)
	lotIDPtr, err := bondsPkg.DeleteBondRedemption(r.Context(), h.queries(), redemptionID)
	if err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	if lotIDPtr == nil {
		writeJSONDetail(w, http.StatusNotFound, "Bond redemption not found")
		return
	}
	lotID := *lotIDPtr
	if isCRUD {
		if IsHtmxRequest(r) {
			notice := &Banner{Level: "info", Title: "Redemption deleted", Message: fmt.Sprintf("Removed redemption #%d.", redemptionID), Dismissible: true}
			h.renderCRUD(w, r, asOf, notice, nil, nil, nil, nil, false, false, false, http.StatusOK)
			return
		}
		http.Redirect(w, r, bondsRedirectPreserved("/transactions/bonds", asOfRaw, crudQueryVals(r.URL.Query())), http.StatusSeeOther)
		return
	}
	if IsHtmxRequest(r) {
		h.renderDetailPartial(w, r, lotID, asOf)
		return
	}
	http.Redirect(w, r, bondsRedirectURL(fmt.Sprintf("/bonds/%d", lotID), asOfRaw), http.StatusSeeOther)
}

func (h *bondsHandlers) handleSaveCPI(w http.ResponseWriter, r *http.Request) {
	form := parseURLForm(r)
	asOfRaw := bondsAsOfRaw(r, form)
	asOf, ok := parseAsOfOr400(w, asOfRaw)
	if !ok {
		return
	}
	isCRUD := bondsIsCRUDView(r, form)
	yearMonth := strings.TrimSpace(form.Get("year_month"))
	yoyBps, parseErr := bondsParseScaled100(form.Get("yoy_pct"), "CPI y/y (%)")
	var err error
	if !bondsYearMonthRegexp.MatchString(yearMonth) {
		err = bondsValidationErrorf("Month must be in YYYY-MM format (e.g. 2025-01).")
	} else if parseErr != nil {
		err = parseErr
	}
	if err != nil {
		if isCRUD {
			h.renderCRUD(w, r, asOf, nil, []string{err.Error()}, nil, nil, form, false, false, true, http.StatusUnprocessableEntity)
			return
		}
		h.renderOverview(w, r, asOf, err.Error(), nil, http.StatusUnprocessableEntity)
		return
	}
	if err := bondsPkg.UpsertCPIMonthly(r.Context(), h.queries(), yearMonth, yoyBps, strings.TrimSpace(form.Get("notes"))); err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	notice := &Banner{Level: "success", Title: "CPI saved", Message: fmt.Sprintf("Saved CPI override for %s.", yearMonth), Dismissible: true}
	h.finishCRUDOrOverview(w, r, isCRUD, true, asOf, asOfRaw, crudValsFromForm(form), notice, nil)
}

func (h *bondsHandlers) handleDeleteCPI(w http.ResponseWriter, r *http.Request) {
	yearMonth := strings.TrimSpace(r.PathValue("year_month"))
	asOfRaw := r.URL.Query().Get("as_of")
	asOf, ok := parseAsOfOr400(w, asOfRaw)
	if !ok {
		return
	}
	isCRUD := bondsIsCRUDView(r, nil)
	deleted, err := bondsPkg.DeleteCPIMonthly(r.Context(), h.queries(), yearMonth)
	if err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !deleted {
		writeJSONDetail(w, http.StatusNotFound, "CPI entry not found")
		return
	}
	notice := &Banner{Level: "info", Title: "CPI deleted", Message: fmt.Sprintf("Removed CPI entry for %s.", yearMonth), Dismissible: true}
	h.finishCRUDOrOverview(w, r, isCRUD, true, asOf, asOfRaw, crudQueryVals(r.URL.Query()), notice, nil)
}
