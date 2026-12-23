package imports

import (
	"context"
	"fmt"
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

func xtbProposedAccountName(accountNumber, taxWrapper string) string {
	number := strings.TrimSpace(accountNumber)
	if number == "" {
		return "XTB"
	}
	wrapper := strings.ToUpper(strings.TrimSpace(taxWrapper))
	if wrapper == "" {
		wrapper = "STANDARD"
	}
	if wrapper != "STANDARD" {
		return fmt.Sprintf("XTB %s %s", wrapper, number)
	}
	return "XTB " + number
}

func xtbAccountAliases(accountNumber, taxWrapper string) []string {
	number := strings.TrimSpace(accountNumber)
	if number == "" {
		return nil
	}
	switch strings.ToUpper(strings.TrimSpace(taxWrapper)) {
	case "STANDARD":
		return []string{"XTB " + number}
	case "IKE":
		return []string{"XTB IKE " + number}
	case "IKZE":
		return []string{"XTB IKZE " + number}
	case "OKI":
		return []string{"XTB OKI " + number}
	default:
		return []string{"XTB " + number, "XTB IKE " + number, "XTB IKZE " + number}
	}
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
		aliases = xtbAccountAliases(accountNumber, taxWrapper)
		marker = "account_number=" + accountNumber
		accountNotes = fmt.Sprintf("Auto-created from XTB import (account_number=%s)", accountNumber)
	}
	return &CanonicalRow{
		RowNumber:          row.RowNumber,
		SourceFile:         filename,
		TradeDate:          row.TradeDate,
		TxType:             txType,
		AccountName:        xtbProposedAccountName(accountNumber, taxWrapper),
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

func (XTBAdapter) Preview(ctx context.Context, q sqlutil.Executor, files []ExtractedFile, opts PreviewOptions) (*UnifiedPreview, error) {
	rows, warnings, err := xtbCanonicalRows(files, opts.TaxWrapper)
	if err != nil {
		return nil, err
	}
	preview, err := PreviewCanonicalRows(ctx, q, "xtb_xlsx", "XTB (Excel .xlsx)", "XTB", rows, opts)
	if err != nil {
		return nil, err
	}
	preview.WarningMessages = append(preview.WarningMessages, warnings...)
	return preview, nil
}

func (XTBAdapter) Commit(ctx context.Context, mgr *db.DBManager, files []ExtractedFile, opts CommitOptions) (*UnifiedCommitResult, error) {
	rows, warnings, err := xtbCanonicalRows(files, opts.TaxWrapper)
	if err != nil {
		return nil, err
	}
	result, err := CommitCanonicalRows(ctx, mgr, "xtb_xlsx", "XTB (Excel .xlsx)", "XTB", rows, opts)
	if err != nil {
		return nil, err
	}
	result.Warnings = append(result.Warnings, warnings...)
	return result, nil
}
