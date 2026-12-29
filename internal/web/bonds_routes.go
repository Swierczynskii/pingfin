package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"pingfin/internal/db"
	"pingfin/internal/db/sqlcdb"
)

var (
	bondsValidSeries          = map[string]bool{"EDO": true, "TOS": true, "OTS": true}
	bondsValidWrappers        = map[string]bool{"STANDARD": true, "IKE": true, "IKZE": true, "OKI": true}
	bondsValidRedemptionTypes = map[string]bool{"EARLY": true, "MATURITY": true}
	bondsYearMonthRegexp      = regexp.MustCompile(`^\d{4}-(0[1-9]|1[0-2])$`)
	bondsSeriesOrder          = []struct {
		Series   string
		LabelKey string
	}{
		{"EDO", "bonds.series_edo"},
		{"TOS", "bonds.series_tos"},
		{"OTS", "bonds.series_ots"},
	}
)

type bondsHandlers struct {
	s   *Server
	mgr *db.DBManager
}

func (h *bondsHandlers) queries() *sqlcdb.Queries     { return h.mgr.Queries() }
func (h *bondsHandlers) readQueries() *sqlcdb.Queries { return h.mgr.ReadQueries() }

func (h *bondsHandlers) t(ctx context.Context, key string, args ...any) string {
	return h.s.Translator().Translate(LangFromContext(ctx), key, args...)
}

func bondsIsCRUDView(r *http.Request, form formValues) bool {
	if strings.TrimSpace(r.Header.Get("HX-Target")) == "crud-workspace" {
		return true
	}
	if form != nil && strings.EqualFold(strings.TrimSpace(form.Get("view")), "crud") {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("view")), "crud")
}

func bondsRedirectURL(base, asOfRaw string) string {
	if strings.TrimSpace(asOfRaw) != "" {
		return base + "?as_of=" + strings.TrimSpace(asOfRaw)
	}
	return base
}

func bondsRedirectPreserved(base, asOfRaw string, vals map[string]string) string {
	q := url.Values{}
	if strings.TrimSpace(asOfRaw) != "" {
		q.Set("as_of", strings.TrimSpace(asOfRaw))
	}
	for k, v := range vals {
		if k == "as_of" || k == "view" || strings.TrimSpace(v) == "" {
			continue
		}
		q.Set(k, v)
	}
	if enc := q.Encode(); enc != "" {
		return base + "?" + enc
	}
	return base
}

func bondsAsOfRaw(r *http.Request, form formValues) string {
	if v := form.Get("as_of"); v != "" {
		return v
	}
	return r.URL.Query().Get("as_of")
}

func bondsCRUDVals(r *http.Request) map[string]string {
	vals := crudQueryVals(r.URL.Query())
	if r.Method != http.MethodGet {
		_ = r.ParseForm()
		for k, vs := range r.PostForm {
			if strings.HasPrefix(k, "f_") && len(vs) > 0 {
				vals[strings.TrimPrefix(k, "f_")] = vs[0]
			}
		}
	}
	return vals
}

func (h *bondsHandlers) renderOverview(w http.ResponseWriter, r *http.Request, asOf time.Time, errorMessage string, banner *Banner, status int) {
	data, err := h.overviewContext(r.Context(), asOf, errorMessage, banner)
	if err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	h.s.RenderPageOrPartial(w, r, "bonds_index", "overview_content", data, status)
}

type bondsCRUDOpts struct {
	notice           *Banner
	formErrors       []string
	fieldErrors      map[string][]string
	purchaseValues   formValues
	redemptionValues formValues
	cpiValues        formValues
	editLotID        int64
	openPurchase     bool
	openRedemption   bool
	openCPI          bool
}

func (h *bondsHandlers) renderCRUD(w http.ResponseWriter, r *http.Request, asOf time.Time, opts bondsCRUDOpts, status int) {
	data := h.crudContext(r.Context(), r, asOf, opts)
	h.s.RenderPageOrPartial(w, r, "bonds_crud", "crud_workspace", data, status)
}

func (h *bondsHandlers) renderDetailFull(w http.ResponseWriter, r *http.Request, lotID int64, asOf time.Time, errorMessage string, status int) bool {
	data, found, err := h.detailContext(r.Context(), lotID, asOf, errorMessage)
	if err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return false
	}
	if !found {
		writeJSONDetail(w, http.StatusNotFound, "Bond lot not found")
		return false
	}
	h.s.RenderPartial(w, r, "bonds_detail", data, status)
	return true
}

