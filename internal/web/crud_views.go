package web

import (
	"context"
	"fmt"
	"html/template"
	"strconv"
	"strings"

	"pingfin/internal/db"
	"pingfin/internal/etl"
)

type accountView struct {
	db.Account
}

type accountCascadePrompt struct {
	ID        int64
	Name      string
	DeleteURL template.URL
	CancelURL template.URL
}

type instrumentCascadePrompt struct {
	ID               int64
	Label            string
	TransactionCount int64
	ManualPriceCount int64
	DeleteURL        template.URL
	CancelURL        template.URL
}

type instrumentView struct {
	ID                int64
	ISIN              string
	ExchangeMIC       string
	Ticker            string
	Name              string
	AssetClass        string
	Currency          string
	QuantityUnit      string
	YfinanceSymbol    string
	PreferredProvider string
	EffectiveYF       string
	IsYFOverride      bool
	HasYFSymbol       bool
	PriceCount        int
	LatestPriceDate   string
}

type transactionView struct {
	ID              int64
	AccountID       int64
	AccountName     string
	InstrumentLabel string
	TxType          string
	TxBadgeClass    string
	TradeDate       string
	QuantityFmt     string
	PriceFmt        string
	GrossFmt        string
	FeeFmt          string
	TaxFmt          string
	NetFmt          string
	Currency        string
	Notes           string
}

type cashBalanceView struct {
	ID             int64
	AccountID      int64
	AccountName    string
	AccountDisplay string
	AsOfDate       string
	Currency       string
	BalanceFmt     string
	Notes          string
}

type manualPriceView struct {
	ID                int64
	InstrumentID      int64
	InstrumentLabel   string
	InstrumentDisplay string
	PriceDate         string
	PriceFmt          string
	Currency          string
	Notes             string
}

type effectivePriceView struct {
	InstrumentID    int64
	InstrumentLabel string
	PriceDate       string
	PriceFmt        string
	Currency        string
	Source          string
	IsManual        bool
}

