package web

import (
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"strings"

	"pingfin/internal/db"
	"pingfin/internal/imports"
)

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
		form := parseFormBody(body)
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
	setBanner(data, banner, "banner")
	return data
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
