package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/shopspring/decimal"

	"pingfin/internal/db/sqlcdb"
	"pingfin/internal/money"
	"pingfin/internal/sqlutil"
	"pingfin/internal/timeutil"
)

var (
	ErrNotFound   = errors.New("not found")
	ErrConflict   = errors.New("conflict")
	ErrValidation = errors.New("validation error")
)

const (
	ScaleMinor  = money.ScaleMinor
	ScaleMicros = money.ScaleMicros
	ScaleE6     = money.ScaleE6
	ScaleE8     = money.ScaleE8
)

var (
	TaxWrappers        = []string{"STANDARD", "IKE", "IKZE", "OKI"}
	AccountTypes       = []string{"BROKERAGE", "BOND", "CASH", "OTHER"}
	AssetClasses       = []string{"EQUITY", "ETF", "BOND_ETF", "REIT", "COMMODITY", "GOLD", "CRYPTO", "OTHER"}
	QuantityUnits      = []string{"UNIT", "GRAM", "TROY_OZ"}
	PreferredProviders = []string{"AUTO", "YFINANCE", "MANUAL"}
	TxTypes            = []string{"BUY", "SELL", "DIVIDEND", "DIVIDEND_REVERSAL", "FEE", "TAX", "DEPOSIT", "WITHDRAWAL", "FX_IN", "FX_OUT", "INTEREST", "ADJUSTMENT"}
)

var (
	micRe  = regexp.MustCompile(`^[A-Z0-9]{4}$`)
	isinRe = regexp.MustCompile(`^[A-Z0-9]{12}$`)
)

type PageParams = sqlutil.PageParams

func NormalizePage(p PageParams) PageParams {
	return sqlutil.NormalizePage(p)
}

func validationErr(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrValidation, fmt.Sprintf(format, args...))
}

func notFoundErr(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrNotFound, fmt.Sprintf(format, args...))
}

func conflictErr(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrConflict, fmt.Sprintf(format, args...))
}

func CleanRequiredText(value, fieldName string) (string, error) {
	cleaned := strings.TrimSpace(value)
	if cleaned == "" {
		return "", validationErr("%s is required.", fieldName)
	}
	return cleaned, nil
}

func CleanOptionalText(value string) *string {
	cleaned := strings.TrimSpace(value)
	if cleaned == "" {
		return nil
	}
	return &cleaned
}

func CleanCurrency(value string) (string, error) {
	cleaned, err := CleanRequiredText(strings.ToUpper(value), "currency")
	if err != nil {
		return "", err
	}
	if !money.IsValidCurrency(cleaned) {
		return "", validationErr("Currency must be a 3-letter ISO-4217 code (e.g. PLN, USD, EUR).")
	}
	return cleaned, nil
}

func ParseISODateString(value, fieldName string) (string, error) {
	cleaned, err := CleanRequiredText(value, fieldName)
	if err != nil {
		return "", err
	}
	if !timeutil.ValidISODate(cleaned) {
		return "", validationErr("%s must be a valid YYYY-MM-DD date.", fieldName)
	}
	return cleaned, nil
}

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

func ParseDecimalValue(value, fieldName string, maxDecimals int, allowNegative, allowZero bool, defaultIfBlank *decimal.Decimal) (decimal.Decimal, error) {
	raw := strings.ReplaceAll(strings.TrimSpace(value), " ", "")
	if raw == "" {
		if defaultIfBlank != nil {
			return *defaultIfBlank, nil
		}
		return decimal.Zero, validationErr("%s is required.", fieldName)
	}
	dec, err := money.ParseDecimalString(raw)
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

func DecimalToScaledIntExact(v decimal.Decimal, scale int64) (int64, error) {
	n, err := money.DecimalToScaledIntExact(v, scale)
	if err != nil {
		return 0, validationErr("%s", err.Error())
	}
	return n, nil
}

func FormatDecimalPlaces(v decimal.Decimal, minPlaces, maxPlaces int) string {
	return money.FormatDecimalPlaces(v, minPlaces, maxPlaces)
}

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

func optDateArg(s string) any {
	s = strings.TrimSpace(s)
	if !timeutil.ValidISODate(s) {
		return nil
	}
	return sqlutil.OptDateArg(s)
}

func paginatePage[Row any, Out any](
	pp PageParams,
	countFn func() (int64, error),
	listFn func(limit, offset int64) ([]Row, error),
	mapFn func(Row) Out,
) ([]Out, int64, int64, error) {
	pp = NormalizePage(pp)
	total, err := countFn()
	if err != nil {
		return nil, 0, 1, err
	}
	page := pp.ClampToTotal(total)
	rows, err := listFn(pp.PerPage, (page-1)*pp.PerPage)
	if err != nil {
		return nil, 0, page, err
	}
	out := make([]Out, len(rows))
	for i, r := range rows {
		out[i] = mapFn(r)
	}
	return out, total, page, nil
}
