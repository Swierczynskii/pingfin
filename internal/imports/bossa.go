package imports

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/csv"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/shopspring/decimal"

	"pingfin/internal/money"
)

// BossaExpectedHeader is the exact header expected in a BOSSA CSV export.
var BossaExpectedHeader = []string{"Data", "Rachunek", "Waluta", "Tytuł operacji", "Wartość"}

var (
	isoCurrencyRE        = regexp.MustCompile(`^[A-Z]{3}$`)
	bossaTaxWrapperRE    = regexp.MustCompile(`\b(IKZE|IKE|OKI)\b`)
	bossaDepositRE       = regexp.MustCompile(`^Przelew do DM BOŚ$`)
	bossaBuyRE           = regexp.MustCompile(`^Rozliczenie transakcji kupna: (?P<name>.+?) \((?P<isin>[A-Z0-9]{12})\) (?P<ticker>\S+) (?P<qty>\d+(?:\.\d+)?) x (?P<price>\d+(?:\.\d+)?) (?P<ccy>[A-Z]{3}) nr (?P<orderid>[A-Z0-9]+)$`)
	bossaSellRE          = regexp.MustCompile(`^Rozliczenie transakcji sprzedaży: (?P<name>.+?) \((?P<isin>[A-Z0-9]{12})\) (?P<ticker>\S+) (?P<qty>\d+(?:\.\d+)?) x (?P<price>\d+(?:\.\d+)?) (?P<ccy>[A-Z]{3}) nr (?P<orderid>[A-Z0-9]+)$`)
	bossaFXRE            = regexp.MustCompile(`^Wymiana waluty (?P<fromccy>[A-Z]{3})/(?P<toccy>[A-Z]{3}) (?P<rate>\d+(?:\.\d+)?)$`)
	bossaDividendGrossRE = regexp.MustCompile(`^Wypłata dywidendy (?P<symbol>\S+)$`)
	bossaDividendNetRE   = regexp.MustCompile(`^Wypłata dywidendy netto (?P<ticker>\S+) (?P<netpct>\d+(?:\.\d+)?)% (?P<ccy>[A-Z]{3})$`)
	bossaDividendRevRE   = regexp.MustCompile(`^Odwołanie przez emitenta wypłaconej dywidendy (?P<ticker>\S+) (?P<ccy>[A-Z]{3})$`)
)

var (
	bossaCent    = decimal.New(1, -2)
	bossaHundred = decimal.NewFromInt(100)
	bossaZero00  = decimal.New(0, -2)
)

// BossaParseError is raised when a BOSSA CSV payload is malformed.
type BossaParseError struct{ Msg string }

func (e *BossaParseError) Error() string { return e.Msg }

func bossaErrf(format string, args ...any) error {
	return &BossaParseError{Msg: fmt.Sprintf(format, args...)}
}

// Row status values.
const (
	BossaRowStatusNew       = "new"
	BossaRowStatusDuplicate = "duplicate"
	BossaRowStatusWarning   = "warning"
)

// BossaParsedRow is a single normalized operation row parsed from a BOSSA CSV export.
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

// BossaImportPreview is a dry-run preview summary against the existing database.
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

// BossaImportResult is returned after committing a BOSSA CSV import.
type BossaImportResult struct {
	Inserted                 int      `json:"inserted"`
	SkippedDuplicates        int      `json:"skipped_duplicates"`
	Warnings                 int      `json:"warnings"`
	CreatedAccounts          int      `json:"created_accounts"`
	CreatedInstruments       int      `json:"created_instruments"`
	CreatedAccountNames      []string `json:"created_account_names"`
	CreatedInstrumentTickers []string `json:"created_instrument_tickers"`
}

func strPtr(s string) *string                        { return &s }
func bossaDecPtr(d decimal.Decimal) *decimal.Decimal { return &d }

