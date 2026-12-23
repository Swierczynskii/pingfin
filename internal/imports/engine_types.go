package imports

import "github.com/shopspring/decimal"

const (
	RowStatusNew       = "new"
	RowStatusDuplicate = "duplicate"
	RowStatusWarning   = "warning"
	RowStatusSkipped   = "skipped"
)

type CanonicalRow struct {
	RowNumber          int
	SourceFile         string
	FileOrdinal        int
	TradeDate          string
	TxType             string
	AccountName        string
	AccountAliases     []string
	AccountMarker      string
	AccountNotes       string
	BrokerName         string
	TaxWrapper         string
	AccountCurrency    string
	InstrumentName     string
	Ticker             string
	ISIN               string
	ExchangeMIC        string
	AssetClass         string
	InstrumentCurrency string
	YfinanceSymbol     string
	Quantity           decimal.Decimal
	UnitPrice          decimal.Decimal
	GrossAmount        decimal.Decimal
	Fee                decimal.Decimal
	Tax                decimal.Decimal
	NetAmount          decimal.Decimal
	Currency           string
	FxRate             *decimal.Decimal
	SourceSlug         string
	ExternalID         string
	ImportHash         string
	OccurrenceIndex    int
	Notes              string
	Status             string
	Warning            string
}

type PreviewOptions struct {
	AccountID  *int64
	TaxWrapper string
}

type CommitOptions struct {
	AccountID     *int64
	TaxWrapper    string
	CustomProfile *BrokerProfile
}

type UnifiedPreview struct {
	ProfileID           string
	ProfileName         string
	SourceSlug          string
	Rows                []*CanonicalRow
	Total               int
	New                 int
	Duplicates          int
	Warnings            int
	Skipped             int
	WarningMessages     []string
	AccountsToCreate    []string
	InstrumentsToCreate []string
}

type UnifiedCommitResult struct {
	ProfileID                string
	ProfileName              string
	Inserted                 int
	SkippedDuplicates        int
	SkippedWarnings          int
	CreatedAccounts          int
	CreatedInstruments       int
	CreatedAccountNames      []string
	CreatedInstrumentTickers []string
	CreatedInstrumentIDs     []int64
	Warnings                 []string
}
