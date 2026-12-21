// Go web broker-import UI routes (ports of bossa_import_routes.py and
// xtb_import_routes.py): multipart upload -> preview (HTMX partial or full
// page) and idempotent commit via internal/imports. Upload bodies are
// capped with http.MaxBytesReader.
package web

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"

	"pingfin/internal/db"
	"pingfin/internal/imports"
)

const (
	bossaMaxUploadBytes = 8 << 20  // 8 MiB CSV
	xtbMaxUploadBytes   = 16 << 20 // 16 MiB XLSX (zip limits enforced again in parser)
)

// importErr builds an error with a verbatim Python message (trailing period
// included for banner parity; avoids ST1005 on literal Errorf calls).
func importErr(msg string) error { return errors.New(msg) }

// ---------------------------------------------------------------------------
// View models
// ---------------------------------------------------------------------------

type bossaRowView struct {
	RowNumber      int
	TradeDate      string
	AccountRaw     string
	TaxWrapper     string
	TxType         string
	OperationTitle string
	InstrumentName string
	ISIN           string
	Ticker         string
	FxDisplay      string
	HasQuantity    bool
	QuantityFmt    string
	HasUnitPrice   bool
	UnitPriceFmt   string
	HasCharges     bool
	ChargesFmt     string
	NetFmt         string
	NetPositive    bool
	NetNegative    bool
	Currency       string
	Status         string
	Warning        string
}

type bossaPreviewView struct {
	Rows                []bossaRowView
	Total               int
	New                 int
	Duplicates          int
	Warnings            int
	WarningMessages     []string
	AccountsToCreate    []string
	InstrumentsToCreate []string
}

func bossaPreviewToView(p *imports.BossaImportPreview) *bossaPreviewView {
	if p == nil {
		return nil
	}
	out := &bossaPreviewView{
		Total: p.Total, New: p.New, Duplicates: p.Duplicates, Warnings: p.Warnings,
		WarningMessages: p.WarningMessages, AccountsToCreate: p.AccountsToCreate,
		InstrumentsToCreate: p.InstrumentsToCreate,
	}
	for _, row := range p.Rows {
		charges := row.Fee.Add(row.Tax)
		fx := ""
		if row.FxRate != nil {
			fx = fmt.Sprintf("%s/%s @ %s", crudStrVal(row.FxFromCurrency), crudStrVal(row.FxToCurrency),
				db.FormatDecimalPlaces(*row.FxRate, 4, 6))
		}
		out.Rows = append(out.Rows, bossaRowView{
			RowNumber: row.RowNumber, TradeDate: row.TradeDate, AccountRaw: row.AccountRaw,
			TaxWrapper: row.TaxWrapper, TxType: crudStrVal(row.TxType), OperationTitle: row.OperationTitle,
			InstrumentName: crudStrVal(row.InstrumentName), ISIN: crudStrVal(row.ISIN), Ticker: crudStrVal(row.Ticker),
			FxDisplay:    fx,
			HasQuantity:  !row.Quantity.IsZero(),
			QuantityFmt:  db.FormatDecimalPlaces(row.Quantity, 0, 8),
			HasUnitPrice: !row.UnitPrice.IsZero(),
			UnitPriceFmt: db.FormatDecimalPlaces(row.UnitPrice, 2, 6),
			HasCharges:   !charges.IsZero(),
			ChargesFmt:   db.FormatDecimalPlaces(charges, 2, 2),
			NetFmt:       db.FormatDecimalPlaces(row.NetAmount, 2, 2),
			NetPositive:  row.NetAmount.IsPositive(),
			NetNegative:  row.NetAmount.IsNegative(),
			Currency:     row.Currency, Status: row.Status, Warning: crudStrVal(row.Warning),
		})
	}
	return out
}

type xtbRowView struct {
	RowNumber   int
	IsSkipped   bool
	IsDuplicate bool
	Warning     string
	TradeDate   string
	RawType     string
	TxType      string
	Ticker      string
	ExchangeMIC string
	QuantityFmt string
	PriceFmt    string
	GrossFmt    string
	FeeFmt      string
	TaxFmt      string
	NetFmt      string
	Currency    string
	OpID        string
}