func bossaStrVal(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func DetectBossaTaxWrapper(accountRaw string) string {
	upper := strings.ToUpper(strings.TrimSpace(accountRaw))
	if m := bossaTaxWrapperRE.FindStringSubmatch(upper); m != nil {
		return m[1]
	}
	return "STANDARD"
}

func bossaCanonicalAccountName(accountRaw string) string {
	cleaned := strings.TrimSpace(accountRaw)
	if strings.HasPrefix(strings.ToUpper(cleaned), "BOSSA") {
		return cleaned
	}
	return "BOSSA " + cleaned
}

var bossaDateRe = regexp.MustCompile(`^\d{2}\.\d{2}\.\d{4}$`)

func bossaParseDate(raw string, rowNumber int) (string, error) {
	cleaned := strings.TrimSpace(raw)
	t, err := time.Parse("02.01.2006", cleaned)
	if err != nil || !bossaDateRe.MatchString(cleaned) {
		return "", bossaErrf("Row %d: invalid date '%s' (expected DD.MM.YYYY).", rowNumber, raw)
	}
	return t.Format("2006-01-02"), nil
}

func bossaParseAmount(raw string, rowNumber int) (decimal.Decimal, error) {
	cleaned := strings.ReplaceAll(strings.TrimSpace(raw), " ", "")
	if cleaned == "" || strings.Contains(cleaned, ".") {
		return decimal.Zero, bossaErrf("Row %d: invalid Wartość '%s' (expected comma-decimal number).", rowNumber, raw)
	}
	normalized := strings.ReplaceAll(cleaned, ",", ".")
	dec, err := decimal.NewFromString(normalized)
	if err != nil {
		return decimal.Zero, bossaErrf("Row %d: invalid Wartość '%s'.", rowNumber, raw)
	}
	scaled := dec.Mul(decimal.NewFromInt(money.ScaleMinor))
	if !scaled.Equal(scaled.Truncate(0)) {
		return decimal.Zero, bossaErrf("Row %d: Wartość '%s' has more than 2 decimal places.", rowNumber, raw)
	}
	return dec.Round(2), nil
}

func bossaParseDotDecimal(raw, fieldName string, maxDecimals int, rowNumber int) (decimal.Decimal, error) {
	dec, err := decimal.NewFromString(raw)
	if err != nil {
		return decimal.Zero, bossaErrf("Row %d: invalid %s '%s'.", rowNumber, fieldName, raw)
	}
	scale := decimal.NewFromInt(1)
	for range maxDecimals {
		scale = scale.Mul(decimal.NewFromInt(10))
	}
	scaled := dec.Mul(scale)
	if !scaled.Equal(scaled.Truncate(0)) {
		return decimal.Zero, bossaErrf("Row %d: %s '%s' exceeds %d decimal places.", rowNumber, fieldName, raw, maxDecimals)
	}
	return dec, nil
}

func bossaComputeImpliedCommission(isBuy bool, qty, price, amount decimal.Decimal) (decimal.Decimal, decimal.Decimal) {
	rawGross := qty.Mul(price)
	grossRounded := rawGross.Round(2)
	var rawDiff decimal.Decimal
	if isBuy {
		rawDiff = amount.Abs().Sub(rawGross)
	} else {
		rawDiff = rawGross.Sub(amount)
	}
	if rawDiff.Abs().LessThan(bossaCent) {
		return grossRounded, bossaZero00
	}
	var diffRounded decimal.Decimal
	if isBuy {
		diffRounded = amount.Abs().Sub(grossRounded)
	} else {
		diffRounded = grossRounded.Sub(amount)
	}
	fee := diffRounded
	if fee.LessThan(decimal.Zero) {
		fee = decimal.Zero
	}
	if fee.Equal(decimal.Zero) {
		return grossRounded, bossaZero00
	}
	return grossRounded, fee.Round(2)
}

func bossaComputeNonTradeHash(tradeDate, accountRaw, currency, operationTitle string, amount decimal.Decimal, occurrenceIndex int) string {
	payload := fmt.Sprintf("bossa:v1|%s|%s|%s|%s|%s|%d", tradeDate, accountRaw, currency, operationTitle, bossaFormatAmount2(amount), occurrenceIndex)
	sum := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(sum[:])
}

// bossaFormatAmount2 renders amount with exactly 2 decimal places (Python f"{amount:.2f}").
// Amounts reaching here are quantized to cents, but use half-up rounding like Python formatting.
func bossaFormatAmount2(d decimal.Decimal) string {
	return d.Round(2).StringFixed(2)
}

func bossaJoinWarnings(warnings []string) *string {
	if len(warnings) == 0 {
		return nil
	}
	s := strings.Join(warnings, " ")
	return &s
}

func bossaParseOperationRow(rowNumber int, tradeDate, accountRaw, taxWrapper, currency, title string, amount decimal.Decimal) (*BossaParsedRow, error) {
	base := func() *BossaParsedRow {
		return &BossaParsedRow{
			RowNumber: rowNumber, TradeDate: tradeDate, AccountRaw: accountRaw,
			TaxWrapper: taxWrapper, Currency: currency, OperationTitle: title,
			Amount: amount, Quantity: decimal.Zero, UnitPrice: decimal.Zero,
			GrossAmount: decimal.Zero, Fee: decimal.Zero, Tax: decimal.Zero,
			NetAmount: amount, Status: BossaRowStatusNew,
		}
	}
	// 1. Cash deposit
	if bossaDepositRE.MatchString(title) {
		row := base()
		row.TxType = strPtr("DEPOSIT")
		row.GrossAmount = amount
		if amount.LessThanOrEqual(decimal.Zero) {
			row.Warning = strPtr("Expected positive Wartość for cash deposit.")
			row.Status = BossaRowStatusWarning
		}
		return row, nil
	}
	// 2 & 3. Buy / Sell trade
	buyMatch := bossaBuyRE.FindStringSubmatch(title)
	var tradeMatch []string
	var isBuy bool
	var txType string
	if buyMatch != nil {
		isBuy = true
		tradeMatch = buyMatch
		txType = "BUY"
	} else if sellMatch := bossaSellRE.FindStringSubmatch(title); sellMatch != nil {
		tradeMatch = sellMatch
		txType = "SELL"
	}
	if tradeMatch != nil {
		qty, err := bossaParseDotDecimal(tradeMatch[bossaBuyRE.SubexpIndex("qty")], "quantity", 8, rowNumber)
		if err != nil {
			return nil, err
		}
		price, err := bossaParseDotDecimal(tradeMatch[bossaBuyRE.SubexpIndex("price")], "unit_price", 6, rowNumber)
		if err != nil {
			return nil, err
		}
		titleCcy := tradeMatch[bossaBuyRE.SubexpIndex("ccy")]
		orderID := tradeMatch[bossaBuyRE.SubexpIndex("orderid")]
		grossRounded, fee := bossaComputeImpliedCommission(isBuy, qty, price, amount)
		var warnings []string
		if titleCcy != currency {
			warnings = append(warnings, fmt.Sprintf("Currency mismatch between Waluta (%s) and title (%s).", currency, titleCcy))
		}
		if isBuy && amount.GreaterThanOrEqual(decimal.Zero) {
			warnings = append(warnings, "Expected negative Wartość for buy trade.")
		}
		if !isBuy && amount.LessThanOrEqual(decimal.Zero) {
			warnings = append(warnings, "Expected positive Wartość for sell trade.")
		}
		row := base()
		row.TxType = strPtr(txType)
		row.Quantity = qty
		row.UnitPrice = price
		row.GrossAmount = grossRounded
		row.Fee = fee
		row.InstrumentName = strPtr(strings.TrimSpace(tradeMatch[bossaBuyRE.SubexpIndex("name")]))
		row.ISIN = strPtr(tradeMatch[bossaBuyRE.SubexpIndex("isin")])
		row.Ticker = strPtr(tradeMatch[bossaBuyRE.SubexpIndex("ticker")])
		row.OrderID = strPtr(orderID)
		row.ExternalID = strPtr("bossa:order:" + orderID)
		if w := bossaJoinWarnings(warnings); w != nil {
			row.Warning = w
			row.Status = BossaRowStatusWarning
		}
		return row, nil
	}
	// 4. FX conversion leg
	if fxMatch := bossaFXRE.FindStringSubmatch(title); fxMatch != nil {
		fromCcy := fxMatch[bossaFXRE.SubexpIndex("fromccy")]
		toCcy := fxMatch[bossaFXRE.SubexpIndex("toccy")]
		rate, err := bossaParseDotDecimal(fxMatch[bossaFXRE.SubexpIndex("rate")], "fx_rate", 6, rowNumber)
		if err != nil {
			return nil, err
		}
		if rate.LessThanOrEqual(decimal.Zero) {
			return nil, bossaErrf("Row %d: FX rate must be positive.", rowNumber)
		}
		var fxTxType, warningText string
		if currency == fromCcy && amount.LessThan(decimal.Zero) {
			fxTxType = "FX_OUT"
		} else if currency == toCcy && amount.GreaterThan(decimal.Zero) {
			fxTxType = "FX_IN"
		} else if amount.LessThan(decimal.Zero) {
			fxTxType = "FX_OUT"
			warningText = fmt.Sprintf("FX outflow currency (%s) does not match %s.", currency, fromCcy)
		} else {
			fxTxType = "FX_IN"
			warningText = fmt.Sprintf("FX inflow currency (%s) does not match %s.", currency, toCcy)
		}
		row := base()
		row.TxType = strPtr(fxTxType)
		row.GrossAmount = amount
		row.FxRate = bossaDecPtr(rate)
		row.FxFromCurrency = strPtr(fromCcy)
		row.FxToCurrency = strPtr(toCcy)
		if warningText != "" {
			row.Warning = strPtr(warningText)
			row.Status = BossaRowStatusWarning
		}
		return row, nil
	}
	// 5a. Foreign net dividend (before gross)
	if m := bossaDividendNetRE.FindStringSubmatch(title); m != nil {
		ticker := m[bossaDividendNetRE.SubexpIndex("ticker")]
		titleCcy := m[bossaDividendNetRE.SubexpIndex("ccy")]
		netPct, err := bossaParseDotDecimal(m[bossaDividendNetRE.SubexpIndex("netpct")], "netpct", 4, rowNumber)
		if err != nil {
			return nil, err
		}
		var warnings []string
		if titleCcy != currency {
			warnings = append(warnings, fmt.Sprintf("Currency mismatch between Waluta (%s) and title (%s).", currency, titleCcy))
		}
		if amount.LessThanOrEqual(decimal.Zero) {
			warnings = append(warnings, "Expected positive Wartość for dividend.")
		}
		var gross, tax decimal.Decimal
		if netPct.GreaterThan(decimal.Zero) && netPct.LessThanOrEqual(bossaHundred) && amount.GreaterThan(decimal.Zero) {
			gross = amount.Div(netPct.Div(bossaHundred)).Round(2)
			if gross.LessThan(amount) {
				gross = amount
			}
			tax = gross.Sub(amount).Round(2)
		} else {
			gross = amount
			tax = bossaZero00
			if netPct.LessThanOrEqual(decimal.Zero) || netPct.GreaterThan(bossaHundred) {
				warnings = append(warnings, fmt.Sprintf("Unexpected net dividend percentage (%s%%).", bossaFormatDecimalPreserve(netPct)))
			}
		}
		row := base()
		row.TxType = strPtr("DIVIDEND")
		row.GrossAmount = gross
		row.Tax = tax
		row.Ticker = strPtr(ticker)
		row.DividendNetPct = bossaDecPtr(netPct)
		if w := bossaJoinWarnings(warnings); w != nil {
			row.Warning = w
			row.Status = BossaRowStatusWarning
		}
		return row, nil
	}
	// 5b. Domestic / gross dividend
	if m := bossaDividendGrossRE.FindStringSubmatch(title); m != nil {
		row := base()
		row.TxType = strPtr("DIVIDEND")
		row.GrossAmount = amount
		row.Ticker = strPtr(m[bossaDividendGrossRE.SubexpIndex("symbol")])
		if amount.LessThanOrEqual(decimal.Zero) {
			row.Warning = strPtr("Expected positive Wartość for dividend.")
			row.Status = BossaRowStatusWarning
		}
		return row, nil
	}
	// 6. Dividend reversal
	if m := bossaDividendRevRE.FindStringSubmatch(title); m != nil {
		ticker := m[bossaDividendRevRE.SubexpIndex("ticker")]
		titleCcy := m[bossaDividendRevRE.SubexpIndex("ccy")]
		var warnings []string
		if titleCcy != currency {
			warnings = append(warnings, fmt.Sprintf("Currency mismatch between Waluta (%s) and title (%s).", currency, titleCcy))
		}
		if amount.GreaterThanOrEqual(decimal.Zero) {
			warnings = append(warnings, "Expected negative Wartość for dividend reversal.")
		}
		row := base()
		row.TxType = strPtr("DIVIDEND_REVERSAL")
		row.GrossAmount = amount
		row.Ticker = strPtr(ticker)
		if w := bossaJoinWarnings(warnings); w != nil {
			row.Warning = w
			row.Status = BossaRowStatusWarning
		}
		return row, nil
	}
	// Unrecognized
	row := base()
	row.TxType = nil
	row.Status = BossaRowStatusWarning
	row.Warning = strPtr(fmt.Sprintf("Unrecognized BOSSA operation: %s", title))
	return row, nil
}

// bossaFormatDecimalPreserve renders d preserving its exponent (Python str(Decimal)).
func bossaFormatDecimalPreserve(d decimal.Decimal) string {
	exp := d.Exponent()
	if exp >= 0 {
		return d.String()
	}
	return d.StringFixed(-exp)
}

func bossaPairFxLegs(rows []*BossaParsedRow) {
	type fxKey struct{ date, account, title string }
	unpaired := map[fxKey][]*BossaParsedRow{}
	counter := map[fxKey]int{}
	for _, row := range rows {
		if row.TxType == nil {
			continue
		}
		key := fxKey{row.TradeDate, row.AccountRaw, row.OperationTitle}
		switch *row.TxType {
		case "FX_OUT":
			unpaired[key] = append(unpaired[key], row)
		case "FX_IN":
			candidates := unpaired[key]
			if len(candidates) > 0 {
				outRow := candidates[0]
				unpaired[key] = candidates[1:]
				counter[key]++
				pairID := fmt.Sprintf("fx:%s:%s:%s->%s:%d", row.TradeDate, row.AccountRaw, bossaStrVal(row.FxFromCurrency), bossaStrVal(row.FxToCurrency), counter[key])
				outRow.FxPairID = strPtr(pairID)
				row.FxPairID = strPtr(pairID)
			} else if row.Warning == nil {
				row.Warning = strPtr("Unpaired FX inflow leg (missing matching FX outflow).")
				row.Status = BossaRowStatusWarning
			}
		}
	}
	for _, candidates := range unpaired {
		for _, outRow := range candidates {
			if outRow.Warning == nil {
				outRow.Warning = strPtr("Unpaired FX outflow leg (missing matching FX inflow).")
				outRow.Status = BossaRowStatusWarning
			}
		}
	}
}

// ParseBossaCSV parses a BOSSA CSV byte payload into normalized rows.
func ParseBossaCSV(content []byte) ([]*BossaParsedRow, error) {
	if len(bytes.TrimSpace(content)) == 0 {
		return nil, bossaErrf("BOSSA CSV payload is empty.")
	}
	textBytes := bytes.TrimPrefix(content, []byte{0xEF, 0xBB, 0xBF})
	if !utf8.Valid(textBytes) {
		return nil, bossaErrf("BOSSA CSV must be valid UTF-8 text.")
	}
	text := string(textBytes)
	reader := csv.NewReader(strings.NewReader(text))
	reader.Comma = ';'
	reader.FieldsPerRecord = -1
	// Python csv reader tolerates quotes; Go default is similar enough.
	type rawRow struct {
		line int
		cols []string
	}
	var nonEmpty []rawRow
	for {
		cols, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, bossaErrf("%s", err.Error())
		}
		lineNo := 0
		// FieldPos requires at least one field; empty records are filtered below.
		if len(cols) > 0 {
			line, _ := reader.FieldPos(0)
			lineNo = line
		}
		isEmpty := true
		for _, c := range cols {
			if strings.TrimSpace(c) != "" {
				isEmpty = false
				break
			}
		}
		if isEmpty {
			continue
		}
		nonEmpty = append(nonEmpty, rawRow{line: lineNo, cols: cols})
	}
	if len(nonEmpty) == 0 {
		return nil, bossaErrf("BOSSA CSV payload contains no header row.")
	}
	headerLine := nonEmpty[0].line
	cleanedHeader := make([]string, len(nonEmpty[0].cols))
	for i, c := range nonEmpty[0].cols {
		cleanedHeader[i] = strings.TrimSpace(c)
	}
	if len(cleanedHeader) != len(BossaExpectedHeader) || !slices.Equal(cleanedHeader, BossaExpectedHeader) {
		return nil, bossaErrf("Line %d: unexpected BOSSA CSV header '%s' (expected '%s').", headerLine, strings.Join(cleanedHeader, ";"), strings.Join(BossaExpectedHeader, ";"))
	}
	var parsedRows []*BossaParsedRow
	nonTradeCounts := map[string]int{}
	for _, rr := range nonEmpty[1:] {
		lineNo := rr.line
		cols := rr.cols
		if len(cols) != len(BossaExpectedHeader) {
			return nil, bossaErrf("Line %d: expected %d semicolon-delimited columns, found %d.", lineNo, len(BossaExpectedHeader), len(cols))
		}
		rawDate, rawAccount, rawCurrency, rawTitle, rawAmount := cols[0], cols[1], cols[2], cols[3], cols[4]
		tradeDate, err := bossaParseDate(rawDate, lineNo)
		if err != nil {
			return nil, err
		}
		accountRaw := strings.TrimSpace(rawAccount)
		if accountRaw == "" {
			return nil, bossaErrf("Line %d: Rachunek cannot be blank.", lineNo)
		}
		currency := strings.ToUpper(strings.TrimSpace(rawCurrency))
		if !isoCurrencyRE.MatchString(currency) {
			return nil, bossaErrf("Line %d: invalid currency '%s'.", lineNo, rawCurrency)
		}
		title := strings.TrimSpace(rawTitle)
		if title == "" {
			return nil, bossaErrf("Line %d: Tytuł operacji cannot be blank.", lineNo)
		}
		amount, err := bossaParseAmount(rawAmount, lineNo)
		if err != nil {
			return nil, err
		}
		taxWrapper := DetectBossaTaxWrapper(accountRaw)
		parsed, err := bossaParseOperationRow(lineNo, tradeDate, accountRaw, taxWrapper, currency, title, amount)
		if err != nil {
			return nil, err
		}
		if parsed.ExternalID == nil {
			sigKey := strings.Join([]string{tradeDate, accountRaw, currency, title, bossaFormatAmount2(amount)}, "\x00")
			occ := nonTradeCounts[sigKey]
			nonTradeCounts[sigKey] = occ + 1
			parsed.OccurrenceIndex = occ
			h := bossaComputeNonTradeHash(tradeDate, accountRaw, currency, title, amount, occ)
			parsed.ImportHash = &h
		}
		parsedRows = append(parsedRows, parsed)
	}
	bossaPairFxLegs(parsedRows)
	return parsedRows, nil
}

