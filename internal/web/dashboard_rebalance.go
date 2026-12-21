package web

import (
	"context"
	"html/template"
	"net/http"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"pingfin/internal/db"
	"pingfin/internal/db/sqlcdb"
	"pingfin/internal/money"
	"pingfin/internal/portfolio"
)

type dashRebalanceRowView struct {
	CategoryKey     string
	CategoryLower   string
	InputName       string
	Label           string
	Style           template.CSS
	CurrentPctStr   string
	TargetPctInput  string
	TargetPctStr    string
	DriftStr        string
	CurrentValueStr string
	SuggestedStr    string
	PostPctStr      string
}

type dashRebalanceView struct {
	Configured        bool
	HasError          bool
	ErrorMsg          string
	Saved             bool
	Currency          string
	AsOfRaw           string
	NewCashInput      string
	HasSuggested      bool
	TotalValueStr     string
	TotalSuggestedStr string
	Rows              []dashRebalanceRowView
}

type dashRebalanceState struct {
	TargetsOverride bool
	InvestmentsRaw  string
	BondsRaw        string
	CashRaw         string
	NewCashRaw      string
	ErrorMsg        string
	HasError        bool
	Saved           bool
}

func dashTargetInputString(d decimal.Decimal) string {
	return d.String()
}

func dashLoadTargetSettings(ctx context.Context, mgr *db.DBManager) db.TargetAllocationSettings {
	if mgr == nil {
		return db.DefaultTargetAllocationSettings()
	}
	var out db.TargetAllocationSettings
	err := mgr.WithReadQueries(func(q *sqlcdb.Queries) error {
		var err error
		out, err = db.LoadTargetAllocationSettings(ctx, q)
		return err
	})
	if err != nil {
		return db.DefaultTargetAllocationSettings()
	}
	return out
}

func dashBuildRebalanceView(snap *portfolio.NetWorthSnapshot, tr *Translator, lang string, settings db.TargetAllocationSettings, state dashRebalanceState) dashRebalanceView {
	ccy := string(snap.ReportingCurrency)
	total := snap.InvestmentsTotal.Add(snap.BondsTotal).Add(snap.CashTotal)
	view := dashRebalanceView{
		Configured:    settings.Configured,
		HasError:      state.HasError,
		ErrorMsg:      state.ErrorMsg,
		Saved:         state.Saved,
		Currency:      ccy,
		NewCashInput:  state.NewCashRaw,
		TotalValueStr: invFormatMoneyDec(total, ccy),
	}
	targetInputs := []string{
		dashTargetInputString(settings.InvestmentsPct),
		dashTargetInputString(settings.BondsPct),
		dashTargetInputString(settings.CashPct),
	}
	if !settings.Configured {
		targetInputs = []string{"", "", ""}
	}
	if state.TargetsOverride {
		targetInputs = []string{state.InvestmentsRaw, state.BondsRaw, state.CashRaw}
	}

	newCash := decimal.Zero
	hasNewCash := false
	if strings.TrimSpace(state.NewCashRaw) != "" {
		d, err := decimal.NewFromString(strings.TrimSpace(state.NewCashRaw))
		if err != nil || d.IsNegative() {
			if !view.HasError {
				view.HasError = true
				view.ErrorMsg = tr.Translate(lang, "dashboard.rebalance_error_new_cash")
			}
		} else {
			newCash = d
			hasNewCash = true
		}
	}

	allocations := [3]decimal.Decimal{}
	if settings.Configured && hasNewCash {
		split, err := portfolio.BuyOnlyRebalance(portfolio.RebalanceInput{
			CurrentInvestments:   snap.InvestmentsTotal,
			CurrentBonds:         snap.BondsTotal,
			CurrentCash:          snap.CashTotal,
			TargetInvestmentsPct: settings.InvestmentsPct,
			TargetBondsPct:       settings.BondsPct,
			TargetCashPct:        settings.CashPct,
			NewCash:              newCash,
		})
		if err == nil {
			view.HasSuggested = true
			allocations = [3]decimal.Decimal{split.Investments, split.Bonds, split.Cash}
			view.TotalSuggestedStr = invFormatMoneyDec(split.Total(), ccy)
		}
	}

	rows := []struct {
		category    portfolio.AssetCategory
		key         string
		lower       string
		inputName   string
		token       string
		value       decimal.Decimal
		targetPct   decimal.Decimal
		allocation  decimal.Decimal
		targetInput string
	}{
		{portfolio.CategoryInvestments, "category.investments", "investments", "investments_pct", "--color-series-indigo", snap.InvestmentsTotal, settings.InvestmentsPct, allocations[0], targetInputs[0]},
		{portfolio.CategoryBonds, "category.bonds", "bonds", "bonds_pct", "--color-series-plum", snap.BondsTotal, settings.BondsPct, allocations[1], targetInputs[1]},
		{portfolio.CategoryCash, "category.cash", "cash", "cash_pct", "--color-series-ochre", snap.CashTotal, settings.CashPct, allocations[2], targetInputs[2]},
	}
	postTotal := total.Add(newCash)
	for _, row := range rows {
		currentPct := decimal.Zero
		if total.GreaterThan(decimal.Zero) {
			currentPct = row.value.Div(total).Mul(money.Hundred)
		}
		targetPctStr := "—"
		driftStr := "—"
		if settings.Configured {
			targetPctStr = invFormatPctDec(row.targetPct, false)
			drift := currentPct.Sub(row.targetPct)
			driftStr = dashFormatPP(drift) + " " + tr.Translate(lang, "dashboard.rebalance_pp")
		}
		suggestedStr := "—"
		postPctStr := "—"
		if view.HasSuggested {
			suggestedStr = invFormatMoneyDec(row.allocation, ccy)
			if postTotal.GreaterThan(decimal.Zero) {
				postPct := row.value.Add(row.allocation).Div(postTotal).Mul(money.Hundred)
				postPctStr = invFormatPctDec(postPct, false)
			}
		}
		view.Rows = append(view.Rows, dashRebalanceRowView{
			CategoryKey:     row.key,
			CategoryLower:   row.lower,
			InputName:       row.inputName,
			Label:           tr.Translate(lang, row.key),
			Style:           dashVarStyle("background-color", row.token),
			CurrentPctStr:   invFormatPctDec(currentPct, false),
			TargetPctInput:  row.targetInput,
			TargetPctStr:    targetPctStr,
			DriftStr:        driftStr,
			CurrentValueStr: invFormatMoneyDec(row.value, ccy),
			SuggestedStr:    suggestedStr,
			PostPctStr:      postPctStr,
		})
	}
	return view
}

