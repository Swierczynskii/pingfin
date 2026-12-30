package web

import (
	"context"
	"database/sql"
	"fmt"
	"html/template"
	"strconv"

	"pingfin/internal/db"
	"pingfin/internal/db/sqlcdb"
)

func crudSpecs(h *crudHandlers) []*crudSpec {
	accountFields := []string{"name", "broker", "account_type", "tax_wrapper", "currency", "notes", "active"}
	instrumentFields := []string{"isin", "exchange_mic", "ticker", "name", "asset_class", "currency", "quantity_unit", "yfinance_symbol", "preferred_provider"}
	txFields := []string{"account_id", "instrument_id", "tx_type", "trade_date", "settlement_date", "quantity", "price", "gross_amount", "fee", "tax", "net_amount", "currency", "fx_rate", "notes"}
	cbFields := []string{"account_id", "currency", "as_of_date", "balance", "notes"}
	mpFields := []string{"instrument_id", "price_date", "price", "currency", "notes"}

	return []*crudSpec{
		{
			section: "accounts", title: "PingFin | Accounts", singular: "Account", entityKey: "crud.entity_account", page: "crud_accounts", fields: accountFields,
			loadData: func(ctx context.Context, vals map[string]string) (map[string]any, error) {
				page, perPage := crudPageParams(vals, "page", "per_page")
				allowedSort := []string{"name", "broker", "type", "wrapper", "currency", "status"}
				sortCol, sortDir, sortKey := crudNormalizeSort(vals, "sort", "dir", allowedSort)
				filters := map[string]string{
					"search": vals["search"], "account_type": vals["account_type"],
					"tax_wrapper": vals["tax_wrapper"], "active": vals["active"],
					"sort": sortCol, "dir": sortDir,
				}
				rows, total, effPage, err := db.ListAccountsPage(ctx, h.mgr.ReadQueries(),
					db.AccountPageFilter{
						Search: vals["search"], AccountType: vals["account_type"],
						TaxWrapper: vals["tax_wrapper"], Active: vals["active"], SortKey: sortKey,
					},
					db.PageParams{Page: page, PerPage: perPage})
				if err != nil {
					return nil, err
				}
				return map[string]any{
					"accounts":      crudAccountViews(rows),
					"pagination":    crudBuildPagination("/accounts", "page", "per_page", filters, effPage, perPage, total),
					"sort_cols":     crudBuildSortColumns("/accounts", "page", "per_page", "sort", "dir", filters, perPage, sortCol, sortDir, allowedSort),
					"filter_values": vals,
				}, nil
			},
			editForm: func(ctx context.Context, id int64) (formValues, bool, error) {
				rec, err := db.GetAccount(ctx, h.mgr.ReadQueries(), id)
				if err != nil {
					return nil, false, err
				}
				if rec == nil {
					return nil, false, nil
				}
				active := "false"
				if rec.Active {
					active = "true"
				}
				return formValues{
					"name": rec.Name, "broker": rec.Broker, "account_type": rec.AccountType,
					"tax_wrapper": rec.TaxWrapper, "currency": rec.Currency, "notes": rec.Notes, "active": active,
				}, true, nil
			},
			create: func(ctx context.Context, form formValues) (string, *crudOutcome, error) {
				in, out := crudParseAccount(form)
				if out != nil && out.has() {
					return "", out, nil
				}
				rec, err := db.CreateAccount(ctx, h.mgr.Queries(), in)
				if err != nil {
					return "", nil, err
				}
				return crudAccountLabel(rec), nil, nil
			},
			update: func(ctx context.Context, id int64, form formValues) (string, *crudOutcome, error) {
				in, out := crudParseAccount(form)
				if out != nil && out.has() {
					return "", out, nil
				}
				rec, err := db.UpdateAccount(ctx, h.mgr.Queries(), id, in)
				if err != nil {
					return "", nil, err
				}
				return crudAccountLabel(rec), nil, nil
			},
			del: func(ctx context.Context, id int64) (string, error) {
				rec, err := db.GetAccount(ctx, h.mgr.ReadQueries(), id)
				if err != nil {
					return "", err
				}
				if err := db.DeleteAccount(ctx, h.mgr.Queries(), id); err != nil {
					return "", err
				}
				return crudAccountLabel(rec), nil
			},
			delCascade: func(ctx context.Context, id int64) (string, error) {
				rec, err := db.GetAccount(ctx, h.mgr.ReadQueries(), id)
				if err != nil {
					return "", err
				}
				if err := db.DeleteAccountCascade(ctx, h.mgr, id); err != nil {
					return "", err
				}
				return crudAccountLabel(rec), nil
			},
			cascadePrompt: func(ctx context.Context, id int64, qs string) any {
				acc, err := db.GetAccount(ctx, h.mgr.ReadQueries(), id)
				if err != nil || acc == nil {
					return nil
				}
				return &accountCascadePrompt{
					ID:        acc.ID,
					Name:      acc.Name,
					DeleteURL: template.URL(fmt.Sprintf("/accounts/%d/delete?%s", acc.ID, qs)),
					CancelURL: template.URL(fmt.Sprintf("/accounts?%s", qs)),
				}
			},
			conflictKey: "crud.delete_conflict_account",
		},
		{
			section: "instruments", title: "PingFin | Instruments", singular: "Instrument", entityKey: "crud.entity_instrument", page: "crud_instruments", fields: instrumentFields,
			loadData: func(ctx context.Context, vals map[string]string) (map[string]any, error) {
				page, perPage := crudPageParams(vals, "page", "per_page")
				allowedSort := []string{"ticker", "mic", "name", "class", "currency"}
				sortCol, sortDir, sortKey := crudNormalizeSort(vals, "sort", "dir", allowedSort)
				filters := map[string]string{"search": vals["search"], "asset_class": vals["asset_class"], "sort": sortCol, "dir": sortDir}
				rows, total, effPage, err := db.ListInstrumentsPage(ctx, h.mgr.ReadQueries(),
					db.InstrumentPageFilter{Search: vals["search"], AssetClass: vals["asset_class"], SortKey: sortKey},
					db.PageParams{Page: page, PerPage: perPage})
				if err != nil {
					return nil, err
				}
				return map[string]any{
					"instruments":   crudInstrumentViews(ctx, h, rows),
					"pagination":    crudBuildPagination("/instruments", "page", "per_page", filters, effPage, perPage, total),
					"sort_cols":     crudBuildSortColumns("/instruments", "page", "per_page", "sort", "dir", filters, perPage, sortCol, sortDir, allowedSort),
					"filter_values": vals,
				}, nil
			},
			editForm: func(ctx context.Context, id int64) (formValues, bool, error) {
				rec, err := db.GetInstrument(ctx, h.mgr.ReadQueries(), id)
				if err != nil {
					return nil, false, err
				}
				if rec == nil {
					return nil, false, nil
				}
				return formValues{
					"isin": crudStrVal(rec.ISIN), "exchange_mic": rec.ExchangeMIC, "ticker": rec.Ticker,
					"name": rec.Name, "asset_class": rec.AssetClass, "currency": rec.Currency,
					"quantity_unit":      rec.QuantityUnit,
					"yfinance_symbol":    crudStrVal(rec.YfinanceSymbol),
					"preferred_provider": rec.PreferredProvider,
				}, true, nil
			},
			create: func(ctx context.Context, form formValues) (string, *crudOutcome, error) {
				rec, err := db.CreateInstrument(ctx, h.mgr.Queries(), crudParseInstrument(form))
				if err != nil {
					return "", nil, err
				}
				return crudInstrumentLabel(rec), nil, nil
			},
			update: func(ctx context.Context, id int64, form formValues) (string, *crudOutcome, error) {
				var rec *db.Instrument
				if err := h.mgr.WithTx(ctx, func(tx *sql.Tx) error {
					var err error
					rec, err = db.UpdateInstrument(ctx, sqlcdb.New(tx), id, crudParseInstrument(form))
					return err
				}); err != nil {
					return "", nil, err
				}
				return crudInstrumentLabel(rec), nil, nil
			},
			del: func(ctx context.Context, id int64) (string, error) {
				rec, err := db.GetInstrument(ctx, h.mgr.ReadQueries(), id)
				if err != nil {
					return "", err
				}
				if err := db.DeleteInstrument(ctx, h.mgr.Queries(), id); err != nil {
					return "", err
				}
				return crudInstrumentLabel(rec), nil
			},
			delCascade: func(ctx context.Context, id int64) (string, error) {
				rec, err := db.GetInstrument(ctx, h.mgr.ReadQueries(), id)
				if err != nil {
					return "", err
				}
				if err := db.DeleteInstrumentCascade(ctx, h.mgr, id); err != nil {
					return "", err
				}
				return crudInstrumentLabel(rec), nil
			},
			cascadePrompt: func(ctx context.Context, id int64, qs string) any {
				inst, err := db.GetInstrument(ctx, h.mgr.ReadQueries(), id)
				if err != nil || inst == nil {
					return nil
				}
				counts, err := db.GetInstrumentDependentCounts(ctx, h.mgr.ReadQueries(), id)
				if err != nil || counts.Transactions == 0 {
					return nil
				}
				return &instrumentCascadePrompt{
					ID:               inst.ID,
					Label:            crudInstrumentLabel(inst),
					TransactionCount: counts.Transactions,
					ManualPriceCount: counts.ManualPrices,
					DeleteURL:        template.URL(fmt.Sprintf("/instruments/%d/delete?%s", inst.ID, qs)),
					CancelURL:        template.URL(fmt.Sprintf("/instruments?%s", qs)),
				}
			},
			conflictKey: "crud.delete_conflict_instrument",
		},
		{
			section: "transactions", title: "PingFin | Transactions", singular: "Transaction", entityKey: "crud.entity_transaction", page: "crud_transactions", fields: txFields,
			loadData: func(ctx context.Context, vals map[string]string) (map[string]any, error) {
				page, perPage := crudPageParams(vals, "page", "per_page")
				allowedSort := []string{"date", "account", "type", "instrument", "amount"}
				sortCol, sortDir, sortKey := crudNormalizeSort(vals, "sort", "dir", allowedSort)
				filters := map[string]string{
					"account_id": vals["account_id"], "instrument_id": vals["instrument_id"],
					"tx_type": vals["tx_type"], "search": vals["search"],
					"date_from": vals["date_from"], "date_to": vals["date_to"],
					"sort": sortCol, "dir": sortDir,
				}
				txs, total, effPage, err := db.ListTransactionsPage(ctx, h.mgr.ReadQueries(),
					db.TransactionPageFilter{
						AccountID: crudFilterInt(vals, "account_id"), InstrumentID: crudFilterInt(vals, "instrument_id"),
						TxType: vals["tx_type"], Search: vals["search"],
						DateFrom: vals["date_from"], DateTo: vals["date_to"], SortKey: sortKey,
					},
					db.PageParams{Page: page, PerPage: perPage})
				if err != nil {
					return nil, err
				}
				accs, err := db.ListAccounts(ctx, h.mgr.ReadQueries(), false)
				if err != nil {
					return nil, err
				}
				insts, err := db.ListInstruments(ctx, h.mgr.ReadQueries())
				if err != nil {
					return nil, err
				}
				return map[string]any{
					"transactions":  crudTransactionViews(txs),
					"accounts":      crudAccountViews(accs),
					"instruments":   crudInstrumentViews(ctx, h, insts),
					"pagination":    crudBuildPagination("/transactions", "page", "per_page", filters, effPage, perPage, total),
					"sort_cols":     crudBuildSortColumns("/transactions", "page", "per_page", "sort", "dir", filters, perPage, sortCol, sortDir, allowedSort),
					"filter_values": vals,
				}, nil
			},
			editForm: func(ctx context.Context, id int64) (formValues, bool, error) {
				rec, err := db.GetTransaction(ctx, h.mgr.ReadQueries(), id)
				if err != nil {
					return nil, false, err
				}
				if rec == nil {
					return nil, false, nil
				}
				instID := ""
				if rec.InstrumentID != nil {
					instID = strconv.FormatInt(*rec.InstrumentID, 10)
				}
				settle := ""
				if rec.SettlementDate != nil {
					settle = *rec.SettlementDate
				}
				fx := ""
				if rec.FxRate != nil {
					fx = db.FormatDecimalPlaces(*rec.FxRate, 2, 6)
				}
				return formValues{
					"account_id": strconv.FormatInt(rec.AccountID, 10), "instrument_id": instID,
					"tx_type": rec.TxType, "trade_date": rec.TradeDate, "settlement_date": settle,
					"quantity":     db.FormatDecimalPlaces(rec.Quantity, 0, 8),
					"price":        db.FormatDecimalPlaces(rec.Price, 2, 6),
					"gross_amount": db.FormatDecimalPlaces(rec.GrossAmount, 2, 2),
					"fee":          db.FormatDecimalPlaces(rec.Fee, 2, 2),
					"tax":          db.FormatDecimalPlaces(rec.Tax, 2, 2),
					"net_amount":   db.FormatDecimalPlaces(rec.NetAmount, 2, 2),
					"currency":     rec.Currency, "fx_rate": fx, "notes": rec.Notes,
				}, true, nil
			},
			create: func(ctx context.Context, form formValues) (string, *crudOutcome, error) {
				in, out := crudParseTransaction(form)
				if out != nil && out.has() {
					return "", out, nil
				}
				rec, err := db.CreateTransaction(ctx, h.mgr.Queries(), in)
				if err != nil {
					return "", nil, err
				}
				return crudTransactionLabel(rec, h.s.Translator(), LangFromContext(ctx)), nil, nil
			},
			update: func(ctx context.Context, id int64, form formValues) (string, *crudOutcome, error) {
				in, out := crudParseTransaction(form)
				if out != nil && out.has() {
					return "", out, nil
				}
				rec, err := db.UpdateTransaction(ctx, h.mgr.Queries(), id, in)
				if err != nil {
					return "", nil, err
				}
				return crudTransactionLabel(rec, h.s.Translator(), LangFromContext(ctx)), nil, nil
			},
			del: func(ctx context.Context, id int64) (string, error) {
				rec, err := db.GetTransaction(ctx, h.mgr.ReadQueries(), id)
				if err != nil {
					return "", err
				}
				if err := db.DeleteTransaction(ctx, h.mgr.Queries(), id); err != nil {
					return "", err
				}
				return crudTransactionLabel(rec, h.s.Translator(), LangFromContext(ctx)), nil
			},
		},
		{
			section: "cash-balances", title: "PingFin | Cash Balances", singular: "Cash balance", entityKey: "crud.entity_cash_balance", page: "crud_cash_balances", fields: cbFields,
			loadData: func(ctx context.Context, vals map[string]string) (map[string]any, error) {
				page, perPage := crudPageParams(vals, "page", "per_page")
				allowedSort := []string{"date", "account", "currency", "balance"}
				sortCol, sortDir, sortKey := crudNormalizeSort(vals, "sort", "dir", allowedSort)
				filters := map[string]string{
					"search": vals["search"], "account_id": vals["account_id"],
					"currency": vals["currency"], "date_from": vals["date_from"], "date_to": vals["date_to"],
					"sort": sortCol, "dir": sortDir,
				}
				rows, total, effPage, err := db.ListCashBalancesPage(ctx, h.mgr.ReadQueries(),
					db.CashBalancePageFilter{
						AccountID: crudFilterInt(vals, "account_id"), Currency: vals["currency"],
						Search: vals["search"], DateFrom: vals["date_from"], DateTo: vals["date_to"], SortKey: sortKey,
					},
					db.PageParams{Page: page, PerPage: perPage})
				if err != nil {
					return nil, err
				}
				accs, err := db.ListAccounts(ctx, h.mgr.ReadQueries(), false)
				if err != nil {
					return nil, err
				}
				return map[string]any{
					"cash_balances": crudCashBalanceViews(rows),
					"accounts":      crudAccountViews(accs),
					"pagination":    crudBuildPagination("/cash-balances", "page", "per_page", filters, effPage, perPage, total),
					"sort_cols":     crudBuildSortColumns("/cash-balances", "page", "per_page", "sort", "dir", filters, perPage, sortCol, sortDir, allowedSort),
					"filter_values": vals,
				}, nil
			},
			editForm: func(ctx context.Context, id int64) (formValues, bool, error) {
				rec, err := db.GetCashBalance(ctx, h.mgr.ReadQueries(), id)
				if err != nil {
					return nil, false, err
				}
				if rec == nil {
					return nil, false, nil
				}
				return formValues{
					"account_id": strconv.FormatInt(rec.AccountID, 10), "currency": rec.Currency,
					"as_of_date": rec.AsOfDate, "balance": db.FormatDecimalPlaces(rec.Balance, 2, 2), "notes": rec.Notes,
				}, true, nil
			},
			create: func(ctx context.Context, form formValues) (string, *crudOutcome, error) {
				in, out := crudParseCashBalance(form)
				if out != nil && out.has() {
					return "", out, nil
				}
				rec, err := db.CreateCashBalance(ctx, h.mgr.Queries(), in)
				if err != nil {
					return "", nil, err
				}
				return crudCashBalanceLabel(rec), nil, nil
			},
			update: func(ctx context.Context, id int64, form formValues) (string, *crudOutcome, error) {
				in, out := crudParseCashBalance(form)
				if out != nil && out.has() {
					return "", out, nil
				}
				rec, err := db.UpdateCashBalance(ctx, h.mgr.Queries(), id, in)
				if err != nil {
					return "", nil, err
				}
				return crudCashBalanceLabel(rec), nil, nil
			},
			del: func(ctx context.Context, id int64) (string, error) {
				rec, err := db.GetCashBalance(ctx, h.mgr.ReadQueries(), id)
				if err != nil {
					return "", err
				}
				if err := db.DeleteCashBalance(ctx, h.mgr.Queries(), id); err != nil {
					return "", err
				}
				return crudCashBalanceLabel(rec), nil
			},
		},
		{
			section: "manual-prices", title: "PingFin | Manual Prices", singular: "Manual price", entityKey: "crud.entity_manual_price", page: "crud_manual_prices", fields: mpFields,
			loadData: func(ctx context.Context, vals map[string]string) (map[string]any, error) {
				page, perPage := crudPageParams(vals, "page", "per_page")
				allowedSort := []string{"date", "instrument", "price", "currency"}
				sortCol, sortDir, sortKey := crudNormalizeSort(vals, "sort", "dir", allowedSort)
				filters := map[string]string{"search": vals["search"], "date_from": vals["date_from"], "date_to": vals["date_to"], "sort": sortCol, "dir": sortDir}
				rows, total, effPage, err := db.ListManualPricesPage(ctx, h.mgr.ReadQueries(),
					db.ManualPricePageFilter{Search: vals["search"], DateFrom: vals["date_from"], DateTo: vals["date_to"], SortKey: sortKey},
					db.PageParams{Page: page, PerPage: perPage})
				if err != nil {
					return nil, err
				}
				eff, err := db.GetLatestEffectivePrices(ctx, h.mgr.ReadQueries(), "")
				if err != nil {
					return nil, err
				}
				insts, err := db.ListInstruments(ctx, h.mgr.ReadQueries())
				if err != nil {
					return nil, err
				}
				return map[string]any{
					"manual_prices":    crudManualPriceViews(rows),
					"effective_prices": crudEffectivePriceViews(eff),
					"instruments":      crudInstrumentViews(ctx, h, insts),
					"pagination":       crudBuildPagination("/manual-prices", "page", "per_page", filters, effPage, perPage, total),
					"sort_cols":        crudBuildSortColumns("/manual-prices", "page", "per_page", "sort", "dir", filters, perPage, sortCol, sortDir, allowedSort),
					"filter_values":    vals,
				}, nil
			},
			editForm: func(ctx context.Context, id int64) (formValues, bool, error) {
				rec, err := db.GetManualPrice(ctx, h.mgr.ReadQueries(), id)
				if err != nil {
					return nil, false, err
				}
				if rec == nil {
					return nil, false, nil
				}
				return formValues{
					"instrument_id": strconv.FormatInt(rec.InstrumentID, 10), "price_date": rec.PriceDate,
					"price": db.FormatDecimalPlaces(rec.Price, 2, 6), "currency": rec.Currency, "notes": rec.Notes,
				}, true, nil
			},
			create: func(ctx context.Context, form formValues) (string, *crudOutcome, error) {
				in, out := crudParseManualPrice(form)
				if out != nil && out.has() {
					return "", out, nil
				}
				rec, err := db.CreateManualPrice(ctx, h.mgr.Queries(), in)
				if err != nil {
					return "", nil, err
				}
				return crudManualPriceLabel(rec), nil, nil
			},
			update: func(ctx context.Context, id int64, form formValues) (string, *crudOutcome, error) {
				in, out := crudParseManualPrice(form)
				if out != nil && out.has() {
					return "", out, nil
				}
				rec, err := db.UpdateManualPrice(ctx, h.mgr.Queries(), id, in)
				if err != nil {
					return "", nil, err
				}
				return crudManualPriceLabel(rec), nil, nil
			},
			del: func(ctx context.Context, id int64) (string, error) {
				rec, err := db.GetManualPrice(ctx, h.mgr.ReadQueries(), id)
				if err != nil {
					return "", err
				}
				if err := db.DeleteManualPrice(ctx, h.mgr.Queries(), id); err != nil {
					return "", err
				}
				return crudManualPriceLabel(rec), nil
			},
		},
	}
}
