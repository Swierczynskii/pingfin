// Go web manual-entry CRUD routes (port of the Python prototype's web/crud_routes.py):
// accounts, instruments, transactions, cash-balances, manual-prices, plus
// the Bonds tab at /transactions/bonds. Form field names, validation
// banners, HTMX targets and status codes mirror Python exactly. Templates
// are embedded here and registered via ParsePage (see templates.go and
// bonds.go) to avoid clobbering other pages' extra FS.
package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"pingfin/internal/db"
	"pingfin/internal/etl"
)

const crudFormMaxBody = 1 << 20 // 1 MiB for urlencoded/JSON form bodies

// ---------------------------------------------------------------------------
// View models
// ---------------------------------------------------------------------------

type accountView struct {
	db.Account
}

type instrumentView struct {
	ID                int64
	ISIN              string
	ExchangeMIC       string
	Ticker            string
	Name              string
	AssetClass        string
	Currency          string
	YfinanceSymbol    string
	StooqSymbol       string
	PreferredProvider string
	EffectiveYF       string
	IsYFOverride      bool
	PriceCount        int
	LatestPriceDate   string
}

type transactionView struct {
	ID              int64
	AccountID       int64
	AccountName     string
	InstrumentLabel string
	TxType          string
	TxBadgeClass    string
	TradeDate       string
	QuantityFmt     string
	PriceFmt        string
	GrossFmt        string
	FeeFmt          string
	TaxFmt          string
	NetFmt          string
	Currency        string
	Notes           string
}

type cashBalanceView struct {
	ID             int64
	AccountID      int64
	AccountName    string
	AccountDisplay string
	AsOfDate       string
	Currency       string
	BalanceFmt     string
	Notes          string
}

type manualPriceView struct {
	ID                int64
	InstrumentID      int64
	InstrumentLabel   string
	InstrumentDisplay string
	PriceDate         string
	PriceFmt          string
	Currency          string
	Notes             string
}

type effectivePriceView struct {
	InstrumentID    int64
	InstrumentLabel string
	PriceDate       string
	PriceFmt        string
	Currency        string
	Source          string
	IsManual        bool
}