// ---------------------------------------------------------------------------
// Account & Instrument Resolution
// ---------------------------------------------------------------------------

// sqlExecutor abstracts *sql.DB and *sql.Tx across BOSSA and XTB importers.
type sqlExecutor interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func loadTxDedupSets(ctx context.Context, exec sqlExecutor, accountID int64) (map[string]bool, map[string]bool, error) {
	rows, err := exec.QueryContext(ctx, `
		SELECT external_id, import_hash
		FROM transactions
		WHERE account_id = ?`, accountID)
	if err != nil {
		return nil, nil, fmt.Errorf("load dedup sets: %w", err)
	}
	defer func() { _ = rows.Close() }()
	extIDs := map[string]bool{}
	hashes := map[string]bool{}
	for rows.Next() {
		var extID, hash sql.NullString
		if err := rows.Scan(&extID, &hash); err != nil {
			return nil, nil, fmt.Errorf("load dedup sets: %w", err)
		}
		if extID.Valid {
			extIDs[extID.String] = true
		}
		if hash.Valid {
			hashes[hash.String] = true
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("load dedup sets: %w", err)
	}
	return extIDs, hashes, nil
}

func bossaFindExistingAccountID(ctx context.Context, q sqlExecutor, accountRaw string) (*int64, error) {
	canonical := bossaCanonicalAccountName(accountRaw)
	marker := "(" + strings.TrimSpace(accountRaw) + ")"
	var id int64
	err := q.QueryRowContext(ctx, `
		SELECT id FROM accounts
		WHERE lower(name) = lower(?)
		   OR lower(name) = lower(?)
		   OR notes LIKE ?
		ORDER BY id ASC
		LIMIT 1`, strings.TrimSpace(accountRaw), canonical, "%"+marker+"%").Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &id, nil
}

func bossaGetOrCreateAccount(ctx context.Context, q sqlExecutor, accountRaw, taxWrapper string) (int64, *string, error) {
	existing, err := bossaFindExistingAccountID(ctx, q, accountRaw)
	if err != nil {
		return 0, nil, err
	}
	if existing != nil {
		return *existing, nil, nil
	}
	canonical := bossaCanonicalAccountName(accountRaw)
	res, err := q.ExecContext(ctx, `
		INSERT INTO accounts (name, broker, account_type, tax_wrapper, currency, notes)
		VALUES (?, 'DM BOŚ', 'BROKERAGE', ?, 'PLN', ?)`,
		canonical, taxWrapper, fmt.Sprintf("Auto-created from BOSSA import (%s)", strings.TrimSpace(accountRaw)))
	if err != nil {
		return 0, nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, nil, err
	}
	return id, &canonical, nil
}

func bossaInferAssetClass(name *string) string {
	if name == nil || *name == "" {
		return "EQUITY"
	}
	upper := strings.ToUpper(*name)
	if strings.Contains(upper, "ETF") || strings.Contains(upper, "UCITS") {
		return "ETF"
	}
	if strings.Contains(upper, "REIT") {
		return "REIT"
	}
	return "EQUITY"
}

func bossaInferExchangeMic(isin *string, currency string, externalID *string) string {
	ccy := strings.ToUpper(currency)
	if isin != nil && *isin != "" {
		prefix := ""
		if len(*isin) >= 2 {
			prefix = strings.ToUpper((*isin)[:2])
		}
		switch prefix {
		case "PL":
			return "XWAR"
		case "DE":
			return "XETR"
		case "GB":
			return "XLON"
		case "US":
			return "XNAS"
		case "IE", "LU":
			if ccy == "EUR" {
				return "XETR"
			}
			return "XLON"
		}
	}
	if externalID != nil && strings.HasPrefix(strings.ToUpper(strings.TrimSpace(*externalID)), "Z") && ccy == "PLN" {
		return "XLON"
	}
	switch ccy {
	case "PLN":
		return "XWAR"
	case "EUR":
		return "XETR"
	case "GBP":
		return "XLON"
	case "USD":
		return "XNAS"
	}
	return "XXXX"
}

func bossaFindExistingInstrumentID(ctx context.Context, q sqlExecutor, isin, ticker, name *string, currency string) (*int64, error) {
	if isin != nil && *isin != "" {
		var id int64
		err := q.QueryRowContext(ctx, "SELECT id FROM instruments WHERE upper(isin) = upper(?) ORDER BY id ASC LIMIT 1", *isin).Scan(&id)
		if err == nil {
			return &id, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	}
	for _, sym := range []*string{ticker, name} {
		if sym == nil || *sym == "" {
			continue
		}
		var id int64
		err := q.QueryRowContext(ctx, `
			SELECT id FROM instruments
			WHERE upper(ticker) = upper(?) OR upper(name) = upper(?)
			ORDER BY CASE WHEN upper(currency) = upper(?) THEN 0 ELSE 1 END, id ASC
			LIMIT 1`, *sym, *sym, currency).Scan(&id)
		if err == nil {
			return &id, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	}
	return nil, nil
}

type bossaSymbolHint struct{ isin, ticker, name string }

func bossaBuildSymbolHints(rows []*BossaParsedRow) map[string]bossaSymbolHint {
	hints := map[string]bossaSymbolHint{}
	for _, row := range rows {
		if row.Ticker != nil && *row.Ticker != "" && row.ISIN != nil && *row.ISIN != "" {
			instName := bossaStrVal(row.InstrumentName)
			if instName == "" {
				instName = *row.Ticker
			}
			entry := bossaSymbolHint{isin: *row.ISIN, ticker: *row.Ticker, name: instName}
			if _, ok := hints[strings.ToUpper(*row.Ticker)]; !ok {
				hints[strings.ToUpper(*row.Ticker)] = entry
			}
			if _, ok := hints[strings.ToUpper(instName)]; !ok {
				hints[strings.ToUpper(instName)] = entry
			}
		}
	}
	return hints
}

func bossaIsInstrumentTx(txType *string) bool {
	if txType == nil {
		return false
	}
	switch *txType {
	case "BUY", "SELL", "DIVIDEND", "DIVIDEND_REVERSAL":
		return true
	}
	return false
}

func bossaGetOrCreateInstrument(ctx context.Context, q sqlExecutor, row *BossaParsedRow, hints map[string]bossaSymbolHint) (*int64, *string, error) {
	if !bossaIsInstrumentTx(row.TxType) {
		return nil, nil, nil
	}
	isin := row.ISIN
	ticker := row.Ticker
	name := row.InstrumentName
	if isin == nil && ticker != nil {
		if hint, ok := hints[strings.ToUpper(*ticker)]; ok {
			isin = &hint.isin
			ticker = &hint.ticker
			name = &hint.name
		}
	}
	existing, err := bossaFindExistingInstrumentID(ctx, q, isin, ticker, name, row.Currency)
	if err != nil {
		return nil, nil, err
	}
	if existing != nil {
		return existing, nil, nil
	}
	resolvedTicker := strings.TrimSpace(bossaFirstNonEmpty(bossaStrVal(ticker), bossaStrVal(name), "UNKNOWN"))
	resolvedName := strings.TrimSpace(bossaStrVal(name))
	if resolvedName == "" {
		resolvedName = resolvedTicker
	}
	exchangeMic := bossaInferExchangeMic(isin, row.Currency, row.ExternalID)
	assetClass := bossaInferAssetClass(&resolvedName)

	var conflictID int64
	err = q.QueryRowContext(ctx, "SELECT id FROM instruments WHERE exchange_mic = ? AND upper(ticker) = upper(?)", exchangeMic, resolvedTicker).Scan(&conflictID)
	if err == nil {
		return &conflictID, nil, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, nil, err
	}
	var isinArg any
	if isin != nil {
		isinArg = *isin
	}
	res, err := q.ExecContext(ctx, `
		INSERT INTO instruments (isin, exchange_mic, ticker, name, asset_class, currency)
		VALUES (?, ?, ?, ?, ?, ?)`, isinArg, exchangeMic, resolvedTicker, resolvedName, assetClass, row.Currency)
	if err != nil {
		return nil, nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, nil, err
	}
	return &id, &resolvedTicker, nil
}

func bossaFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// ---------------------------------------------------------------------------
// Preview & Commit
// ---------------------------------------------------------------------------

// PreviewBossaImport parses a BOSSA CSV and flags duplicate rows without writing.
func PreviewBossaImport(ctx context.Context, db *sql.DB, content []byte) (*BossaImportPreview, error) {
	rows, err := ParseBossaCSV(content)
	if err != nil {
		return nil, err
	}
	hints := bossaBuildSymbolHints(rows)
	accountIDs := map[string]*int64{}
	dedupByAccount := map[int64][2]map[string]bool{}
	var accountsToCreate []string
	seenNewAccounts := map[string]bool{}
	var instrumentsToCreate []string
	seenNewInstrumentKeys := map[string]bool{}
	seenInFileExt := map[string]bool{}
	seenInFileHash := map[string]bool{}
	var warningMessages []string
	newCount, dupCount, warningCount := 0, 0, 0

	for _, row := range rows {
		if _, ok := accountIDs[row.AccountRaw]; !ok {
			accID, err := bossaFindExistingAccountID(ctx, db, row.AccountRaw)
			if err != nil {
				return nil, err
			}
			accountIDs[row.AccountRaw] = accID
			if accID != nil {
				extSet, hashSet, err := loadTxDedupSets(ctx, db, *accID)
				if err != nil {
					return nil, err
				}
				dedupByAccount[*accID] = [2]map[string]bool{extSet, hashSet}
			} else if !seenNewAccounts[row.AccountRaw] {
				seenNewAccounts[row.AccountRaw] = true
				accountsToCreate = append(accountsToCreate, fmt.Sprintf("%s (%s)", bossaCanonicalAccountName(row.AccountRaw), row.TaxWrapper))
			}
		}
		accID := accountIDs[row.AccountRaw]
		isDup := false
		if row.ExternalID != nil {
			fileKey := row.AccountRaw + "\x00" + *row.ExternalID
			if seenInFileExt[fileKey] || (accID != nil && dedupByAccount[*accID][0][*row.ExternalID]) {
				isDup = true
			}
			seenInFileExt[fileKey] = true
		} else if row.ImportHash != nil {
			fileKey := row.AccountRaw + "\x00" + *row.ImportHash
			if seenInFileHash[fileKey] || (accID != nil && dedupByAccount[*accID][1][*row.ImportHash]) {
				isDup = true
			}
			seenInFileHash[fileKey] = true
		}
		row.IsDuplicate = isDup

		if row.TxType == nil {
			row.Status = BossaRowStatusWarning
			warningCount++
			if row.Warning != nil {
				warningMessages = append(warningMessages, fmt.Sprintf("Line %d: %s", row.RowNumber, *row.Warning))
			}
			continue
		}
		if isDup {
			row.Status = BossaRowStatusDuplicate
			dupCount++
		} else {
			if row.Warning != nil {
				warningMessages = append(warningMessages, fmt.Sprintf("Line %d: %s", row.RowNumber, *row.Warning))
				warningCount++
			}
			row.Status = BossaRowStatusNew
			newCount++
			if bossaIsInstrumentTx(row.TxType) {
				isin := row.ISIN
				ticker := row.Ticker
				name := row.InstrumentName
				if isin == nil && ticker != nil {
					if hint, ok := hints[strings.ToUpper(*ticker)]; ok {
						isin = &hint.isin
						ticker = &hint.ticker
						name = &hint.name
					}
				}
				instKey := strings.ToUpper(bossaFirstNonEmpty(bossaStrVal(isin), bossaStrVal(ticker), bossaStrVal(name)))
				if instKey != "" && !seenNewInstrumentKeys[instKey] {
					existing, err := bossaFindExistingInstrumentID(ctx, db, isin, ticker, name, row.Currency)
					if err != nil {
						return nil, err
					}
					seenNewInstrumentKeys[instKey] = true
					if existing == nil {
						label := bossaFirstNonEmpty(bossaStrVal(ticker), bossaStrVal(name))
						if isin != nil && *isin != "" {
							label += " (" + *isin + ")"
						}
						instrumentsToCreate = append(instrumentsToCreate, label)
					}
				}
			}
		}
	}
	if warningMessages == nil {
		warningMessages = []string{}
	}
	if accountsToCreate == nil {
		accountsToCreate = []string{}
	}
	if instrumentsToCreate == nil {
		instrumentsToCreate = []string{}
	}
	return &BossaImportPreview{
		Rows: rows, Total: len(rows), New: newCount, Duplicates: dupCount, Warnings: warningCount,
		WarningMessages: warningMessages, AccountsToCreate: accountsToCreate, InstrumentsToCreate: instrumentsToCreate,
	}, nil
}

func bossaFormatRowNotes(row *BossaParsedRow) string {
	if row.FxPairID != nil {
		return fmt.Sprintf("%s [%s]", row.OperationTitle, *row.FxPairID)
	}
	return row.OperationTitle
}

func nullString(p *string) sql.NullString {
	if p == nil {
		return sql.NullString{}
	}
	return sql.NullString{String: *p, Valid: true}
}

func bossaNullDecimal(p *decimal.Decimal, scale int64) sql.NullInt64 {
	if p == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: money.DecimalToScaledInt(*p, scale), Valid: true}
}

// CommitBossaImport imports non-duplicate rows atomically, creating missing accounts & instruments.
func CommitBossaImport(ctx context.Context, db *sql.DB, content []byte) (*BossaImportResult, error) {
	preview, err := PreviewBossaImport(ctx, db, content)
	if err != nil {
		return nil, err
	}
	hints := bossaBuildSymbolHints(preview.Rows)
	inserted := 0
	skippedDuplicates := 0
	var createdAccountNames []string
	var createdInstrumentTickers []string
	accountCache := map[string]int64{}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	for _, row := range preview.Rows {
		if row.TxType == nil {
			continue
		}
		if row.IsDuplicate {
			skippedDuplicates++
			continue
		}
		var accountID int64
		if cached, ok := accountCache[row.AccountRaw]; ok {
			accountID = cached
		} else {
			id, createdName, err := bossaGetOrCreateAccount(ctx, tx, row.AccountRaw, row.TaxWrapper)
			if err != nil {
				return nil, err
			}
			accountID = id
			accountCache[row.AccountRaw] = id
			if createdName != nil {
				createdAccountNames = append(createdAccountNames, *createdName)
			}
		}
		instrumentID, createdTicker, err := bossaGetOrCreateInstrument(ctx, tx, row, hints)
		if err != nil {
			return nil, err
		}
		if createdTicker != nil {
			createdInstrumentTickers = append(createdInstrumentTickers, *createdTicker)
		}
		var instrumentArg any
		if instrumentID != nil {
			instrumentArg = *instrumentID
		}
		_, err = tx.ExecContext(ctx, `
			INSERT INTO transactions (
				account_id, instrument_id, tx_type, trade_date, settlement_date,
				quantity_e8, unit_price_micros, gross_amount_minor, fee_minor, tax_minor,
				net_amount_minor, currency, fx_rate_e6, source, external_id, import_hash,
				notes
			)
			VALUES (?, ?, ?, ?, NULL, ?, ?, ?, ?, ?, ?, ?, ?, 'BOSSA', ?, ?, ?)`,
			accountID,
			instrumentArg,
			*row.TxType,
			row.TradeDate,
			money.DecimalToScaledInt(row.Quantity, money.ScaleE8),
			money.DecimalToScaledInt(row.UnitPrice, money.ScaleMicros),
			money.DecimalToScaledInt(row.GrossAmount, money.ScaleMinor),
			money.DecimalToScaledInt(row.Fee, money.ScaleMinor),
			money.DecimalToScaledInt(row.Tax, money.ScaleMinor),
			money.DecimalToScaledInt(row.NetAmount, money.ScaleMinor),
			row.Currency,
			bossaNullDecimal(row.FxRate, money.ScaleE6),
			nullString(row.ExternalID),
			nullString(row.ImportHash),
			bossaFormatRowNotes(row),
		)
		if err != nil {
			return nil, err
		}
		inserted++
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	if createdAccountNames == nil {
		createdAccountNames = []string{}
	}
	if createdInstrumentTickers == nil {
		createdInstrumentTickers = []string{}
	}
	return &BossaImportResult{
		Inserted: inserted, SkippedDuplicates: skippedDuplicates, Warnings: preview.Warnings,
		CreatedAccounts: len(createdAccountNames), CreatedInstruments: len(createdInstrumentTickers),
		CreatedAccountNames: createdAccountNames, CreatedInstrumentTickers: createdInstrumentTickers,
	}, nil
}
