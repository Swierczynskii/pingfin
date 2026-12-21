// XTB `.xlsx` workbook parser, previewer, and idempotent SQLite importer.
//
// This is a Go port of the Python prototype's imports/xtb.py. The
// classification rules, comment regexes, import_hash payload, and warning
// messages are verbatim ports so that rows imported by the Python prototype
// deduplicate (external_id / import_hash) against rows parsed here.
package imports

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"pingfin/internal/money"
)

// Upload / decompression limits (zip-bomb hardening for .xlsx uploads).
const (
	// MaxXTBUploadBytes caps the compressed workbook size accepted by the parser.
	MaxXTBUploadBytes int64 = 10 << 20 // 10 MiB
	// MaxXTBUncompressedBytes caps the total uncompressed size of workbook parts.
	MaxXTBUncompressedBytes int64 = 100 << 20 // 100 MiB
	// MaxXTBXMLDecompressedBytes caps worksheet/shared-string XML decompression.
	MaxXTBXMLDecompressedBytes int64 = 64 << 20 // 64 MiB
)

// XTBParseError is raised when an uploaded XTB workbook is malformed or
// missing required structure (mirrors Python XtbParseError).
type XTBParseError struct {
	Message string
}

func (e *XTBParseError) Error() string { return e.Message }

func xtbParseErr(format string, args ...any) error {
	return &XTBParseError{Message: fmt.Sprintf(format, args...)}
}

var (
	xtbBuyCommentRe      = regexp.MustCompile(`^OPEN BUY (?:(?P<ticker>[A-Z0-9._-]+) )?(?P<qty>\d+(?:\.\d+)?)(?:/(?P<total_qty>\d+(?:\.\d+)?))? @ (?P<price>\d+(?:\.\d+)?)$`)
	xtbSellCommentRe     = regexp.MustCompile(`^CLOSE BUY (?:(?P<ticker>[A-Z0-9._-]+) )?(?P<qty>\d+(?:\.\d+)?)(?:/(?P<total_qty>\d+(?:\.\d+)?))? @ (?P<price>\d+(?:\.\d+)?)$`)
	xtbDividendCommentRe = regexp.MustCompile(`^(?P<ticker>[A-Z0-9._-]+) (?P<ccy>[A-Z]{3}) (?P<per_share>\d+(?:\.\d+)?)/ SHR$`)
	xtbWHTCommentRe      = regexp.MustCompile(`^(?P<ticker>[A-Z0-9._-]+) (?P<ccy>[A-Z]{3}) WHT (?P<wht_pct>\d+(?:\.\d+)?)%$`)
	xtbFilenameMetaRe    = regexp.MustCompile(`^(?P<ccy>[A-Z]{3})_(?P<account>[A-Za-z0-9-]+)(?:_|$)`)
	xtbNumericIDHintsRe  = regexp.MustCompile(`^[+-]?(\d+\.\d*|\.\d+|\d+)([eE][+-]?\d+)?$`)
)

// xtbSuffixInfo maps an XTB ticker suffix to (ISO 10383 MIC, yfinance suffix,
// default instrument currency). Verbatim port of _XTB_SUFFIX_MAP.
type xtbSuffixInfo struct {
	mic        string
	yfSuffix   string
	defaultCcy string
}

var xtbSuffixMap = map[string]xtbSuffixInfo{
	"US": {mic: "XNAS", yfSuffix: "", defaultCcy: "USD"},
	"PL": {mic: "XWAR", yfSuffix: ".WA", defaultCcy: "PLN"},
	"DE": {mic: "XETR", yfSuffix: ".DE", defaultCcy: "EUR"},
	"UK": {mic: "XLON", yfSuffix: ".L", defaultCcy: "GBP"},
	"FR": {mic: "XPAR", yfSuffix: ".PA", defaultCcy: "EUR"},
	"NL": {mic: "XAMS", yfSuffix: ".AS", defaultCcy: "EUR"},
	"CH": {mic: "XSWX", yfSuffix: ".SW", defaultCcy: "CHF"},
	"IT": {mic: "XMIL", yfSuffix: ".MI", defaultCcy: "EUR"},
	"ES": {mic: "XMAD", yfSuffix: ".MC", defaultCcy: "EUR"},
	"CZ": {mic: "XPRA", yfSuffix: ".PR", defaultCcy: "CZK"},
	"SE": {mic: "XSTO", yfSuffix: ".ST", defaultCcy: "SEK"},
	"NO": {mic: "XOSL", yfSuffix: ".OL", defaultCcy: "NOK"},
	"DK": {mic: "XCSE", yfSuffix: ".CO", defaultCcy: "DKK"},
	"PT": {mic: "XLIS", yfSuffix: ".LS", defaultCcy: "EUR"},
	"BE": {mic: "XBRU", yfSuffix: ".BR", defaultCcy: "EUR"},
	"FI": {mic: "XHEL", yfSuffix: ".HE", defaultCcy: "EUR"},
}

var xtbDirectCashTypes = map[string]string{
	"deposit":                    "DEPOSIT",
	"ike deposit":                "DEPOSIT",
	"ikze deposit":               "DEPOSIT",
	"blik deposit":               "DEPOSIT",
	"card deposit":               "DEPOSIT",
	"wpłata":                     "DEPOSIT",
	"wpłata ike":                 "DEPOSIT",
	"wpłata ikze":                "DEPOSIT",
	"withdrawal":                 "WITHDRAWAL",
	"ike withdrawal":             "WITHDRAWAL",
	"ikze withdrawal":            "WITHDRAWAL",
	"wypłata":                    "WITHDRAWAL",
	"wypłata ike":                "WITHDRAWAL",
	"wypłata ikze":               "WITHDRAWAL",
	"free funds interest":        "INTEREST",
	"free-funds interest":        "INTEREST",
	"interest":                   "INTEREST",
	"odsetki od wolnych środków": "INTEREST",
	"odsetki":                    "INTEREST",
}

var xtbTradeTypes = map[string]string{
	"stock purchase": "BUY",
	"stock sell":     "SELL",
}

var xtbDividendTypes = map[string]bool{
	"dividend":            true,
	"divident":            true,
	"dividend equivalent": true,
	"dywidenda":           true,
}

var xtbTaxTypes = map[string]bool{
	"withholding tax":         true,
	"free funds interest tax": true,
	"free-funds interest tax": true,
	"tax":                     true,
	"interest tax":            true,
	"dividend tax":            true,
	"podatek u źródła":        true,
	"podatek od odsetek od wolnych środków": true,
	"podatek": true,
}

var xtbFeeTypes = map[string]bool{
	"sec fee":                   true,
	"commission":                true,
	"custody fee":               true,
	"fee":                       true,
	"swap":                      true,
	"rollover":                  true,
	"stamp duty":                true,
	"financial transaction tax": true,
	"ftt":                       true,
	"prowizja":                  true,
	"opłata":                    true,
}