func crudStrVal(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func crudAccountViews(rows []db.Account) []accountView {
	out := make([]accountView, 0, len(rows))
	for _, r := range rows {
		out = append(out, accountView{r})
	}
	return out
}

func crudInstrumentViews(ctx context.Context, h *crudHandlers, rows []db.Instrument) []instrumentView {
	type stats struct {
		count int
		date  string
	}
	byID := map[int64]stats{}
	if h.mgr != nil && h.mgr.ReadDB() != nil {
		dbRows, err := h.mgr.ReadDB().QueryContext(ctx,
			"SELECT instrument_id, COUNT(*) AS price_count, MAX(price_date) AS latest_price_date FROM market_prices GROUP BY instrument_id")
		if err == nil {
			defer dbRows.Close() //nolint:errcheck // read-only scan
			for dbRows.Next() {
				var id int64
				var count int
				var latest *string
				if err := dbRows.Scan(&id, &count, &latest); err == nil {
					d := ""
					if latest != nil {
						d = *latest
					}
					byID[id] = stats{count: count, date: d}
				}
			}
		}
	}
	out := make([]instrumentView, 0, len(rows))
	for _, r := range rows {
		mi := etl.MarketInstrument{
			ID: r.ID, ExchangeMIC: r.ExchangeMIC, Ticker: r.Ticker, Name: r.Name,
			Currency: r.Currency, ISIN: crudStrVal(r.ISIN), AssetClass: r.AssetClass,
			YfinanceSymbol: crudStrVal(r.YfinanceSymbol), StooqSymbol: crudStrVal(r.StooqSymbol),
			PreferredProvider: etl.PreferredProvider(r.PreferredProvider),
		}
		st := byID[r.ID]
		out = append(out, instrumentView{
			ID: r.ID, ISIN: crudStrVal(r.ISIN), ExchangeMIC: r.ExchangeMIC, Ticker: r.Ticker,
			Name: r.Name, AssetClass: r.AssetClass, Currency: r.Currency,
			YfinanceSymbol: crudStrVal(r.YfinanceSymbol), StooqSymbol: crudStrVal(r.StooqSymbol),
			PreferredProvider: r.PreferredProvider,
			EffectiveYF:       etl.ResolveYFinanceSymbol(mi),
			IsYFOverride:      strings.TrimSpace(crudStrVal(r.YfinanceSymbol)) != "",
			PriceCount:        st.count, LatestPriceDate: st.date,
		})
	}
	return out
}

func crudTxBadgeClass(txType string) string {
	switch strings.ToUpper(strings.TrimSpace(txType)) {
	case "BUY", "DEPOSIT", "DIVIDEND", "INTEREST":
		return "badge-tx-in"
	case "SELL", "WITHDRAWAL":
		return "badge-tx-out"
	case "FEE", "TAX":
		return "badge-tx-cost"
	default:
		return "badge-tx-neutral"
	}
}

func crudTransactionViews(rows []db.Transaction) []transactionView {
	out := make([]transactionView, 0, len(rows))
	for _, r := range rows {
		out = append(out, transactionView{
			ID: r.ID, AccountID: r.AccountID, AccountName: crudStrVal(r.AccountName),
			InstrumentLabel: crudStrVal(r.InstrumentLabel), TxType: r.TxType,
			TxBadgeClass: crudTxBadgeClass(r.TxType), TradeDate: r.TradeDate,
			QuantityFmt: db.FormatDecimalPlaces(r.Quantity, 0, 8),
			PriceFmt:    db.FormatDecimalPlaces(r.Price, 2, 6),
			GrossFmt:    db.FormatDecimalPlaces(r.GrossAmount, 2, 2),
			FeeFmt:      db.FormatDecimalPlaces(r.Fee, 2, 2),
			TaxFmt:      db.FormatDecimalPlaces(r.Tax, 2, 2),
			NetFmt:      db.FormatDecimalPlaces(r.NetAmount, 2, 2),
			Currency:    r.Currency,
			Notes:       r.Notes,
		})
	}
	return out
}

func crudCashBalanceViews(rows []db.CashBalance) []cashBalanceView {
	out := make([]cashBalanceView, 0, len(rows))
	for _, r := range rows {
		name := crudStrVal(r.AccountName)
		display := name
		if display == "" {
			display = strconv.FormatInt(r.AccountID, 10)
		}
		out = append(out, cashBalanceView{
			ID: r.ID, AccountID: r.AccountID, AccountName: name, AccountDisplay: display,
			AsOfDate: r.AsOfDate, Currency: r.Currency,
			BalanceFmt: db.FormatDecimalPlaces(r.Balance, 2, 2), Notes: r.Notes,
		})
	}
	return out
}

func crudManualPriceViews(rows []db.ManualPrice) []manualPriceView {
	out := make([]manualPriceView, 0, len(rows))
	for _, r := range rows {
		label := crudStrVal(r.InstrumentLabel)
		display := label
		if display == "" {
			display = strconv.FormatInt(r.InstrumentID, 10)
		}
		out = append(out, manualPriceView{
			ID: r.ID, InstrumentID: r.InstrumentID, InstrumentLabel: label, InstrumentDisplay: display,
			PriceDate: r.PriceDate, PriceFmt: db.FormatDecimalPlaces(r.Price, 2, 6),
			Currency: r.Currency, Notes: r.Notes,
		})
	}
	return out
}

func crudEffectivePriceViews(rows []db.EffectivePrice) []effectivePriceView {
	out := make([]effectivePriceView, 0, len(rows))
	for _, r := range rows {
		out = append(out, effectivePriceView{
			InstrumentID: r.InstrumentID, InstrumentLabel: crudStrVal(r.InstrumentLabel),
			PriceDate: r.PriceDate, PriceFmt: db.FormatDecimalPlaces(r.Price, 2, 6),
			Currency: r.Currency, Source: r.Source, IsManual: r.IsManual,
		})
	}
	return out
}

// ---------------------------------------------------------------------------
// Form parsing + validation outcome plumbing
// ---------------------------------------------------------------------------

type crudOutcome struct {
	fieldErrs map[string][]string
	formErrs  []string
}

func (o *crudOutcome) has() bool {
	return o != nil && (len(o.fieldErrs) > 0 || len(o.formErrs) > 0)
}

func (o *crudOutcome) addField(field, msg string) {
	if o.fieldErrs == nil {
		o.fieldErrs = map[string][]string{}
	}
	o.fieldErrs[field] = append(o.fieldErrs[field], msg)
}

// crudParseFormData mirrors Python _parse_form_data: JSON object bodies or
// urlencoded bodies (last value wins, keep_blank_values).
func crudParseFormData(r *http.Request) bondsFormValues {
	out := bondsFormValues{}
	body, err := io.ReadAll(io.LimitReader(r.Body, crudFormMaxBody))
	if err != nil || len(body) == 0 {
		return out
	}
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.Contains(ct, "application/json") {
		var payload map[string]any
		if err := json.Unmarshal(body, &payload); err != nil {
			return out
		}
		for k, v := range payload {
			if v == nil {
				out[k] = ""
			} else {
				out[k] = fmt.Sprint(v)
			}
		}
		return out
	}
	return crudParseFormBody(body)
}

func crudStripErr(err error) string {
	msg := err.Error()
	for {
		changed := false
		for _, p := range []string{"validation error: ", "not found: ", "conflict: ", "crud error: "} {
			if strings.HasPrefix(msg, p) {
				msg = strings.TrimPrefix(msg, p)
				changed = true
			}
		}
		if !changed {
			return msg
		}
	}
}

// crudFieldForMessage maps a db validation message to a form field when the
// message starts with the field name (Python field_errors parity).
func crudFieldForMessage(msg string, fields []string) string {
	lower := strings.ToLower(msg)
	if strings.HasPrefix(lower, "exchange mic") {
		if slices.Contains(fields, "exchange_mic") {
			return "exchange_mic"
		}
	}
	if strings.HasPrefix(lower, "isin") {
		if slices.Contains(fields, "isin") {
			return "isin"
		}
	}
	first := lower
	if i := strings.IndexAny(lower, " ."); i >= 0 {
		first = lower[:i]
	}
	for _, f := range fields {
		if f == first {
			return f
		}
	}
	return ""
}

// crudClassifyErr maps a db error to (status, outcome) for create/update:
// not-found -> 404 (handled by caller via status), validation/conflict ->
// 422 outcome, other -> 500.
func crudClassifyErr(err error, fields []string) (int, *crudOutcome) {
	msg := crudStripErr(err)
	if errors.Is(err, db.ErrNotFound) {
		return http.StatusNotFound, &crudOutcome{formErrs: []string{msg}}
	}
	if errors.Is(err, db.ErrConflict) {
		return http.StatusUnprocessableEntity, &crudOutcome{formErrs: []string{msg}}
	}
	if errors.Is(err, db.ErrValidation) {
		out := &crudOutcome{}
		if f := crudFieldForMessage(msg, fields); f != "" {
			out.addField(f, msg)
		} else {
			out.formErrs = append(out.formErrs, msg)
		}
		return http.StatusUnprocessableEntity, out
	}
	return http.StatusInternalServerError, &crudOutcome{formErrs: []string{msg}}
}

func crudRequiredInt(form bondsFormValues, field string, out *crudOutcome) int64 {
	raw := strings.TrimSpace(form.Get(field))
	if raw == "" {
		out.addField(field, fmt.Sprintf("%s is required.", field))
		return 0
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		out.addField(field, fmt.Sprintf("%s must be a valid integer.", field))
		return 0
	}
	if n <= 0 {
		out.addField(field, fmt.Sprintf("%s must be > 0.", field))
		return 0
	}
	return n
}

func crudOptionalInt(form bondsFormValues, field string, out *crudOutcome) *int64 {
	p, err := db.ParsePositiveInt(form.Get(field), field)
	if err != nil {
		out.addField(field, crudStripErr(err))
		return nil
	}
	return p
}

func crudDecimal(form bondsFormValues, field string, maxDec int, allowNeg, allowZero bool, def *decimal.Decimal, out *crudOutcome) decimal.Decimal {
	v, err := db.ParseDecimalValue(form.Get(field), field, maxDec, allowNeg, allowZero, def)
	if err != nil {
		out.addField(field, crudStripErr(err))
		return decimal.Zero
	}
	return v
}

var zeroDecimal = decimal.Zero

// ---------------------------------------------------------------------------
// Handlers
// ---------------------------------------------------------------------------

type crudHandlers struct {
	s   *Server
	mgr *db.DBManager
}

func crudIsPartial(r *http.Request) bool {
	return IsHtmxRequest(r) || strings.TrimSpace(r.Header.Get("HX-Target")) == "crud-workspace"
}

// renderCrud renders the full crud page or the workspace partial, matching
// Python _render_workspace (HX-Request) plus the HX-Target check.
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

type crudSpec struct {
	section  string
	title    string
	singular string
	page     string
	fields   []string
	loadData func(ctx context.Context, vals map[string]string) (map[string]any, error)
	editForm func(ctx context.Context, id int64) (bondsFormValues, bool, error)
	create   func(ctx context.Context, form bondsFormValues) (*crudOutcome, error)
	update   func(ctx context.Context, id int64, form bondsFormValues) (*crudOutcome, error)
	del      func(ctx context.Context, id int64) error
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
	default: // manual-prices
		return withCrudPage(def, map[string]any{"manual_prices": []manualPriceView{}, "effective_prices": []effectivePriceView{}, "instruments": []instrumentView{}})
	}
}

