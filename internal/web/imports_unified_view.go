package web

import (
	"context"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"pingfin/internal/db"
	"pingfin/internal/imports"
)

type unifiedProfileOption struct {
	ID          string
	DisplayName string
	SourceSlug  string
}

type unifiedRowView struct {
	RowNumber      int
	SourceFile     string
	TradeDate      string
	TxType         string
	AccountName    string
	Ticker         string
	ISIN           string
	InstrumentName string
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

type unifiedPreviewView struct {
	ProfileID           string
	ProfileName         string
	SourceSlug          string
	Confidence          int
	Rows                []unifiedRowView
	Total               int
	New                 int
	Duplicates          int
	Warnings            int
	Skipped             int
	WarningMessages     []string
	AccountsToCreate    []string
	InstrumentsToCreate []string
	RowsTruncated       bool
	RowsShown           int
	UnrecognizedCSV     bool
	SampleFilename      string
	SampleEncoding      string
	SampleDelimiter     string
	SampleHeaders       []string
	SampleRows          [][]string
}

type unifiedResultView struct {
	ProfileID                string
	ProfileName              string
	Inserted                 int
	SkippedDuplicates        int
	SkippedWarnings          int
	CreatedAccounts          int
	CreatedInstruments       int
	CreatedAccountNames      []string
	CreatedInstrumentTickers []string
	Warnings                 []string
	PriceSyncTriggered       bool
	PriceSyncSkippedRunning  bool
	PriceSyncError           string
}

func unifiedPreviewToView(p *imports.UnifiedPreview, confidence int) *unifiedPreviewView {
	if p == nil {
		return nil
	}
	out := &unifiedPreviewView{
		ProfileID:           p.ProfileID,
		ProfileName:         p.ProfileName,
		SourceSlug:          p.SourceSlug,
		Confidence:          confidence,
		Total:               p.Total,
		New:                 p.New,
		Duplicates:          p.Duplicates,
		Warnings:            p.Warnings,
		Skipped:             p.Skipped,
		WarningMessages:     p.WarningMessages,
		AccountsToCreate:    p.AccountsToCreate,
		InstrumentsToCreate: p.InstrumentsToCreate,
	}
	shown := 0
	for _, row := range p.Rows {
		if row == nil {
			continue
		}
		if shown >= unifiedMaxPreviewRows {
			out.RowsTruncated = true
			break
		}
		shown++
		charges := row.Fee.Add(row.Tax)
		out.Rows = append(out.Rows, unifiedRowView{
			RowNumber:      row.RowNumber,
			SourceFile:     row.SourceFile,
			TradeDate:      row.TradeDate,
			TxType:         row.TxType,
			AccountName:    row.AccountName,
			Ticker:         row.Ticker,
			ISIN:           row.ISIN,
			InstrumentName: row.InstrumentName,
			HasQuantity:    !row.Quantity.IsZero(),
			QuantityFmt:    db.FormatDecimalPlaces(row.Quantity, 0, 8),
			HasUnitPrice:   !row.UnitPrice.IsZero(),
			UnitPriceFmt:   db.FormatDecimalPlaces(row.UnitPrice, 2, 6),
			HasCharges:     !charges.IsZero(),
			ChargesFmt:     db.FormatDecimalPlaces(charges, 2, 2),
			NetFmt:         db.FormatDecimalPlaces(row.NetAmount, 2, 2),
			NetPositive:    row.NetAmount.IsPositive(),
			NetNegative:    row.NetAmount.IsNegative(),
			Currency:       row.Currency,
			Status:         row.Status,
			Warning:        row.Warning,
		})
	}
	out.RowsShown = shown
	return out
}

func unifiedResultToView(res *imports.UnifiedCommitResult) *unifiedResultView {
	if res == nil {
		return nil
	}
	return &unifiedResultView{
		ProfileID:                res.ProfileID,
		ProfileName:              res.ProfileName,
		Inserted:                 res.Inserted,
		SkippedDuplicates:        res.SkippedDuplicates,
		SkippedWarnings:          res.SkippedWarnings,
		CreatedAccounts:          res.CreatedAccounts,
		CreatedInstruments:       res.CreatedInstruments,
		CreatedAccountNames:      res.CreatedAccountNames,
		CreatedInstrumentTickers: res.CreatedInstrumentTickers,
		Warnings:                 res.Warnings,
	}
}

func unifiedProfileOptions(reg *imports.Registry) []unifiedProfileOption {
	if reg == nil {
		return nil
	}
	importers := reg.Importers()
	out := make([]unifiedProfileOption, 0, len(importers))
	for _, imp := range importers {
		out = append(out, unifiedProfileOption{ID: imp.ID(), DisplayName: imp.DisplayName(), SourceSlug: imp.SourceSlug()})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].DisplayName != out[j].DisplayName {
			return out[i].DisplayName < out[j].DisplayName
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func unifiedAccountIDString(accountID *int64) string {
	if accountID == nil {
		return ""
	}
	return strconv.FormatInt(*accountID, 10)
}

func applyUnifiedBanner(data map[string]any, banner *Banner, r *http.Request) {
	if banner == nil {
		return
	}
	data["Banner"] = *banner
	if IsHtmxRequest(r) {
		data["banner"] = *banner
		return
	}
	delete(data, "banner")
}

func (h *crudHandlers) unifiedErrorBanner(r *http.Request, status int, titleKey string, err error) (*Banner, int) {
	lang := LangFromContext(r.Context())
	tr := h.s.Translator().TranslateForLang(lang)
	message := err.Error()
	if status >= http.StatusInternalServerError || looksLikeInternalError(message) {
		message = tr("import.unified_internal_error")
		if status >= http.StatusInternalServerError {
			status = http.StatusInternalServerError
		} else {
			status = http.StatusUnprocessableEntity
		}
	}
	if status == http.StatusBadRequest {
		status = http.StatusUnprocessableEntity
	}
	if IsHtmxRequest(r) && status >= http.StatusInternalServerError {
		status = http.StatusUnprocessableEntity
	}
	return &Banner{Level: "error", Title: tr(titleKey), Message: message, Dismissible: true}, status
}

func (h *crudHandlers) unifiedContext(r *http.Request, selectedProfile string, accountID *int64, taxWrapper, filesPayload string, preview *unifiedPreviewView, result *unifiedResultView, banner *Banner) map[string]any {
	ctx := r.Context()
	var accounts []db.Account
	if h.mgr != nil {
		if loaded, err := db.ListAccounts(ctx, h.mgr.ReadQueries(), false); err == nil {
			accounts = loaded
		}
	}
	reg := imports.DefaultRegistry()
	var customProfiles []unifiedProfileOption
	if h.mgr != nil {
		if loaded, err := imports.LoadCustomProfiles(ctx, h.mgr.ReadQueries()); err == nil {
			for _, profile := range loaded {
				customProfiles = append(customProfiles, unifiedProfileOption{
					ID: profile.ID, DisplayName: profile.Name, SourceSlug: profile.SourceSlug,
				})
			}
			if extra, err := imports.ProfilesToImporters(loaded); err == nil {
				if withCustom, err := reg.WithExtraImportersChecked(extra); err == nil {
					reg = withCustom
				}
			}
		}
	}
	data := map[string]any{
		"Title":               "PingFin - Import",
		"ActiveNav":           "transactions",
		"active_section":      "import",
		"use_htmx_tabs":       false,
		"accounts":            accounts,
		"profiles":            unifiedProfileOptions(reg),
		"custom_profiles":     customProfiles,
		"selected_profile_id": selectedProfile,
		"selected_account_id": unifiedAccountIDString(accountID),
		"tax_wrapper":         taxWrapper,
		"files_payload":       filesPayload,
		"preview":             preview,
		"result":              result,
		"generic_mapping": unifiedGenericMappingView{
			DateLayout:      "auto",
			DecimalLocale:   "auto",
			DefaultCurrency: "PLN",
		},
		"generic_columns": []unifiedColumnOption{},
		"tx_types": []string{
			"BUY", "SELL", "DIVIDEND", "DIVIDEND_REVERSAL", "FEE", "TAX",
			"DEPOSIT", "WITHDRAWAL", "FX_IN", "FX_OUT", "INTEREST", "ADJUSTMENT",
		},
	}
	if preview != nil && len(preview.SampleHeaders) > 0 {
		data["generic_columns"] = genericColumnOptions(preview.SampleHeaders)
	}
	applyUnifiedBanner(data, banner, r)
	return data
}

func looksLikeInternalError(msg string) bool {
	lower := strings.ToLower(msg)
	for _, needle := range []string{"sql:", "sqlite", "constraint", "database", "no such table", "driver", "parse csv:", "xml:", "unexpected eof", "zip:"} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}

func (h *crudHandlers) unifiedCommitBanner(ctx context.Context, result *imports.UnifiedCommitResult, view *unifiedResultView) *Banner {
	lang := LangFromContext(ctx)
	tr := h.s.Translator().TranslateForLang(lang)
	level := "info"
	title := tr("import.unified_banner_no_new")
	if result.Inserted > 0 {
		level = "success"
		title = tr("import.unified_banner_imported", "count", result.Inserted)
	}
	msg := tr("import.unified_banner_summary",
		"duplicates", result.SkippedDuplicates,
		"warnings", result.SkippedWarnings,
		"accounts", result.CreatedAccounts,
		"instruments", result.CreatedInstruments)
	if result.Inserted > 0 && view == nil {
		level = "success"
	}
	return &Banner{Level: level, Title: title, Message: msg, Dismissible: true}
}
