package imports

import (
	"context"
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
		if strings.TrimSpace(header[i]) != expected {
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

func bossaRowToCanonical(row *BossaParsedRow, filename, taxWrapperOverride string, hint *bossaSymbolHint) *CanonicalRow {
	txType := bossaStrDeref(row.TxType)
	status := row.Status
	if status == "" {
		status = RowStatusNew
	}
	taxWrapper := row.TaxWrapper
	if taxWrapperOverride != "" {
		taxWrapper = taxWrapperOverride
	}
	accountRaw := strings.TrimSpace(row.AccountRaw)
	var aliases []string
	marker := ""
	accountNotes := ""
	if accountRaw != "" {
		aliases = []string{accountRaw}
		marker = "(" + accountRaw + ")"
		accountNotes = fmt.Sprintf("Auto-created from BOSSA import (%s)", accountRaw)
	}
	canonical := &CanonicalRow{
		RowNumber:       row.RowNumber,
		SourceFile:      filename,
		TradeDate:       row.TradeDate,
		TxType:          txType,
		AccountName:     bossaCanonicalAccountName(row.AccountRaw),
		AccountAliases:  aliases,
		AccountMarker:   marker,
		AccountNotes:    accountNotes,
		BrokerName:      "DM BOŚ",
		TaxWrapper:      taxWrapper,
		AccountCurrency: "PLN",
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
		isin := bossaStrDeref(row.ISIN)
		ticker := bossaStrDeref(row.Ticker)
		name := bossaStrDeref(row.InstrumentName)
		if isin == "" && ticker != "" && hint != nil {
			isin = hint.isin
			ticker = hint.ticker
			name = hint.name
		}
		canonical.Ticker = ticker
		canonical.InstrumentName = name
		canonical.ISIN = isin
		var isinPtr *string
		if isin != "" {
			isinPtr = &isin
		}
		var externalIDPtr *string
		if canonical.ExternalID != "" {
			externalIDPtr = &canonical.ExternalID
		}
		canonical.ExchangeMIC = bossaInferExchangeMic(isinPtr, row.Currency, externalIDPtr)
		canonical.AssetClass = bossaInferAssetClass(ticker, name)
		if canonical.AssetClass == "CRYPTO" {
			canonical.ExchangeMIC = "XXXX"
		}
	}
	return canonical
}

func bossaCanonicalRows(files []ExtractedFile, taxWrapper string) ([]*CanonicalRow, error) {
	type parsedBossaRow struct {
		row      *BossaParsedRow
		filename string
		ordinal  int
	}
	var parsed []parsedBossaRow
	var allParsedRows []*BossaParsedRow
	for i, file := range files {
		rows, err := parseBossaAdapterFile(file)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			parsed = append(parsed, parsedBossaRow{row: row, filename: file.Filename, ordinal: i + 1})
			allParsedRows = append(allParsedRows, row)
		}
	}
	hints := bossaBuildSymbolHints(allParsedRows)
	out := make([]*CanonicalRow, 0, len(parsed))
	for _, item := range parsed {
		var hint *bossaSymbolHint
		if item.row.Ticker != nil {
			if found, ok := hints[strings.ToUpper(bossaStrDeref(item.row.Ticker))]; ok {
				hint = &found
			}
		}
		canonical := bossaRowToCanonical(item.row, item.filename, taxWrapper, hint)
		canonical.FileOrdinal = item.ordinal
		out = append(out, canonical)
	}
	return out, nil
}

func (BossaAdapter) Parse(file ExtractedFile) ([]*CanonicalRow, []string, error) {
	rows, err := bossaCanonicalRows([]ExtractedFile{file}, "")
	if err != nil {
		return nil, nil, err
	}
	warnings := make([]string, 0)
	for _, row := range rows {
		if row.Warning != "" {
			warnings = append(warnings, fmt.Sprintf("Line %d: %s", row.RowNumber, row.Warning))
		}
	}
	return rows, warnings, nil
}

func (BossaAdapter) Preview(ctx context.Context, q sqlutil.Executor, files []ExtractedFile, opts PreviewOptions) (*UnifiedPreview, error) {
	rows, err := bossaCanonicalRows(files, opts.TaxWrapper)
	if err != nil {
		return nil, err
	}
	return PreviewCanonicalRows(ctx, q, "bossa_csv", "DM BOŚ (BOSSA CSV)", "BOSSA", rows, opts)
}

func (BossaAdapter) Commit(ctx context.Context, mgr *db.DBManager, files []ExtractedFile, opts CommitOptions) (*UnifiedCommitResult, error) {
	rows, err := bossaCanonicalRows(files, opts.TaxWrapper)
	if err != nil {
		return nil, err
	}
	return CommitCanonicalRows(ctx, mgr, "bossa_csv", "DM BOŚ (BOSSA CSV)", "BOSSA", rows, opts)
}
