package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"pingfin/internal/db"
	"pingfin/internal/timeutil"
)

type crudHandlers struct {
	s   *Server
	mgr *db.DBManager
}

type crudSpec struct {
	section       string
	title         string
	singular      string
	entityKey     string
	page          string
	fields        []string
	loadData      func(ctx context.Context, vals map[string]string) (map[string]any, error)
	editForm      func(ctx context.Context, id int64) (formValues, bool, error)
	create        func(ctx context.Context, form formValues) (string, *crudOutcome, error)
	update        func(ctx context.Context, id int64, form formValues) (string, *crudOutcome, error)
	del           func(ctx context.Context, id int64) (string, error)
	delCascade    func(ctx context.Context, id int64) (string, error)
	cascadePrompt func(ctx context.Context, id int64, qs string) any
	conflictKey   string
}

var crudTemplateFiles = []string{
	"templates/crud_page.html",
	"templates/partials/crud_workspace.html",
	"templates/partials/crud_pagination.html",
	"templates/partials/crud_tabs.html",
	"templates/partials/crud_overview.html",
	"templates/partials/crud_accounts.html",
	"templates/partials/crud_instruments.html",
	"templates/partials/crud_transactions.html",
	"templates/partials/crud_cash_balances.html",
	"templates/partials/crud_manual_prices.html",
	"templates/partials/crud_bonds.html",
}

func crudIsPartial(r *http.Request) bool {
	return IsHtmxRequest(r) || strings.TrimSpace(r.Header.Get("HX-Target")) == "crud-workspace"
}