func dashRebalanceFormValue(r *http.Request, key string) string {
	if v := strings.TrimSpace(r.PostForm.Get(key)); v != "" {
		return v
	}
	return strings.TrimSpace(r.URL.Query().Get(key))
}

func dashRebalanceRequestParams(r *http.Request, now time.Time) (string, time.Time, string, error) {
	currency := parseReportingCurrency(dashRebalanceFormValue(r, "currency"))
	asOfRaw := dashRebalanceFormValue(r, "as_of")
	asOf, err := parseAsOfDateAt(asOfRaw, now)
	if err != nil {
		return currency, time.Time{}, asOfRaw, err
	}
	return currency, asOf, asOfRaw, nil
}

func dashHandleRebalanceTargets(s *Server, mgr *db.DBManager, w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		writeJSONDetail(w, http.StatusBadRequest, err.Error())
		return
	}
	currency, asOf, asOfRaw, err := dashRebalanceRequestParams(r, s.nowTime())
	if err != nil {
		writeJSONDetail(w, http.StatusBadRequest, err.Error())
		return
	}
	lang := LangFromContext(r.Context())
	tr := s.Translator()
	state := dashRebalanceState{
		TargetsOverride: true,
		InvestmentsRaw:  dashRebalanceFormValue(r, "investments_pct"),
		BondsRaw:        dashRebalanceFormValue(r, "bonds_pct"),
		CashRaw:         dashRebalanceFormValue(r, "cash_pct"),
	}
	rawValues := []string{state.InvestmentsRaw, state.BondsRaw, state.CashRaw}
	parsed := [3]decimal.Decimal{}
	parseFailed := false
	for i, raw := range rawValues {
		d, err := decimal.NewFromString(raw)
		if err != nil {
			parseFailed = true
			break
		}
		parsed[i] = d
	}
	status := http.StatusOK
	switch {
	case parseFailed:
		state.HasError = true
		state.ErrorMsg = tr.Translate(lang, "dashboard.rebalance_error_invalid")
		status = http.StatusUnprocessableEntity
	case parsed[0].IsNegative() || parsed[1].IsNegative() || parsed[2].IsNegative():
		state.HasError = true
		state.ErrorMsg = tr.Translate(lang, "dashboard.rebalance_error_negative")
		status = http.StatusUnprocessableEntity
	default:
		sum := parsed[0].Add(parsed[1]).Add(parsed[2])
		if !sum.Equal(money.Hundred) {
			state.HasError = true
			state.ErrorMsg = tr.Translate(lang, "dashboard.rebalance_error_sum", "sum", sum.String())
			status = http.StatusUnprocessableEntity
		} else {
			update := db.TargetAllocationUpdate{
				InvestmentsPct: parsed[0],
				BondsPct:       parsed[1],
				CashPct:        parsed[2],
			}
			if err := ensureSettingsTable(r, mgr); err != nil {
				writeJSONDetail(w, http.StatusInternalServerError, err.Error())
				return
			}
			if mgr != nil {
				if err := mgr.WithQueries(func(q *sqlcdb.Queries) error {
					_, err := db.SaveTargetAllocationSettings(r.Context(), q, update)
					return err
				}); err != nil {
					writeJSONDetail(w, http.StatusUnprocessableEntity, err.Error())
					return
				}
				mgr.NotifyWrite()
			}
			state.TargetsOverride = false
			state.Saved = true
		}
	}
	data, err := dashDashboardData(s, mgr, r, currency, asOf, asOfRaw, state)
	if err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.RenderPageOrPartial(w, r, "dashboard", "rebalance_panel", data, status)
}

func dashHandleRebalancePreview(s *Server, mgr *db.DBManager, w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		writeJSONDetail(w, http.StatusBadRequest, err.Error())
		return
	}
	currency, asOf, asOfRaw, err := dashRebalanceRequestParams(r, s.nowTime())
	if err != nil {
		writeJSONDetail(w, http.StatusBadRequest, err.Error())
		return
	}
	state := dashRebalanceState{NewCashRaw: dashRebalanceFormValue(r, "new_cash")}
	data, err := dashDashboardData(s, mgr, r, currency, asOf, asOfRaw, state)
	if err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	status := http.StatusOK
	if view, ok := data["Dashboard"].(dashDashboardView); ok && view.Rebalance.HasError {
		status = http.StatusUnprocessableEntity
	}
	s.RenderPageOrPartial(w, r, "dashboard", "rebalance_panel", data, status)
}
