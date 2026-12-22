package imports

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"pingfin/internal/db"
	"pingfin/internal/sqlutil"
)

type BossaAdapter struct{}

func (BossaAdapter) ID() string { return "bossa_csv" }

func (BossaAdapter) DisplayName() string { return "DM BOŚ (BOSSA CSV)" }

func (BossaAdapter) SourceSlug() string { return "BOSSA" }

func (BossaAdapter) Detect(file ExtractedFile) int {
	if file.Format != FileFormatCSV || len(file.Tables) == 0 {
		return 0
	}
	rows := file.Tables[0].Rows
	if len(rows) == 0 {
		return 0
	}
	header := rows[0]
	if len(header) != len(BossaExpectedHeader) {
		return 0
	}
	for i, expected := range BossaExpectedHeader {
		if !strings.EqualFold(strings.TrimSpace(header[i]), expected) {
			return 0
		}
	}
	if strings.Contains(strings.ToLower(file.Filename), "bossa") {
		return 100
	}
	return 95
}

func bossaStrDeref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func parseBossaAdapterFile(file ExtractedFile) ([]*BossaParsedRow, error) {
	text, _, err := DecodeTextBytes(file.RawBytes)
	if err != nil {
		return nil, err
	}
	return parseBossaCSVText(text)
}

func bossaRowToCanonical(row *BossaParsedRow, filename string, opts bossaImportOptions) *CanonicalRow {
	txType := ""
	if row.TxType != nil {
		txType = *row.TxType
	}
	status := row.Status
	if status == "" {
		status = RowStatusNew
	}
	taxWrapper := row.TaxWrapper
	if opts.TaxWrapper != "" {
		taxWrapper = opts.TaxWrapper
	}
	canonical := &CanonicalRow{
		RowNumber:       row.RowNumber,
		SourceFile:      filename,
		TradeDate:       row.TradeDate,
		TxType:          txType,
		AccountName:     row.AccountRaw,
		BrokerName:      "DM BOŚ",
		TaxWrapper:      taxWrapper,
		AccountCurrency: row.Currency,
		InstrumentName:  bossaStrDeref(row.InstrumentName),
		Ticker:          bossaStrDeref(row.Ticker),
		ISIN:            bossaStrDeref(row.ISIN),
		Quantity:        row.Quantity,
		UnitPrice:       row.UnitPrice,
		GrossAmount:     row.GrossAmount,
		Fee:             row.Fee,
		Tax:             row.Tax,
		NetAmount:       row.NetAmount,
		Currency:        row.Currency,
		FxRate:          row.FxRate,
		SourceSlug:      "BOSSA",
		ExternalID:      bossaStrDeref(row.ExternalID),
		ImportHash:      bossaStrDeref(row.ImportHash),
		OccurrenceIndex: row.OccurrenceIndex,
		Notes:           bossaFormatRowNotes(row),
		Status:          status,
		Warning:         bossaStrDeref(row.Warning),
	}
	if isInstrumentTxType(txType) {
		canonical.ExchangeMIC = bossaInferExchangeMic(row.ISIN, row.Currency, row.ExternalID)
		canonical.AssetClass = bossaInferAssetClass(row.InstrumentName)
	}
	return canonical
}

func (BossaAdapter) Parse(file ExtractedFile) ([]*CanonicalRow, []string, error) {
	rows, err := parseBossaAdapterFile(file)
	if err != nil {
		return nil, nil, err
	}
	out := make([]*CanonicalRow, 0, len(rows))
	var warnings []string
	for _, row := range rows {
		canonical := bossaRowToCanonical(row, file.Filename, bossaImportOptions{})
		out = append(out, canonical)
		if canonical.Warning != "" {
			warnings = append(warnings, fmt.Sprintf("Line %d: %s", canonical.RowNumber, canonical.Warning))
		}
	}
	return out, warnings, nil
}

func accountNameByID(ctx context.Context, q sqlutil.Executor, id int64) (string, error) {
	var name string
	err := q.QueryRowContext(ctx, "SELECT name FROM accounts WHERE id = ?", id).Scan(&name)
	if err != nil {
		return "", fmt.Errorf("lookup account name: %w", err)
	}
	return name, nil
}

func (BossaAdapter) Preview(ctx context.Context, q sqlutil.Executor, files []ExtractedFile, opts PreviewOptions) (*UnifiedPreview, error) {
	var allRows []*BossaParsedRow
	filenames := map[*BossaParsedRow]string{}
	for _, file := range files {
		rows, err := parseBossaAdapterFile(file)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			filenames[row] = file.Filename
		}
		allRows = append(allRows, rows...)
	}
	importOpts := bossaImportOptions(opts)
	bp, err := previewBossaImportRows(ctx, q, allRows, importOpts)
	if err != nil {
		return nil, err
	}
	preview := &UnifiedPreview{
		ProfileID:           "bossa_csv",
		ProfileName:         "DM BOŚ (BOSSA CSV)",
		SourceSlug:          "BOSSA",
		Total:               bp.Total,
		New:                 bp.New,
		Duplicates:          bp.Duplicates,
		Warnings:            bp.Warnings,
		WarningMessages:     bp.WarningMessages,
		AccountsToCreate:    bp.AccountsToCreate,
		InstrumentsToCreate: bp.InstrumentsToCreate,
	}
	overrideName := ""
	if opts.AccountID != nil {
		name, err := accountNameByID(ctx, q, *opts.AccountID)
		if err != nil {
			return nil, err
		}
		overrideName = name
	}
	for _, row := range bp.Rows {
		canonical := bossaRowToCanonical(row, filenames[row], importOpts)
		if overrideName != "" {
			canonical.AccountName = overrideName
		}
		if row.TxType == nil {
			preview.Skipped++
		}
		preview.Rows = append(preview.Rows, canonical)
	}
	return preview, nil
}

func (BossaAdapter) Commit(ctx context.Context, mgr *db.DBManager, files []ExtractedFile, opts CommitOptions) (*UnifiedCommitResult, error) {
	var allRows []*BossaParsedRow
	for _, file := range files {
		rows, err := parseBossaAdapterFile(file)
		if err != nil {
			return nil, err
		}
		allRows = append(allRows, rows...)
	}
	importOpts := bossaImportOptions(opts)
	result := &UnifiedCommitResult{
		ProfileID:                "bossa_csv",
		ProfileName:              "DM BOŚ (BOSSA CSV)",
		CreatedAccountNames:      []string{},
		CreatedInstrumentTickers: []string{},
		CreatedInstrumentIDs:     []int64{},
		Warnings:                 []string{},
	}
	err := mgr.WithTx(ctx, func(tx *sql.Tx) error {
		outcome, err := commitBossaImportRows(ctx, tx, allRows, importOpts)
		if err != nil {
			return err
		}
		result.Inserted = outcome.result.Inserted
		result.SkippedDuplicates = outcome.result.SkippedDuplicates
		result.SkippedWarnings = outcome.skippedWarnings
		result.CreatedAccounts = outcome.result.CreatedAccounts
		result.CreatedInstruments = outcome.result.CreatedInstruments
		result.CreatedAccountNames = outcome.result.CreatedAccountNames
		result.CreatedInstrumentTickers = outcome.result.CreatedInstrumentTickers
		result.CreatedInstrumentIDs = outcome.createdInstrumentIDs
		result.Warnings = outcome.skippedWarningMsgs
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
