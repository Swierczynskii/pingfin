package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"pingfin/internal/db/sqlcdb"
	"pingfin/internal/money"
)

// Sentinel errors mirroring crud.py CrudNotFoundError / CrudConflictError /
// CrudValidationError. Errors wrap these so callers can errors.Is them.
var (
	ErrNotFound   = errors.New("not found")
	ErrConflict   = errors.New("conflict")
	ErrValidation = errors.New("validation error")
)

// Scale factors re-exported from internal/money (schema.sql conventions).
const (
	ScaleMinor  = money.ScaleMinor
	ScaleMicros = money.ScaleMicros
	ScaleE6     = money.ScaleE6
	ScaleE8     = money.ScaleE8
)

// Enum value sets mirroring crud.py tuples.
var (
	TaxWrappers        = []string{"STANDARD", "IKE", "IKZE", "OKI"}
	AccountTypes       = []string{"BROKERAGE", "BOND", "CASH", "OTHER"}
	AssetClasses       = []string{"EQUITY", "ETF", "BOND_ETF", "REIT", "COMMODITY", "OTHER"}
	PreferredProviders = []string{"AUTO", "YFINANCE", "STOOQ", "MANUAL"}
	TxTypes            = []string{"BUY", "SELL", "DIVIDEND", "DIVIDEND_REVERSAL", "FEE", "TAX", "DEPOSIT", "WITHDRAWAL", "FX_IN", "FX_OUT", "INTEREST", "ADJUSTMENT"}
)

var (
	currencyRe = regexp.MustCompile(`^[A-Z]{3}$`)
	micRe      = regexp.MustCompile(`^[A-Z0-9]{4}$`)
	isinRe     = regexp.MustCompile(`^[A-Z0-9]{12}$`)
)

func validationErr(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrValidation, fmt.Sprintf(format, args...))
}
func notFoundErr(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrNotFound, fmt.Sprintf(format, args...))
}
func conflictErr(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrConflict, fmt.Sprintf(format, args...))
}

// CleanRequiredText mirrors _clean_required_text.
func CleanRequiredText(value, fieldName string) (string, error) {
	cleaned := strings.TrimSpace(value)
	if cleaned == "" {
		return "", validationErr("%s is required.", fieldName)
	}
	return cleaned, nil
}

// CleanOptionalText mirrors _clean_optional_text ("" -> nil).
func CleanOptionalText(value string) *string {
	cleaned := strings.TrimSpace(value)
	if cleaned == "" {
		return nil
	}
	return &cleaned
}

// CleanCurrency mirrors _clean_currency.
func CleanCurrency(value string) (string, error) {
	cleaned, err := CleanRequiredText(strings.ToUpper(value), "currency")
	if err != nil {
		return "", err
	}
	if !currencyRe.MatchString(cleaned) {
		return "", validationErr("Currency must be a 3-letter ISO-4217 code (e.g. PLN, USD, EUR).")
	}
	return cleaned, nil
}

// ParseISODateString validates a YYYY-MM-DD date string, returning it.
// Mirrors _parse_iso_date (field-name-parameterized message).
func ParseISODateString(value, fieldName string) (string, error) {
	cleaned, err := CleanRequiredText(value, fieldName)
	if err != nil {
		return "", err
	}
	if !validISODate(cleaned) {
		return "", validationErr("%s must be a valid YYYY-MM-DD date.", fieldName)
	}
	return cleaned, nil
}

// ParseOptionalISODateString mirrors _parse_optional_iso_date.
func ParseOptionalISODateString(value string, fieldName string) (*string, error) {
	cleaned := strings.TrimSpace(value)
	if cleaned == "" {
		return nil, nil
	}
	v, err := ParseISODateString(cleaned, fieldName)
	if err != nil {
		return nil, err
	}
	return &v, nil
}

func validISODate(s string) bool {
	if len(s) != 10 {
		return false
	}
	t, err := time.Parse("2006-01-02", s)
	return err == nil && t.Format("2006-01-02") == s
}

// ParseDecimalValue mirrors crud.py parse_decimal_value for string inputs
// (comma decimal separator "1000,50" accepted, spaces stripped).
// defaultIfBlank is used when the input is blank (pass nil to require a value).
func ParseDecimalValue(value, fieldName string, maxDecimals int, allowNegative, allowZero bool, defaultIfBlank *decimal.Decimal) (decimal.Decimal, error) {
	raw := strings.ReplaceAll(strings.TrimSpace(value), " ", "")
	if raw == "" {
		if defaultIfBlank != nil {
			return *defaultIfBlank, nil
		}
		return decimal.Zero, validationErr("%s is required.", fieldName)
	}
	if strings.Contains(raw, ",") && !strings.Contains(raw, ".") && strings.Count(raw, ",") == 1 {
		raw = strings.Replace(raw, ",", ".", 1)
	}
	dec, err := decimal.NewFromString(raw)
	if err != nil {
		return decimal.Zero, validationErr("%s must be a valid decimal number.", fieldName)
	}
	return validateDecimal(dec, fieldName, maxDecimals, allowNegative, allowZero)
}

func validateDecimal(dec decimal.Decimal, fieldName string, maxDecimals int, allowNegative, allowZero bool) (decimal.Decimal, error) {
	if !allowNegative && dec.IsNegative() {
		return decimal.Zero, validationErr("%s must be >= 0.", fieldName)
	}
	if !allowZero && dec.IsZero() {
		return decimal.Zero, validationErr("%s must be non-zero.", fieldName)
	}
	scaled := dec.Mul(decimal.New(1, int32(maxDecimals)))
	if !scaled.Equal(scaled.Truncate(0)) {
		return decimal.Zero, validationErr("%s supports at most %d decimal places.", fieldName, maxDecimals)
	}
	return dec, nil
}

// DecimalToScaledIntExact converts a validated Decimal to a scaled int,
// erroring if the value is not integral at that scale (crud.py
// decimal_to_scaled_int uses to_integral_exact).
func DecimalToScaledIntExact(v decimal.Decimal, scale int64) (int64, error) {
	scaled := v.Mul(decimal.NewFromInt(scale))
	if !scaled.Equal(scaled.Truncate(0)) {
		return 0, validationErr("value %s is not exact at scale %d", v.String(), scale)
	}
	return scaled.IntPart(), nil
}