func withCrudPage(def, m map[string]any) map[string]any {
	for k, v := range def {
		m[k] = v
	}
	return m
}

func (h *crudHandlers) baseContext(spec *crudSpec, sectionData map[string]any, form bondsFormValues, out *crudOutcome, editID int64, notice *Banner) map[string]any {
	if form == nil {
		form = bondsFormValues{}
	}
	openForm := editID > 0 || (out != nil && out.has())
	data := map[string]any{
		"Title":               spec.title,
		"ActiveNav":           "transactions",
		"active_section":      spec.section,
		"use_htmx_tabs":       true,
		"tax_wrappers":        db.TaxWrappers,
		"account_types":       db.AccountTypes,
		"asset_classes":       db.AssetClasses,
		"preferred_providers": db.PreferredProviders,
		"tx_types":            db.TxTypes,
		"today_iso":           time.Now().Format("2006-01-02"),
		"form_values":         form,
		"errors":              map[string][]string{},
		"form_errors":         []string{},
		"edit_id":             editID,
		"open_form":           openForm,
		// active_checked mirrors the accounts template checkbox state.
		"active_checked": crudActiveChecked(form),
	}
	if out != nil {
		if out.fieldErrs != nil {
			data["errors"] = out.fieldErrs
		}
		if out.formErrs != nil {
			data["form_errors"] = out.formErrs
		}
	}
	if notice != nil {
		data["notice"] = *notice
		data["Banner"] = *notice
	}
	for k, v := range sectionData {
		data[k] = v
	}
	if _, ok := data["pagination"]; !ok {
		data["pagination"] = crudBuildPagination("/"+spec.section, "page", "per_page", nil, 1, 10, 0)
	}
	if _, ok := data["filter_values"]; !ok {
		data["filter_values"] = map[string]string{}
	}
	// Pre-select active filtered account on fresh create forms for convenience.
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

func crudActiveChecked(form bondsFormValues) bool {
	v, ok := form["active"]
	if !ok {
		return true
	}
	return parseCheckbox(v, true)
}

// loadRead mirrors Python _load_read_context.
func (h *crudHandlers) loadRead(spec *crudSpec, vals map[string]string) (map[string]any, *Banner) {
	if h.mgr == nil || h.mgr.Path() == "" {
		if _, err := os.Stat(h.s.Config().DBPath); err != nil {
			return h.baseContext(spec, h.emptyData(spec.section), nil, nil, 0,
				&Banner{Level: "warning", Title: "Database not initialized", Message: "Apply the PingFin schema to create ledger tables.", Dismissible: false}), nil
		}
	}
	if _, err := os.Stat(h.mgr.Path()); err != nil && h.mgr.Path() != "" {
		return h.baseContext(spec, h.emptyData(spec.section), nil, nil, 0,
			&Banner{Level: "warning", Title: "Database not initialized", Message: "Apply the PingFin schema to create ledger tables.", Dismissible: false}), nil
	}
	data, err := spec.loadData(context.Background(), vals)
	if err != nil {
		return h.baseContext(spec, h.emptyData(spec.section), nil, nil, 0,
			&Banner{Level: "warning", Title: "Database schema missing", Message: "Apply the PingFin schema before recording ledger entries.", Dismissible: false}), nil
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
		ctx, _ := h.loadRead(spec, vals)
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
		out, err := spec.create(r.Context(), form)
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
		notice := &Banner{Level: "success", Title: fmt.Sprintf("%s saved", spec.singular), Message: fmt.Sprintf("Created %s successfully.", strings.ToLower(spec.singular)), Dismissible: true}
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
		// Pre-check existence (Python _handle_update 404s before validation).
		if _, found, err := spec.editForm(r.Context(), id); err != nil {
			writeJSONDetail(w, http.StatusInternalServerError, crudStripErr(err))
			return
		} else if !found {
			writeJSONDetail(w, http.StatusNotFound, fmt.Sprintf("%s %d not found.", spec.singular, id))
			return
		}
		form := crudParseFormData(r)
		out, err := spec.update(r.Context(), id, form)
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
		notice := &Banner{Level: "success", Title: fmt.Sprintf("%s updated", spec.singular), Message: fmt.Sprintf("Saved changes to %s #%d.", strings.ToLower(spec.singular), id), Dismissible: true}
		data := h.baseContext(spec, h.loadDataOrEmpty(spec, crudValsFromForm(form)), nil, nil, 0, notice)
		h.renderCrud(w, r, spec.page, data, http.StatusOK)
	}
}

func (h *crudHandlers) handleDelete(spec *crudSpec) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(r, "item_id")
		if !ok {
			writeJSONDetail(w, http.StatusNotFound, fmt.Sprintf("%s %s not found.", spec.singular, r.PathValue("item_id")))
			return
		}
		if err := spec.del(r.Context(), id); err != nil {
			if errors.Is(err, db.ErrNotFound) {
				writeJSONDetail(w, http.StatusNotFound, crudStripErr(err))
				return
			}
			if errors.Is(err, db.ErrConflict) {
				out := &crudOutcome{formErrs: []string{crudStripErr(err)}}
				data := h.baseContext(spec, h.loadDataOrEmpty(spec, crudQueryVals(r.URL.Query())), nil, out, 0, nil)
				h.renderCrud(w, r, spec.page, data, http.StatusConflict)
				return
			}
			writeJSONDetail(w, http.StatusInternalServerError, crudStripErr(err))
			return
		}
		notice := &Banner{Level: "info", Title: fmt.Sprintf("%s deleted", spec.singular), Message: fmt.Sprintf("Removed %s #%d.", strings.ToLower(spec.singular), id), Dismissible: true}
		data := h.baseContext(spec, h.loadDataOrEmpty(spec, crudQueryVals(r.URL.Query())), nil, nil, 0, notice)
		h.renderCrud(w, r, spec.page, data, http.StatusOK)
	}
}