var xtbCorrectionTypes = map[string]bool{
	"correction": true,
	"korekta":    true,
}

var xtbTransferTypes = map[string]bool{
	"transfer":                  true,
	"subaccount transfer":       true,
	"internal transfer":         true,
	"account transfer":          true,
	"investment plan transfer":  true,
	"ike transfer":              true,
	"ikze transfer":             true,
	"przelew":                   true,
	"przelew wewnętrzny":        true,
	"przelew między rachunkami": true,
}

var xtbAdjustmentTypes = map[string]bool{
	"close trade":        true,
	"profit":             true,
	"cashback":           true,
	"bonus":              true,
	"credit":             true,
	"credit in":          true,
	"credit out":         true,
	"promo":              true,
	"promotion":          true,
	"refund":             true,
	"rebate":             true,
	"fractional shares":  true,
	"zamknięcie pozycji": true,
}

var xtbFXTypes = map[string]bool{
	"currency conversion": true,
	"fx":                  true,
	"fx conversion":       true,
	"currency exchange":   true,
	"przewalutowanie":     true,
}

// XTBParsedRow is the normalized representation of a single
// `Cash Operations` row (mirrors Python XtbParsedRow). Decimal fields are
// quantized exactly as the Python parser quantizes them; their JSON
// rendering reproduces Python's Decimal string form (see MarshalJSON).
type XTBParsedRow struct {
	RowNumber          int             `json:"row_number"`
	OpID               string          `json:"op_id"`
	RawType            string          `json:"raw_type"`
	TxType             *string         `json:"tx_type"`
	TradeDate          string          `json:"trade_date"`
	TimestampUTC       string          `json:"timestamp_utc"`
	InstrumentName     string          `json:"instrument_name"`
	RawTicker          string          `json:"raw_ticker"`
	Ticker             string          `json:"ticker"`
	ExchangeMIC        string          `json:"exchange_mic"`
	YfinanceSymbol     *string         `json:"yfinance_symbol"`
	InstrumentCurrency *string         `json:"instrument_currency"`
	Category           string          `json:"category"`
	Quantity           decimal.Decimal `json:"quantity"`
	Price              decimal.Decimal `json:"price"`
	GrossAmount        decimal.Decimal `json:"gross_amount"`
	Fee                decimal.Decimal `json:"fee"`
	Tax                decimal.Decimal `json:"tax"`
	NetAmount          decimal.Decimal `json:"net_amount"`
	Currency           string          `json:"currency"`
	Comment            string          `json:"comment"`
	PositionID         string          `json:"position_id"`
	ExternalID         string          `json:"external_id"`
	ImportHash         string          `json:"import_hash"`
	Notes              string          `json:"notes"`
	IsDuplicate        bool            `json:"is_duplicate"`
	IsSkipped          bool            `json:"is_skipped"`
	Warning            *string         `json:"warning"`
}

// XTBParsedWorkbook is the parsed contents of an XTB `.xlsx` export workbook.
type XTBParsedWorkbook struct {
	AccountNumber     string          `json:"account_number"`
	Currency          string          `json:"currency"`
	TaxWrapper        string          `json:"tax_wrapper"`
	Filename          string          `json:"filename"`
	DateFrom          string          `json:"date_from,omitempty"`
	DateTo            string          `json:"date_to,omitempty"`
	Rows              []*XTBParsedRow `json:"rows"`
	Warnings          []string        `json:"warnings"`
	SkippedFooterRows int             `json:"skipped_footer_rows"`
}

// XTBImportPreview is the dry-run import preview with duplicate and warning
// indicators (mirrors Python XtbImportPreview).
type XTBImportPreview struct {
	AccountNumber     string          `json:"account_number"`
	AccountID         *int64          `json:"account_id"`
	AccountName       string          `json:"account_name"`
	WillCreateAccount bool            `json:"will_create_account"`
	Currency          string          `json:"currency"`
	TaxWrapper        string          `json:"tax_wrapper"`
	Filename          string          `json:"filename"`
	DateFrom          string          `json:"date_from,omitempty"`
	DateTo            string          `json:"date_to,omitempty"`
	Rows              []*XTBParsedRow `json:"rows"`
	TotalCount        int             `json:"total_count"`
	NewCount          int             `json:"new_count"`
	DuplicateCount    int             `json:"duplicate_count"`
	SkippedCount      int             `json:"skipped_count"`
	Warnings          []string        `json:"warnings"`
}

// XTBImportResult summarizes a committed XTB import (mirrors Python
// XtbImportResult).
type XTBImportResult struct {
	AccountID          *int64   `json:"account_id"`
	AccountName        string   `json:"account_name"`
	AccountNumber      string   `json:"account_number"`
	Currency           string   `json:"currency"`
	Inserted           int      `json:"inserted"`
	SkippedDuplicates  int      `json:"skipped_duplicates"`
	SkippedWarnings    int      `json:"skipped_warnings"`
	CreatedAccounts    int      `json:"created_accounts"`
	CreatedInstruments int      `json:"created_instruments"`
	Warnings           []string `json:"warnings"`
}

// xtbSheet holds formatted and raw views of one worksheet. Formatted values
// mirror what openpyxl returns for text/date cells; raw values preserve the
// exact stored numeric text for Amount/ID cells and Excel serials for dates.
type xtbSheet struct {
	formatted [][]string
	raw       [][]string
}

func (s *xtbSheet) maxRow() int {
	n := len(s.formatted)
	if len(s.raw) > n {
		n = len(s.raw)
	}
	return n
}

func xtbCell(rows [][]string, row, col int) string {
	if row < 1 || col < 1 || row > len(rows) {
		return ""
	}
	r := rows[row-1]
	if col > len(r) {
		return ""
	}
	return r[col-1]
}

func (s *xtbSheet) formattedCell(row, col int) string {
	return strings.TrimSpace(xtbCell(s.formatted, row, col))
}

func (s *xtbSheet) rawCell(row, col int) string {
	return strings.TrimSpace(xtbCell(s.raw, row, col))
}

// xtbNormalizeID normalizes numeric/string IDs (e.g. `800000003.0` ->
// `"800000003"`), mirroring Python _normalize_id/_cell_str. Plain integer
// strings (which may be text cells with significant leading zeros) are kept
// verbatim; only float-looking forms are canonicalized.
func xtbNormalizeID(value string) string {
	v := strings.TrimSpace(value)
	if v == "" {
		return ""
	}
	if strings.ContainsAny(v, ".eE") && xtbNumericIDHintsRe.MatchString(v) {
		if d, err := decimal.NewFromString(v); err == nil && d.IsInteger() {
			return d.Round(0).String()
		}
	}
	return v
}