// FormatDecimalPlaces formats v fixed-point: quantized to maxPlaces, then
// trailing zeros trimmed but at least minPlaces fractional digits kept.
func FormatDecimalPlaces(v decimal.Decimal, minPlaces, maxPlaces int) string {
	quantized := v.Round(int32(maxPlaces))
	text := quantized.StringFixed(int32(maxPlaces))
	if !strings.Contains(text, ".") {
		return text
	}
	whole, frac, _ := strings.Cut(text, ".")
	trimmed := strings.TrimRight(frac, "0")
	for len(trimmed) < minPlaces {
		trimmed += "0"
	}
	if trimmed == "" {
		return whole
	}
	return whole + "." + trimmed
}

// ParseBoolFlag mirrors _parse_bool_flag.
func ParseBoolFlag(value string, def bool) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "true", "yes", "on":
		return true, nil
	case "0", "false", "no", "off":
		return false, nil
	case "":
		return def, nil
	default:
		return false, validationErr("Must be a valid boolean value.")
	}
}

func nullString(p *string) sql.NullString {
	if p == nil {
		return sql.NullString{}
	}
	return sql.NullString{String: *p, Valid: true}
}
func nullInt64(p *int64) sql.NullInt64 {
	if p == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: *p, Valid: true}
}
func strPtr(ns sql.NullString) *string {
	if !ns.Valid {
		return nil
	}
	v := ns.String
	return &v
}
func intPtr(ni sql.NullInt64) *int64 {
	if !ni.Valid {
		return nil
	}
	v := ni.Int64
	return &v
}

func rowsAffected(res sql.Result) int64 {
	n, _ := res.RowsAffected()
	return n
}

func isConstraintErr(err error) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	return strings.Contains(s, "constraint failed") || strings.Contains(s, "FOREIGN KEY") ||
		strings.Contains(s, "UNIQUE constraint") || strings.Contains(s, "CHECK constraint")
}

func requireAccountExists(ctx context.Context, q *sqlcdb.Queries, accountID int64) error {
	if _, err := q.AccountExists(ctx, accountID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return validationErr("Account %d does not exist.", accountID)
		}
		return err
	}
	return nil
}

func requireInstrumentExists(ctx context.Context, q *sqlcdb.Queries, instrumentID int64) error {
	if _, err := q.InstrumentExists(ctx, instrumentID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return validationErr("Instrument %d does not exist.", instrumentID)
		}
		return err
	}
	return nil
}

// ---------------------------------------------------------------------------
// Accounts
// ---------------------------------------------------------------------------

// AccountInput is the validated create/update payload for an account.
// Active nil means true (pydantic default).
type AccountInput struct {
	Name        string
	Broker      string
	AccountType string
	TaxWrapper  string
	Currency    string
	Notes       string
	Active      *bool
}

// IsActive resolves the Active pointer with pydantic's default of true.
func (a AccountInput) IsActive() bool {
	if a.Active == nil {
		return true
	}
	return *a.Active
}

// Normalize validates and normalizes the input in place.
func (a *AccountInput) Normalize() error {
	var err error
	if a.Name, err = CleanRequiredText(a.Name, "name"); err != nil {
		return err
	}
	if a.Broker, err = CleanRequiredText(a.Broker, "broker"); err != nil {
		return err
	}
	a.AccountType = strings.ToUpper(strings.TrimSpace(a.AccountType))
	if !slices.Contains(AccountTypes, a.AccountType) {
		return validationErr("account_type must be one of %s.", strings.Join(AccountTypes, ", "))
	}
	if strings.TrimSpace(a.TaxWrapper) == "" {
		a.TaxWrapper = "STANDARD"
	} else {
		a.TaxWrapper = strings.ToUpper(strings.TrimSpace(a.TaxWrapper))
	}
	if !slices.Contains(TaxWrappers, a.TaxWrapper) {
		return validationErr("tax_wrapper must be one of %s.", strings.Join(TaxWrappers, ", "))
	}
	if strings.TrimSpace(a.Currency) == "" {
		a.Currency = "PLN"
	} else if a.Currency, err = CleanCurrency(a.Currency); err != nil {
		return err
	}
	a.Notes = strings.TrimSpace(a.Notes)
	return nil
}

// Account is a persisted account record.
type Account struct {
	ID          int64
	Name        string
	Broker      string
	AccountType string
	TaxWrapper  string
	Currency    string
	Notes       string
	IsArchived  bool
	Active      bool
	CreatedAt   string
	UpdatedAt   string
}

