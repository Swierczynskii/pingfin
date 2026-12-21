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

func extractBossaPayload(w http.ResponseWriter, r *http.Request) ([]byte, string, error) {
	r.Body = http.MaxBytesReader(w, r.Body, bossaMaxUploadBytes)
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.Contains(ct, "multipart/form-data") {
		if err := r.ParseMultipartForm(1 << 20); err != nil && !strings.Contains(err.Error(), "http: request body too large") {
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
		form := parseFormBody(body)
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
	setBanner(data, banner, "banner")
	return data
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