type xtbPreviewView struct {
	AccountNumber     string
	AccountID         *int64
	AccountName       string
	WillCreateAccount bool
	Currency          string
	TaxWrapper        string
	Filename          string
	DateFrom          string
	DateTo            string
	Rows              []xtbRowView
	TotalCount        int
	NewCount          int
	DuplicateCount    int
	SkippedCount      int
	Warnings          []string
}

func xtbPreviewToView(p *imports.XTBImportPreview) *xtbPreviewView {
	if p == nil {
		return nil
	}
	out := &xtbPreviewView{
		AccountNumber: p.AccountNumber, AccountID: p.AccountID, AccountName: p.AccountName,
		WillCreateAccount: p.WillCreateAccount, Currency: p.Currency, TaxWrapper: p.TaxWrapper,
		Filename: p.Filename, DateFrom: p.DateFrom, DateTo: p.DateTo,
		TotalCount: p.TotalCount, NewCount: p.NewCount, DuplicateCount: p.DuplicateCount,
		SkippedCount: p.SkippedCount, Warnings: p.Warnings,
	}
	for _, row := range p.Rows {
		out.Rows = append(out.Rows, xtbRowView{
			RowNumber: row.RowNumber, IsSkipped: row.IsSkipped, IsDuplicate: row.IsDuplicate,
			Warning: crudStrVal(row.Warning), TradeDate: row.TradeDate, RawType: row.RawType,
			TxType: crudStrVal(row.TxType), Ticker: row.Ticker, ExchangeMIC: row.ExchangeMIC,
			QuantityFmt: db.FormatDecimalPlaces(row.Quantity, 0, 8),
			PriceFmt:    db.FormatDecimalPlaces(row.Price, 2, 6),
			GrossFmt:    db.FormatDecimalPlaces(row.GrossAmount, 2, 2),
			FeeFmt:      db.FormatDecimalPlaces(row.Fee, 2, 2),
			TaxFmt:      db.FormatDecimalPlaces(row.Tax, 2, 2),
			NetFmt:      db.FormatDecimalPlaces(row.NetAmount, 2, 2),
			Currency:    row.Currency, OpID: row.OpID,
		})
	}
	return out
}

// ---------------------------------------------------------------------------
// Upload extraction (ports of _extract_csv_payload / _extract_upload_payload)
// ---------------------------------------------------------------------------

func importDisplayFilename(name, fallback string) string {
	name = strings.TrimSpace(strings.ReplaceAll(name, "\\", "/"))
	if name == "" {
		return fallback
	}
	base := filepath.Base(name)
	if base == "." || base == "/" || base == "" {
		return fallback
	}
	return base
}

func readMultipartFile(r *http.Request, field string) ([]byte, string, bool, error) {
	f, header, err := r.FormFile(field)
	if err != nil {
		return nil, "", false, nil //nolint:nilerr // absent file field is not an error here
	}
	defer f.Close() //nolint:errcheck // read-only
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, "", false, err
	}
	return data, header.Filename, true, nil
}