func (h *crudHandlers) renderCrud(w http.ResponseWriter, r *http.Request, pageKey string, data map[string]any, status int) {
	entry, err := h.s.templates.lookupEntry(r, pageKey, data)
	if err != nil {
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	name := "base.html"
	if crudIsPartial(r) {
		name = "crud_workspace"
	}
	if err := h.s.templates.execute(w, r, entry, name, data, status); err != nil {
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
	}
}

func (h *crudHandlers) emptyData(section string) map[string]any {
	def := map[string]any{"pagination": crudBuildPagination("/"+section, "page", "per_page", nil, 1, 10, 0), "filter_values": map[string]string{}}
	switch section {
	case "accounts":
		return withCrudPage(def, map[string]any{"accounts": []accountView{}})
	case "instruments":
		return withCrudPage(def, map[string]any{"instruments": []instrumentView{}})
	case "transactions":
		return withCrudPage(def, map[string]any{"transactions": []transactionView{}, "accounts": []accountView{}, "instruments": []instrumentView{}})
	case "cash-balances":
		return withCrudPage(def, map[string]any{"cash_balances": []cashBalanceView{}, "accounts": []accountView{}})
	default:
		return withCrudPage(def, map[string]any{"manual_prices": []manualPriceView{}, "effective_prices": []effectivePriceView{}, "instruments": []instrumentView{}})
	}
}

func withCrudPage(def, m map[string]any) map[string]any {
	for k, v := range def {
		m[k] = v
	}
	return m
}

func (h *crudHandlers) baseContext(spec *crudSpec, sectionData map[string]any, form formValues, out *crudOutcome, editID int64, notice *Banner) map[string]any {
	if form == nil {
		form = formValues{}
	}
	openForm := editID > 0 || (out != nil && out.has())
	data := map[string]any{
		"Title":               spec.title,
		"ActiveNav":           "operations",
		"active_section":      spec.section,
		"use_htmx_tabs":       true,
		"tax_wrappers":        db.TaxWrappers,
		"account_types":       db.AccountTypes,
		"asset_classes":       db.AssetClasses,
		"quantity_units":      db.QuantityUnits,
		"preferred_providers": db.PreferredProviders,
		"tx_types":            db.TxTypes,
		"today_iso":           time.Now().Format(timeutil.DateLayout),
		"form_values":         form,
		"errors":              map[string][]string{},
		"form_errors":         []string{},
		"edit_id":             editID,
		"open_form":           openForm,
		"active_checked":      crudActiveChecked(form),
	}
	if out != nil {
		if out.fieldErrs != nil {
			data["errors"] = out.fieldErrs
		}
		if out.formErrs != nil {
			data["form_errors"] = out.formErrs
		}
	}
	setBanner(data, notice, "notice")
	for k, v := range sectionData {
		data[k] = v
	}
	if _, ok := data["pagination"]; !ok {
		data["pagination"] = crudBuildPagination("/"+spec.section, "page", "per_page", nil, 1, 10, 0)
	}
	if _, ok := data["filter_values"]; !ok {
		data["filter_values"] = map[string]string{}
	}
	if !openForm && form.Get("account_id") == "" {
		if fv, ok := data["filter_values"].(map[string]string); ok {
			if accID := strings.TrimSpace(fv["account_id"]); accID != "" {
				form["account_id"] = accID
				if form.Get("currency") == "" {
					if accs, ok := data["accounts"].([]accountView); ok {
						for _, a := range accs {
							if strconv.FormatInt(a.ID, 10) == accID && a.Currency != "" {
								form["currency"] = a.Currency
								break
							}
						}
					}
				}
			}
		}
	}
	return data
}

func (h *crudHandlers) t(ctx context.Context, key string, args ...any) string {
	return h.s.Translator().Translate(LangFromContext(ctx), key, args...)
}

func (h *crudHandlers) deleteConflictMessage(ctx context.Context, spec *crudSpec, err error) string {
	if spec.conflictKey != "" {
		return h.t(ctx, spec.conflictKey)
	}
	return crudStripErr(err)
}

func (h *crudHandlers) loadRead(ctx context.Context, spec *crudSpec, vals map[string]string) (map[string]any, *Banner) {
	if h.mgr == nil || h.mgr.Path() == "" {
		if _, err := os.Stat(h.s.Config().DBPath); err != nil {
			return h.baseContext(spec, h.emptyData(spec.section), nil, nil, 0,
				&Banner{Level: "warning", Title: h.t(ctx, "crud.notice_db_uninit_title"), Message: h.t(ctx, "crud.notice_db_uninit_msg"), Dismissible: false}), nil
		}
	}
	if _, err := os.Stat(h.mgr.Path()); err != nil && h.mgr.Path() != "" {
		return h.baseContext(spec, h.emptyData(spec.section), nil, nil, 0,
			&Banner{Level: "warning", Title: h.t(ctx, "crud.notice_db_uninit_title"), Message: h.t(ctx, "crud.notice_db_uninit_msg"), Dismissible: false}), nil
	}
	data, err := spec.loadData(ctx, vals)
	if err != nil {
		return h.baseContext(spec, h.emptyData(spec.section), nil, nil, 0,
			&Banner{Level: "warning", Title: h.t(ctx, "crud.notice_schema_missing_title"), Message: h.t(ctx, "crud.notice_schema_missing_msg"), Dismissible: false}), nil
	}
	return h.baseContext(spec, data, nil, nil, 0, nil), nil
}

func (h *crudHandlers) loadDataOrEmpty(spec *crudSpec, vals map[string]string) map[string]any {
	data, err := spec.loadData(context.Background(), vals)
	if err != nil {
		return h.emptyData(spec.section)
	}
	return data
}

func (h *crudHandlers) handleList(spec *crudSpec) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		vals := crudQueryVals(r.URL.Query())
		ctx, _ := h.loadRead(r.Context(), spec, vals)
		switch strings.ToLower(strings.TrimSpace(vals["new"])) {
		case "1", "true", "yes":
			ctx["open_form"] = true
		}
		h.renderCrud(w, r, spec.page, ctx, http.StatusOK)
	}
}

func (h *crudHandlers) handleEdit(spec *crudSpec) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(r, "item_id")
		if !ok {
			writeJSONDetail(w, http.StatusNotFound, fmt.Sprintf("%s %s not found.", spec.singular, r.PathValue("item_id")))
			return
		}
		form, found, err := spec.editForm(r.Context(), id)
		if err != nil {
			writeJSONDetail(w, http.StatusInternalServerError, crudStripErr(err))
			return
		}
		if !found {
			writeJSONDetail(w, http.StatusNotFound, fmt.Sprintf("%s %d not found.", spec.singular, id))
			return
		}
		data := h.baseContext(spec, h.loadDataOrEmpty(spec, crudQueryVals(r.URL.Query())), form, nil, id, nil)
		h.renderCrud(w, r, spec.page, data, http.StatusOK)
	}
}

