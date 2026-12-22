package imports

import (
	"context"
	"database/sql"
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
			hasCash = true
		}
		if strings.Contains(name, "CLOSED POSITION HISTORY") || strings.Contains(name, "OPEN POSITION") {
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

func xtbRowToCanonical(row *XTBParsedRow, accountName, filename string) *CanonicalRow {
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
	return &CanonicalRow{
		RowNumber:      row.RowNumber,
		SourceFile:     filename,
		TradeDate:      row.TradeDate,
		TxType:         txType,
		AccountName:    accountName,
		BrokerName:     "XTB",
		TaxWrapper:     "",
		InstrumentName: row.InstrumentName,
		Ticker:         row.Ticker,
		ExchangeMIC:    row.ExchangeMIC,
		AssetClass:     xtbMapAssetClass(row.Category),
		Quantity:       row.Quantity,
		UnitPrice:      row.Price,
		GrossAmount:    row.GrossAmount,
		Fee:            row.Fee,
		Tax:            row.Tax,
		NetAmount:      row.NetAmount,
		Currency:       row.Currency,
		SourceSlug:     "XTB",
		ExternalID:     row.ExternalID,
		ImportHash:     row.ImportHash,
		Notes:          row.Notes,
		Status:         status,
		Warning:        warning,
	}
}

func (XTBAdapter) Parse(file ExtractedFile) ([]*CanonicalRow, []string, error) {
	parsed, err := ParseXTBXLSX(file.RawBytes, file.Filename)
	if err != nil {
		return nil, nil, err
	}
	accountName := xtbProposedAccountName(parsed.AccountNumber, parsed.TaxWrapper)
	out := make([]*CanonicalRow, 0, len(parsed.Rows))
	var warnings []string
	for _, row := range parsed.Rows {
		canonical := xtbRowToCanonical(row, accountName, file.Filename)
		canonical.TaxWrapper = parsed.TaxWrapper
		canonical.AccountCurrency = parsed.Currency
		out = append(out, canonical)
		if canonical.Warning != "" {
			warnings = append(warnings, fmt.Sprintf("Line %d: %s", canonical.RowNumber, canonical.Warning))
		}
	}
	warnings = append(warnings, parsed.Warnings...)
	return out, warnings, nil
}

func (XTBAdapter) Preview(ctx context.Context, q sqlutil.Executor, files []ExtractedFile, opts PreviewOptions) (*UnifiedPreview, error) {
	sqlDB, ok := q.(*sql.DB)
	if !ok {
		return nil, fmt.Errorf("XTB preview requires a *sql.DB executor")
	}
	preview := &UnifiedPreview{
		ProfileID:           "xtb_xlsx",
		ProfileName:         "XTB (Excel .xlsx)",
		SourceSlug:          "XTB",
		WarningMessages:     []string{},
		AccountsToCreate:    []string{},
		InstrumentsToCreate: []string{},
	}
	instrumentSet := map[string]bool{}
	for _, file := range files {
		filePreview, err := PreviewXTBImport(ctx, sqlDB, file.RawBytes, file.Filename)
		if err != nil {
			return nil, err
		}
		preview.Total += filePreview.TotalCount
		preview.New += filePreview.NewCount
		preview.Duplicates += filePreview.DuplicateCount
		preview.Skipped += filePreview.SkippedCount
		preview.Warnings += len(filePreview.Warnings)
		preview.WarningMessages = append(preview.WarningMessages, filePreview.Warnings...)
		if filePreview.WillCreateAccount && filePreview.AccountName != "" {
			preview.AccountsToCreate = append(preview.AccountsToCreate, filePreview.AccountName)
		}
		for _, row := range filePreview.Rows {
			canonical := xtbRowToCanonical(row, filePreview.AccountName, file.Filename)
			canonical.TaxWrapper = filePreview.TaxWrapper
			canonical.AccountCurrency = filePreview.Currency
			preview.Rows = append(preview.Rows, canonical)
			if !row.IsSkipped && !row.IsDuplicate && row.Ticker != "" {
				instrumentSet[row.Ticker] = true
			}
		}
	}
	labels := make([]string, 0, len(instrumentSet))
	for label := range instrumentSet {
		labels = append(labels, label)
	}
	sort.Strings(labels)
	preview.InstrumentsToCreate = labels
	return preview, nil
}

func (XTBAdapter) Commit(ctx context.Context, mgr *db.DBManager, files []ExtractedFile, opts CommitOptions) (*UnifiedCommitResult, error) {
	before, err := snapshotInstruments(ctx, mgr.DB())
	if err != nil {
		return nil, err
	}
	result := &UnifiedCommitResult{
		ProfileID:                "xtb_xlsx",
		ProfileName:              "XTB (Excel .xlsx)",
		CreatedAccountNames:      []string{},
		CreatedInstrumentTickers: []string{},
		CreatedInstrumentIDs:     []int64{},
		Warnings:                 []string{},
	}
	for _, file := range files {
		res, err := CommitXTBImport(ctx, mgr.DB(), file.RawBytes, file.Filename)
		if err != nil {
			return nil, err
		}
		result.Inserted += res.Inserted
		result.SkippedDuplicates += res.SkippedDuplicates
		result.SkippedWarnings += res.SkippedWarnings
		result.CreatedAccounts += res.CreatedAccounts
		result.CreatedInstruments += res.CreatedInstruments
		if res.CreatedAccounts > 0 && res.AccountName != "" {
			result.CreatedAccountNames = append(result.CreatedAccountNames, res.AccountName)
		}
		result.Warnings = append(result.Warnings, res.Warnings...)
	}
	newIDs, newTickers, err := instrumentDiff(ctx, mgr.DB(), before)
	if err != nil {
		return nil, err
	}
	result.CreatedInstrumentIDs = newIDs
	if len(newTickers) > 0 {
		result.CreatedInstrumentTickers = newTickers
	}
	return result, nil
}