// extractBossaPayload returns CSV bytes + display filename.
func extractBossaPayload(w http.ResponseWriter, r *http.Request) ([]byte, string, error) {
	r.Body = http.MaxBytesReader(w, r.Body, bossaMaxUploadBytes)
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.Contains(ct, "multipart/form-data") {
		if err := r.ParseMultipartForm(1 << 20); err != nil && !strings.Contains(err.Error(), "http: request body too large") {
			// ParseMultipartForm may still populate Form for b64-only posts.
			if r.MultipartForm == nil {
				return nil, "", importErr("Malformed multipart/form-data upload payload.")
			}
		}
		if data, name, ok, err := readMultipartFile(r, "file"); err == nil && ok {
			return data, importDisplayFilename(name, "bossa.csv"), nil
		}
		if r.MultipartForm != nil {
			if vals := r.MultipartForm.Value["csv_b64"]; len(vals) > 0 {
				raw, err := decodeB64Strict(vals[len(vals)-1], "Invalid base64 CSV payload.")
				if err != nil {
					return nil, "", err
				}
				filename := "bossa.csv"
				if fv := r.MultipartForm.Value["filename"]; len(fv) > 0 && strings.TrimSpace(fv[len(fv)-1]) != "" {
					filename = fv[len(fv)-1]
				}
				return raw, filename, nil
			}
		}
		return nil, "", importErr("Please select a BOSSA CSV file to upload.")
	}
	if strings.Contains(ct, "application/x-www-form-urlencoded") {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, "", err
		}
		form := crudParseFormBody(body)
		raw, err := decodeB64Strict(form.Get("csv_b64"), "Invalid base64 CSV payload.")
		if err != nil {
			return nil, "", err
		}
		filename := strings.TrimSpace(form.Get("filename"))
		if filename == "" {
			filename = "bossa.csv"
		}
		return raw, filename, nil
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, "", err
	}
	return body, "bossa.csv", nil
}

// extractXTBPayload returns XLSX bytes + filename (may be "").
func extractXTBPayload(w http.ResponseWriter, r *http.Request) ([]byte, string, error) {
	r.Body = http.MaxBytesReader(w, r.Body, xtbMaxUploadBytes)
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	queryFilename := r.URL.Query().Get("filename")
	if queryFilename == "" {
		queryFilename = r.Header.Get("X-Filename")
	}
	if strings.Contains(ct, "multipart/form-data") {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			if r.MultipartForm == nil {
				return nil, "", importErr("Malformed multipart/form-data request: missing boundary.")
			}
		}
		filename := queryFilename
		if data, name, ok, err := readMultipartFile(r, "file"); err == nil && ok && len(data) > 0 {
			if strings.TrimSpace(name) != "" {
				filename = name
			}
			return data, filename, nil
		}
		if r.MultipartForm != nil {
			if vals := r.MultipartForm.Value["payload_b64"]; len(vals) > 0 && strings.TrimSpace(vals[len(vals)-1]) != "" {
				raw, err := decodeB64Strict(vals[len(vals)-1], "Invalid encoded workbook payload.")
				if err != nil {
					return nil, "", err
				}
				if fv := r.MultipartForm.Value["filename"]; len(fv) > 0 && strings.TrimSpace(fv[len(fv)-1]) != "" {
					filename = fv[len(fv)-1]
				}
				return raw, filename, nil
			}
			if fv := r.MultipartForm.Value["filename"]; len(fv) > 0 && filename == "" {
				filename = fv[len(fv)-1]
			}
		}
		return []byte{}, filename, nil
	}
	if strings.Contains(ct, "application/x-www-form-urlencoded") {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, "", err
		}
		form := crudParseFormBody(body)
		filename := form.Get("filename")
		if strings.TrimSpace(filename) == "" {
			filename = queryFilename
		}
		if strings.TrimSpace(form.Get("payload_b64")) != "" {
			raw, err := decodeB64Strict(form.Get("payload_b64"), "Invalid encoded workbook payload.")
			if err != nil {
				return nil, "", err
			}
			return raw, filename, nil
		}
		return []byte{}, filename, nil
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, "", err
	}
	return body, queryFilename, nil
}

func decodeB64Strict(raw, errMsg string) ([]byte, error) {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" {
		return nil, importErr("No CSV payload provided.")
	}
	out, err := base64.StdEncoding.DecodeString(cleaned)
	if err != nil {
		return nil, fmt.Errorf("%s", errMsg)
	}
	return out, nil
}

