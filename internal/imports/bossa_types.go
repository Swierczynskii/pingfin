package imports

import (
	"fmt"
	"strings"

	"github.com/shopspring/decimal"
)

var BossaExpectedHeader = []string{"Data", "Rachunek", "Waluta", "Tytuł operacji", "Wartość"}

type BossaParseError struct{ Msg string }

func (e *BossaParseError) Error() string { return e.Msg }

func bossaErrf(format string, args ...any) error {
	return &BossaParseError{Msg: fmt.Sprintf(format, args...)}
}

const (
	BossaRowStatusNew       = "new"
	BossaRowStatusDuplicate = "duplicate"
	BossaRowStatusWarning   = "warning"
)

type BossaParsedRow struct {
	RowNumber       int              `json:"row_number"`
	TradeDate       string           `json:"trade_date"`
	AccountRaw      string           `json:"account_raw"`
	TaxWrapper      string           `json:"tax_wrapper"`
	Currency        string           `json:"currency"`
	OperationTitle  string           `json:"operation_title"`
	Amount          decimal.Decimal  `json:"amount"`
	TxType          *string          `json:"tx_type"`
	Quantity        decimal.Decimal  `json:"quantity"`
	UnitPrice       decimal.Decimal  `json:"unit_price"`
	GrossAmount     decimal.Decimal  `json:"gross_amount"`
	Fee             decimal.Decimal  `json:"fee"`
	Tax             decimal.Decimal  `json:"tax"`
	NetAmount       decimal.Decimal  `json:"net_amount"`
	FxRate          *decimal.Decimal `json:"fx_rate"`
	FxFromCurrency  *string          `json:"fx_from_currency"`
	FxToCurrency    *string          `json:"fx_to_currency"`
	FxPairID        *string          `json:"fx_pair_id"`
	InstrumentName  *string          `json:"instrument_name"`
	ISIN            *string          `json:"isin"`
	Ticker          *string          `json:"ticker"`
	OrderID         *string          `json:"order_id"`
	DividendNetPct  *decimal.Decimal `json:"dividend_net_pct"`
	ExternalID      *string          `json:"external_id"`
	ImportHash      *string          `json:"import_hash"`
	OccurrenceIndex int              `json:"occurrence_index"`
	Status          string           `json:"status"`
	IsDuplicate     bool             `json:"is_duplicate"`
	Warning         *string          `json:"warning"`
}

type BossaImportPreview struct {
	Rows                []*BossaParsedRow `json:"rows"`
	Total               int               `json:"total"`
	New                 int               `json:"new"`
	Duplicates          int               `json:"duplicates"`
	Warnings            int               `json:"warnings"`
	WarningMessages     []string          `json:"warning_messages"`
	AccountsToCreate    []string          `json:"accounts_to_create"`
	InstrumentsToCreate []string          `json:"instruments_to_create"`
}

type BossaImportResult struct {
	Inserted                 int      `json:"inserted"`
	SkippedDuplicates        int      `json:"skipped_duplicates"`
	Warnings                 int      `json:"warnings"`
	CreatedAccounts          int      `json:"created_accounts"`
	CreatedInstruments       int      `json:"created_instruments"`
	CreatedAccountNames      []string `json:"created_account_names"`
	CreatedInstrumentTickers []string `json:"created_instrument_tickers"`
}

func bossaDecPtr(d decimal.Decimal) *decimal.Decimal { return &d }

func bossaStrVal(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func bossaFormatAmount2(d decimal.Decimal) string {
	return d.Round(2).StringFixed(2)
}

func bossaFormatDecimalPreserve(d decimal.Decimal) string {
	exp := d.Exponent()
	if exp >= 0 {
		return d.String()
	}
	return d.StringFixed(-exp)
}

func bossaJoinWarnings(warnings []string) *string {
	if len(warnings) == 0 {
		return nil
	}
	s := strings.Join(warnings, " ")
	return &s
}

func bossaFormatRowNotes(row *BossaParsedRow) string {
	if row.FxPairID != nil {
		return fmt.Sprintf("%s [%s]", row.OperationTitle, *row.FxPairID)
	}
	return row.OperationTitle
}