func (h *crudHandlers) handleCreate(spec *crudSpec) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		form := crudParseFormData(r)
		label, out, err := spec.create(r.Context(), form)
		if err != nil {
			status, o := crudClassifyErr(err, spec.fields)
			if status == http.StatusNotFound || status == http.StatusInternalServerError {
				writeJSONDetail(w, status, o.formErrs[0])
				return
			}
			out = o
		}
		if out != nil && out.has() {
			data := h.baseContext(spec, h.loadDataOrEmpty(spec, crudValsFromForm(form)), form, out, 0, nil)
			h.renderCrud(w, r, spec.page, data, http.StatusUnprocessableEntity)
			return
		}
		entity := h.t(r.Context(), spec.entityKey)
		notice := &Banner{
			Level:       "success",
			Title:       h.t(r.Context(), "crud.notice_saved_title", "entity", entity),
			Message:     h.t(r.Context(), "crud.notice_saved_msg", "label", label),
			Dismissible: true,
		}
		data := h.baseContext(spec, h.loadDataOrEmpty(spec, crudValsFromForm(form)), nil, nil, 0, notice)
		h.renderCrud(w, r, spec.page, data, http.StatusOK)
	}
}

func (h *crudHandlers) handleUpdate(spec *crudSpec) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(r, "item_id")
		if !ok {
			writeJSONDetail(w, http.StatusNotFound, fmt.Sprintf("%s %s not found.", spec.singular, r.PathValue("item_id")))
			return
		}
		if _, found, err := spec.editForm(r.Context(), id); err != nil {
			writeJSONDetail(w, http.StatusInternalServerError, crudStripErr(err))
			return
		} else if !found {
			writeJSONDetail(w, http.StatusNotFound, fmt.Sprintf("%s %d not found.", spec.singular, id))
			return
		}
		form := crudParseFormData(r)
		label, out, err := spec.update(r.Context(), id, form)
		if err != nil {
			status, o := crudClassifyErr(err, spec.fields)
			if status == http.StatusNotFound || status == http.StatusInternalServerError {
				writeJSONDetail(w, status, o.formErrs[0])
				return
			}
			out = o
		}
		if out != nil && out.has() {
			data := h.baseContext(spec, h.loadDataOrEmpty(spec, crudValsFromForm(form)), form, out, id, nil)
			h.renderCrud(w, r, spec.page, data, http.StatusUnprocessableEntity)
			return
		}
		entity := h.t(r.Context(), spec.entityKey)
		notice := &Banner{
			Level:       "success",
			Title:       h.t(r.Context(), "crud.notice_updated_title", "entity", entity),
			Message:     h.t(r.Context(), "crud.notice_updated_msg", "label", label),
			Dismissible: true,
		}
		data := h.baseContext(spec, h.loadDataOrEmpty(spec, crudValsFromForm(form)), nil, nil, 0, notice)
		h.renderCrud(w, r, spec.page, data, http.StatusOK)
	}
}

func crudCascadeRequested(r *http.Request) bool {
	raw := strings.TrimSpace(r.URL.Query().Get("cascade"))
	if parseCheckbox(raw, raw != "") {
		return true
	}
	raw = strings.TrimSpace(crudParseFormData(r).Get("cascade"))
	return parseCheckbox(raw, raw != "")
}

