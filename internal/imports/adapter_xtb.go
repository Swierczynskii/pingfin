package imports

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"pingfin/internal/db"
	"pingfin/internal/sqlutil"
)

type XTBAdapter struct{}

func (XTBAdapter) ID() string { return "xtb_xlsx" }

func (XTBAdapter) DisplayName() string { return "XTB (Excel .xlsx)" }

func (XTBAdapter) SourceSlug() string { return "XTB" }

func (XTBAdapter) Detect(file ExtractedFile) int {
	if file.Format != FileFormatXLSX || len(file.Tables) == 0 {
		return 0
	}
	hasCash := false
	hasClosedOrOpen := false
	for _, table := range file.Tables {
		name := strings.ToUpper(strings.TrimSpace(table.SheetName))
		if strings.Contains(name, "CASH OPERATION HISTORY") || strings.Contains(name, "CASH OPERATIONS") {
			for i, row := range table.Rows {
				if i >= 15 {
					break
				}
				headers := map[string]bool{}
				for _, cell := range row {
					headers[strings.ToLower(strings.TrimSpace(cell))] = true
				}
				if headers["type"] && headers["time"] && headers["amount"] && headers["id"] {
					hasCash = true
					break
				}
			}
		}
		if name == "CLOSED POSITIONS" || name == "OPEN POSITIONS" {
			hasClosedOrOpen = true
		}
	}
	if !hasCash {
		return 0
	}
	score := 90
	if hasClosedOrOpen {
		score += 5
	}
	if strings.Contains(strings.ToLower(file.Filename), "xtb") {
		score += 5
	}
	if score > 100 {
		score = 100
	}
	return score
}

func xtbRowToCanonical(row *XTBParsedRow, filename, taxWrapper, accountCurrency, accountNumber string) *CanonicalRow {
	txType := ""
	if row.TxType != nil {
		txType = *row.TxType
	}
	status := RowStatusNew
	switch {
	case row.IsSkipped || (row.TxType == nil && row.Warning != nil):
		status = RowStatusSkipped
	case row.IsDuplicate:
		status = RowStatusDuplicate
	case row.Warning != nil:
		status = RowStatusWarning
	}
	warning := ""
	if row.Warning != nil {
		warning = *row.Warning
	}
	instrumentCurrency := row.Currency
	if row.InstrumentCurrency != nil && strings.TrimSpace(*row.InstrumentCurrency) != "" {
		instrumentCurrency = strings.ToUpper(strings.TrimSpace(*row.InstrumentCurrency))
	}
	yfinanceSymbol := ""
	if row.YfinanceSymbol != nil {
		yfinanceSymbol = strings.TrimSpace(*row.YfinanceSymbol)
	}
	var aliases []string
	marker := ""
	accountNotes := ""
	if accountNumber != "" {
		aliases = []string{
			"XTB " + accountNumber,
			"XTB IKE " + accountNumber,
			"XTB IKZE " + accountNumber,
		}
		marker = "account_number=" + accountNumber
		accountNotes = fmt.Sprintf("Auto-created from XTB import (account_number=%s)", accountNumber)
	}
	return &CanonicalRow{
		RowNumber:          row.RowNumber,
		SourceFile:         filename,
		TradeDate:          row.TradeDate,
		TxType:             txType,
		AccountName:        "XTB",
		AccountAliases:     aliases,
		AccountMarker:      marker,
		AccountNotes:       accountNotes,
		BrokerName:         "XTB",
		TaxWrapper:         taxWrapper,
		AccountCurrency:    accountCurrency,
		InstrumentName:     row.InstrumentName,
		Ticker:             row.Ticker,
		ExchangeMIC:        row.ExchangeMIC,
		AssetClass:         xtbMapAssetClass(row.Category),
		InstrumentCurrency: instrumentCurrency,
		YfinanceSymbol:     yfinanceSymbol,
		Quantity:           row.Quantity,
		UnitPrice:          row.Price,
		GrossAmount:        row.GrossAmount,
		Fee:                row.Fee,
		Tax:                row.Tax,
		NetAmount:          row.NetAmount,
		Currency:           row.Currency,
		SourceSlug:         "XTB",
		ExternalID:         row.ExternalID,
		ImportHash:         row.ImportHash,
		Notes:              row.Notes,
		Status:             status,
		Warning:            warning,
	}
}

func xtbCanonicalRows(files []ExtractedFile, taxWrapperOverride string) ([]*CanonicalRow, []string, error) {
	var out []*CanonicalRow
	var warnings []string
	for i, file := range files {
		parsed, err := ParseXTBXLSX(file.RawBytes, file.Filename)
		if err != nil {
			return nil, nil, err
		}
		taxWrapper := firstNonEmpty(taxWrapperOverride, parsed.TaxWrapper)
		for _, row := range parsed.Rows {
			canonical := xtbRowToCanonical(row, file.Filename, taxWrapper, parsed.Currency, parsed.AccountNumber)
			canonical.FileOrdinal = i + 1
			out = append(out, canonical)
		}
		warnings = append(warnings, parsed.Warnings...)
	}
	return out, warnings, nil
}

func (XTBAdapter) Parse(file ExtractedFile) ([]*CanonicalRow, []string, error) {
	return xtbCanonicalRows([]ExtractedFile{file}, "")
}

func xtbPreviewInstrumentLabels(ctx context.Context, q sqlutil.Executor, rows []*CanonicalRow) ([]string, error) {
	seen := map[string]bool{}
	var labels []string
	for _, row := range rows {
		if row == nil || row.Status != RowStatusNew || !isInstrumentTxType(row.TxType) {
			continue
		}
		if strings.TrimSpace(row.Ticker) == "" || strings.TrimSpace(row.ExchangeMIC) == "" {
			continue
		}
		existing, err := ResolveInstrumentID(ctx, q, row)
		if err != nil {
			return nil, err
		}
		if existing != nil {
			continue
		}
		label := row.Ticker
		if row.ExchangeMIC != "XXXX" {
			label = fmt.Sprintf("%s (%s)", row.Ticker, row.ExchangeMIC)
		}
		if !seen[label] {
			seen[label] = true
			labels = append(labels, label)
		}
	}
	sort.Strings(labels)
	return labels, nil
}

func (XTBAdapter) Preview(ctx context.Context, q sqlutil.Executor, files []ExtractedFile, opts PreviewOptions) (*UnifiedPreview, error) {
	rows, _, err := xtbCanonicalRows(files, opts.TaxWrapper)
	if err != nil {
		return nil, err
	}
	preview, err := PreviewCanonicalRows(ctx, q, "xtb_xlsx", "XTB (Excel .xlsx)", "XTB", rows, opts)
	if err != nil {
		return nil, err
	}
	labels, err := xtbPreviewInstrumentLabels(ctx, q, preview.Rows)
	if err != nil {
		return nil, err
	}
	preview.InstrumentsToCreate = labels
	return preview, nil
}

func (XTBAdapter) Commit(ctx context.Context, mgr *db.DBManager, files []ExtractedFile, opts CommitOptions) (*UnifiedCommitResult, error) {
	rows, _, err := xtbCanonicalRows(files, opts.TaxWrapper)
	if err != nil {
		return nil, err
	}
	return CommitCanonicalRows(ctx, mgr, "xtb_xlsx", "XTB (Excel .xlsx)", "XTB", rows, opts)
}