func rowToAccount(r sqlcdb.Account) Account {
	return Account{
		ID: r.ID, Name: r.Name, Broker: r.Broker, AccountType: r.AccountType,
		TaxWrapper: r.TaxWrapper, Currency: r.Currency, Notes: r.Notes,
		IsArchived: r.IsArchived != 0, Active: r.IsArchived == 0,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

// ListAccounts mirrors list_accounts (activeOnly -> ListActiveAccounts).
func ListAccounts(ctx context.Context, q *sqlcdb.Queries, activeOnly bool) ([]Account, error) {
	var rows []sqlcdb.Account
	var err error
	if activeOnly {
		rows, err = q.ListActiveAccounts(ctx)
	} else {
		rows, err = q.ListAccounts(ctx)
	}
	if err != nil {
		return nil, err
	}
	out := make([]Account, len(rows))
	for i, r := range rows {
		out[i] = rowToAccount(r)
	}
	return out, nil
}

// GetAccount returns nil, nil when not found (crud.py parity).
func GetAccount(ctx context.Context, q *sqlcdb.Queries, id int64) (*Account, error) {
	r, err := q.GetAccount(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	a := rowToAccount(r)
	return &a, nil
}

// CreateAccount inserts an account.
func CreateAccount(ctx context.Context, q *sqlcdb.Queries, data AccountInput) (*Account, error) {
	if err := data.Normalize(); err != nil {
		return nil, err
	}
	isArchived := int64(0)
	if !data.IsActive() {
		isArchived = 1
	}
	r, err := q.CreateAccount(ctx, sqlcdb.CreateAccountParams{
		Name: data.Name, Broker: data.Broker, AccountType: data.AccountType,
		TaxWrapper: data.TaxWrapper, Currency: data.Currency, Notes: data.Notes,
		IsArchived: isArchived,
	})
	if err != nil {
		if isConstraintErr(err) {
			return nil, conflictErr("An account named '%s' already exists.", data.Name)
		}
		return nil, err
	}
	a := rowToAccount(r)
	return &a, nil
}

// UpdateAccount updates an account by ID.
func UpdateAccount(ctx context.Context, q *sqlcdb.Queries, id int64, data AccountInput) (*Account, error) {
	if err := data.Normalize(); err != nil {
		return nil, err
	}
	isArchived := int64(0)
	if !data.IsActive() {
		isArchived = 1
	}
	res, err := q.UpdateAccount(ctx, sqlcdb.UpdateAccountParams{
		Name: data.Name, Broker: data.Broker, AccountType: data.AccountType,
		TaxWrapper: data.TaxWrapper, Currency: data.Currency, Notes: data.Notes,
		IsArchived: isArchived, ID: id,
	})
	if err != nil {
		if isConstraintErr(err) {
			return nil, conflictErr("An account named '%s' already exists.", data.Name)
		}
		return nil, err
	}
	if rowsAffected(res) == 0 {
		return nil, notFoundErr("Account %d not found.", id)
	}
	return GetAccount(ctx, q, id)
}

// DeleteAccount deletes an account, rejecting referenced accounts.
func DeleteAccount(ctx context.Context, q *sqlcdb.Queries, id int64) error {
	res, err := q.DeleteAccount(ctx, id)
	if err != nil {
		if isConstraintErr(err) {
			return conflictErr("Cannot delete this account because it is referenced by existing transactions, cash balances, or bonds.")
		}
		return err
	}
	if rowsAffected(res) == 0 {
		return notFoundErr("Account %d not found.", id)
	}
	return nil
}

// ---------------------------------------------------------------------------
// Instruments
// ---------------------------------------------------------------------------

// InstrumentInput is the validated create/update payload for an instrument.
type InstrumentInput struct {
	ISIN              *string
	ExchangeMIC       string
	Ticker            string
	Name              string
	AssetClass        string
	Currency          string
	YfinanceSymbol    *string
	StooqSymbol       *string
	PreferredProvider string
}

// Normalize validates and normalizes the input in place.
func (in *InstrumentInput) Normalize() error {
	var err error
	if in.ISIN != nil {
		upper := strings.ToUpper(strings.TrimSpace(*in.ISIN))
		in.ISIN = nil
		if upper != "" {
			if !isinRe.MatchString(upper) {
				return validationErr("ISIN must be 12 uppercase alphanumeric characters.")
			}
			in.ISIN = &upper
		}
	}
	if in.ExchangeMIC, err = CleanRequiredText(strings.ToUpper(in.ExchangeMIC), "exchange_mic"); err != nil {
		return err
	}
	if !micRe.MatchString(in.ExchangeMIC) {
		return validationErr("Exchange MIC must be a 4-character code (e.g. XWAR, XNAS).")
	}
	if in.Ticker, err = CleanRequiredText(in.Ticker, "ticker"); err != nil {
		return err
	}
	if in.Name, err = CleanRequiredText(in.Name, "name"); err != nil {
		return err
	}
	in.AssetClass = strings.ToUpper(strings.TrimSpace(in.AssetClass))
	if !slices.Contains(AssetClasses, in.AssetClass) {
		return validationErr("asset_class must be one of %s.", strings.Join(AssetClasses, ", "))
	}
	if in.Currency, err = CleanCurrency(in.Currency); err != nil {
		return err
	}
	if in.YfinanceSymbol != nil {
		in.YfinanceSymbol = CleanOptionalText(*in.YfinanceSymbol)
	}
	if in.StooqSymbol != nil {
		in.StooqSymbol = CleanOptionalText(*in.StooqSymbol)
	}
	if strings.TrimSpace(in.PreferredProvider) == "" {
		in.PreferredProvider = "AUTO"
	} else {
		in.PreferredProvider = strings.ToUpper(strings.TrimSpace(in.PreferredProvider))
	}
	if !slices.Contains(PreferredProviders, in.PreferredProvider) {
		return validationErr("preferred_provider must be one of %s.", strings.Join(PreferredProviders, ", "))
	}
	return nil
}

// Instrument is a persisted instrument record.
type Instrument struct {
	ID                int64
	ISIN              *string
	ExchangeMIC       string
	Ticker            string
	Name              string
	AssetClass        string
	Currency          string
	YfinanceSymbol    *string
	StooqSymbol       *string
	PreferredProvider string
	CreatedAt         string
	UpdatedAt         string
}

func rowToInstrument(r sqlcdb.Instrument) Instrument {
	return Instrument{
		ID: r.ID, ISIN: strPtr(r.Isin), ExchangeMIC: r.ExchangeMic, Ticker: r.Ticker,
		Name: r.Name, AssetClass: r.AssetClass, Currency: r.Currency,
		YfinanceSymbol: strPtr(r.YfinanceSymbol), StooqSymbol: strPtr(r.StooqSymbol),
		PreferredProvider: r.PreferredProvider, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

// ListInstruments mirrors list_instruments.
func ListInstruments(ctx context.Context, q *sqlcdb.Queries) ([]Instrument, error) {
	rows, err := q.ListInstruments(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Instrument, len(rows))
	for i, r := range rows {
		out[i] = rowToInstrument(r)
	}
	return out, nil
}

// GetInstrument returns nil, nil when not found.
func GetInstrument(ctx context.Context, q *sqlcdb.Queries, id int64) (*Instrument, error) {
	r, err := q.GetInstrument(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	v := rowToInstrument(r)
	return &v, nil
}

// CreateInstrument inserts an instrument.
func CreateInstrument(ctx context.Context, q *sqlcdb.Queries, data InstrumentInput) (*Instrument, error) {
	if err := data.Normalize(); err != nil {
		return nil, err
	}
	r, err := q.CreateInstrument(ctx, sqlcdb.CreateInstrumentParams{
		Isin: nullString(data.ISIN), ExchangeMic: data.ExchangeMIC, Ticker: data.Ticker,
		Name: data.Name, AssetClass: data.AssetClass, Currency: data.Currency,
		YfinanceSymbol: nullString(data.YfinanceSymbol), StooqSymbol: nullString(data.StooqSymbol),
		PreferredProvider: data.PreferredProvider,
	})
	if err != nil {
		if isConstraintErr(err) {
			return nil, conflictErr("Instrument %s (%s) already exists.", data.Ticker, data.ExchangeMIC)
		}
		return nil, err
	}
	v := rowToInstrument(r)
	return &v, nil
}

// UpdateInstrument updates an instrument by ID.
func UpdateInstrument(ctx context.Context, q *sqlcdb.Queries, id int64, data InstrumentInput) (*Instrument, error) {
	if err := data.Normalize(); err != nil {
		return nil, err
	}
	res, err := q.UpdateInstrument(ctx, sqlcdb.UpdateInstrumentParams{
		Isin: nullString(data.ISIN), ExchangeMic: data.ExchangeMIC, Ticker: data.Ticker,
		Name: data.Name, AssetClass: data.AssetClass, Currency: data.Currency,
		YfinanceSymbol: nullString(data.YfinanceSymbol), StooqSymbol: nullString(data.StooqSymbol),
		PreferredProvider: data.PreferredProvider, ID: id,
	})
	if err != nil {
		if isConstraintErr(err) {
			return nil, conflictErr("Instrument %s (%s) already exists.", data.Ticker, data.ExchangeMIC)
		}
		return nil, err
	}
	if rowsAffected(res) == 0 {
		return nil, notFoundErr("Instrument %d not found.", id)
	}
	return GetInstrument(ctx, q, id)
}

// DeleteInstrument deletes an instrument unless referenced.
func DeleteInstrument(ctx context.Context, q *sqlcdb.Queries, id int64) error {
	res, err := q.DeleteInstrument(ctx, id)
	if err != nil {
		if isConstraintErr(err) {
			return conflictErr("Cannot delete this instrument because it is referenced by existing transactions.")
		}
		return err
	}
	if rowsAffected(res) == 0 {
		return notFoundErr("Instrument %d not found.", id)
	}
	return nil
}

// ---------------------------------------------------------------------------
// Transactions
// ---------------------------------------------------------------------------

// TransactionInput is the validated create/update payload for a transaction.
// Decimal fields carry parsed values (parsers above); NetAmount nil means
// gross - fee - tax (model_validator parity). Dates are YYYY-MM-DD strings.
type TransactionInput struct {
	AccountID      int64
	InstrumentID   *int64
	TxType         string
	TradeDate      string
	SettlementDate *string
	Quantity       decimal.Decimal
	Price          decimal.Decimal
	GrossAmount    decimal.Decimal
	Fee            decimal.Decimal
	Tax            decimal.Decimal
	NetAmount      *decimal.Decimal
	Currency       string
	FxRate         *decimal.Decimal
	Notes          string
}

// Normalize validates and normalizes the input in place.
func (t *TransactionInput) Normalize() error {
	if t.AccountID <= 0 {
		return validationErr("account_id is required.")
	}
	if t.InstrumentID != nil && *t.InstrumentID <= 0 {
		return validationErr("instrument_id must be > 0.")
	}
	var err error
	if t.TxType, err = CleanRequiredText(strings.ToUpper(t.TxType), "tx_type"); err != nil {
		return err
	}
	if !slices.Contains(TxTypes, t.TxType) {
		return validationErr("tx_type must be one of %s.", strings.Join(TxTypes, ", "))
	}
	if t.TradeDate, err = ParseISODateString(t.TradeDate, "trade_date"); err != nil {
		return err
	}
	if t.SettlementDate != nil {
		if t.SettlementDate, err = ParseOptionalISODateString(*t.SettlementDate, "settlement_date"); err != nil {
			return err
		}
	}
	if _, err := validateDecimal(t.Quantity, "quantity", 8, true, true); err != nil {
		return err
	}
	if _, err := validateDecimal(t.Price, "price", 6, false, true); err != nil {
		return err
	}
	if _, err := validateDecimal(t.GrossAmount, "gross_amount", 2, true, true); err != nil {
		return err
	}
	if _, err := validateDecimal(t.Fee, "fee", 2, false, true); err != nil {
		return err
	}
	if _, err := validateDecimal(t.Tax, "tax", 2, false, true); err != nil {
		return err
	}
	if t.NetAmount != nil {
		if _, err := validateDecimal(*t.NetAmount, "net_amount", 2, true, true); err != nil {
			return err
		}
	}
	if t.Currency, err = CleanCurrency(t.Currency); err != nil {
		return err
	}
	if t.FxRate != nil {
		if _, err := validateDecimal(*t.FxRate, "fx_rate", 6, false, false); err != nil {
			return err
		}
	}
	t.Notes = strings.TrimSpace(t.Notes)
	return nil
}

// NetAmountValue returns net_amount or gross-fee-tax when unset.
func (t TransactionInput) NetAmountValue() decimal.Decimal {
	if t.NetAmount != nil {
		return *t.NetAmount
	}
	return t.GrossAmount.Sub(t.Fee).Sub(t.Tax)
}

func (t TransactionInput) scaledParams() (q sqlcdb.CreateTransactionParams, err error) {
	q.AccountID = t.AccountID
	q.InstrumentID = nullInt64(t.InstrumentID)
	q.TxType = t.TxType
	q.TradeDate = t.TradeDate
	q.SettlementDate = nullString(t.SettlementDate)
	if q.QuantityE8, err = DecimalToScaledIntExact(t.Quantity, ScaleE8); err != nil {
		return q, err
	}
	if q.UnitPriceMicros, err = DecimalToScaledIntExact(t.Price, ScaleMicros); err != nil {
		return q, err
	}
	if q.GrossAmountMinor, err = DecimalToScaledIntExact(t.GrossAmount, ScaleMinor); err != nil {
		return q, err
	}
	if q.FeeMinor, err = DecimalToScaledIntExact(t.Fee, ScaleMinor); err != nil {
		return q, err
	}
	if q.TaxMinor, err = DecimalToScaledIntExact(t.Tax, ScaleMinor); err != nil {
		return q, err
	}
	if q.NetAmountMinor, err = DecimalToScaledIntExact(t.NetAmountValue(), ScaleMinor); err != nil {
		return q, err
	}
	q.Currency = t.Currency
	if t.FxRate != nil {
		var fx int64
		if fx, err = DecimalToScaledIntExact(*t.FxRate, ScaleE6); err != nil {
			return q, err
		}
		q.FxRateE6 = sql.NullInt64{Int64: fx, Valid: true}
	}
	q.Notes = t.Notes
	return q, nil
}

// Transaction is a persisted transaction with joined labels and decimals.
type Transaction struct {
	ID               int64
	AccountID        int64
	AccountName      *string
	InstrumentID     *int64
	InstrumentLabel  *string
	TxType           string
	TradeDate        string
	SettlementDate   *string
	QuantityE8       int64
	UnitPriceMicros  int64
	GrossAmountMinor int64
	FeeMinor         int64
	TaxMinor         int64
	NetAmountMinor   int64
	Quantity         decimal.Decimal
	Price            decimal.Decimal
	GrossAmount      decimal.Decimal
	Fee              decimal.Decimal
	Tax              decimal.Decimal
	NetAmount        decimal.Decimal
	Currency         string
	FxRateE6         *int64
	FxRate           *decimal.Decimal
	Source           string
	Notes            string
	CreatedAt        string
	UpdatedAt        string
}

func formatInstrumentLabel(ticker, mic string) *string {
	if ticker == "" {
		return nil
	}
	v := fmt.Sprintf("%s (%s)", ticker, mic)
	return &v
}

func instrumentLabel(ticker, mic sql.NullString) *string {
	if !ticker.Valid {
		return nil
	}
	return formatInstrumentLabel(ticker.String, mic.String)
}

func rowToTransaction(id, accountID int64, accountName string, instrumentID sql.NullInt64,
	ticker, mic sql.NullString, txType, tradeDate string, settlement sql.NullString,
	qtyE8, priceMicros, grossMinor, feeMinor, taxMinor, netMinor int64,
	currency string, fxE6 sql.NullInt64, source, notes, createdAt, updatedAt string) Transaction {
	var fxRate *decimal.Decimal
	if fxE6.Valid {
		d := money.ScaledIntToDecimal(fxE6.Int64, ScaleE6)
		fxRate = &d
	}
	var acctName *string
	if accountName != "" {
		acctName = &accountName
	}
	return Transaction{
		ID: id, AccountID: accountID, AccountName: acctName,
		InstrumentID: intPtr(instrumentID), InstrumentLabel: instrumentLabel(ticker, mic),
		TxType: txType, TradeDate: tradeDate, SettlementDate: strPtr(settlement),
		QuantityE8: qtyE8, UnitPriceMicros: priceMicros,
		GrossAmountMinor: grossMinor, FeeMinor: feeMinor, TaxMinor: taxMinor, NetAmountMinor: netMinor,
		Quantity: money.ScaledIntToDecimal(qtyE8, ScaleE8), Price: money.ScaledIntToDecimal(priceMicros, ScaleMicros),
		GrossAmount: money.ScaledIntToDecimal(grossMinor, ScaleMinor), Fee: money.ScaledIntToDecimal(feeMinor, ScaleMinor),
		Tax: money.ScaledIntToDecimal(taxMinor, ScaleMinor), NetAmount: money.ScaledIntToDecimal(netMinor, ScaleMinor),
		Currency: currency, FxRateE6: intPtr(fxE6), FxRate: fxRate,
		Source: source, Notes: notes, CreatedAt: createdAt, UpdatedAt: updatedAt,
	}
}

func GetTransaction(ctx context.Context, q *sqlcdb.Queries, id int64) (*Transaction, error) {
	r, err := q.GetTransaction(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	v := rowToTransaction(r.ID, r.AccountID, r.AccountName, r.InstrumentID,
		r.InstrumentTicker, r.InstrumentMic, r.TxType, r.TradeDate, r.SettlementDate,
		r.QuantityE8, r.UnitPriceMicros, r.GrossAmountMinor, r.FeeMinor, r.TaxMinor, r.NetAmountMinor,
		r.Currency, r.FxRateE6, r.Source, r.Notes, r.CreatedAt, r.UpdatedAt)
	return &v, nil
}

func prepareTransactionParams(ctx context.Context, q *sqlcdb.Queries, data TransactionInput) (sqlcdb.CreateTransactionParams, error) {
	if err := data.Normalize(); err != nil {
		return sqlcdb.CreateTransactionParams{}, err
	}
	if err := requireAccountExists(ctx, q, data.AccountID); err != nil {
		return sqlcdb.CreateTransactionParams{}, err
	}
	if data.InstrumentID != nil {
		if err := requireInstrumentExists(ctx, q, *data.InstrumentID); err != nil {
			return sqlcdb.CreateTransactionParams{}, err
		}
	}
	return data.scaledParams()
}

func CreateTransaction(ctx context.Context, q *sqlcdb.Queries, data TransactionInput) (*Transaction, error) {
	params, err := prepareTransactionParams(ctx, q, data)
	if err != nil {
		return nil, err
	}
	row, err := q.CreateTransaction(ctx, params)
	if err != nil {
		return nil, err
	}
	return GetTransaction(ctx, q, row.ID)
}

func UpdateTransaction(ctx context.Context, q *sqlcdb.Queries, id int64, data TransactionInput) (*Transaction, error) {
	params, err := prepareTransactionParams(ctx, q, data)
	if err != nil {
		return nil, err
	}
	res, err := q.UpdateTransaction(ctx, sqlcdb.UpdateTransactionParams{
		AccountID: params.AccountID, InstrumentID: params.InstrumentID, TxType: params.TxType,
		TradeDate: params.TradeDate, SettlementDate: params.SettlementDate,
		QuantityE8: params.QuantityE8, UnitPriceMicros: params.UnitPriceMicros,
		GrossAmountMinor: params.GrossAmountMinor, FeeMinor: params.FeeMinor, TaxMinor: params.TaxMinor,
		NetAmountMinor: params.NetAmountMinor, Currency: params.Currency, FxRateE6: params.FxRateE6,
		Notes: params.Notes, ID: id,
	})
	if err != nil {
		return nil, err
	}
	if rowsAffected(res) == 0 {
		return nil, notFoundErr("Transaction %d not found.", id)
	}
	return GetTransaction(ctx, q, id)
}

// DeleteTransaction deletes a transaction by ID.
func DeleteTransaction(ctx context.Context, q *sqlcdb.Queries, id int64) error {
	res, err := q.DeleteTransaction(ctx, id)
	if err != nil {
		return err
	}
	if rowsAffected(res) == 0 {
		return notFoundErr("Transaction %d not found.", id)
	}
	return nil
}

// ---------------------------------------------------------------------------
// Cash balances
// ---------------------------------------------------------------------------

// CashBalanceInput is the validated payload for a cash balance.
type CashBalanceInput struct {
	AccountID int64
	Currency  string
	AsOfDate  string
	Balance   decimal.Decimal
	Notes     string
}

// Normalize validates and normalizes the input in place.
func (c *CashBalanceInput) Normalize() error {
	if c.AccountID <= 0 {
		return validationErr("account_id is required.")
	}
	var err error
	if c.Currency, err = CleanCurrency(c.Currency); err != nil {
		return err
	}
	if c.AsOfDate, err = ParseISODateString(c.AsOfDate, "as_of_date"); err != nil {
		return err
	}
	if _, err := validateDecimal(c.Balance, "balance", 2, true, true); err != nil {
		return err
	}
	c.Notes = strings.TrimSpace(c.Notes)
	return nil
}

// CashBalance is a persisted cash balance snapshot.
type CashBalance struct {
	ID           int64
	AccountID    int64
	AccountName  *string
	AsOfDate     string
	Currency     string
	BalanceMinor int64
	Balance      decimal.Decimal
	Notes        string
	CreatedAt    string
	UpdatedAt    string
}

func cashRowToBalance(id, accountID int64, accountName, asOf, currency string, minor int64, notes, created, updated string) CashBalance {
	var name *string
	if accountName != "" {
		name = &accountName
	}
	return CashBalance{
		ID: id, AccountID: accountID, AccountName: name, AsOfDate: asOf, Currency: currency,
		BalanceMinor: minor, Balance: money.ScaledIntToDecimal(minor, ScaleMinor),
		Notes: notes, CreatedAt: created, UpdatedAt: updated,
	}
}

// GetCashBalance returns nil, nil when not found.
func GetCashBalance(ctx context.Context, q *sqlcdb.Queries, id int64) (*CashBalance, error) {
	r, err := q.GetCashBalance(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	v := cashRowToBalance(r.ID, r.AccountID, r.AccountName, r.AsOfDate, r.Currency, r.BalanceMinor, r.Notes, r.CreatedAt, r.UpdatedAt)
	return &v, nil
}

func prepareCashBalance(ctx context.Context, q *sqlcdb.Queries, data *CashBalanceInput) (int64, error) {
	if err := data.Normalize(); err != nil {
		return 0, err
	}
	if err := requireAccountExists(ctx, q, data.AccountID); err != nil {
		return 0, err
	}
	return DecimalToScaledIntExact(data.Balance, ScaleMinor)
}

func CreateCashBalance(ctx context.Context, q *sqlcdb.Queries, data CashBalanceInput) (*CashBalance, error) {
	minor, err := prepareCashBalance(ctx, q, &data)
	if err != nil {
		return nil, err
	}
	row, err := q.CreateCashBalance(ctx, sqlcdb.CreateCashBalanceParams{
		AccountID: data.AccountID, AsOfDate: data.AsOfDate, Currency: data.Currency,
		BalanceMinor: minor, Notes: data.Notes,
	})
	if err != nil {
		if isConstraintErr(err) {
			return nil, conflictErr("A cash balance already exists for this account, currency (%s), and date (%s).", data.Currency, data.AsOfDate)
		}
		return nil, err
	}
	return GetCashBalance(ctx, q, row.ID)
}

func UpdateCashBalance(ctx context.Context, q *sqlcdb.Queries, id int64, data CashBalanceInput) (*CashBalance, error) {
	minor, err := prepareCashBalance(ctx, q, &data)
	if err != nil {
		return nil, err
	}
	res, err := q.UpdateCashBalance(ctx, sqlcdb.UpdateCashBalanceParams{
		AccountID: data.AccountID, AsOfDate: data.AsOfDate, Currency: data.Currency,
		BalanceMinor: minor, Notes: data.Notes, ID: id,
	})
	if err != nil {
		if isConstraintErr(err) {
			return nil, conflictErr("A cash balance already exists for this account, currency (%s), and date (%s).", data.Currency, data.AsOfDate)
		}
		return nil, err
	}
	if rowsAffected(res) == 0 {
		return nil, notFoundErr("Cash balance %d not found.", id)
	}
	return GetCashBalance(ctx, q, id)
}

// DeleteCashBalance deletes a cash balance by ID.
func DeleteCashBalance(ctx context.Context, q *sqlcdb.Queries, id int64) error {
	res, err := q.DeleteCashBalance(ctx, id)
	if err != nil {
		return err
	}
	if rowsAffected(res) == 0 {
		return notFoundErr("Cash balance %d not found.", id)
	}
	return nil
}

// ---------------------------------------------------------------------------
// Manual prices & effective prices
// ---------------------------------------------------------------------------

// ManualPriceInput is the validated payload for a manual price override.
type ManualPriceInput struct {
	InstrumentID int64
	PriceDate    string
	Price        decimal.Decimal
	Currency     string
	Notes        string
}

// Normalize validates and normalizes the input in place.
func (m *ManualPriceInput) Normalize() error {
	if m.InstrumentID <= 0 {
		return validationErr("instrument_id is required.")
	}
	var err error
	if m.PriceDate, err = ParseISODateString(m.PriceDate, "price_date"); err != nil {
		return err
	}
	if _, err := validateDecimal(m.Price, "price", 6, false, false); err != nil {
		return err
	}
	if m.Currency, err = CleanCurrency(m.Currency); err != nil {
		return err
	}
	m.Notes = strings.TrimSpace(m.Notes)
	return nil
}

// ManualPrice is a persisted manual price override.
type ManualPrice struct {
	ID              int64
	InstrumentID    int64
	InstrumentLabel *string
	PriceDate       string
	PriceMicros     int64
	Price           decimal.Decimal
	Currency        string
	Notes           string
	CreatedAt       string
	UpdatedAt       string
}

func manualRow(id, instrumentID int64, ticker, mic, date string, micros int64, currency, notes, created, updated string) ManualPrice {
	return ManualPrice{
		ID: id, InstrumentID: instrumentID, InstrumentLabel: formatInstrumentLabel(ticker, mic),
		PriceDate: date, PriceMicros: micros, Price: money.ScaledIntToDecimal(micros, ScaleMicros),
		Currency: currency, Notes: notes, CreatedAt: created, UpdatedAt: updated,
	}
}

// GetManualPrice returns nil, nil when not found.
func GetManualPrice(ctx context.Context, q *sqlcdb.Queries, id int64) (*ManualPrice, error) {
	r, err := q.GetManualPrice(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	v := manualRow(r.ID, r.InstrumentID, r.InstrumentTicker, r.InstrumentMic, r.PriceDate, r.PriceMicros, r.Currency, r.Notes, r.CreatedAt, r.UpdatedAt)
	return &v, nil
}

func prepareManualPrice(ctx context.Context, q *sqlcdb.Queries, data *ManualPriceInput) (int64, error) {
	if err := data.Normalize(); err != nil {
		return 0, err
	}
	if err := requireInstrumentExists(ctx, q, data.InstrumentID); err != nil {
		return 0, err
	}
	return DecimalToScaledIntExact(data.Price, ScaleMicros)
}

func CreateManualPrice(ctx context.Context, q *sqlcdb.Queries, data ManualPriceInput) (*ManualPrice, error) {
	micros, err := prepareManualPrice(ctx, q, &data)
	if err != nil {
		return nil, err
	}
	row, err := q.CreateManualPrice(ctx, sqlcdb.CreateManualPriceParams{
		InstrumentID: data.InstrumentID, PriceDate: data.PriceDate, PriceMicros: micros,
		Currency: data.Currency, Notes: data.Notes,
	})
	if err != nil {
		if isConstraintErr(err) {
			return nil, conflictErr("A manual price already exists for this instrument on %s.", data.PriceDate)
		}
		return nil, err
	}
	return GetManualPrice(ctx, q, row.ID)
}

func UpdateManualPrice(ctx context.Context, q *sqlcdb.Queries, id int64, data ManualPriceInput) (*ManualPrice, error) {
	micros, err := prepareManualPrice(ctx, q, &data)
	if err != nil {
		return nil, err
	}
	res, err := q.UpdateManualPrice(ctx, sqlcdb.UpdateManualPriceParams{
		InstrumentID: data.InstrumentID, PriceDate: data.PriceDate, PriceMicros: micros,
		Currency: data.Currency, Notes: data.Notes, ID: id,
	})
	if err != nil {
		if isConstraintErr(err) {
			return nil, conflictErr("A manual price already exists for this instrument on %s.", data.PriceDate)
		}
		return nil, err
	}
	if rowsAffected(res) == 0 {
		return nil, notFoundErr("Manual price %d not found.", id)
	}
	return GetManualPrice(ctx, q, id)
}

// DeleteManualPrice deletes a manual price by ID.
func DeleteManualPrice(ctx context.Context, q *sqlcdb.Queries, id int64) error {
	res, err := q.DeleteManualPrice(ctx, id)
	if err != nil {
		return err
	}
	if rowsAffected(res) == 0 {
		return notFoundErr("Manual price %d not found.", id)
	}
	return nil
}

// EffectivePrice is a resolved valuation price (manual overrides market).
type EffectivePrice struct {
	InstrumentID    int64
	InstrumentLabel *string
	PriceDate       string
	PriceMicros     int64
	Price           decimal.Decimal
	Currency        string
	Source          string
	IsManual        bool
}

func effectiveRow(instrumentID int64, ticker, mic, date string, micros int64, currency string, source any, isManual int64) EffectivePrice {
	src := ""
	switch v := source.(type) {
	case string:
		src = v
	case []byte:
		src = string(v)
	case nil:
		src = ""
	default:
		src = fmt.Sprint(v)
	}
	return EffectivePrice{
		InstrumentID: instrumentID, InstrumentLabel: formatInstrumentLabel(ticker, mic), PriceDate: date,
		PriceMicros: micros, Price: money.ScaledIntToDecimal(micros, ScaleMicros),
		Currency: currency, Source: src, IsManual: isManual != 0,
	}
}

func GetLatestEffectivePrices(ctx context.Context, q *sqlcdb.Queries, asOf string) ([]EffectivePrice, error) {
	date, err := ParseOptionalISODateString(asOf, "as_of_date")
	if err != nil {
		return nil, err
	}
	cutoff := "9999-12-31"
	if date != nil {
		cutoff = *date
	}
	rows, err := q.GetLatestEffectivePricesAsOf(ctx, sqlcdb.GetLatestEffectivePricesAsOfParams{
		PriceDate: cutoff, PriceDate_2: cutoff,
	})
	if err != nil {
		return nil, err
	}
	out := make([]EffectivePrice, len(rows))
	for i, r := range rows {
		out[i] = effectiveRow(r.InstrumentID, r.InstrumentTicker, r.InstrumentMic, r.PriceDate, r.PriceMicros, r.Currency, r.Source, r.IsManual)
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// pin-pxcg: SQL-level pagination for CRUD tables (default 10 rows/page).
// ---------------------------------------------------------------------------

// PageParams carries 1-based page and per-page size for CRUD lists.
type PageParams struct {
	Page    int64
	PerPage int64
}

func NormalizePage(p PageParams) PageParams {
	if p.Page < 1 {
		p.Page = 1
	}
	if p.PerPage < 1 {
		p.PerPage = 10
	}
	if p.PerPage > 100 {
		p.PerPage = 100
	}
	return p
}

func (p PageParams) ClampToTotal(total int64) int64 {
	p = NormalizePage(p)
	if total <= 0 {
		return 1
	}
	last := (total + p.PerPage - 1) / p.PerPage
	if p.Page > last {
		return last
	}
	return p.Page
}

func optStrArg(s string) interface{} {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	return s
}

func optIntArg(p *int64) interface{} {
	if p == nil {
		return nil
	}
	return *p
}

func optDateArg(s string) interface{} {
	s = strings.TrimSpace(s)
	if s == "" || !validISODate(s) {
		return nil
	}
	return s
}

// AccountPageFilter filters ListAccountsPage.
type AccountPageFilter struct {
	Search      string
	AccountType string
}

// ListAccountsPage returns one page plus total count and effective page.
func ListAccountsPage(ctx context.Context, q *sqlcdb.Queries, f AccountPageFilter, pp PageParams) ([]Account, int64, int64, error) {
	pp = NormalizePage(pp)
	arg := sqlcdb.ListAccountsPageParams{SearchTerm: optStrArg(f.Search), AccountType: optStrArg(strings.ToUpper(f.AccountType))}
	ac := sqlcdb.CountAccountsPageParams{SearchTerm: arg.SearchTerm, AccountType: arg.AccountType}
	total, err := q.CountAccountsPage(ctx, ac)
	if err != nil {
		return nil, 0, 1, err
	}
	page := pp.ClampToTotal(total)
	arg.Limit = pp.PerPage
	arg.Offset = (page - 1) * pp.PerPage
	rows, err := q.ListAccountsPage(ctx, arg)
	if err != nil {
		return nil, 0, page, err
	}
	out := make([]Account, len(rows))
	for i, r := range rows {
		out[i] = rowToAccount(r)
	}
	return out, total, page, nil
}

// InstrumentPageFilter filters ListInstrumentsPage.
type InstrumentPageFilter struct {
	Search     string
	AssetClass string
}

// ListInstrumentsPage returns one page plus total count and effective page.
func ListInstrumentsPage(ctx context.Context, q *sqlcdb.Queries, f InstrumentPageFilter, pp PageParams) ([]Instrument, int64, int64, error) {
	pp = NormalizePage(pp)
	arg := sqlcdb.ListInstrumentsPageParams{SearchTerm: optStrArg(f.Search), AssetClass: optStrArg(strings.ToUpper(f.AssetClass))}
	total, err := q.CountInstrumentsPage(ctx, sqlcdb.CountInstrumentsPageParams{SearchTerm: arg.SearchTerm, AssetClass: arg.AssetClass})
	if err != nil {
		return nil, 0, 1, err
	}
	page := pp.ClampToTotal(total)
	arg.Limit = pp.PerPage
	arg.Offset = (page - 1) * pp.PerPage
	rows, err := q.ListInstrumentsPage(ctx, arg)
	if err != nil {
		return nil, 0, page, err
	}
	out := make([]Instrument, len(rows))
	for i, r := range rows {
		out[i] = rowToInstrument(r)
	}
	return out, total, page, nil
}

// TransactionPageFilter filters ListTransactionsPage.
type TransactionPageFilter struct {
	AccountID *int64
	TxType    string
	Search    string
	DateFrom  string
	DateTo    string
}

// ListTransactionsPage returns one page plus total count and effective page.
func ListTransactionsPage(ctx context.Context, q *sqlcdb.Queries, f TransactionPageFilter, pp PageParams) ([]Transaction, int64, int64, error) {
	pp = NormalizePage(pp)
	arg := sqlcdb.ListTransactionsPageParams{
		AccountID: optIntArg(f.AccountID), TxType: optStrArg(strings.ToUpper(f.TxType)),
		SearchTerm: optStrArg(f.Search), DateFrom: optDateArg(f.DateFrom), DateTo: optDateArg(f.DateTo),
	}
	carg := sqlcdb.CountTransactionsPageParams{AccountID: arg.AccountID, TxType: arg.TxType, SearchTerm: arg.SearchTerm, DateFrom: arg.DateFrom, DateTo: arg.DateTo}
	total, err := q.CountTransactionsPage(ctx, carg)
	if err != nil {
		return nil, 0, 1, err
	}
	page := pp.ClampToTotal(total)
	arg.Limit = pp.PerPage
	arg.Offset = (page - 1) * pp.PerPage
	rows, err := q.ListTransactionsPage(ctx, arg)
	if err != nil {
		return nil, 0, page, err
	}
	out := make([]Transaction, len(rows))
	for i, r := range rows {
		out[i] = rowToTransaction(r.ID, r.AccountID, r.AccountName, r.InstrumentID,
			r.InstrumentTicker, r.InstrumentMic, r.TxType, r.TradeDate, r.SettlementDate,
			r.QuantityE8, r.UnitPriceMicros, r.GrossAmountMinor, r.FeeMinor, r.TaxMinor, r.NetAmountMinor,
			r.Currency, r.FxRateE6, r.Source, r.Notes, r.CreatedAt, r.UpdatedAt)
	}
	return out, total, page, nil
}

// CashBalancePageFilter filters ListCashBalancesPage.
type CashBalancePageFilter struct {
	AccountID *int64
	Currency  string
	DateFrom  string
	DateTo    string
}

// ListCashBalancesPage returns one page plus total count and effective page.
func ListCashBalancesPage(ctx context.Context, q *sqlcdb.Queries, f CashBalancePageFilter, pp PageParams) ([]CashBalance, int64, int64, error) {
	pp = NormalizePage(pp)
	arg := sqlcdb.ListCashBalancesPageParams{
		AccountID: optIntArg(f.AccountID), Currency: optStrArg(strings.ToUpper(f.Currency)),
		DateFrom: optDateArg(f.DateFrom), DateTo: optDateArg(f.DateTo),
	}
	total, err := q.CountCashBalancesPage(ctx, sqlcdb.CountCashBalancesPageParams{AccountID: arg.AccountID, Currency: arg.Currency, DateFrom: arg.DateFrom, DateTo: arg.DateTo})
	if err != nil {
		return nil, 0, 1, err
	}
	page := pp.ClampToTotal(total)
	arg.Limit = pp.PerPage
	arg.Offset = (page - 1) * pp.PerPage
	rows, err := q.ListCashBalancesPage(ctx, arg)
	if err != nil {
		return nil, 0, page, err
	}
	out := make([]CashBalance, len(rows))
	for i, r := range rows {
		out[i] = cashRowToBalance(r.ID, r.AccountID, r.AccountName, r.AsOfDate, r.Currency, r.BalanceMinor, r.Notes, r.CreatedAt, r.UpdatedAt)
	}
	return out, total, page, nil
}

// ManualPricePageFilter filters ListManualPricesPage.
type ManualPricePageFilter struct {
	Search   string
	DateFrom string
	DateTo   string
}

// ListManualPricesPage returns one page plus total count and effective page.
func ListManualPricesPage(ctx context.Context, q *sqlcdb.Queries, f ManualPricePageFilter, pp PageParams) ([]ManualPrice, int64, int64, error) {
	pp = NormalizePage(pp)
	arg := sqlcdb.ListManualPricesPageParams{SearchTerm: optStrArg(f.Search), DateFrom: optDateArg(f.DateFrom), DateTo: optDateArg(f.DateTo)}
	total, err := q.CountManualPricesPage(ctx, sqlcdb.CountManualPricesPageParams{SearchTerm: arg.SearchTerm, DateFrom: arg.DateFrom, DateTo: arg.DateTo})
	if err != nil {
		return nil, 0, 1, err
	}
	page := pp.ClampToTotal(total)
	arg.Limit = pp.PerPage
	arg.Offset = (page - 1) * pp.PerPage
	rows, err := q.ListManualPricesPage(ctx, arg)
	if err != nil {
		return nil, 0, page, err
	}
	out := make([]ManualPrice, len(rows))
	for i, r := range rows {
		out[i] = manualRow(r.ID, r.InstrumentID, r.InstrumentTicker, r.InstrumentMic, r.PriceDate, r.PriceMicros, r.Currency, r.Notes, r.CreatedAt, r.UpdatedAt)
	}
	return out, total, page, nil
}

// ParsePositiveInt mirrors _parse_optional_positive_int for string inputs.
func ParsePositiveInt(value, fieldName string) (*int64, error) {
	cleaned := strings.TrimSpace(value)
	if cleaned == "" {
		return nil, nil
	}
	n, err := strconv.ParseInt(cleaned, 10, 64)
	if err != nil {
		return nil, validationErr("%s must be a valid integer.", fieldName)
	}
	if n <= 0 {
		return nil, validationErr("%s must be > 0.", fieldName)
	}
	return &n, nil
}