// crudParseFormBody parses an urlencoded body (last value wins).
func crudParseFormBody(body []byte) bondsFormValues {
	out := bondsFormValues{}
	values, err := url.ParseQuery(string(body))
	if err != nil && values == nil {
		return out
	}
	for k, vs := range values {
		if len(vs) > 0 {
			out[k] = vs[len(vs)-1]
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// Rendering + contexts
// ---------------------------------------------------------------------------

func bossaContext(preview *bossaPreviewView, result *imports.BossaImportResult, csvB64, filename string, banner *Banner) map[string]any {
	data := map[string]any{
		"Title":          "PingFin — Import BOSSA",
		"ActiveNav":      "transactions",
		"active_section": "import",
		"active_tab":     "bossa",
		"use_htmx_tabs":  false,
		"preview":        preview,
		"result":         result,
		"csv_b64":        csvB64,
		"filename":       filename,
	}
	if banner != nil {
		data["banner"] = *banner
		data["Banner"] = *banner
	}
	return data
}

func xtbContext(preview *xtbPreviewView, result *imports.XTBImportResult, banner *Banner, payloadB64 string) map[string]any {
	data := map[string]any{
		"Title":             "PingFin — Import XTB",
		"ActiveNav":         "transactions",
		"active_section":    "import",
		"active_import_tab": "xtb",
		"use_htmx_tabs":     false,
		"preview":           preview,
		"result":            result,
		"payload_b64":       payloadB64,
	}
	if preview != nil {
		data["preview_filename"] = preview.Filename
	}
	if banner != nil {
		data["banner"] = *banner
		data["Banner"] = *banner
	}
	return data
}

// ---------------------------------------------------------------------------
// Routes
// ---------------------------------------------------------------------------

func registerImportRoutes(s *Server, h *crudHandlers) {
	bossaPage := func(w http.ResponseWriter, r *http.Request) {
		s.RenderPartial(w, r, "import_bossa", bossaContext(nil, nil, "", "bossa.csv", nil), http.StatusOK)
	}
	s.HandleFunc("GET /import", bossaPage)
	s.HandleFunc("GET /import/bossa", bossaPage)
	s.HandleFunc("POST /import/bossa/preview", h.handleBossaPreview)
	s.HandleFunc("POST /import/bossa/commit", h.handleBossaCommit)
	s.HandleFunc("GET /import/xtb", func(w http.ResponseWriter, r *http.Request) {
		s.RenderPartial(w, r, "import_xtb", xtbContext(nil, nil, nil, ""), http.StatusOK)
	})
	s.HandleFunc("POST /import/xtb/preview", h.handleXTBPreview)
	s.HandleFunc("POST /import/xtb/commit", h.handleXTBCommit)
}

func (h *crudHandlers) handleBossaPreview(w http.ResponseWriter, r *http.Request) {
	csvBytes, filename, err := extractBossaPayload(w, r)
	if err == nil && len(strings.TrimSpace(string(csvBytes))) == 0 {
		err = importErr("Please select a non-empty BOSSA CSV file to preview.")
	}
	var preview *imports.BossaImportPreview
	if err == nil {
		preview, err = imports.PreviewBossaImport(r.Context(), h.mgr.ReadDB(), csvBytes)
	}
	if err != nil {
		banner := &Banner{Level: "error", Title: "BOSSA CSV parse error", Message: err.Error(), Dismissible: true}
		h.s.RenderPageOrPartial(w, r, "import_bossa", "bossa_preview", bossaContext(nil, nil, "", "bossa.csv", banner), http.StatusBadRequest)
		return
	}
	csvB64 := base64.StdEncoding.EncodeToString(csvBytes)
	h.s.RenderPageOrPartial(w, r, "import_bossa", "bossa_preview", bossaContext(bossaPreviewToView(preview), nil, csvB64, filename, nil), http.StatusOK)
}

func (h *crudHandlers) handleBossaCommit(w http.ResponseWriter, r *http.Request) {
	csvBytes, filename, err := extractBossaPayload(w, r)
	if err == nil && len(strings.TrimSpace(string(csvBytes))) == 0 {
		err = importErr("No CSV payload provided for import.")
	}
	var result *imports.BossaImportResult
	var updated *imports.BossaImportPreview
	if err == nil {
		result, err = imports.CommitBossaImport(r.Context(), h.mgr.DB(), csvBytes)
	}
	if err == nil {
		updated, err = imports.PreviewBossaImport(r.Context(), h.mgr.ReadDB(), csvBytes)
	}
	if err != nil {
		banner := &Banner{Level: "error", Title: "BOSSA import failed", Message: err.Error(), Dismissible: true}
		h.s.RenderPageOrPartial(w, r, "import_bossa", "bossa_preview", bossaContext(nil, nil, "", "bossa.csv", banner), http.StatusBadRequest)
		return
	}
	var banner *Banner
	if result.Inserted > 0 {
		banner = &Banner{Level: "success", Title: fmt.Sprintf("Imported %d BOSSA transaction(s)", result.Inserted),
			Message:     fmt.Sprintf("Skipped %d duplicate(s), created %d account(s), created %d instrument(s).", result.SkippedDuplicates, result.CreatedAccounts, result.CreatedInstruments),
			Dismissible: true}
	} else {
		banner = &Banner{Level: "info", Title: "No new BOSSA transactions imported",
			Message:     fmt.Sprintf("Skipped %d duplicate(s); warnings: %d.", result.SkippedDuplicates, result.Warnings),
			Dismissible: true}
	}
	csvB64 := base64.StdEncoding.EncodeToString(csvBytes)
	h.s.RenderPageOrPartial(w, r, "import_bossa", "bossa_preview", bossaContext(bossaPreviewToView(updated), result, csvB64, filename, banner), http.StatusOK)
}

func (h *crudHandlers) handleXTBPreview(w http.ResponseWriter, r *http.Request) {
	content, filename, err := extractXTBPayload(w, r)
	if err == nil && len(content) == 0 {
		err = importErr("Please select a non-empty XTB .xlsx file to preview.")
	}
	var preview *imports.XTBImportPreview
	if err == nil {
		preview, err = imports.PreviewXTBImport(r.Context(), h.mgr.ReadDB(), content, filename)
	}
	if err != nil {
		banner := &Banner{Level: "error", Title: "Could not parse XTB file", Message: err.Error(), Dismissible: true}
		h.s.RenderPageOrPartial(w, r, "import_xtb", "xtb_preview", xtbContext(nil, nil, banner, ""), http.StatusUnprocessableEntity)
		return
	}
	payloadB64 := base64.StdEncoding.EncodeToString(content)
	h.s.RenderPageOrPartial(w, r, "import_xtb", "xtb_preview", xtbContext(xtbPreviewToView(preview), nil, nil, payloadB64), http.StatusOK)
}

func (h *crudHandlers) handleXTBCommit(w http.ResponseWriter, r *http.Request) {
	content, filename, err := extractXTBPayload(w, r)
	if err == nil && len(content) == 0 {
		err = importErr("Please select a non-empty XTB .xlsx file to import.")
	}
	var result *imports.XTBImportResult
	if err == nil {
		result, err = imports.CommitXTBImport(r.Context(), h.mgr.DB(), content, filename)
	}
	if err != nil {
		banner := &Banner{Level: "error", Title: "XTB import failed", Message: err.Error(), Dismissible: true}
		h.s.RenderPageOrPartial(w, r, "import_xtb", "xtb_preview", xtbContext(nil, nil, banner, ""), http.StatusUnprocessableEntity)
		return
	}
	level := "info"
	title := "No new transactions to import"
	if result.Inserted > 0 {
		level = "success"
		title = "XTB import committed"
	}
	msg := fmt.Sprintf("Inserted %d new row(s) into %s (%s); skipped %d duplicate(s). Created %d account(s) and %d instrument(s).",
		result.Inserted, result.AccountName, result.Currency, result.SkippedDuplicates, result.CreatedAccounts, result.CreatedInstruments)
	banner := &Banner{Level: level, Title: title, Message: msg, Dismissible: true}
	h.s.RenderPageOrPartial(w, r, "import_xtb", "xtb_preview", xtbContext(nil, result, banner, ""), http.StatusOK)
}