func pathID(r *http.Request, name string) (int64, bool) {
	v, err := strconv.ParseInt(strings.TrimSpace(r.PathValue(name)), 10, 64)
	return v, err == nil
}

// handleBondsCRUD serves GET /transactions/bonds: renders the eb9q
// crud_bonds section inside the transactions CRUD workspace (tabs + notices).
func (h *crudHandlers) handleBondsCRUD(w http.ResponseWriter, r *http.Request) {
	asOf, err := parseAsOfDate(r.URL.Query().Get("as_of"))
	if err != nil {
		writeJSONDetail(w, http.StatusBadRequest, err.Error())
		return
	}
	openCPI := parseCheckbox(r.URL.Query().Get("cpi"), true)
	bh := &bondsHandlers{s: h.s, mgr: h.mgr}
	data := bh.crudContext(r.Context(), r, asOf, nil, nil, nil, nil, nil, false, false, openCPI)
	data["use_htmx_tabs"] = true
	// crudContext only sets a notice on collect error; ensure keys exist.
	if _, ok := data["notice"]; !ok {
		data["notice"] = nil
	}
	h.renderCrud(w, r, "crud_bonds_tx", data, http.StatusOK)
}

// ---------------------------------------------------------------------------
// Registration
// ---------------------------------------------------------------------------

