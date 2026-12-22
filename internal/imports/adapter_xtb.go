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

func xtbInstrumentLabel(ticker, mic string) string {
	if mic == "" || mic == "XXXX" {
		return ticker
	}
	return fmt.Sprintf("%s (%s)", ticker, mic)
}

func (XTBAdapter) Preview(ctx context.Context, q sqlutil.Executor, files []ExtractedFile, opts PreviewOptions) (*UnifiedPreview, error) {
	workbooks := make([]*XTBParsedWorkbook, 0, len(files))
	for _, file := range files {
		parsed, err := ParseXTBXLSX(file.RawBytes, file.Filename)
		if err != nil {
			return nil, err
		}
		workbooks = append(workbooks, parsed)
	}
	filePreviews, err := previewXTBWorkbooks(ctx, q, workbooks, xtbImportOptions(opts))
	if err != nil {
		return nil, err
	}
	preview := &UnifiedPreview{
		ProfileID:           "xtb_xlsx",
		ProfileName:         "XTB (Excel .xlsx)",
		SourceSlug:          "XTB",
		WarningMessages:     []string{},
		AccountsToCreate:    []string{},
		InstrumentsToCreate: []string{},
	}
	accountSet := map[string]bool{}
	instrumentLabels := map[string]string{}
	for i, filePreview := range filePreviews {
		preview.Total += filePreview.TotalCount
		preview.New += filePreview.NewCount
		preview.Duplicates += filePreview.DuplicateCount
		preview.Skipped += filePreview.SkippedCount
		preview.Warnings += len(filePreview.Warnings)
		preview.WarningMessages = append(preview.WarningMessages, filePreview.Warnings...)
		if filePreview.WillCreateAccount && filePreview.AccountName != "" && !accountSet[filePreview.AccountName] {
			accountSet[filePreview.AccountName] = true
			preview.AccountsToCreate = append(preview.AccountsToCreate, filePreview.AccountName)
		}
		filename := workbooks[i].Filename
		for _, row := range filePreview.Rows {
			canonical := xtbRowToCanonical(row, filePreview.AccountName, filename)
			canonical.TaxWrapper = filePreview.TaxWrapper
			canonical.AccountCurrency = filePreview.Currency
			preview.Rows = append(preview.Rows, canonical)
			if row.IsSkipped || row.IsDuplicate || row.Ticker == "" || row.ExchangeMIC == "" {
				continue
			}
			if _, exists, err := xtbFindExistingInstrumentID(ctx, q, row); err != nil {
				return nil, err
			} else if exists {
				continue
			}
			key := row.ExchangeMIC + "\x00" + row.Ticker
			if _, ok := instrumentLabels[key]; !ok {
				instrumentLabels[key] = xtbInstrumentLabel(row.Ticker, row.ExchangeMIC)
			}
		}
	}
	preview.InstrumentsToCreate = make([]string, 0, len(instrumentLabels))
	for _, label := range instrumentLabels {
		preview.InstrumentsToCreate = append(preview.InstrumentsToCreate, label)
	}
	sort.Strings(preview.InstrumentsToCreate)
	return preview, nil
}

func (XTBAdapter) Commit(ctx context.Context, mgr *db.DBManager, files []ExtractedFile, opts CommitOptions) (*UnifiedCommitResult, error) {
	workbooks := make([]*XTBParsedWorkbook, 0, len(files))
	for _, file := range files {
		parsed, err := ParseXTBXLSX(file.RawBytes, file.Filename)
		if err != nil {
			return nil, err
		}
		workbooks = append(workbooks, parsed)
	}
	result := &UnifiedCommitResult{
		ProfileID:                "xtb_xlsx",
		ProfileName:              "XTB (Excel .xlsx)",
		CreatedAccountNames:      []string{},
		CreatedInstrumentTickers: []string{},
		CreatedInstrumentIDs:     []int64{},
		Warnings:                 []string{},
	}
	err := mgr.WithTx(ctx, func(tx *sql.Tx) error {
		outcome, err := commitXTBWorkbooksTx(ctx, tx, workbooks, xtbImportOptions(opts))
		if err != nil {
			return err
		}
		result.Inserted = outcome.inserted
		result.SkippedDuplicates = outcome.skippedDuplicates
		result.SkippedWarnings = outcome.skippedWarnings
		result.CreatedAccounts = outcome.createdAccounts
		result.CreatedInstruments = outcome.createdInstruments
		result.CreatedAccountNames = outcome.createdAccountNames
		result.CreatedInstrumentIDs = outcome.createdInstrumentIDs
		result.CreatedInstrumentTickers = outcome.createdInstrumentTickers
		result.Warnings = outcome.warnings
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