func crudStrVal(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func crudAccountLabel(rec *db.Account) string {
	if rec == nil {
		return ""
	}
	return rec.Name
}

func crudInstrumentLabel(rec *db.Instrument) string {
	if rec == nil {
		return ""
	}
	return fmt.Sprintf("%s (%s)", rec.Ticker, rec.ExchangeMIC)
}

func crudTickerFromLabel(label string) string {
	label = strings.TrimSpace(label)
	if i := strings.Index(label, " ("); i > 0 {
		return strings.TrimSpace(label[:i])
	}
	return label
}

func crudTransactionLabel(rec *db.Transaction, tr *Translator, lang string) string {
	if rec == nil {
		return ""
	}
	txType := rec.TxType
	if tr != nil {
		txType = tr.TranslateEnum(lang, "tx_type", rec.TxType)
	}
	parts := []string{txType}
	if ticker := crudTickerFromLabel(crudStrVal(rec.InstrumentLabel)); ticker != "" {
		parts = append(parts, ticker)
	}
	return fmt.Sprintf("%s (%s)", strings.Join(parts, " "), rec.TradeDate)
}

func crudCashBalanceLabel(rec *db.CashBalance) string {
	if rec == nil {
		return ""
	}
	account := crudStrVal(rec.AccountName)
	if account == "" {
		account = strconv.FormatInt(rec.AccountID, 10)
	}
	return fmt.Sprintf("%s · %s (%s)", account, rec.Currency, rec.AsOfDate)
}

func crudManualPriceLabel(rec *db.ManualPrice) string {
	if rec == nil {
		return ""
	}
	label := crudStrVal(rec.InstrumentLabel)
	if label == "" {
		label = strconv.FormatInt(rec.InstrumentID, 10)
	}
	return fmt.Sprintf("%s · %s", label, rec.PriceDate)
}

func crudAccountViews(rows []db.Account) []accountView {
	out := make([]accountView, 0, len(rows))
	for _, r := range rows {
		out = append(out, accountView{r})
	}
	return out
}

func crudInstrumentViews(ctx context.Context, h *crudHandlers, rows []db.Instrument) []instrumentView {
	type stats struct {
		count int
		date  string
	}
	byID := map[int64]stats{}
	if h.mgr != nil && h.mgr.ReadDB() != nil {
		dbRows, err := h.mgr.ReadDB().QueryContext(ctx,
			"SELECT instrument_id, COUNT(*) AS price_count, MAX(price_date) AS latest_price_date FROM market_prices GROUP BY instrument_id")
		if err == nil {
			defer func() { _ = dbRows.Close() }()
			for dbRows.Next() {
				var id int64
				var count int
				var latest *string
				if err := dbRows.Scan(&id, &count, &latest); err == nil {
					d := ""
					if latest != nil {
						d = *latest
					}
					byID[id] = stats{count: count, date: d}
				}
			}
		}
	}
	out := make([]instrumentView, 0, len(rows))
	for _, r := range rows {
		mi := etl.MarketInstrument{
			ID: r.ID, ExchangeMIC: r.ExchangeMIC, Ticker: r.Ticker, Name: r.Name,
			Currency: r.Currency, QuantityUnit: r.QuantityUnit, ISIN: crudStrVal(r.ISIN), AssetClass: r.AssetClass,
			YfinanceSymbol:    crudStrVal(r.YfinanceSymbol),
			PreferredProvider: etl.PreferredProvider(r.PreferredProvider),
		}
		st := byID[r.ID]
		isOverride := strings.TrimSpace(crudStrVal(r.YfinanceSymbol)) != ""
		hasSymbol := isOverride || etl.AutoYFinanceSymbolSupported(mi)
		effectiveYF := ""
		if hasSymbol {
			effectiveYF = etl.ResolveYFinanceSymbol(mi)
		}
		out = append(out, instrumentView{
			ID: r.ID, ISIN: crudStrVal(r.ISIN), ExchangeMIC: r.ExchangeMIC, Ticker: r.Ticker,
			Name: r.Name, AssetClass: r.AssetClass, Currency: r.Currency, QuantityUnit: r.QuantityUnit,
			YfinanceSymbol:    crudStrVal(r.YfinanceSymbol),
			PreferredProvider: r.PreferredProvider,
			EffectiveYF:       effectiveYF,
			IsYFOverride:      isOverride,
			HasYFSymbol:       hasSymbol,
			PriceCount:        st.count, LatestPriceDate: st.date,
		})
	}
	return out
}

func crudTxBadgeClass(txType string) string {
	switch strings.ToUpper(strings.TrimSpace(txType)) {
	case "BUY", "DEPOSIT", "DIVIDEND", "INTEREST":
		return "badge-tx-in"
	case "SELL", "WITHDRAWAL":
		return "badge-tx-out"
	case "FEE", "TAX":
		return "badge-tx-cost"
	default:
		return "badge-tx-neutral"
	}
}

func crudTransactionViews(rows []db.Transaction) []transactionView {
	out := make([]transactionView, 0, len(rows))
	for _, r := range rows {
		out = append(out, transactionView{
			ID: r.ID, AccountID: r.AccountID, AccountName: crudStrVal(r.AccountName),
			InstrumentLabel: crudStrVal(r.InstrumentLabel), TxType: r.TxType,
			TxBadgeClass: crudTxBadgeClass(r.TxType), TradeDate: r.TradeDate,
			QuantityFmt: db.FormatDecimalPlaces(r.Quantity, 0, 8),
			PriceFmt:    db.FormatDecimalPlaces(r.Price, 2, 6),
			GrossFmt:    db.FormatDecimalPlaces(r.GrossAmount, 2, 2),
			FeeFmt:      db.FormatDecimalPlaces(r.Fee, 2, 2),
			TaxFmt:      db.FormatDecimalPlaces(r.Tax, 2, 2),
			NetFmt:      db.FormatDecimalPlaces(r.NetAmount, 2, 2),
			Currency:    r.Currency,
			Notes:       r.Notes,
		})
	}
	return out
}

func crudCashBalanceViews(rows []db.CashBalance) []cashBalanceView {
	out := make([]cashBalanceView, 0, len(rows))
	for _, r := range rows {
		name := crudStrVal(r.AccountName)
		display := name
		if display == "" {
			display = strconv.FormatInt(r.AccountID, 10)
		}
		out = append(out, cashBalanceView{
			ID: r.ID, AccountID: r.AccountID, AccountName: name, AccountDisplay: display,
			AsOfDate: r.AsOfDate, Currency: r.Currency,
			BalanceFmt: db.FormatDecimalPlaces(r.Balance, 2, 2), Notes: r.Notes,
		})
	}
	return out
}

func crudManualPriceViews(rows []db.ManualPrice) []manualPriceView {
	out := make([]manualPriceView, 0, len(rows))
	for _, r := range rows {
		label := crudStrVal(r.InstrumentLabel)
		display := label
		if display == "" {
			display = strconv.FormatInt(r.InstrumentID, 10)
		}
		out = append(out, manualPriceView{
			ID: r.ID, InstrumentID: r.InstrumentID, InstrumentLabel: label, InstrumentDisplay: display,
			PriceDate: r.PriceDate, PriceFmt: db.FormatDecimalPlaces(r.Price, 2, 6),
			Currency: r.Currency, Notes: r.Notes,
		})
	}
	return out
}

func crudEffectivePriceViews(rows []db.EffectivePrice) []effectivePriceView {
	out := make([]effectivePriceView, 0, len(rows))
	for _, r := range rows {
		out = append(out, effectivePriceView{
			InstrumentID: r.InstrumentID, InstrumentLabel: crudStrVal(r.InstrumentLabel),
			PriceDate: r.PriceDate, PriceFmt: db.FormatDecimalPlaces(r.Price, 2, 6),
			Currency: r.Currency, Source: r.Source, IsManual: r.IsManual,
		})
	}
	return out
}