func crudSpecs(h *crudHandlers) []*crudSpec {
	accountFields := []string{"name", "broker", "account_type", "tax_wrapper", "currency", "notes", "active"}
	instrumentFields := []string{"isin", "exchange_mic", "ticker", "name", "asset_class", "currency", "yfinance_symbol", "stooq_symbol", "preferred_provider"}
	txFields := []string{"account_id", "instrument_id", "tx_type", "trade_date", "settlement_date", "quantity", "price", "gross_amount", "fee", "tax", "net_amount", "currency", "fx_rate", "notes"}
	cbFields := []string{"account_id", "currency", "as_of_date", "balance", "notes"}
	mpFields := []string{"instrument_id", "price_date", "price", "currency", "notes"}

	parseAccount := func(form bondsFormValues) (db.AccountInput, *crudOutcome) {
		out := &crudOutcome{}
		active, err := db.ParseBoolFlag(form.Get("active"), true)
		if err != nil {
			out.formErrs = append(out.formErrs, crudStripErr(err))
		}
		in := db.AccountInput{
			Name: form.Get("name"), Broker: form.Get("broker"),
			AccountType: form.Get("account_type"), TaxWrapper: form.Get("tax_wrapper"),
			Currency: form.Get("currency"), Notes: form.Get("notes"),
		}
		if err == nil {
			in.Active = &active
		}
		if out.has() {
			return in, out
		}
		return in, nil
	}
	parseInstrument := func(form bondsFormValues) db.InstrumentInput {
		return db.InstrumentInput{
			ISIN: strPtrOrNil(form.Get("isin")), ExchangeMIC: form.Get("exchange_mic"),
			Ticker: form.Get("ticker"), Name: form.Get("name"), AssetClass: form.Get("asset_class"),
			Currency: form.Get("currency"), YfinanceSymbol: strPtrOrNil(form.Get("yfinance_symbol")),
			StooqSymbol: strPtrOrNil(form.Get("stooq_symbol")), PreferredProvider: form.Get("preferred_provider"),
		}
	}
	parseTx := func(form bondsFormValues) (db.TransactionInput, *crudOutcome) {
		out := &crudOutcome{}
		in := db.TransactionInput{
			AccountID:    crudRequiredInt(form, "account_id", out),
			InstrumentID: crudOptionalInt(form, "instrument_id", out),
			TxType:       form.Get("tx_type"),
			TradeDate:    form.Get("trade_date"),
			Quantity:     crudDecimal(form, "quantity", 8, true, true, &zeroDecimal, out),
			Price:        crudDecimal(form, "price", 6, false, true, &zeroDecimal, out),
			GrossAmount:  crudDecimal(form, "gross_amount", 2, true, true, &zeroDecimal, out),
			Fee:          crudDecimal(form, "fee", 2, false, true, &zeroDecimal, out),
			Tax:          crudDecimal(form, "tax", 2, false, true, &zeroDecimal, out),
			Currency:     form.Get("currency"),
			Notes:        form.Get("notes"),
		}
		if strings.TrimSpace(form.Get("settlement_date")) != "" {
			v := form.Get("settlement_date")
			in.SettlementDate = &v
		}
		if strings.TrimSpace(form.Get("net_amount")) != "" {
			v := crudDecimal(form, "net_amount", 2, true, true, nil, out)
			in.NetAmount = &v
		}
		if strings.TrimSpace(form.Get("fx_rate")) != "" {
			v := crudDecimal(form, "fx_rate", 6, false, false, nil, out)
			in.FxRate = &v
		}
		if out.has() {
			return in, out
		}
		return in, nil
	}
	parseCB := func(form bondsFormValues) (db.CashBalanceInput, *crudOutcome) {
		out := &crudOutcome{}
		in := db.CashBalanceInput{
			AccountID: crudRequiredInt(form, "account_id", out),
			Currency:  form.Get("currency"), AsOfDate: form.Get("as_of_date"),
			Balance: crudDecimal(form, "balance", 2, true, true, nil, out),
			Notes:   form.Get("notes"),
		}
		if out.has() {
			return in, out
		}
		return in, nil
	}
	parseMP := func(form bondsFormValues) (db.ManualPriceInput, *crudOutcome) {
		out := &crudOutcome{}
		in := db.ManualPriceInput{
			InstrumentID: crudRequiredInt(form, "instrument_id", out),
			PriceDate:    form.Get("price_date"),
			Price:        crudDecimal(form, "price", 6, false, false, nil, out),
			Currency:     form.Get("currency"), Notes: form.Get("notes"),
		}
		if out.has() {
			return in, out
		}
		return in, nil
	}

	return []*crudSpec{
		{
			section: "accounts", title: "PingFin — Accounts", singular: "Account", page: "crud_accounts", fields: accountFields,
			loadData: func(ctx context.Context, vals map[string]string) (map[string]any, error) {
				page, perPage := crudPageParams(vals, "page", "per_page")
				filters := map[string]string{"search": vals["search"], "account_type": vals["account_type"]}
				rows, total, effPage, err := db.ListAccountsPage(ctx, h.mgr.ReadQueries(),
					db.AccountPageFilter{Search: vals["search"], AccountType: vals["account_type"]},
					db.PageParams{Page: page, PerPage: perPage})
				if err != nil {
					return nil, err
				}
				return map[string]any{"accounts": crudAccountViews(rows),
					"pagination":    crudBuildPagination("/accounts", "page", "per_page", filters, effPage, perPage, total),
					"filter_values": vals}, nil
			},
			editForm: func(ctx context.Context, id int64) (bondsFormValues, bool, error) {
				rec, err := db.GetAccount(ctx, h.mgr.ReadQueries(), id)
				if err != nil {
					return nil, false, err
				}
				if rec == nil {
					return nil, false, nil
				}
				active := "false"
				if rec.Active {
					active = "true"
				}
				return bondsFormValues{
					"name": rec.Name, "broker": rec.Broker, "account_type": rec.AccountType,
					"tax_wrapper": rec.TaxWrapper, "currency": rec.Currency, "notes": rec.Notes, "active": active,
				}, true, nil
			},
			create: func(ctx context.Context, form bondsFormValues) (*crudOutcome, error) {
				in, out := parseAccount(form)
				if out != nil && out.has() {
					return out, nil
				}
				_, err := db.CreateAccount(ctx, h.mgr.Queries(), in)
				return nil, err
			},
			update: func(ctx context.Context, id int64, form bondsFormValues) (*crudOutcome, error) {
				in, out := parseAccount(form)
				if out != nil && out.has() {
					return out, nil
				}
				_, err := db.UpdateAccount(ctx, h.mgr.Queries(), id, in)
				return nil, err
			},
			del: func(ctx context.Context, id int64) error { return db.DeleteAccount(ctx, h.mgr.Queries(), id) },
		},
		{
			section: "instruments", title: "PingFin — Instruments", singular: "Instrument", page: "crud_instruments", fields: instrumentFields,
			loadData: func(ctx context.Context, vals map[string]string) (map[string]any, error) {
				page, perPage := crudPageParams(vals, "page", "per_page")
				filters := map[string]string{"search": vals["search"], "asset_class": vals["asset_class"]}
				rows, total, effPage, err := db.ListInstrumentsPage(ctx, h.mgr.ReadQueries(),
					db.InstrumentPageFilter{Search: vals["search"], AssetClass: vals["asset_class"]},
					db.PageParams{Page: page, PerPage: perPage})
				if err != nil {
					return nil, err
				}
				return map[string]any{"instruments": crudInstrumentViews(ctx, h, rows),
					"pagination":    crudBuildPagination("/instruments", "page", "per_page", filters, effPage, perPage, total),
					"filter_values": vals}, nil
			},
			editForm: func(ctx context.Context, id int64) (bondsFormValues, bool, error) {
				rec, err := db.GetInstrument(ctx, h.mgr.ReadQueries(), id)
				if err != nil {
					return nil, false, err
				}
				if rec == nil {
					return nil, false, nil
				}
				return bondsFormValues{
					"isin": crudStrVal(rec.ISIN), "exchange_mic": rec.ExchangeMIC, "ticker": rec.Ticker,
					"name": rec.Name, "asset_class": rec.AssetClass, "currency": rec.Currency,
					"yfinance_symbol": crudStrVal(rec.YfinanceSymbol), "stooq_symbol": crudStrVal(rec.StooqSymbol),
					"preferred_provider": rec.PreferredProvider,
				}, true, nil
			},
			create: func(ctx context.Context, form bondsFormValues) (*crudOutcome, error) {
				_, err := db.CreateInstrument(ctx, h.mgr.Queries(), parseInstrument(form))
				return nil, err
			},
			update: func(ctx context.Context, id int64, form bondsFormValues) (*crudOutcome, error) {
				_, err := db.UpdateInstrument(ctx, h.mgr.Queries(), id, parseInstrument(form))
				return nil, err
			},
			del: func(ctx context.Context, id int64) error { return db.DeleteInstrument(ctx, h.mgr.Queries(), id) },
		},
		{
			section: "transactions", title: "PingFin — Transactions", singular: "Transaction", page: "crud_transactions", fields: txFields,
			loadData: func(ctx context.Context, vals map[string]string) (map[string]any, error) {
				page, perPage := crudPageParams(vals, "page", "per_page")
				filters := map[string]string{"account_id": vals["account_id"], "tx_type": vals["tx_type"], "search": vals["search"], "date_from": vals["date_from"], "date_to": vals["date_to"]}
				txs, total, effPage, err := db.ListTransactionsPage(ctx, h.mgr.ReadQueries(),
					db.TransactionPageFilter{AccountID: crudFilterInt(vals, "account_id"), TxType: vals["tx_type"], Search: vals["search"], DateFrom: vals["date_from"], DateTo: vals["date_to"]},
					db.PageParams{Page: page, PerPage: perPage})
				if err != nil {
					return nil, err
				}
				accs, err := db.ListAccounts(ctx, h.mgr.ReadQueries(), false)
				if err != nil {
					return nil, err
				}
				insts, err := db.ListInstruments(ctx, h.mgr.ReadQueries())
				if err != nil {
					return nil, err
				}
				return map[string]any{
					"transactions":  crudTransactionViews(txs),
					"accounts":      crudAccountViews(accs),
					"instruments":   crudInstrumentViews(ctx, h, insts),
					"pagination":    crudBuildPagination("/transactions", "page", "per_page", filters, effPage, perPage, total),
					"filter_values": vals,
				}, nil
			},
			editForm: func(ctx context.Context, id int64) (bondsFormValues, bool, error) {
				rec, err := db.GetTransaction(ctx, h.mgr.ReadQueries(), id)
				if err != nil {
					return nil, false, err
				}
				if rec == nil {
					return nil, false, nil
				}
				instID := ""
				if rec.InstrumentID != nil {
					instID = strconv.FormatInt(*rec.InstrumentID, 10)
				}
				settle := ""
				if rec.SettlementDate != nil {
					settle = *rec.SettlementDate
				}
				fx := ""
				if rec.FxRate != nil {
					fx = db.FormatDecimalPlaces(*rec.FxRate, 2, 6)
				}
				return bondsFormValues{
					"account_id": strconv.FormatInt(rec.AccountID, 10), "instrument_id": instID,
					"tx_type": rec.TxType, "trade_date": rec.TradeDate, "settlement_date": settle,
					"quantity":     db.FormatDecimalPlaces(rec.Quantity, 0, 8),
					"price":        db.FormatDecimalPlaces(rec.Price, 2, 6),
					"gross_amount": db.FormatDecimalPlaces(rec.GrossAmount, 2, 2),
					"fee":          db.FormatDecimalPlaces(rec.Fee, 2, 2),
					"tax":          db.FormatDecimalPlaces(rec.Tax, 2, 2),
					"net_amount":   db.FormatDecimalPlaces(rec.NetAmount, 2, 2),
					"currency":     rec.Currency, "fx_rate": fx, "notes": rec.Notes,
				}, true, nil
			},
			create: func(ctx context.Context, form bondsFormValues) (*crudOutcome, error) {
				in, out := parseTx(form)
				if out != nil && out.has() {
					return out, nil
				}
				_, err := db.CreateTransaction(ctx, h.mgr.Queries(), in)
				return nil, err
			},
			update: func(ctx context.Context, id int64, form bondsFormValues) (*crudOutcome, error) {
				in, out := parseTx(form)
				if out != nil && out.has() {
					return out, nil
				}
				_, err := db.UpdateTransaction(ctx, h.mgr.Queries(), id, in)
				return nil, err
			},
			del: func(ctx context.Context, id int64) error { return db.DeleteTransaction(ctx, h.mgr.Queries(), id) },
		},
		{
			section: "cash-balances", title: "PingFin — Cash Balances", singular: "Cash balance", page: "crud_cash_balances", fields: cbFields,
			loadData: func(ctx context.Context, vals map[string]string) (map[string]any, error) {
				page, perPage := crudPageParams(vals, "page", "per_page")
				filters := map[string]string{"account_id": vals["account_id"], "currency": vals["currency"], "date_from": vals["date_from"], "date_to": vals["date_to"]}
				rows, total, effPage, err := db.ListCashBalancesPage(ctx, h.mgr.ReadQueries(),
					db.CashBalancePageFilter{AccountID: crudFilterInt(vals, "account_id"), Currency: vals["currency"], DateFrom: vals["date_from"], DateTo: vals["date_to"]},
					db.PageParams{Page: page, PerPage: perPage})
				if err != nil {
					return nil, err
				}
				accs, err := db.ListAccounts(ctx, h.mgr.ReadQueries(), false)
				if err != nil {
					return nil, err
				}
				return map[string]any{"cash_balances": crudCashBalanceViews(rows), "accounts": crudAccountViews(accs),
					"pagination":    crudBuildPagination("/cash-balances", "page", "per_page", filters, effPage, perPage, total),
					"filter_values": vals}, nil
			},
			editForm: func(ctx context.Context, id int64) (bondsFormValues, bool, error) {
				rec, err := db.GetCashBalance(ctx, h.mgr.ReadQueries(), id)
				if err != nil {
					return nil, false, err
				}
				if rec == nil {
					return nil, false, nil
				}
				return bondsFormValues{
					"account_id": strconv.FormatInt(rec.AccountID, 10), "currency": rec.Currency,
					"as_of_date": rec.AsOfDate, "balance": db.FormatDecimalPlaces(rec.Balance, 2, 2), "notes": rec.Notes,
				}, true, nil
			},
			create: func(ctx context.Context, form bondsFormValues) (*crudOutcome, error) {
				in, out := parseCB(form)
				if out != nil && out.has() {
					return out, nil
				}
				_, err := db.CreateCashBalance(ctx, h.mgr.Queries(), in)
				return nil, err
			},
			update: func(ctx context.Context, id int64, form bondsFormValues) (*crudOutcome, error) {
				in, out := parseCB(form)
				if out != nil && out.has() {
					return out, nil
				}
				_, err := db.UpdateCashBalance(ctx, h.mgr.Queries(), id, in)
				return nil, err
			},
			del: func(ctx context.Context, id int64) error { return db.DeleteCashBalance(ctx, h.mgr.Queries(), id) },
		},
		{
			section: "manual-prices", title: "PingFin — Manual Prices", singular: "Manual price", page: "crud_manual_prices", fields: mpFields,
			loadData: func(ctx context.Context, vals map[string]string) (map[string]any, error) {
				page, perPage := crudPageParams(vals, "page", "per_page")
				filters := map[string]string{"search": vals["search"], "date_from": vals["date_from"], "date_to": vals["date_to"]}
				rows, total, effPage, err := db.ListManualPricesPage(ctx, h.mgr.ReadQueries(),
					db.ManualPricePageFilter{Search: vals["search"], DateFrom: vals["date_from"], DateTo: vals["date_to"]},
					db.PageParams{Page: page, PerPage: perPage})
				if err != nil {
					return nil, err
				}
				eff, err := db.GetLatestEffectivePrices(ctx, h.mgr.ReadQueries(), "")
				if err != nil {
					return nil, err
				}
				insts, err := db.ListInstruments(ctx, h.mgr.ReadQueries())
				if err != nil {
					return nil, err
				}
				return map[string]any{
					"manual_prices":    crudManualPriceViews(rows),
					"effective_prices": crudEffectivePriceViews(eff),
					"instruments":      crudInstrumentViews(ctx, h, insts),
					"pagination":       crudBuildPagination("/manual-prices", "page", "per_page", filters, effPage, perPage, total),
					"filter_values":    vals,
				}, nil
			},
			editForm: func(ctx context.Context, id int64) (bondsFormValues, bool, error) {
				rec, err := db.GetManualPrice(ctx, h.mgr.ReadQueries(), id)
				if err != nil {
					return nil, false, err
				}
				if rec == nil {
					return nil, false, nil
				}
				return bondsFormValues{
					"instrument_id": strconv.FormatInt(rec.InstrumentID, 10), "price_date": rec.PriceDate,
					"price": db.FormatDecimalPlaces(rec.Price, 2, 6), "currency": rec.Currency, "notes": rec.Notes,
				}, true, nil
			},
			create: func(ctx context.Context, form bondsFormValues) (*crudOutcome, error) {
				in, out := parseMP(form)
				if out != nil && out.has() {
					return out, nil
				}
				_, err := db.CreateManualPrice(ctx, h.mgr.Queries(), in)
				return nil, err
			},
			update: func(ctx context.Context, id int64, form bondsFormValues) (*crudOutcome, error) {
				in, out := parseMP(form)
				if out != nil && out.has() {
					return out, nil
				}
				_, err := db.UpdateManualPrice(ctx, h.mgr.Queries(), id, in)
				return nil, err
			},
			del: func(ctx context.Context, id int64) error { return db.DeleteManualPrice(ctx, h.mgr.Queries(), id) },
		},
	}
}

