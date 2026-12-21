package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/shopspring/decimal"

	"pingfin/internal/db"
	"pingfin/internal/sqlutil"
)

const crudFormMaxBody = 1 << 20

var zeroDecimal = decimal.Zero

type crudOutcome struct {
	fieldErrs map[string][]string
	formErrs  []string
}

func (o *crudOutcome) has() bool {
	return o != nil && (len(o.fieldErrs) > 0 || len(o.formErrs) > 0)
}

func (o *crudOutcome) addField(field, msg string) {
	if o.fieldErrs == nil {
		o.fieldErrs = map[string][]string{}
	}
	o.fieldErrs[field] = append(o.fieldErrs[field], msg)
}

func crudParseFormData(r *http.Request) formValues {
	out := formValues{}
	body, err := io.ReadAll(io.LimitReader(r.Body, crudFormMaxBody))
	if err != nil || len(body) == 0 {
		return out
	}
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.Contains(ct, "application/json") {
		var payload map[string]any
		if err := json.Unmarshal(body, &payload); err != nil {
			return out
		}
		for k, v := range payload {
			if v == nil {
				out[k] = ""
			} else {
				out[k] = fmt.Sprint(v)
			}
		}
		return out
	}
	return parseFormBody(body)
}

func crudStripErr(err error) string {
	msg := err.Error()
	for {
		changed := false
		for _, p := range []string{"validation error: ", "not found: ", "conflict: ", "crud error: "} {
			if strings.HasPrefix(msg, p) {
				msg = strings.TrimPrefix(msg, p)
				changed = true
			}
		}
		if !changed {
			return msg
		}
	}
}

func crudFieldForMessage(msg string, fields []string) string {
	lower := strings.ToLower(msg)
	if strings.HasPrefix(lower, "exchange mic") {
		if slices.Contains(fields, "exchange_mic") {
			return "exchange_mic"
		}
	}
	if strings.HasPrefix(lower, "isin") {
		if slices.Contains(fields, "isin") {
			return "isin"
		}
	}
	first := lower
	if i := strings.IndexAny(lower, " ."); i >= 0 {
		first = lower[:i]
	}
	for _, f := range fields {
		if f == first {
			return f
		}
	}
	return ""
}

func crudClassifyErr(err error, fields []string) (int, *crudOutcome) {
	msg := crudStripErr(err)
	if errors.Is(err, db.ErrNotFound) {
		return http.StatusNotFound, &crudOutcome{formErrs: []string{msg}}
	}
	if errors.Is(err, db.ErrConflict) {
		return http.StatusUnprocessableEntity, &crudOutcome{formErrs: []string{msg}}
	}
	if errors.Is(err, db.ErrValidation) {
		out := &crudOutcome{}
		if f := crudFieldForMessage(msg, fields); f != "" {
			out.addField(f, msg)
		} else {
			out.formErrs = append(out.formErrs, msg)
		}
		return http.StatusUnprocessableEntity, out
	}
	return http.StatusInternalServerError, &crudOutcome{formErrs: []string{msg}}
}

func crudRequiredInt(form formValues, field string, out *crudOutcome) int64 {
	raw := strings.TrimSpace(form.Get(field))
	if raw == "" {
		out.addField(field, fmt.Sprintf("%s is required.", field))
		return 0
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		out.addField(field, fmt.Sprintf("%s must be a valid integer.", field))
		return 0
	}
	if n <= 0 {
		out.addField(field, fmt.Sprintf("%s must be > 0.", field))
		return 0
	}
	return n
}

func crudOptionalInt(form formValues, field string, out *crudOutcome) *int64 {
	p, err := db.ParsePositiveInt(form.Get(field), field)
	if err != nil {
		out.addField(field, crudStripErr(err))
		return nil
	}
	return p
}

func crudDecimal(form formValues, field string, maxDec int, allowNeg, allowZero bool, def *decimal.Decimal, out *crudOutcome) decimal.Decimal {
	v, err := db.ParseDecimalValue(form.Get(field), field, maxDec, allowNeg, allowZero, def)
	if err != nil {
		out.addField(field, crudStripErr(err))
		return decimal.Zero
	}
	return v
}