// xtbParseDecimalCell parses and quantizes a numeric cell, mirroring Python
// _parse_decimal_cell (comma decimals, space stripping, ROUND_HALF_UP).
func xtbParseDecimalCell(value string, scalePlaces int, fieldName string) (decimal.Decimal, error) {
	cleaned := strings.ReplaceAll(strings.TrimSpace(value), " ", "")
	if cleaned == "" {
		return decimal.Zero, xtbParseErr("Blank numeric value for %s.", fieldName)
	}
	if strings.Contains(cleaned, ",") && !strings.Contains(cleaned, ".") && strings.Count(cleaned, ",") == 1 {
		cleaned = strings.Replace(cleaned, ",", ".", 1)
	}
	dec, err := decimal.NewFromString(cleaned)
	if err != nil {
		return decimal.Zero, xtbParseErr("Invalid numeric value '%s' for %s.", value, fieldName)
	}
	return dec.Round(int32(scalePlaces)), nil
}

var xtbISOLayouts = []string{
	time.RFC3339Nano,
	"2006-01-02T15:04:05.999999999",
	"2006-01-02T15:04:05",
	"2006-01-02 15:04:05.999999999",
	"2006-01-02 15:04:05",
	"2006-01-02 15:04",
	"2006-01-02",
	"2006/01/02 15:04:05",
	"2006/01/02",
}

// xtbUSLayouts cover date cells whose number format renders in a
// US short-date pattern (e.g. "2/10/25 10:00", as stored text cells).
// The raw Excel serial is tried first, so these are only a last resort.
var xtbUSLayouts = []string{
	"01/02/2006 15:04:05",
	"01/02/2006 15:04",
	"1/2/2006 15:04:05",
	"1/2/2006 15:04",
	"01/02/06 15:04:05",
	"01/02/06 15:04",
	"1/2/06 15:04:05",
	"1/2/06 15:04",
}

func xtbFormatTimestamp(t time.Time) (string, string) {
	t = t.UTC()
	return t.Format("2006-01-02"), t.Format("2006-01-02T15:04:05Z")
}

func xtbParseTimeValue(formatted, raw string) (string, string, bool) {
	for _, cand := range []string{formatted, raw} {
		cand = strings.TrimSpace(cand)
		if cand == "" {
			continue
		}
		for _, layout := range xtbISOLayouts {
			if t, err := time.Parse(layout, cand); err == nil {
				date, ts := xtbFormatTimestamp(t)
				return date, ts, true
			}
		}
	}
	for _, cand := range []string{raw, formatted} {
		cand = strings.TrimSpace(cand)
		if cand == "" || !xtbNumericIDHintsRe.MatchString(cand) {
			continue
		}
		if v, err := strconv.ParseFloat(cand, 64); err == nil && v >= 1 && v < 200000 {
			date, ts := xtbFormatTimestamp(xlsxSerialToTime(v, false))
			return date, ts, true
		}
	}
	for _, cand := range []string{formatted, raw} {
		cand = strings.TrimSpace(cand)
		if cand == "" {
			continue
		}
		for _, layout := range xtbUSLayouts {
			if t, err := time.Parse(layout, cand); err == nil {
				date, ts := xtbFormatTimestamp(t)
				return date, ts, true
			}
		}
	}
	return "", "", false
}

// xtbParseOptionalMetaDate mirrors Python _parse_optional_meta_date: any
// unparsable/empty value yields "" (no date).
func xtbParseOptionalMetaDate(formatted, raw string) string {
	if strings.TrimSpace(formatted) == "" && strings.TrimSpace(raw) == "" {
		return ""
	}
	if date, _, ok := xtbParseTimeValue(formatted, raw); ok {
		return date
	}
	return ""
}

// xtbResolveTicker maps an XTB ticker (e.g. `ACME.US`) to
// (ticker, exchange_mic, yf_symbol, default_ccy). Nil pointers mirror Python
// None values.
func xtbResolveTicker(rawTicker string) (ticker, mic string, yfSymbol, ccy *string) {
	cleaned := strings.ToUpper(strings.TrimSpace(rawTicker))
	if cleaned == "" {
		return "", "", nil, nil
	}
	if idx := strings.LastIndex(cleaned, "."); idx > 0 {
		base := cleaned[:idx]
		suffix := cleaned[idx+1:]
		if info, ok := xtbSuffixMap[suffix]; ok {
			yf := base + info.yfSuffix
			c := info.defaultCcy
			return base, info.mic, &yf, &c
		}
	}
	return cleaned, "XXXX", nil, nil
}

// xtbMapAssetClass mirrors Python _map_asset_class.
func xtbMapAssetClass(category string) string {
	switch strings.ToUpper(strings.TrimSpace(category)) {
	case "ETF":
		return "ETF"
	case "STOCK":
		return "EQUITY"
	case "REIT":
		return "REIT"
	case "COMMODITY":
		return "COMMODITY"
	default:
		return "OTHER"
	}
}

// xtbDetectTaxWrapper mirrors Python _detect_tax_wrapper. The Python regex
// `(?<![A-Z0-9])(IKZE|IKE)(?![A-Z0-9])` uses lookarounds unsupported by RE2,
// so boundaries are checked manually; the leftmost match wins, with IKZE
// preferred over IKE at the same position (regex alternation order).
func xtbDetectTaxWrapper(candidates ...string) string {
	for _, text := range candidates {
		if text == "" {
			continue
		}
		upper := strings.ToUpper(text)
		for i := 0; i < len(upper); i++ {
			for _, token := range []string{"IKZE", "IKE"} {
				if !strings.HasPrefix(upper[i:], token) {
					continue
				}
				beforeOK := i == 0 || !xtbIsUpperAlnum(upper[i-1])
				end := i + len(token)
				afterOK := end >= len(upper) || !xtbIsUpperAlnum(upper[end])
				if beforeOK && afterOK {
					return token
				}
			}
		}
	}
	return "STANDARD"
}

