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
	payload, fieldErrs, err := bondsParsePurchaseFormWithErrors(form)
	if err != nil {
		if isCRUD {
			h.renderCRUD(w, r, asOf, bondsCRUDOpts{
				formErrors:     []string{err.Error()},
				fieldErrors:    fieldErrs,
				purchaseValues: form,
				openPurchase:   true,
			}, http.StatusUnprocessableEntity)
			return
		}
		h.renderOverview(w, r, asOf, err.Error(), nil, http.StatusUnprocessableEntity)
		return
	}
	if _, err := bondsPkg.CreateBondPurchase(r.Context(), h.queries(), payload); err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	notice := &Banner{
		Level:       "success",
		Title:       h.t(r.Context(), "bonds.notice_lot_added_title"),
		Message:     h.t(r.Context(), "bonds.notice_lot_added_msg", "qty", payload.Quantity, "code", payload.EmissionCode),
		Dismissible: true,
	}
	h.finishCRUDOrOverview(w, r, isCRUD, false, asOf, asOfRaw, crudValsFromForm(form), notice, notice)
}

func (h *bondsHandlers) handleEditPurchaseForm(w http.ResponseWriter, r *http.Request) {
	lotID, ok := pathID(r, "lot_id")
	if !ok {
		writeJSONDetail(w, http.StatusNotFound, "Bond lot not found")
		return
	}
	asOf, ok := parseAsOfOr400(w, r.URL.Query().Get("as_of"))
	if !ok {
		return
	}
	existing, err := bondsPkg.GetBondLot(r.Context(), h.readQueries(), lotID)
	if err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	if existing == nil {
		writeJSONDetail(w, http.StatusNotFound, "Bond lot not found")
		return
	}
	h.renderCRUD(w, r, asOf, bondsCRUDOpts{
		purchaseValues: bondsLotFormValues(*existing),
		editLotID:      lotID,
		openPurchase:   true,
	}, http.StatusOK)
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
	isCRUD := bondsIsCRUDView(r, form)
	existing, err := bondsPkg.GetBondLot(r.Context(), h.queries(), lotID)
	if err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	if existing == nil {
		writeJSONDetail(w, http.StatusNotFound, "Bond lot not found")
		return
	}
	payload, fieldErrs, err := bondsParsePurchaseFormWithErrors(form)
	if err == nil {
		var redeemed int64
		for _, red := range existing.Redemptions {
			redeemed += red.Quantity
		}
		if payload.Quantity < redeemed {
			err = bondsValidationErrorf("Quantity (%d) cannot be less than already redeemed (%d).", payload.Quantity, redeemed)
			fieldErrs = map[string][]string{"quantity": {err.Error()}}
		}
	}
	if err != nil {
		if isCRUD {
			h.renderCRUD(w, r, asOf, bondsCRUDOpts{
				formErrors:     []string{err.Error()},
				fieldErrors:    fieldErrs,
				purchaseValues: form,
				editLotID:      lotID,
				openPurchase:   true,
			}, http.StatusUnprocessableEntity)
			return
		}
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
	if isCRUD {
		notice := &Banner{
			Level:       "success",
			Title:       h.t(r.Context(), "bonds.notice_lot_updated_title"),
			Message:     h.t(r.Context(), "bonds.notice_lot_updated_msg", "code", payload.EmissionCode, "id", lotID),
			Dismissible: true,
		}
		h.finishCRUDOrOverview(w, r, true, false, asOf, asOfRaw, crudValsFromForm(form), notice, nil)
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
	notice := &Banner{
		Level:       "info",
		Title:       h.t(r.Context(), "bonds.notice_lot_deleted_title"),
		Message:     h.t(r.Context(), "bonds.notice_lot_deleted_msg", "id", lotID),
		Dismissible: true,
	}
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
		h.renderCRUD(w, r, asOf, bondsCRUDOpts{
			formErrors:       []string{err.Error()},
			redemptionValues: form,
			openRedemption:   true,
		}, http.StatusUnprocessableEntity)
		return
	}
	if IsHtmxRequest(r) {
		notice := &Banner{
			Level:       "success",
			Title:       h.t(r.Context(), "bonds.notice_redemption_added_title"),
			Message:     h.t(r.Context(), "bonds.notice_redemption_added_msg", "qty", quantity, "code", lot.EmissionCode),
			Dismissible: true,
		}
		h.renderCRUD(w, r, asOf, bondsCRUDOpts{notice: notice}, http.StatusOK)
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
			h.renderCRUD(w, r, asOf, bondsCRUDOpts{
				formErrors:       []string{err.Error()},
				redemptionValues: redValues,
				openRedemption:   true,
			}, http.StatusUnprocessableEntity)
			return
		}
		h.renderDetailFull(w, r, lotID, asOf, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	if isCRUD {
		if IsHtmxRequest(r) {
			notice := &Banner{
				Level:       "success",
				Title:       h.t(r.Context(), "bonds.notice_redemption_added_title"),
				Message:     h.t(r.Context(), "bonds.notice_redemption_added_msg", "qty", quantity, "code", lot.EmissionCode),
				Dismissible: true,
			}
			h.renderCRUD(w, r, asOf, bondsCRUDOpts{notice: notice}, http.StatusOK)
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
			notice := &Banner{
				Level:       "info",
				Title:       h.t(r.Context(), "bonds.notice_redemption_deleted_title"),
				Message:     h.t(r.Context(), "bonds.notice_redemption_deleted_msg", "id", redemptionID),
				Dismissible: true,
			}
			h.renderCRUD(w, r, asOf, bondsCRUDOpts{notice: notice}, http.StatusOK)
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
			h.renderCRUD(w, r, asOf, bondsCRUDOpts{
				formErrors: []string{err.Error()},
				cpiValues:  form,
				openCPI:    true,
			}, http.StatusUnprocessableEntity)
			return
		}
		h.renderOverview(w, r, asOf, err.Error(), nil, http.StatusUnprocessableEntity)
		return
	}
	if err := bondsPkg.UpsertCPIMonthly(r.Context(), h.queries(), yearMonth, yoyBps, strings.TrimSpace(form.Get("notes"))); err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	notice := &Banner{
		Level:       "success",
		Title:       h.t(r.Context(), "bonds.notice_cpi_saved_title"),
		Message:     h.t(r.Context(), "bonds.notice_cpi_saved_msg", "ym", yearMonth),
		Dismissible: true,
	}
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
	notice := &Banner{
		Level:       "info",
		Title:       h.t(r.Context(), "bonds.notice_cpi_deleted_title"),
		Message:     h.t(r.Context(), "bonds.notice_cpi_deleted_msg", "ym", yearMonth),
		Dismissible: true,
	}
	h.finishCRUDOrOverview(w, r, isCRUD, true, asOf, asOfRaw, crudQueryVals(r.URL.Query()), notice, nil)
}