func crudActiveChecked(form formValues) bool {
	v, ok := form["active"]
	if !ok {
		return true
	}
	return parseCheckbox(v, true)
}

func crudParseAccount(form formValues) (db.AccountInput, *crudOutcome) {
	out := &crudOutcome{}
	active, err := db.ParseBoolFlag(form.Get("active"), true)
	if err != nil {
		out.formErrs = append(out.formErrs, crudStripErr(err))
	}
	in := db.AccountInput{
		Name: form.Get("name"), Broker: form.Get("broker"),
		AccountType: form.Get("account_type"), TaxWrapper: form.Get("tax_wrapper"),
		Currency: form.Get("currency"), Notes: form.Get("notes"),
	}
	if err == nil {
		in.Active = &active
	}
	if out.has() {
		return in, out
	}
	return in, nil
}

func crudParseInstrument(form formValues) db.InstrumentInput {
	return db.InstrumentInput{
		ISIN: sqlutil.StrPtrOrNil(form.Get("isin")), ExchangeMIC: form.Get("exchange_mic"),
		Ticker: form.Get("ticker"), Name: form.Get("name"), AssetClass: form.Get("asset_class"),
		Currency: form.Get("currency"), YfinanceSymbol: sqlutil.StrPtrOrNil(form.Get("yfinance_symbol")),
		StooqSymbol: sqlutil.StrPtrOrNil(form.Get("stooq_symbol")), PreferredProvider: form.Get("preferred_provider"),
	}
}

func crudParseTransaction(form formValues) (db.TransactionInput, *crudOutcome) {
	out := &crudOutcome{}
	in := db.TransactionInput{
		AccountID:    crudRequiredInt(form, "account_id", out),
		InstrumentID: crudOptionalInt(form, "instrument_id", out),
		TxType:       form.Get("tx_type"),
		TradeDate:    form.Get("trade_date"),
		Quantity:     crudDecimal(form, "quantity", 8, true, true, &zeroDecimal, out),
		Price:        crudDecimal(form, "price", 6, false, true, &zeroDecimal, out),
		GrossAmount:  crudDecimal(form, "gross_amount", 2, true, true, &zeroDecimal, out),
		Fee:          crudDecimal(form, "fee", 2, false, true, &zeroDecimal, out),
		Tax:          crudDecimal(form, "tax", 2, false, true, &zeroDecimal, out),
		Currency:     form.Get("currency"),
		Notes:        form.Get("notes"),
	}
	if strings.TrimSpace(form.Get("settlement_date")) != "" {
		v := form.Get("settlement_date")
		in.SettlementDate = &v
	}
	if strings.TrimSpace(form.Get("net_amount")) != "" {
		v := crudDecimal(form, "net_amount", 2, true, true, nil, out)
		in.NetAmount = &v
	}
	if strings.TrimSpace(form.Get("fx_rate")) != "" {
		v := crudDecimal(form, "fx_rate", 6, false, false, nil, out)
		in.FxRate = &v
	}
	if out.has() {
		return in, out
	}
	return in, nil
}

func crudParseCashBalance(form formValues) (db.CashBalanceInput, *crudOutcome) {
	out := &crudOutcome{}
	in := db.CashBalanceInput{
		AccountID: crudRequiredInt(form, "account_id", out),
		Currency:  form.Get("currency"), AsOfDate: form.Get("as_of_date"),
		Balance: crudDecimal(form, "balance", 2, true, true, nil, out),
		Notes:   form.Get("notes"),
	}
	if out.has() {
		return in, out
	}
	return in, nil
}

func crudParseManualPrice(form formValues) (db.ManualPriceInput, *crudOutcome) {
	out := &crudOutcome{}
	in := db.ManualPriceInput{
		InstrumentID: crudRequiredInt(form, "instrument_id", out),
		PriceDate:    form.Get("price_date"),
		Price:        crudDecimal(form, "price", 6, false, false, nil, out),
		Currency:     form.Get("currency"), Notes: form.Get("notes"),
	}
	if out.has() {
		return in, out
	}
	return in, nil
}
