package web

import (
	"context"
	"fmt"
	"html/template"
	"net/http"

	"github.com/shopspring/decimal"

	"pingfin/internal/db/sqlcdb"
	"pingfin/internal/money"
	"pingfin/internal/portfolio"
	"pingfin/internal/timeutil"
)

type operationsSummary struct {
	AccountsCount     int64
	InstrumentsCount  int64
	TransactionsCount int64
	BondLotsCount     int64
}

type operationsLimitRowView struct {
	Wrapper        string
	Label          string
	SubLabel       string
	ContributedStr string
	LimitStr       string
	RemainingStr   string
	PercentStr     string
	BarStyle       template.CSS
	PercentNow     string
	IsOver         bool
}

type operationsOKIRowView struct {
	Label        string
	ValueStr     string
	LimitStr     string
	RemainingStr string
	PercentStr   string
	BreakdownStr string
	BarStyle     template.CSS
	PercentNow   string
	IsOver       bool
}

type operationsLimitsView struct {
	Year             int
	HasContributions bool
	HasOKI           bool
	ContributionRows []operationsLimitRowView
	OKIRows          []operationsOKIRowView
}

func limitBarStyle(pct decimal.Decimal, over bool) (template.CSS, string) {
	width := decimal.Zero
	if pct.GreaterThan(decimal.Zero) {
		width = pct
	}
	if over || width.GreaterThan(money.Hundred) {
		width = money.Hundred
	}
	widthFloat, _ := width.Float64()
	return template.CSS(fmt.Sprintf("width: %.2f%%;", widthFloat)), fmt.Sprintf("%d", int(widthFloat))
}

func operationsLimitRowViewFrom(status portfolio.ContributionLimitStatus, mode portfolio.IKZELimitMode, tr *Translator, lang string) operationsLimitRowView {
	barStyle, percentNow := limitBarStyle(status.PercentUsed, status.OverLimit)
	remaining := status.Remaining
	if remaining.IsNegative() {
		remaining = decimal.Zero
	}
	row := operationsLimitRowView{
		Wrapper:        status.Wrapper,
		Label:          status.Wrapper,
		ContributedStr: invFormatMoneyDec(status.Contributed, "PLN"),
		LimitStr:       invFormatMoneyDec(status.Limit, "PLN"),
		RemainingStr:   invFormatMoneyDec(remaining, "PLN"),
		PercentStr:     invFormatPctDec(status.PercentUsed, false),
		BarStyle:       barStyle,
		PercentNow:     percentNow,
		IsOver:         status.OverLimit,
	}
	if status.Wrapper == "IKZE" {
		if mode == portfolio.IKZELimitModeJDG {
			row.SubLabel = tr.Translate(lang, "investments.limits_mode_jdg")
		} else {
			row.SubLabel = tr.Translate(lang, "investments.limits_mode_standard")
		}
	}
	return row
}

func operationsOKIRowViewFrom(oki portfolio.OKILimitStatus, tr *Translator, lang string) []operationsOKIRowView {
	totalRemaining := oki.TotalRemaining
	if totalRemaining.IsNegative() {
		totalRemaining = decimal.Zero
	}
	totalBar, totalNow := limitBarStyle(oki.TotalPercentUsed, oki.TotalOver)

	cbRemaining := oki.CashBondsRemaining
	if cbRemaining.IsNegative() {
		cbRemaining = decimal.Zero
	}
	cbBar, cbNow := limitBarStyle(oki.CashBondsPercent, oki.CashBondsOver)

	return []operationsOKIRowView{
		{
			Label:        tr.Translate(lang, "operations.oki_total_label"),
			ValueStr:     invFormatMoneyDec(oki.TotalValue, "PLN"),
			LimitStr:     invFormatMoneyDec(oki.TotalThreshold, "PLN"),
			RemainingStr: invFormatMoneyDec(totalRemaining, "PLN"),
			PercentStr:   invFormatPctDec(oki.TotalPercentUsed, false),
			BreakdownStr: tr.Translate(lang, "operations.oki_breakdown_total", "positions", invFormatMoneyDec(oki.PositionsValue, "PLN"), "cash", invFormatMoneyDec(oki.CashValue, "PLN"), "bonds", invFormatMoneyDec(oki.BondsValue, "PLN")),
			BarStyle:     totalBar,
			PercentNow:   totalNow,
			IsOver:       oki.TotalOver,
		},
		{
			Label:        tr.Translate(lang, "operations.oki_cash_bonds_label"),
			ValueStr:     invFormatMoneyDec(oki.CashBondsValue, "PLN"),
			LimitStr:     invFormatMoneyDec(oki.CashBondsThreshold, "PLN"),
			RemainingStr: invFormatMoneyDec(cbRemaining, "PLN"),
			PercentStr:   invFormatPctDec(oki.CashBondsPercent, false),
			BreakdownStr: tr.Translate(lang, "operations.oki_breakdown_cash_bonds", "cash", invFormatMoneyDec(oki.CashValue, "PLN"), "bonds", invFormatMoneyDec(oki.BondsValue, "PLN")),
			BarStyle:     cbBar,
			PercentNow:   cbNow,
			IsOver:       oki.CashBondsOver,
		},
	}
}