func xtbIsUpperAlnum(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

// xtbExtractAccountNumber mirrors Python _extract_account_number_from_sheet.
func xtbExtractAccountNumber(sheet *xtbSheet) string {
	for rowIdx := 1; rowIdx <= min(sheet.maxRow(), 8); rowIdx++ {
		label := strings.ToLower(sheet.formattedCell(rowIdx, 1))
		if label == "account number" {
			if val := xtbNormalizeID(sheet.formattedCell(rowIdx, 2)); val != "" {
				return val
			}
		}
	}
	return ""
}

// xtbExtractCurrencyFromOpenPositions mirrors
// Python _extract_currency_from_open_positions (Open Positions!D5/D6 first).
func xtbExtractCurrencyFromOpenPositions(sheet *xtbSheet) string {
	for _, rowIdx := range []int{5, 6} {
		if rowIdx <= sheet.maxRow() {
			val := strings.ToUpper(sheet.formattedCell(rowIdx, 4))
			if isoCurrencyRE.MatchString(val) {
				return val
			}
		}
	}
	for rowIdx := 1; rowIdx <= min(sheet.maxRow(), 10); rowIdx++ {
		for colIdx := 1; colIdx <= 6; colIdx++ {
			header := strings.ToLower(sheet.formattedCell(rowIdx, colIdx))
			if header == "currency" && rowIdx+1 <= sheet.maxRow() {
				candidate := strings.ToUpper(sheet.formattedCell(rowIdx+1, colIdx))
				if isoCurrencyRE.MatchString(candidate) {
					return candidate
				}
			}
		}
	}
	return ""
}

// xtbExtractFilenameMeta mirrors Python _extract_filename_meta.
func xtbExtractFilenameMeta(filename string) (ccy, account string) {
	if filename == "" {
		return "", ""
	}
	stem := filename
	if idx := strings.LastIndex(stem, "/"); idx >= 0 {
		stem = stem[idx+1:]
	}
	if idx := strings.LastIndex(stem, `\`); idx >= 0 {
		stem = stem[idx+1:]
	}
	m := xtbFilenameMetaRe.FindStringSubmatch(stem)
	if m == nil {
		return "", ""
	}
	c := strings.ToUpper(m[1])
	if isoCurrencyRE.MatchString(c) {
		ccy = c
	}
	return ccy, m[2]
}

// xtbLocateCashOpsHeader mirrors Python _locate_cash_ops_header.
func xtbLocateCashOpsHeader(sheet *xtbSheet) (int, map[string]int, error) {
	for rowIdx := 1; rowIdx <= min(sheet.maxRow(), 15); rowIdx++ {
		headers := map[string]int{}
		// Scan the widest row view for this row.
		maxCol := 0
		for _, rows := range [][][]string{sheet.formatted, sheet.raw} {
			if rowIdx <= len(rows) && len(rows[rowIdx-1]) > maxCol {
				maxCol = len(rows[rowIdx-1])
			}
		}
		for colIdx := 1; colIdx <= maxCol; colIdx++ {
			label := sheet.formattedCell(rowIdx, colIdx)
			if label != "" {
				headers[strings.ToLower(label)] = colIdx
			}
		}
		if _, hasType := headers["type"]; hasType {
			if _, hasTime := headers["time"]; hasTime {
				if _, hasAmount := headers["amount"]; hasAmount {
					if _, hasID := headers["id"]; hasID {
						return rowIdx, headers, nil
					}
				}
			}
		}
	}
	return 0, nil, xtbParseErr("Could not locate 'Cash Operations' column header row (Type, Time, Amount, ID).")
}

// xtbBuildImportHash computes the verbatim Python import_hash:
// sha256("xtb|{account_number}|{op_id}|{tx_type}|{trade_date}|{raw_ticker}|{qty_e8}|{price_micros}|{net_amount_minor}|{currency}")
func xtbBuildImportHash(accountNumber, opID, txType, tradeDate, rawTicker string, quantity, price, netAmount decimal.Decimal, currency string) string {
	payload := strings.Join([]string{
		"xtb",
		accountNumber,
		opID,
		txType,
		tradeDate,
		rawTicker,
		strconv.FormatInt(money.DecimalToScaledInt(quantity, money.ScaleE8), 10),
		strconv.FormatInt(money.DecimalToScaledInt(price, money.ScaleMicros), 10),
		strconv.FormatInt(money.DecimalToScaledInt(netAmount, money.ScaleMinor), 10),
		currency,
	}, "|")
	sum := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(sum[:])
}

func xtbFormatNotes(rawType, timestampUTC, positionID, comment string) string {
	parts := []string{"XTB " + rawType, "[" + timestampUTC + "]"}
	if positionID != "" {
		parts = append(parts, "[pos="+positionID+"]")
	}
	prefix := strings.Join(parts, " ")
	if comment != "" {
		return prefix + ": " + comment
	}
	return prefix
}

// xtbInferCurrencyFromComments mirrors Python _infer_currency_from_comments.
func xtbInferCurrencyFromComments(sheet *xtbSheet, headerRow int, colMap map[string]int) string {
	commentCol, ok := colMap["comment"]
	if !ok {
		return ""
	}
	for rowIdx := headerRow + 1; rowIdx <= sheet.maxRow(); rowIdx++ {
		comment := sheet.formattedCell(rowIdx, commentCol)
		if comment == "" {
			continue
		}
		if m := xtbDividendCommentRe.FindStringSubmatch(comment); m != nil {
			return strings.ToUpper(m[2])
		}
		if m := xtbWHTCommentRe.FindStringSubmatch(comment); m != nil {
			return strings.ToUpper(m[2])
		}
	}
	return ""
}

// xtbParseTradeComment mirrors Python _parse_trade_comment. canonicalType is
// "Stock purchase" (BUY / OPEN BUY) or "Stock sell" (SELL / CLOSE BUY).
func xtbParseTradeComment(canonicalType, comment, rawTicker string, rowNumber int) (qty, price decimal.Decimal, effectiveTicker string, warning *string) {
	pattern := xtbSellCommentRe
	if canonicalType == "Stock purchase" {
		pattern = xtbBuyCommentRe
	}
	m := pattern.FindStringSubmatch(comment)
	if m == nil {
		w := fmt.Sprintf("Row %d: could not parse trade comment '%s' for %s; skipped.", rowNumber, comment, canonicalType)
		return decimal.Zero, decimal.Zero, rawTicker, &w
	}
	q, err := xtbParseDecimalCell(m[pattern.SubexpIndex("qty")], 8, "quantity")
	if err != nil {
		w := err.Error()
		return decimal.Zero, decimal.Zero, rawTicker, &w
	}
	p, err := xtbParseDecimalCell(m[pattern.SubexpIndex("price")], 6, "price")
	if err != nil {
		w := err.Error()
		return decimal.Zero, decimal.Zero, rawTicker, &w
	}
	effectiveTicker = rawTicker
	if effectiveTicker == "" {
		effectiveTicker = m[pattern.SubexpIndex("ticker")]
	}
	return q, p, effectiveTicker, nil
}

type xtbClassification struct {
	txType          *string
	quantity        decimal.Decimal
	price           decimal.Decimal
	grossAmount     decimal.Decimal
	fee             decimal.Decimal
	tax             decimal.Decimal
	netAmount       decimal.Decimal
	effectiveTicker string
	warning         *string
}

// xtbClassifyOperation mirrors Python _classify_operation exactly.
func xtbClassifyOperation(rawType string, amountDec decimal.Decimal, comment, rawTicker string, rowNumber int) xtbClassification {
	zeroQty := decimal.Zero
	zeroPrice := decimal.Zero
	zeroMoney := decimal.New(0, -2)
	normalizedType := strings.ToLower(strings.Join(strings.Fields(rawType), " "))

	if txType, ok := xtbTradeTypes[normalizedType]; ok {
		canonical := "Stock sell"
		if txType == "BUY" {
			canonical = "Stock purchase"
		}
		qty, price, effectiveTicker, warn := xtbParseTradeComment(canonical, comment, rawTicker, rowNumber)
		if warn != nil {
			return xtbClassification{
				txType: nil, quantity: zeroQty, price: zeroPrice,
				grossAmount: zeroMoney, fee: zeroMoney, tax: zeroMoney,
				netAmount: amountDec, effectiveTicker: effectiveTicker, warning: warn,
			}
		}
		return xtbClassification{
			txType: strPtr(txType), quantity: qty, price: price,
			grossAmount: amountDec.Abs(), fee: zeroMoney, tax: zeroMoney,
			netAmount: amountDec, effectiveTicker: effectiveTicker, warning: nil,
		}
	}

	if xtbDividendTypes[normalizedType] {
		perShare := zeroPrice
		effectiveTicker := rawTicker
		if m := xtbDividendCommentRe.FindStringSubmatch(comment); m != nil {
			if parsed, err := xtbParseDecimalCell(m[3], 6, "dividend per share"); err == nil {
				perShare = parsed
			}
			if effectiveTicker == "" {
				effectiveTicker = m[1]
			}
		}
		divType := "DIVIDEND"
		if amountDec.Sign() < 0 {
			divType = "DIVIDEND_REVERSAL"
		}
		return xtbClassification{
			txType: strPtr(divType), quantity: zeroQty, price: perShare,
			grossAmount: amountDec, fee: zeroMoney, tax: zeroMoney,
			netAmount: amountDec, effectiveTicker: effectiveTicker, warning: nil,
		}
	}

	if xtbTaxTypes[normalizedType] {
		effectiveTicker := rawTicker
		if m := xtbWHTCommentRe.FindStringSubmatch(comment); m != nil && effectiveTicker == "" {
			effectiveTicker = m[1]
		}
		if amountDec.Sign() <= 0 {
			return xtbClassification{
				txType: strPtr("TAX"), quantity: zeroQty, price: zeroPrice,
				grossAmount: zeroMoney, fee: zeroMoney, tax: amountDec.Abs(),
				netAmount: amountDec, effectiveTicker: effectiveTicker, warning: nil,
			}
		}
		return xtbClassification{
			txType: strPtr("ADJUSTMENT"), quantity: zeroQty, price: zeroPrice,
			grossAmount: amountDec, fee: zeroMoney, tax: zeroMoney,
			netAmount: amountDec, effectiveTicker: effectiveTicker, warning: nil,
		}
	}

	if txType, ok := xtbDirectCashTypes[normalizedType]; ok {
		return xtbClassification{
			txType: strPtr(txType), quantity: zeroQty, price: zeroPrice,
			grossAmount: amountDec, fee: zeroMoney, tax: zeroMoney,
			netAmount: amountDec, effectiveTicker: rawTicker, warning: nil,
		}
	}

	if xtbFeeTypes[normalizedType] {
		if amountDec.Sign() <= 0 {
			return xtbClassification{
				txType: strPtr("FEE"), quantity: zeroQty, price: zeroPrice,
				grossAmount: zeroMoney, fee: amountDec.Abs(), tax: zeroMoney,
				netAmount: amountDec, effectiveTicker: rawTicker, warning: nil,
			}
		}
		return xtbClassification{
			txType: strPtr("ADJUSTMENT"), quantity: zeroQty, price: zeroPrice,
			grossAmount: amountDec, fee: zeroMoney, tax: zeroMoney,
			netAmount: amountDec, effectiveTicker: rawTicker, warning: nil,
		}
	}

	if xtbCorrectionTypes[normalizedType] {
		if amountDec.Sign() < 0 {
			return xtbClassification{
				txType: strPtr("FEE"), quantity: zeroQty, price: zeroPrice,
				grossAmount: zeroMoney, fee: amountDec.Abs(), tax: zeroMoney,
				netAmount: amountDec, effectiveTicker: rawTicker, warning: nil,
			}
		}
		return xtbClassification{
			txType: strPtr("ADJUSTMENT"), quantity: zeroQty, price: zeroPrice,
			grossAmount: amountDec, fee: zeroMoney, tax: zeroMoney,
			netAmount: amountDec, effectiveTicker: rawTicker, warning: nil,
		}
	}

	if xtbTransferTypes[normalizedType] || xtbAdjustmentTypes[normalizedType] {
		return xtbClassification{
			txType: strPtr("ADJUSTMENT"), quantity: zeroQty, price: zeroPrice,
			grossAmount: amountDec, fee: zeroMoney, tax: zeroMoney,
			netAmount: amountDec, effectiveTicker: rawTicker, warning: nil,
		}
	}

	if xtbFXTypes[normalizedType] {
		fxType := "FX_OUT"
		if amountDec.Sign() >= 0 {
			fxType = "FX_IN"
		}
		return xtbClassification{
			txType: strPtr(fxType), quantity: zeroQty, price: zeroPrice,
			grossAmount: amountDec, fee: zeroMoney, tax: zeroMoney,
			netAmount: amountDec, effectiveTicker: rawTicker, warning: nil,
		}
	}

	warn := fmt.Sprintf("Row %d: unrecognized XTB operation type '%s' — skipped.", rowNumber, rawType)
	return xtbClassification{
		txType: nil, quantity: zeroQty, price: zeroPrice,
		grossAmount: zeroMoney, fee: zeroMoney, tax: zeroMoney,
		netAmount: amountDec, effectiveTicker: rawTicker, warning: &warn,
	}
}

func xtbCheckZipLimits(content []byte) error {
	if int64(len(content)) > MaxXTBUploadBytes {
		return xtbParseErr("Uploaded XTB file exceeds maximum size of %d bytes.", MaxXTBUploadBytes)
	}
	zr, err := zip.NewReader(bytes.NewReader(content), int64(len(content)))
	if err != nil {
		return xtbParseErr("Could not open file as a valid Excel .xlsx workbook.")
	}
	var total uint64
	for _, file := range zr.File {
		total += file.UncompressedSize64
		if total > uint64(MaxXTBUncompressedBytes) {
			return xtbParseErr("Uploaded XTB workbook decompressed size exceeds limit of %d bytes.", MaxXTBUncompressedBytes)
		}
	}
	return nil
}

func xtbColOr(colMap map[string]int, name string, fallback int) int {
	if col, ok := colMap[name]; ok {
		return col
	}
	return fallback
}

// ParseXTBXLSX parses an XTB `.xlsx` export workbook from raw bytes. filename
// may be empty; when given it supplies CCY_ACCOUNT metadata and IKE/IKZE
// wrapper detection exactly as in the Python parser.
func ParseXTBXLSX(content []byte, filename string) (*XTBParsedWorkbook, error) {
	if len(content) == 0 {
		return nil, xtbParseErr("Uploaded XTB file is empty.")
	}
	if err := xtbCheckZipLimits(content); err != nil {
		return nil, err
	}
	workbook, err := xlsxOpen(content)
	if err != nil {
		// Preserve the parse-error type/message callers rely on.
		if _, ok := err.(*XTBParseError); ok {
			return nil, err
		}
		return nil, xtbParseErr("Could not open file as a valid Excel .xlsx workbook.")
	}

	sheetList := workbook.sheetNames()
	if !slices.Contains(sheetList, "Cash Operations") {
		return nil, xtbParseErr("Workbook is missing the required 'Cash Operations' sheet.")
	}
	cashSheet, err := workbook.loadSheet("Cash Operations")
	if err != nil {
		return nil, xtbParseErr("Could not open file as a valid Excel .xlsx workbook.")
	}
	var openSheet, closedSheet *xtbSheet
	if slices.Contains(sheetList, "Open Positions") {
		if openSheet, err = workbook.loadSheet("Open Positions"); err != nil {
			return nil, xtbParseErr("Could not open file as a valid Excel .xlsx workbook.")
		}
	}
	if slices.Contains(sheetList, "Closed Positions") {
		if closedSheet, err = workbook.loadSheet("Closed Positions"); err != nil {
			return nil, xtbParseErr("Could not open file as a valid Excel .xlsx workbook.")
		}
	}

	filenameCcy, filenameAccount := xtbExtractFilenameMeta(filename)
	accountNumber := xtbExtractAccountNumber(cashSheet)
	if accountNumber == "" && openSheet != nil {
		accountNumber = xtbExtractAccountNumber(openSheet)
	}
	if accountNumber == "" && closedSheet != nil {
		accountNumber = xtbExtractAccountNumber(closedSheet)
	}
	if accountNumber == "" {
		accountNumber = filenameAccount
	}
	if accountNumber == "" {
		return nil, xtbParseErr("Could not determine XTB account number from workbook metadata or filename.")
	}

	headerRow, colMap, err := xtbLocateCashOpsHeader(cashSheet)
	if err != nil {
		return nil, err
	}

	accountCurrency := ""
	if openSheet != nil {
		accountCurrency = xtbExtractCurrencyFromOpenPositions(openSheet)
	}
	if accountCurrency == "" {
		accountCurrency = filenameCcy
	}
	if accountCurrency == "" {
		accountCurrency = xtbInferCurrencyFromComments(cashSheet, headerRow, colMap)
	}
	if accountCurrency == "" {
		return nil, xtbParseErr("Could not determine account currency from 'Open Positions!D5', filename prefix, or dividend comments.")
	}

	var metaDateFrom, metaDateTo string
	for rowIdx := 1; rowIdx < headerRow; rowIdx++ {
		label := strings.ToLower(cashSheet.formattedCell(rowIdx, 1))
		if strings.HasPrefix(label, "date from") {
			metaDateFrom = xtbParseOptionalMetaDate(cashSheet.formattedCell(rowIdx, 2), cashSheet.rawCell(rowIdx, 2))
		} else if strings.HasPrefix(label, "date to") {
			metaDateTo = xtbParseOptionalMetaDate(cashSheet.formattedCell(rowIdx, 2), cashSheet.rawCell(rowIdx, 2))
		}
	}

	openProductHint := ""
	if openSheet != nil {
		openProductHint = openSheet.formattedCell(5, 1)
	}
	taxWrapper := xtbDetectTaxWrapper(filename, accountNumber, openProductHint)

	typeCol := colMap["type"]
	instCol := xtbColOr(colMap, "instrument", 2)
	tickerCol := xtbColOr(colMap, "ticker", 3)
	catCol := xtbColOr(colMap, "category", 4)
	timeCol := colMap["time"]
	amountCol := colMap["amount"]
	idCol := colMap["id"]
	commentCol := xtbColOr(colMap, "comment", 8)
	posCol := xtbColOr(colMap, "position id", 10)

	var rows []*XTBParsedRow
	warnings := []string{}
	skippedFooterRows := 0

	for rowIdx := headerRow + 1; rowIdx <= cashSheet.maxRow(); rowIdx++ {
		rawType := cashSheet.formattedCell(rowIdx, typeCol)
		instName := cashSheet.formattedCell(rowIdx, instCol)
		rawTickerCell := cashSheet.formattedCell(rowIdx, tickerCol)
		category := cashSheet.formattedCell(rowIdx, catCol)
		timeFormatted := cashSheet.formattedCell(rowIdx, timeCol)
		timeRaw := cashSheet.rawCell(rowIdx, timeCol)
		amountFormatted := cashSheet.formattedCell(rowIdx, amountCol)
		amountRaw := cashSheet.rawCell(rowIdx, amountCol)
		opID := xtbNormalizeID(cashSheet.formattedCell(rowIdx, idCol))
		comment := cashSheet.formattedCell(rowIdx, commentCol)
		positionID := xtbNormalizeID(cashSheet.formattedCell(rowIdx, posCol))

		// Skip blank padding rows.
		if rawType == "" && instName == "" && rawTickerCell == "" &&
			timeFormatted == "" && timeRaw == "" &&
			amountFormatted == "" && amountRaw == "" && opID == "" {
			continue
		}
		// Skip summary footer row (`A = "Total"`).
		if strings.ToLower(rawType) == "total" {
			skippedFooterRows++
			continue
		}

		if timeFormatted == "" && timeRaw == "" {
			return nil, xtbParseErr("Row %d: missing Time value.", rowIdx)
		}
		tradeDate, timestampUTC, ok := xtbParseTimeValue(timeFormatted, timeRaw)
		if !ok {
			display := timeFormatted
			if display == "" {
				display = timeRaw
			}
			return nil, xtbParseErr("Row %d: invalid Time value '%s'.", rowIdx, display)
		}

		amountText := amountRaw
		if amountText == "" {
			amountText = amountFormatted
		}
		amountDec, err := xtbParseDecimalCell(amountText, 2, fmt.Sprintf("Amount (row %d)", rowIdx))
		if err != nil {
			return nil, err
		}

		if opID == "" {
			opID = fmt.Sprintf("row-%d", rowIdx)
			warnings = append(warnings, fmt.Sprintf("Row %d: missing Cash Operations ID; using synthetic '%s'.", rowIdx, opID))
		}

		classified := xtbClassifyOperation(rawType, amountDec, comment, rawTickerCell, rowIdx)
		effectiveTicker := classified.effectiveTicker

		ticker, exchangeMIC, yfSymbol, instCcy := xtbResolveTicker(effectiveTicker)
		if instCcy == nil && effectiveTicker != "" {
			c := accountCurrency
			instCcy = &c
		}
		if m := xtbDividendCommentRe.FindStringSubmatch(comment); m != nil {
			c := strings.ToUpper(m[2])
			instCcy = &c
		} else if m := xtbWHTCommentRe.FindStringSubmatch(comment); m != nil {
			c := strings.ToUpper(m[2])
			instCcy = &c
		}

		isSkipped := classified.txType == nil
		if classified.warning != nil {
			warnings = append(warnings, *classified.warning)
		}

		externalID := fmt.Sprintf("xtb:%s:%s", accountNumber, opID)
		importHash := ""
		if classified.txType != nil {
			importHash = xtbBuildImportHash(
				accountNumber, opID, *classified.txType, tradeDate, effectiveTicker,
				classified.quantity, classified.price, classified.netAmount, accountCurrency,
			)
		}

		rows = append(rows, &XTBParsedRow{
			RowNumber:          rowIdx,
			OpID:               opID,
			RawType:            rawType,
			TxType:             classified.txType,
			TradeDate:          tradeDate,
			TimestampUTC:       timestampUTC,
			InstrumentName:     instName,
			RawTicker:          effectiveTicker,
			Ticker:             ticker,
			ExchangeMIC:        exchangeMIC,
			YfinanceSymbol:     yfSymbol,
			InstrumentCurrency: instCcy,
			Category:           strings.ToUpper(category),
			Quantity:           classified.quantity,
			Price:              classified.price,
			GrossAmount:        classified.grossAmount,
			Fee:                classified.fee,
			Tax:                classified.tax,
			NetAmount:          classified.netAmount,
			Currency:           accountCurrency,
			Comment:            comment,
			PositionID:         positionID,
			ExternalID:         externalID,
			ImportHash:         importHash,
			Notes:              xtbFormatNotes(rawType, timestampUTC, positionID, comment),
			IsDuplicate:        false,
			IsSkipped:          isSkipped,
			Warning:            classified.warning,
		})
	}
	if rows == nil {
		rows = []*XTBParsedRow{}
	}

	return &XTBParsedWorkbook{
		AccountNumber:     accountNumber,
		Currency:          accountCurrency,
		TaxWrapper:        taxWrapper,
		Filename:          filename,
		DateFrom:          metaDateFrom,
		DateTo:            metaDateTo,
		Rows:              rows,
		Warnings:          warnings,
		SkippedFooterRows: skippedFooterRows,
	}, nil
}

func xtbProposedAccountName(accountNumber, taxWrapper string) string {
	if taxWrapper != "STANDARD" {
		return fmt.Sprintf("XTB %s %s", taxWrapper, accountNumber)
	}
	return fmt.Sprintf("XTB %s", accountNumber)
}

func xtbFindExistingAccount(ctx context.Context, exec sqlExecutor, accountNumber string) (int64, string, bool, error) {
	var id int64
	var name string
	err := exec.QueryRowContext(ctx, `
		SELECT id, name
		FROM accounts
		WHERE broker = 'XTB'
		  AND (
		      name = ?
		      OR name = ?
		      OR name = ?
		      OR instr(notes, ?) > 0
		  )
		ORDER BY id ASC
		LIMIT 1`,
		"XTB "+accountNumber,
		"XTB IKE "+accountNumber,
		"XTB IKZE "+accountNumber,
		"account_number="+accountNumber,
	).Scan(&id, &name)
	if err == sql.ErrNoRows {
		return 0, "", false, nil
	}
	if err != nil {
		return 0, "", false, fmt.Errorf("find XTB account: %w", err)
	}
	return id, name, true, nil
}

// PreviewXTBImport parses an XTB `.xlsx` file and flags rows already present
// in SQLite (mirrors Python preview_xtb_import).
func PreviewXTBImport(ctx context.Context, db *sql.DB, content []byte, filename string) (*XTBImportPreview, error) {
	parsed, err := ParseXTBXLSX(content, filename)
	if err != nil {
		return nil, err
	}
	existingID, existingName, found, err := xtbFindExistingAccount(ctx, db, parsed.AccountNumber)
	if err != nil {
		return nil, err
	}

	var accountID *int64
	var accountName string
	willCreateAccount := false
	existingExtIDs := map[string]bool{}
	existingHashes := map[string]bool{}
	if found {
		accountID = &existingID
		accountName = existingName
		existingExtIDs, existingHashes, err = loadTxDedupSets(ctx, db, existingID)
		if err != nil {
			return nil, err
		}
	} else {
		accountName = xtbProposedAccountName(parsed.AccountNumber, parsed.TaxWrapper)
		willCreateAccount = true
	}

	seenInFile := map[string]bool{}
	flaggedRows := make([]*XTBParsedRow, 0, len(parsed.Rows))
	newCount, duplicateCount, skippedCount := 0, 0, 0
	for _, row := range parsed.Rows {
		if row.IsSkipped {
			skippedCount++
			flaggedRows = append(flaggedRows, row)
			continue
		}
		isDup := existingExtIDs[row.ExternalID] ||
			(row.ImportHash != "" && existingHashes[row.ImportHash]) ||
			seenInFile[row.ExternalID]
		seenInFile[row.ExternalID] = true
		if isDup {
			duplicateCount++
		} else {
			newCount++
		}
		flagged := *row
		flagged.IsDuplicate = isDup
		flaggedRows = append(flaggedRows, &flagged)
	}

	return &XTBImportPreview{
		AccountNumber:     parsed.AccountNumber,
		AccountID:         accountID,
		AccountName:       accountName,
		WillCreateAccount: willCreateAccount,
		Currency:          parsed.Currency,
		TaxWrapper:        parsed.TaxWrapper,
		Filename:          parsed.Filename,
		DateFrom:          parsed.DateFrom,
		DateTo:            parsed.DateTo,
		Rows:              flaggedRows,
		TotalCount:        len(flaggedRows),
		NewCount:          newCount,
		DuplicateCount:    duplicateCount,
		SkippedCount:      skippedCount,
		Warnings:          parsed.Warnings,
	}, nil
}

func xtbResolveOrCreateAccount(ctx context.Context, exec sqlExecutor, accountNumber, currency, taxWrapper string) (int64, string, int, error) {
	if id, name, found, err := xtbFindExistingAccount(ctx, exec, accountNumber); err != nil {
		return 0, "", 0, err
	} else if found {
		return id, name, 0, nil
	}
	name := xtbProposedAccountName(accountNumber, taxWrapper)
	notes := fmt.Sprintf("Auto-created from XTB import (account_number=%s)", accountNumber)
	res, err := exec.ExecContext(ctx, `
		INSERT INTO accounts (name, broker, account_type, tax_wrapper, currency, notes)
		VALUES (?, 'XTB', 'BROKERAGE', ?, ?, ?)`,
		name, taxWrapper, currency, notes)
	if err != nil {
		return 0, "", 0, fmt.Errorf("create XTB account: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, "", 0, fmt.Errorf("create XTB account: %w", err)
	}
	return id, name, 1, nil
}

func xtbResolveOrCreateInstrument(ctx context.Context, exec sqlExecutor, row *XTBParsedRow, cache map[string]int64) (int64, bool, error) {
	cacheKey := row.ExchangeMIC + ":" + row.Ticker
	if id, ok := cache[cacheKey]; ok {
		return id, false, nil
	}
	var instID int64
	err := exec.QueryRowContext(ctx, `
		SELECT id
		FROM instruments
		WHERE exchange_mic = ? AND ticker = ?`,
		row.ExchangeMIC, row.Ticker).Scan(&instID)
	if err == nil {
		cache[cacheKey] = instID
		return instID, false, nil
	} else if err != sql.ErrNoRows {
		return 0, false, fmt.Errorf("find instrument: %w", err)
	}

	// Fallback: match by ticker or raw_ticker if manually registered under another MIC.
	fallbackCandidates := []string{row.Ticker}
	if row.RawTicker != "" && row.RawTicker != row.Ticker {
		fallbackCandidates = append(fallbackCandidates, row.RawTicker)
	}
	for _, candidate := range fallbackCandidates {
		err := exec.QueryRowContext(ctx, `
			SELECT id
			FROM instruments
			WHERE ticker = ?
			ORDER BY id ASC
			LIMIT 1`, candidate).Scan(&instID)
		if err == nil {
			cache[cacheKey] = instID
			return instID, false, nil
		} else if err != sql.ErrNoRows {
			return 0, false, fmt.Errorf("find instrument by ticker: %w", err)
		}
	}

	instName := strings.TrimSpace(row.InstrumentName)
	if instName == "" {
		instName = row.Ticker
	}
	assetClass := xtbMapAssetClass(row.Category)
	instCurrency := strings.ToUpper(row.Currency)
	if row.InstrumentCurrency != nil {
		instCurrency = strings.ToUpper(*row.InstrumentCurrency)
	}
	res, err := exec.ExecContext(ctx, `
		INSERT INTO instruments (
			isin, exchange_mic, ticker, name, asset_class, currency, yfinance_symbol
		)
		VALUES (NULL, ?, ?, ?, ?, ?, ?)`,
		row.ExchangeMIC, row.Ticker, instName, assetClass, instCurrency, nullString(row.YfinanceSymbol))
	if err != nil {
		return 0, false, fmt.Errorf("create instrument: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, false, fmt.Errorf("create instrument: %w", err)
	}
	cache[cacheKey] = id
	return id, true, nil
}

// CommitXTBImport imports non-duplicate rows from an XTB `.xlsx` workbook
// atomically (mirrors Python commit_xtb_import). Rows whose external_id or
// import_hash already exists are skipped, making re-imports idempotent.
func CommitXTBImport(ctx context.Context, db *sql.DB, content []byte, filename string) (*XTBImportResult, error) {
	preview, err := PreviewXTBImport(ctx, db, content, filename)
	if err != nil {
		return nil, err
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin XTB import: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after successful Commit.

	accountID, accountName, createdAccounts, err := xtbResolveOrCreateAccount(ctx, tx, preview.AccountNumber, preview.Currency, preview.TaxWrapper)
	if err != nil {
		return nil, err
	}
	existingExtIDs, existingHashes, err := loadTxDedupSets(ctx, tx, accountID)
	if err != nil {
		return nil, err
	}

	instrumentCache := map[string]int64{}
	inserted, skippedDuplicates, skippedWarnings, createdInstruments := 0, 0, 0, 0

	for _, row := range preview.Rows {
		if row.IsSkipped || row.TxType == nil {
			skippedWarnings++
			continue
		}
		if row.IsDuplicate || existingExtIDs[row.ExternalID] ||
			(row.ImportHash != "" && existingHashes[row.ImportHash]) {
			skippedDuplicates++
			continue
		}

		var instrumentID sql.NullInt64
		if row.Ticker != "" && row.ExchangeMIC != "" {
			id, createdInst, err := xtbResolveOrCreateInstrument(ctx, tx, row, instrumentCache)
			if err != nil {
				return nil, err
			}
			if createdInst {
				createdInstruments++
			}
			instrumentID = sql.NullInt64{Int64: id, Valid: true}
		}

		if _, err := tx.ExecContext(ctx, `
			INSERT INTO transactions (
				account_id, instrument_id, tx_type, trade_date, settlement_date,
				quantity_e8, unit_price_micros, gross_amount_minor, fee_minor, tax_minor,
				net_amount_minor, currency, fx_rate_e6, source, external_id, import_hash, notes
			)
			VALUES (?, ?, ?, ?, NULL, ?, ?, ?, ?, ?, ?, ?, NULL, 'XTB', ?, ?, ?)`,
			accountID,
			instrumentID,
			*row.TxType,
			row.TradeDate,
			money.DecimalToScaledInt(row.Quantity, money.ScaleE8),
			money.DecimalToScaledInt(row.Price, money.ScaleMicros),
			money.DecimalToScaledInt(row.GrossAmount, money.ScaleMinor),
			money.DecimalToScaledInt(row.Fee, money.ScaleMinor),
			money.DecimalToScaledInt(row.Tax, money.ScaleMinor),
			money.DecimalToScaledInt(row.NetAmount, money.ScaleMinor),
			row.Currency,
			row.ExternalID,
			row.ImportHash,
			row.Notes,
		); err != nil {
			return nil, fmt.Errorf("insert XTB transaction: %w", err)
		}
		existingExtIDs[row.ExternalID] = true
		if row.ImportHash != "" {
			existingHashes[row.ImportHash] = true
		}
		inserted++
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit XTB import: %w", err)
	}

	return &XTBImportResult{
		AccountID:          &accountID,
		AccountName:        accountName,
		AccountNumber:      preview.AccountNumber,
		Currency:           preview.Currency,
		Inserted:           inserted,
		SkippedDuplicates:  skippedDuplicates,
		SkippedWarnings:    skippedWarnings,
		CreatedAccounts:    createdAccounts,
		CreatedInstruments: createdInstruments,
		Warnings:           preview.Warnings,
	}, nil
}
