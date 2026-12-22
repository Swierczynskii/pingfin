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

func bossaRowToCanonical(row *BossaParsedRow, filename string) *CanonicalRow {
	txType := ""
	if row.TxType != nil {
		txType = *row.TxType
	}
	status := row.Status
	if status == "" {
		status = RowStatusNew
	}
	canonical := &CanonicalRow{
		RowNumber:       row.RowNumber,
		SourceFile:      filename,
		TradeDate:       row.TradeDate,
		TxType:          txType,
		AccountName:     row.AccountRaw,
		BrokerName:      "DM BOŚ",
		TaxWrapper:      row.TaxWrapper,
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
	rows, err := ParseBossaCSV(file.RawBytes)
	if err != nil {
		return nil, nil, err
	}
	out := make([]*CanonicalRow, 0, len(rows))
	var warnings []string
	for _, row := range rows {
		canonical := bossaRowToCanonical(row, file.Filename)
		out = append(out, canonical)
		if canonical.Warning != "" {
			warnings = append(warnings, fmt.Sprintf("Line %d: %s", canonical.RowNumber, canonical.Warning))
		}
	}
	return out, warnings, nil
}

func (BossaAdapter) Preview(ctx context.Context, q sqlutil.Executor, files []ExtractedFile, opts PreviewOptions) (*UnifiedPreview, error) {
	sqlDB, ok := q.(*sql.DB)
	if !ok {
		return nil, fmt.Errorf("BOSSA preview requires a *sql.DB executor")
	}
	preview := &UnifiedPreview{
		ProfileID:           "bossa_csv",
		ProfileName:         "DM BOŚ (BOSSA CSV)",
		SourceSlug:          "BOSSA",
		WarningMessages:     []string{},
		AccountsToCreate:    []string{},
		InstrumentsToCreate: []string{},
	}
	for _, file := range files {
		filePreview, err := PreviewBossaImport(ctx, sqlDB, file.RawBytes)
		if err != nil {
			return nil, err
		}
		preview.Total += filePreview.Total
		preview.New += filePreview.New
		preview.Duplicates += filePreview.Duplicates
		preview.Warnings += filePreview.Warnings
		preview.WarningMessages = append(preview.WarningMessages, filePreview.WarningMessages...)
		preview.AccountsToCreate = append(preview.AccountsToCreate, filePreview.AccountsToCreate...)
		preview.InstrumentsToCreate = append(preview.InstrumentsToCreate, filePreview.InstrumentsToCreate...)
		for _, row := range filePreview.Rows {
			preview.Rows = append(preview.Rows, bossaRowToCanonical(row, file.Filename))
		}
	}
	return preview, nil
}

func (BossaAdapter) Commit(ctx context.Context, mgr *db.DBManager, files []ExtractedFile, opts CommitOptions) (*UnifiedCommitResult, error) {
	before, err := snapshotInstruments(ctx, mgr.DB())
	if err != nil {
		return nil, err
	}
	result := &UnifiedCommitResult{
		ProfileID:                "bossa_csv",
		ProfileName:              "DM BOŚ (BOSSA CSV)",
		CreatedAccountNames:      []string{},
		CreatedInstrumentTickers: []string{},
		CreatedInstrumentIDs:     []int64{},
		Warnings:                 []string{},
	}
	for _, file := range files {
		res, err := CommitBossaImport(ctx, mgr.DB(), file.RawBytes)
		if err != nil {
			return nil, err
		}
		result.Inserted += res.Inserted
		result.SkippedDuplicates += res.SkippedDuplicates
		result.SkippedWarnings += res.Warnings
		result.CreatedAccounts += res.CreatedAccounts
		result.CreatedInstruments += res.CreatedInstruments
		result.CreatedAccountNames = append(result.CreatedAccountNames, res.CreatedAccountNames...)
		result.CreatedInstrumentTickers = append(result.CreatedInstrumentTickers, res.CreatedInstrumentTickers...)
	}
	newIDs, _, err := instrumentDiff(ctx, mgr.DB(), before)
	if err != nil {
		return nil, err
	}
	result.CreatedInstrumentIDs = newIDs
	return result, nil
}

func snapshotInstruments(ctx context.Context, q sqlutil.Executor) (map[int64]string, error) {
	rows, err := q.QueryContext(ctx, "SELECT id, ticker FROM instruments ORDER BY id")
	if err != nil {
		return nil, fmt.Errorf("snapshot instruments: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[int64]string{}
	for rows.Next() {
		var id int64
		var ticker string
		if err := rows.Scan(&id, &ticker); err != nil {
			return nil, err
		}
		out[id] = ticker
	}
	return out, rows.Err()
}

func instrumentDiff(ctx context.Context, q sqlutil.Executor, before map[int64]string) ([]int64, []string, error) {
	after, err := snapshotInstruments(ctx, q)
	if err != nil {
		return nil, nil, err
	}
	var ids []int64
	var tickers []string
	for id, ticker := range after {
		if _, existed := before[id]; existed {
			continue
		}
		ids = append(ids, id)
		tickers = append(tickers, ticker)
	}
	for i := 0; i < len(ids); i++ {
		for j := i + 1; j < len(ids); j++ {
			if ids[j] < ids[i] {
				ids[i], ids[j] = ids[j], ids[i]
				tickers[i], tickers[j] = tickers[j], tickers[i]
			}
		}
	}
	if ids == nil {
		ids = []int64{}
	}
	if tickers == nil {
		tickers = []string{}
	}
	return ids, tickers, nil
}