func strPtrOrNil(s string) *string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	v := s
	return &v
}

// RegisterCRUDRoutes registers all manual-entry CRUD routes and the
// BOSSA/XTB import UI routes on s. Template pages are registered via
// the shared embedded templates FS, so it is safe to call alongside
// RegisterBondsRoutes.
var crudTemplateFiles = []string{
	"templates/crud_page.html",
	"templates/partials/crud_workspace.html",
	"templates/partials/crud_pagination.html",
	"templates/partials/crud_tabs.html",
	"templates/partials/crud_accounts.html",
	"templates/partials/crud_instruments.html",
	"templates/partials/crud_transactions.html",
	"templates/partials/crud_cash_balances.html",
	"templates/partials/crud_manual_prices.html",
	"templates/partials/crud_bonds.html",
}

func RegisterCRUDRoutes(s *Server, mgr *db.DBManager) {
	s.setDBManager(mgr)
	ts := s.Templates()
	const tabs = "templates/partials/crud_tabs.html"
	pages := []struct {
		name  string
		files []string
	}{
		{"crud_accounts", crudTemplateFiles},
		{"crud_instruments", crudTemplateFiles},
		{"crud_transactions", crudTemplateFiles},
		{"crud_cash_balances", crudTemplateFiles},
		{"crud_manual_prices", crudTemplateFiles},
		{"crud_bonds_tx", crudTemplateFiles},
		{"import_bossa", []string{"templates/imports/bossa.html", tabs, "templates/imports/partials/bossa_preview.html"}},
		{"import_xtb", []string{"templates/imports/xtb.html", tabs, "templates/imports/partials/xtb_preview.html"}},
	}
	for _, page := range pages {
		if err := ts.RegisterPage(page.name, page.files...); err != nil {
			panic(fmt.Sprintf("pingfin web: register crud page %s: %v", page.name, err))
		}
	}

	h := &crudHandlers{s: s, mgr: mgr}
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