func operationsLimitsViewFrom(limits *portfolio.ContributionLimits, tr *Translator, lang string) *operationsLimitsView {
	if limits == nil || !limits.Visible() {
		return nil
	}
	view := &operationsLimitsView{Year: limits.Year}
	if limits.HasIKE {
		view.ContributionRows = append(view.ContributionRows, operationsLimitRowViewFrom(limits.IKE, limits.IKZEMode, tr, lang))
	}
	if limits.HasIKZE {
		view.ContributionRows = append(view.ContributionRows, operationsLimitRowViewFrom(limits.IKZE, limits.IKZEMode, tr, lang))
	}
	view.HasContributions = len(view.ContributionRows) > 0
	if limits.HasOKI {
		view.OKIRows = operationsOKIRowViewFrom(limits.OKI, tr, lang)
		view.HasOKI = len(view.OKIRows) > 0
	}
	if !view.HasContributions && !view.HasOKI {
		return nil
	}
	return view
}

func loadOperationsSummary(ctx context.Context, q *sqlcdb.Queries) (operationsSummary, error) {
	var out operationsSummary
	var err error
	if out.AccountsCount, err = q.CountAccountsPage(ctx, sqlcdb.CountAccountsPageParams{}); err != nil {
		return out, err
	}
	if out.InstrumentsCount, err = q.CountInstrumentsPage(ctx, sqlcdb.CountInstrumentsPageParams{}); err != nil {
		return out, err
	}
	if out.TransactionsCount, err = q.CountTransactionsPage(ctx, sqlcdb.CountTransactionsPageParams{}); err != nil {
		return out, err
	}
	if out.BondLotsCount, err = q.CountBondPurchasesPage(ctx, sqlcdb.CountBondPurchasesPageParams{}); err != nil {
		return out, err
	}
	return out, nil
}

func (h *crudHandlers) handleOverview(w http.ResponseWriter, r *http.Request) {
	asOf, ok := parseAsOfOr400(w, r.URL.Query().Get("as_of"))
	if !ok {
		return
	}
	lang := LangFromContext(r.Context())
	data := map[string]any{
		"Title":          "PingFin | Operations",
		"ActiveNav":      "operations",
		"active_section": "overview",
		"use_htmx_tabs":  true,
		"as_of":          asOf.Format(timeutil.DateLayout),
		"summary":        operationsSummary{},
		"Limits":         (*operationsLimitsView)(nil),
		"notice":         nil,
	}
	if h.mgr == nil {
		data["notice"] = &Banner{
			Level:       "warning",
			Title:       h.t(r.Context(), "crud.notice_db_uninit_title"),
			Message:     h.t(r.Context(), "crud.notice_db_uninit_msg"),
			Dismissible: false,
		}
		h.renderCrud(w, r, "crud_overview", data, http.StatusOK)
		return
	}
	q := h.mgr.ReadQueries()
	summary, err := loadOperationsSummary(r.Context(), q)
	if err != nil {
		data["notice"] = &Banner{
			Level:       "warning",
			Title:       h.t(r.Context(), "crud.notice_schema_missing_title"),
			Message:     h.t(r.Context(), "crud.notice_schema_missing_msg"),
			Dismissible: false,
		}
		h.renderCrud(w, r, "crud_overview", data, http.StatusOK)
		return
	}
	settings := loadSettingsSafeCtx(r, h.mgr)
	limits, err := portfolio.ComputeContributionLimits(r.Context(), q, portfolio.LimitOptions{
		AsOfDate:        &asOf,
		IKZEMode:        settings.IKZELimitMode,
		IKECustomLimit:  invParseCustomLimit(settings.IKECustomLimit),
		IKZECustomLimit: invParseCustomLimit(settings.IKZECustomLimit),
	})
	if err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	data["summary"] = summary
	data["Limits"] = operationsLimitsViewFrom(limits, h.s.Translator(), lang)
	h.renderCrud(w, r, "crud_overview", data, http.StatusOK)
}