func (h *crudHandlers) handleDelete(spec *crudSpec) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(r, "item_id")
		if !ok {
			writeJSONDetail(w, http.StatusNotFound, fmt.Sprintf("%s %s not found.", spec.singular, r.PathValue("item_id")))
			return
		}
		var label string
		var err error
		if spec.delCascade != nil && crudCascadeRequested(r) {
			label, err = spec.delCascade(r.Context(), id)
		} else {
			label, err = spec.del(r.Context(), id)
		}
		if err != nil {
			if errors.Is(err, db.ErrNotFound) {
				writeJSONDetail(w, http.StatusNotFound, crudStripErr(err))
				return
			}
			if errors.Is(err, db.ErrConflict) {
				sectionData := h.loadDataOrEmpty(spec, crudQueryVals(r.URL.Query()))
				var out *crudOutcome
				if spec.cascadePrompt != nil {
					qs := ""
					if p, ok := sectionData["pagination"].(crudPaginationView); ok {
						qs = p.QueryString
					}
					if prompt := spec.cascadePrompt(r.Context(), id, qs); prompt != nil {
						sectionData["cascade_prompt"] = prompt
					} else {
						out = &crudOutcome{formErrs: []string{h.deleteConflictMessage(r.Context(), spec, err)}}
					}
				} else {
					out = &crudOutcome{formErrs: []string{h.deleteConflictMessage(r.Context(), spec, err)}}
				}
				data := h.baseContext(spec, sectionData, nil, out, 0, nil)
				h.renderCrud(w, r, spec.page, data, http.StatusConflict)
				return
			}
			writeJSONDetail(w, http.StatusInternalServerError, crudStripErr(err))
			return
		}
		entity := h.t(r.Context(), spec.entityKey)
		notice := &Banner{
			Level:       "info",
			Title:       h.t(r.Context(), "crud.notice_deleted_title", "entity", entity),
			Message:     h.t(r.Context(), "crud.notice_deleted_msg", "label", label),
			Dismissible: true,
		}
		data := h.baseContext(spec, h.loadDataOrEmpty(spec, crudQueryVals(r.URL.Query())), nil, nil, 0, notice)
		h.renderCrud(w, r, spec.page, data, http.StatusOK)
	}
}

func (h *crudHandlers) handleBondsCRUD(w http.ResponseWriter, r *http.Request) {
	asOf, ok := parseAsOfOr400(w, r.URL.Query().Get("as_of"))
	if !ok {
		return
	}
	openCPI := parseCheckbox(r.URL.Query().Get("cpi"), true)
	openPurchase := parseCheckbox(r.URL.Query().Get("new"), true)
	bh := &bondsHandlers{s: h.s, mgr: h.mgr}
	data := bh.crudContext(r.Context(), r, asOf, bondsCRUDOpts{openCPI: openCPI, openPurchase: openPurchase})
	data["use_htmx_tabs"] = true
	if _, ok := data["notice"]; !ok {
		data["notice"] = nil
	}
	h.renderCrud(w, r, "crud_bonds_tx", data, http.StatusOK)
}

func RegisterCRUDRoutes(s *Server, mgr *db.DBManager) {
	s.setDBManager(mgr)
	ts := s.Templates()
	pages := []struct {
		name  string
		files []string
	}{
		{"crud_overview", crudTemplateFiles},
		{"crud_accounts", crudTemplateFiles},
		{"crud_instruments", crudTemplateFiles},
		{"crud_transactions", crudTemplateFiles},
		{"crud_cash_balances", crudTemplateFiles},
		{"crud_manual_prices", crudTemplateFiles},
		{"crud_bonds_tx", crudTemplateFiles},
	}
	for _, page := range pages {
		if err := ts.RegisterPage(page.name, page.files...); err != nil {
			panic(fmt.Sprintf("pingfin web: register crud page %s: %v", page.name, err))
		}
	}

	h := &crudHandlers{s: s, mgr: mgr}
	s.HandleFunc("GET /operations", h.handleOverview)
	for _, spec := range crudSpecs(h) {
		prefix := "/" + spec.section
		s.HandleFunc("GET "+prefix, h.handleList(spec))
		s.HandleFunc("GET "+prefix+"/{item_id}/edit", h.handleEdit(spec))
		s.HandleFunc("POST "+prefix, h.handleCreate(spec))
		s.HandleFunc("PUT "+prefix+"/{item_id}", h.handleUpdate(spec))
		s.HandleFunc("POST "+prefix+"/{item_id}", h.handleUpdate(spec))
		s.HandleFunc("DELETE "+prefix+"/{item_id}", h.handleDelete(spec))
		s.HandleFunc("POST "+prefix+"/{item_id}/delete", h.handleDelete(spec))
	}
	s.HandleFunc("GET /transactions/bonds", h.handleBondsCRUD)
	registerImportRoutes(s, h)
}
