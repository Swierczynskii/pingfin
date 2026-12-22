package imports

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"pingfin/internal/money"
	"pingfin/internal/timeutil"
	"pingfin/internal/xlsx"
)

const (
	MaxXTBUploadBytes          int64 = 10 << 20
	MaxXTBUncompressedBytes    int64 = 100 << 20
	MaxXTBXMLDecompressedBytes int64 = 64 << 20
)

type XTBParseError struct {
	Message string
}

func (e *XTBParseError) Error() string { return e.Message }

func xtbParseErr(format string, args ...any) error {
	return &XTBParseError{Message: fmt.Sprintf(format, args...)}
}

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

type xtbSheet struct {
	sheet *xlsx.Sheet
}

func (s *xtbSheet) maxRow() int {
	n := len(s.sheet.Formatted)
	if len(s.sheet.Raw) > n {
		n = len(s.sheet.Raw)
	}
	return n
}

func (s *xtbSheet) rowWidth(row int) int {
	maxCol := 0
	for _, rows := range [][][]string{s.sheet.Formatted, s.sheet.Raw} {
		if row <= len(rows) && len(rows[row-1]) > maxCol {
			maxCol = len(rows[row-1])
		}
	}
	return maxCol
}

func (s *xtbSheet) formattedCell(row, col int) string {
	return strings.TrimSpace(s.sheet.FormattedCell(row, col))
}

func (s *xtbSheet) rawCell(row, col int) string {
	return strings.TrimSpace(s.sheet.RawCell(row, col))
}

func xtbMapXLSXErr(err error) error {
	if errors.Is(err, xlsx.ErrPartTooLarge) {
		return xtbParseErr("Uploaded XTB workbook XML part exceeds decompressed size limit of %d bytes.", MaxXTBXMLDecompressedBytes)
	}
	return xtbParseErr("Could not open file as a valid Excel .xlsx workbook.")
}

func xtbOpenWorkbook(content []byte) (*xlsx.Workbook, error) {
	wb, err := xlsx.Open(content, MaxXTBXMLDecompressedBytes)
	if err != nil {
		return nil, xtbMapXLSXErr(err)
	}
	return wb, nil
}

func xtbLoadSheet(wb *xlsx.Workbook, name string) (*xtbSheet, error) {
	s, err := wb.LoadSheet(name)
	if err != nil {
		return nil, xtbMapXLSXErr(err)
	}
	return &xtbSheet{sheet: s}, nil
}

func xtbCheckZipLimits(content []byte) error {
	if int64(len(content)) > MaxXTBUploadBytes {
		return xtbParseErr("Uploaded XTB file exceeds maximum size of %d bytes.", MaxXTBUploadBytes)
	}
	zr, err := zip.NewReader(bytes.NewReader(content), int64(len(content)))
	if err != nil {
		return xtbParseErr("Could not open file as a valid Excel .xlsx workbook.")
	}
	if len(zr.File) > 1024 {
		return xtbParseErr("Uploaded XTB workbook contains too many archive entries.")
	}
	limit := uint64(MaxXTBUncompressedBytes)
	var total uint64
	for _, file := range zr.File {
		if file.UncompressedSize64 > limit-total {
			return xtbParseErr("Uploaded XTB workbook decompressed size exceeds limit of %d bytes.", MaxXTBUncompressedBytes)
		}
		total += file.UncompressedSize64
	}
	return nil
}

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

func xtbParseDecimalCell(value string, scalePlaces int, fieldName string) (decimal.Decimal, error) {
	if strings.ReplaceAll(strings.TrimSpace(value), " ", "") == "" {
		return decimal.Zero, xtbParseErr("Blank numeric value for %s.", fieldName)
	}
	dec, err := money.ParseDecimalString(value)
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
	timeutil.DateLayout,
	"2006/01/02 15:04:05",
	"2006/01/02",
}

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

func xtbSerialToTime(serial float64, date1904 bool) time.Time {
	epoch := time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC)
	if date1904 {
		epoch = time.Date(1904, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	seconds := int64(math.Round(serial * 86400))
	return epoch.Add(time.Duration(seconds) * time.Second)
}

func xtbFormatTimestamp(t time.Time) (string, string) {
	t = t.UTC()
	return t.Format(timeutil.DateLayout), t.Format(timeutil.TimestampUTCLayout)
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
			date, ts := xtbFormatTimestamp(xtbSerialToTime(v, false))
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

func xtbParseOptionalMetaDate(formatted, raw string) string {
	if strings.TrimSpace(formatted) == "" && strings.TrimSpace(raw) == "" {
		return ""
	}
	if date, _, ok := xtbParseTimeValue(formatted, raw); ok {
		return date
	}
	return ""
}