func (h *bondsHandlers) renderDetailPartial(w http.ResponseWriter, r *http.Request, lotID int64, asOf time.Time) {
	data, found, err := h.detailContext(r.Context(), lotID, asOf, "")
	if err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !found {
		writeJSONDetail(w, http.StatusNotFound, "Bond lot not found")
		return
	}
	h.s.RenderPageOrPartial(w, r, "bonds_detail", "detail_content", data, http.StatusOK)
}

func (h *bondsHandlers) finishCRUDOrOverview(w http.ResponseWriter, r *http.Request, isCRUD, openCPI bool, asOf time.Time, asOfRaw string, preserveVals map[string]string, crudNotice, overviewNotice *Banner) {
	if isCRUD {
		if IsHtmxRequest(r) {
			h.renderCRUD(w, r, asOf, bondsCRUDOpts{notice: crudNotice, openCPI: openCPI}, http.StatusOK)
			return
		}
		http.Redirect(w, r, bondsRedirectPreserved("/transactions/bonds", asOfRaw, preserveVals), http.StatusSeeOther)
		return
	}
	if IsHtmxRequest(r) {
		h.renderOverview(w, r, asOf, "", overviewNotice, http.StatusOK)
		return
	}
	http.Redirect(w, r, bondsRedirectURL("/bonds", asOfRaw), http.StatusSeeOther)
}

func (h *bondsHandlers) handleOverview(w http.ResponseWriter, r *http.Request) {
	asOf, ok := parseAsOfOr400(w, r.URL.Query().Get("as_of"))
	if !ok {
		return
	}
	data, err := h.overviewContext(r.Context(), asOf, "", nil)
	if err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	h.s.RenderPartial(w, r, "bonds_index", data, http.StatusOK)
}

func (h *bondsHandlers) handleDetail(w http.ResponseWriter, r *http.Request) {
	lotID, ok := pathID(r, "lot_id")
	if !ok {
		writeJSONDetail(w, http.StatusNotFound, "Bond lot not found")
		return
	}
	asOf, ok := parseAsOfOr400(w, r.URL.Query().Get("as_of"))
	if !ok {
		return
	}
	h.renderDetailFull(w, r, lotID, asOf, "", http.StatusOK)
}

func RegisterBondsRoutes(s *Server, mgr *db.DBManager) {
	s.setDBManager(mgr)
	ts := s.Templates()
	pages := []struct {
		name  string
		files []string
	}{
		{"bonds_index", []string{"templates/bonds/index.html", "templates/bonds/partials/overview_content.html"}},
		{"bonds_detail", []string{"templates/bonds/detail.html", "templates/bonds/partials/detail_content.html"}},
		{"bonds_crud", crudTemplateFiles},
	}
	for _, page := range pages {
		if err := ts.RegisterPage(page.name, page.files...); err != nil {
			panic(fmt.Sprintf("pingfin web: register bond page %s: %v", page.name, err))
		}
	}

	h := &bondsHandlers{s: s, mgr: mgr}
	s.HandleFunc("GET /bonds", h.handleOverview)
	s.HandleFunc("POST /bonds/purchases", h.handleCreatePurchase)
	s.HandleFunc("GET /bonds/purchases/{lot_id}/edit", h.handleEditPurchaseForm)
	s.HandleFunc("POST /bonds/purchases/{lot_id}/edit", h.handleEditPurchase)
	s.HandleFunc("POST /bonds/purchases/{lot_id}/delete", h.handleDeletePurchase)
	s.HandleFunc("DELETE /bonds/purchases/{lot_id}", h.handleDeletePurchase)
	s.HandleFunc("POST /bonds/redemptions", h.handleCreateRedemptionCRUD)
	s.HandleFunc("POST /bonds/purchases/{lot_id}/redemptions", h.handleCreateRedemptionForLot)
	s.HandleFunc("POST /bonds/redemptions/{redemption_id}/delete", h.handleDeleteRedemption)
	s.HandleFunc("DELETE /bonds/redemptions/{redemption_id}", h.handleDeleteRedemption)
	s.HandleFunc("POST /bonds/cpi", h.handleSaveCPI)
	s.HandleFunc("POST /bonds/cpi/{year_month}/delete", h.handleDeleteCPI)
	s.HandleFunc("DELETE /bonds/cpi/{year_month}", h.handleDeleteCPI)
	s.HandleFunc("GET /bonds/portfolio-series.json", h.handlePortfolioSeries)
	s.HandleFunc("GET /bonds/{lot_id}/series.json", h.handleLotSeries)
	s.HandleFunc("GET /bonds/{lot_id}", h.handleDetail)
}
