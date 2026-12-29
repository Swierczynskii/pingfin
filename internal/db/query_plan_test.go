package db_test

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"pingfin/internal/db"
	"pingfin/internal/testdb"
)

var hotQueryFiles = []string{"portfolio.sql", "prices.sql", "bonds.sql", "transactions.sql"}

var (
	queryNameLine = regexp.MustCompile(`^-- name: ([A-Za-z0-9_]+) :([a-z]+)$`)
	sqlcParamRef  = regexp.MustCompile(`sqlc\.n?arg\([^)]*\)`)
)

type sqlQuery struct {
	file    string
	name    string
	command string
	body    string
}

func (q sqlQuery) readOnly() bool {
	head := strings.ToUpper(q.body)
	return (q.command == "one" || q.command == "many") &&
		(strings.HasPrefix(head, "SELECT") || strings.HasPrefix(head, "WITH"))
}

func loadQueries(t *testing.T, file string) []sqlQuery {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("queries", file))
	if err != nil {
		t.Fatalf("read %s: %v", file, err)
	}
	var out []sqlQuery
	var cur *sqlQuery
	var body strings.Builder
	flush := func() {
		if cur == nil {
			return
		}
		cur.body = sqlcParamRef.ReplaceAllString(strings.TrimSpace(body.String()), "?")
		out = append(out, *cur)
		cur = nil
		body.Reset()
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if m := queryNameLine.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
			flush()
			cur = &sqlQuery{file: file, name: m[1], command: m[2]}
			continue
		}
		if cur != nil {
			body.WriteString(line)
			body.WriteByte('\n')
		}
	}
	flush()
	return out
}

type planStep struct {
	id     int
	parent int
	detail string
}

type queryPlan struct {
	query sqlQuery
	steps []planStep
}

func (p queryPlan) text() string {
	var b strings.Builder
	for _, s := range p.steps {
		b.WriteString(s.detail)
		b.WriteByte('\n')
	}
	return b.String()
}

func (p queryPlan) targets(verb string) []string {
	var out []string
	for _, s := range p.steps {
		fields := strings.Fields(s.detail)
		if len(fields) >= 2 && fields[0] == verb {
			out = append(out, fields[1])
		}
	}
	sort.Strings(out)
	return out
}

func explainQueryPlan(t *testing.T, handle *sql.DB, q sqlQuery) queryPlan {
	t.Helper()
	args := make([]any, strings.Count(q.body, "?"))
	rows, err := handle.QueryContext(context.Background(), "EXPLAIN QUERY PLAN "+q.body, args...)
	if err != nil {
		t.Fatalf("EXPLAIN QUERY PLAN %s: %v", q.name, err)
	}
	defer func() { _ = rows.Close() }()
	p := queryPlan{query: q}
	for rows.Next() {
		var s planStep
		var notUsed int
		if err := rows.Scan(&s.id, &s.parent, &notUsed, &s.detail); err != nil {
			t.Fatalf("scan plan row for %s: %v", q.name, err)
		}
		p.steps = append(p.steps, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read plan rows for %s: %v", q.name, err)
	}
	if len(p.steps) == 0 {
		t.Fatalf("EXPLAIN QUERY PLAN %s returned no rows", q.name)
	}
	return p
}

type queryPlanCase struct {
	name       string
	file       string
	wantSearch []string
	wantScan   []string
	wantIndex  []string
	allowTemp  bool
	allowAuto  bool
	note       string
	todo       string
	current    []string
}

var queryPlanCases = []queryPlanCase{
	{
		name:       "ListPortfolioTransactions",
		file:       "portfolio.sql",
		wantSearch: []string{"a", "t"},
		wantIndex:  []string{"idx_transactions_trade_date"},
	},
	{
		name:       "ListFxRatesUpTo",
		file:       "portfolio.sql",
		wantSearch: []string{"fx_rates"},
		wantIndex:  []string{"COVERING INDEX idx_fx_rates_currency_date_rate"},
	},
	{
		name:       "ListFxRatesRange",
		file:       "portfolio.sql",
		wantSearch: []string{"fx_rates"},
		wantScan:   []string{"c", "currencies"},
		wantIndex:  []string{"COVERING INDEX idx_fx_rates_currency_date_rate"},
		note:       "recursive CTE enumerates distinct currencies, then seeks the covering-index date range per currency",
	},
	{
		name:       "ListLatestFxRatesAsOf",
		file:       "portfolio.sql",
		wantSearch: []string{"fx_rates"},
		wantScan:   []string{"c", "currencies"},
		wantIndex:  []string{"COVERING INDEX idx_fx_rates_currency_date_rate"},
		note:       "recursive CTE enumerates distinct currencies, then seeks the latest covering-index row per currency",
	},
	{
		name:       "ListMarketPriceHistoryRangeForInstrument",
		file:       "portfolio.sql",
		wantSearch: []string{"market_prices"},
		wantIndex:  []string{"COVERING INDEX idx_market_prices_inst_date_close"},
	},
	{
		name:       "GetLatestMarketPriceAsOfForInstrument",
		file:       "portfolio.sql",
		wantSearch: []string{"market_prices"},
		wantIndex:  []string{"COVERING INDEX idx_market_prices_inst_date_close"},
	},
	{
		name:       "GetLatestManualPriceAsOfForInstrument",
		file:       "portfolio.sql",
		wantSearch: []string{"manual_prices"},
		wantIndex:  []string{"idx_manual_prices_instrument_date"},
	},
	{
		name:       "ListManualPriceHistoryRangeForInstrument",
		file:       "portfolio.sql",
		wantSearch: []string{"manual_prices"},
		wantIndex:  []string{"idx_manual_prices_instrument_date"},
	},
	{
		name:       "ListMarketPriceHistoryRangeForInstruments",
		file:       "portfolio.sql",
		wantSearch: []string{"mp"},
		wantScan:   []string{"j"},
		wantIndex:  []string{"COVERING INDEX idx_market_prices_inst_date_close"},
		note:       "json_each virtual table drives per-instrument covering-index range scans on market_prices with no temp sort",
	},
	{
		name:       "ListManualPriceHistoryRangeForInstruments",
		file:       "portfolio.sql",
		wantSearch: []string{"mp"},
		wantScan:   []string{"j"},
		wantIndex:  []string{"idx_manual_prices_instrument_date"},
		note:       "json_each virtual table drives per-instrument index range scans on manual_prices with no temp sort",
	},
	{
		name:       "ListLatestMarketPricesAsOfForInstruments",
		file:       "portfolio.sql",
		wantSearch: []string{"mp", "mp2"},
		wantScan:   []string{"j"},
		wantIndex:  []string{"idx_market_prices_inst_date_close"},
		note:       "json_each virtual table drives per-instrument index seeks for carry-forward market price seeds including source",
	},
	{
		name:       "ListLatestManualPricesAsOfForInstruments",
		file:       "portfolio.sql",
		wantSearch: []string{"mp", "mp2"},
		wantScan:   []string{"j"},
		wantIndex:  []string{"idx_manual_prices_instrument_date"},
		note:       "json_each virtual table drives per-instrument index seeks for carry-forward manual price seeds",
	},
	{
		name:       "ListMarketPriceSourcesForPairs",
		file:       "portfolio.sql",
		wantSearch: []string{"mp"},
		wantScan:   []string{"j"},
		wantIndex:  []string{"idx_market_prices_inst_date_close"},
		note:       "json_each virtual table drives index lookups to resolve source for market tail rows only",
	},
	{
		name:      "ListMarketSplitsUpTo",
		file:      "portfolio.sql",
		wantScan:  []string{"market_splits"},
		wantIndex: []string{"sqlite_autoindex_market_splits_1"},
		note:      "market_splits is small; the PK scan keeps ORDER BY instrument_id, split_date index-ordered without a temp sort",
	},
	{
		name:       "GetLatestEffectivePricesAsOf",
		file:       "prices.sql",
		wantSearch: []string{"mk", "mk2", "mp", "mp2"},
		wantScan:   []string{"i"},
		wantIndex:  []string{"idx_manual_prices_instrument_date", "idx_market_prices_inst_date_close"},
		allowTemp:  true,
		note:       "drives from instruments with per-instrument index seeks on manual_prices and market_prices; temp B-tree is solely for ORDER BY on the tiny instruments result set",
	},
	{
		name:       "GetLatestMarketPriceDateAsOf",
		file:       "prices.sql",
		wantSearch: []string{"market_prices"},
		wantIndex:  []string{"COVERING INDEX idx_market_prices_date"},
	},
	{
		name:      "ListBondPurchases",
		file:      "bonds.sql",
		wantScan:  []string{"bond_purchases"},
		wantIndex: []string{"idx_bond_purchases_date"},
		note:      "bond_purchases is small; the index scan keeps ORDER BY purchase_date, id index-ordered without a temp sort",
	},
	{
		name:       "GetBondPurchase",
		file:       "bonds.sql",
		wantSearch: []string{"bond_purchases"},
		wantIndex:  []string{"INTEGER PRIMARY KEY"},
	},
	{
		name:      "ListBondRedemptions",
		file:      "bonds.sql",
		wantScan:  []string{"bond_redemptions"},
		allowTemp: true,
		note:      "bond_redemptions is small and has no global redemption_date index; the full scan plus temp sort is acceptable",
	},
	{
		name:       "ListBondRedemptionsByLot",
		file:       "bonds.sql",
		wantSearch: []string{"bond_redemptions"},
		wantIndex:  []string{"idx_bond_redemptions_lot_date"},
	},
	{
		name:       "GetBondRedemption",
		file:       "bonds.sql",
		wantSearch: []string{"bond_redemptions"},
		wantIndex:  []string{"INTEGER PRIMARY KEY"},
	},
	{
		name:      "ListBondPeriodRates",
		file:      "bonds.sql",
		wantScan:  []string{"bond_period_rates"},
		wantIndex: []string{"sqlite_autoindex_bond_period_rates_1"},
		note:      "bond_period_rates is small; the PK scan keeps ORDER BY lot_id, period_no index-ordered without a temp sort",
	},
	{
		name:       "GetBondPeriodRates",
		file:       "bonds.sql",
		wantSearch: []string{"bond_period_rates"},
		wantIndex:  []string{"sqlite_autoindex_bond_period_rates_1"},
	},
	{
		name:       "ListBondPurchasesPage",
		file:       "bonds.sql",
		wantSearch: []string{"r"},
		wantScan:   []string{"bp"},
		wantIndex:  []string{"idx_bond_redemptions_lot_date"},
		note:       "bond_purchases is small and the optional filters cannot be indexed; each correlated redemption SUM seeks idx_bond_redemptions_lot_date",
	},
	{
		name:       "ListBondPurchasesPageSorted",
		file:       "bonds.sql",
		wantSearch: []string{"r"},
		wantScan:   []string{"CONSTANT", "_sort", "bp"},
		wantIndex:  []string{"idx_bond_redemptions_lot_date"},
		allowTemp:  true,
		note:       "dynamic user-chosen sort on small bond_purchases table uses a temp B-tree only when explicit sorting is requested",
	},
	{
		name:       "CountBondPurchasesPage",
		file:       "bonds.sql",
		wantSearch: []string{"r"},
		wantScan:   []string{"bp"},
		wantIndex:  []string{"idx_bond_redemptions_lot_date"},
		note:       "bond_purchases is small and the optional filters cannot be indexed; each correlated redemption SUM seeks idx_bond_redemptions_lot_date",
	},
	{
		name:       "ListBondRedemptionsPage",
		file:       "bonds.sql",
		wantSearch: []string{"bp"},
		wantScan:   []string{"r"},
		wantIndex:  []string{"idx_bond_redemptions_lot_date"},
		allowTemp:  true,
		note:       "bond_redemptions is small; the index scan plus temp sort for ORDER BY redemption_date DESC is acceptable",
	},
	{
		name:       "ListBondRedemptionsPageFiltered",
		file:       "bonds.sql",
		wantSearch: []string{"bp"},
		wantScan:   []string{"CONSTANT", "_sort", "r"},
		allowTemp:  true,
		note:       "filtered/sorted bond redemptions page on small bond_redemptions table",
	},
	{
		name:      "CountBondRedemptionsPage",
		file:      "bonds.sql",
		wantScan:  []string{"bond_redemptions"},
		wantIndex: []string{"COVERING INDEX idx_bond_redemptions_lot_date"},
		note:      "unfiltered COUNT(*) is answered by a covering index scan of the small bond_redemptions table",
	},
	{
		name:       "CountBondRedemptionsPageFiltered",
		file:       "bonds.sql",
		wantSearch: []string{"bp"},
		wantScan:   []string{"r"},
		note:       "filtered COUNT(*) joins bond_purchases on PK for emission code search",
	},
	{
		name:       "GetTransaction",
		file:       "transactions.sql",
		wantSearch: []string{"a", "i", "t"},
		wantIndex:  []string{"INTEGER PRIMARY KEY"},
	},
	{
		name:       "ListTransactionsPage",
		file:       "transactions.sql",
		wantSearch: []string{"a", "i"},
		wantScan:   []string{"t"},
		wantIndex:  []string{"idx_transactions_trade_date"},
		note:       "paged list has no selective filter; the backward index scan stops after LIMIT rows and needs no temp sort",
	},
	{
		name:       "ListTransactionsPageSorted",
		file:       "transactions.sql",
		wantSearch: []string{"i", "t"},
		wantScan:   []string{"CONSTANT", "_sort", "a"},
		allowTemp:  true,
		note:       "dynamic user-chosen sort on transactions page uses a temp B-tree only when explicit sorting is requested",
	},
	{
		name:       "CountTransactionsPage",
		file:       "transactions.sql",
		wantSearch: []string{"i", "t"},
		wantScan:   []string{"a"},
		wantIndex:  []string{"idx_transactions_account_date"},
		note:       "unfiltered COUNT(*) walks the tiny accounts index and seeks transactions per account instead of scanning the transactions table",
	},
}

func TestQueryPlans(t *testing.T) {
	ctx := context.Background()
	path, err := testdb.CreateIn(ctx, t.TempDir())
	if err != nil {
		t.Fatalf("seed test database: %v", err)
	}
	mgr, err := db.Open(path)
	if err != nil {
		t.Fatalf("open seeded database: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })
	scaleHotTables(t, mgr.DB())
	if _, err := mgr.DB().ExecContext(ctx, "ANALYZE"); err != nil {
		t.Fatalf("ANALYZE: %v", err)
	}

	readQueries := map[string]sqlQuery{}
	for _, file := range hotQueryFiles {
		for _, q := range loadQueries(t, file) {
			if !q.readOnly() {
				continue
			}
			if prev, dup := readQueries[q.name]; dup {
				t.Fatalf("duplicate query name %s in %s and %s", q.name, prev.file, q.file)
			}
			readQueries[q.name] = q
		}
	}

	plans := make([]queryPlan, 0, len(queryPlanCases))
	notes := map[string]string{}
	todos := map[string]string{}
	covered := map[string]bool{}
	for _, c := range queryPlanCases {
		q, ok := readQueries[c.name]
		if !ok {
			t.Errorf("%s: no read query with that name in %s", c.name, c.file)
			continue
		}
		if q.file != c.file {
			t.Errorf("%s: declared in %s but defined in %s", c.name, c.file, q.file)
			continue
		}
		covered[c.name] = true
		if c.note != "" {
			notes[c.name] = c.note
		}
		if c.todo != "" {
			todos[c.name] = c.todo
		}
		p := explainQueryPlan(t, mgr.DB(), q)
		plans = append(plans, p)
		assertQueryPlan(t, c, p)
	}
	for name, q := range readQueries {
		if !covered[name] {
			t.Errorf("read query %s (%s) has no EXPLAIN QUERY PLAN check", name, q.file)
		}
	}

	logPlanSummary(t, plans, notes, todos)
}

func TestFXAndEarliestDateQueryPlansWithoutAnalyze(t *testing.T) {
	ctx := context.Background()
	path, err := testdb.CreateIn(ctx, t.TempDir())
	if err != nil {
		t.Fatalf("seed test database: %v", err)
	}
	mgr, err := db.Open(path)
	if err != nil {
		t.Fatalf("open seeded database: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })
	scaleHotTables(t, mgr.DB())
	var statTables int
	if err := mgr.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'sqlite_stat1'").Scan(&statTables); err != nil {
		t.Fatalf("inspect sqlite_stat1: %v", err)
	}
	if statTables != 0 {
		t.Fatalf("sqlite_stat1 tables = %d, want 0", statTables)
	}
	readQueries := map[string]sqlQuery{}
	for _, file := range []string{"portfolio.sql", "fx_rates.sql"} {
		for _, q := range loadQueries(t, file) {
			if !q.readOnly() {
				continue
			}
			if prev, dup := readQueries[q.name]; dup {
				t.Fatalf("duplicate query name %s in %s and %s", q.name, prev.file, q.file)
			}
			readQueries[q.name] = q
		}
	}
	cases := []queryPlanCase{
		{
			name:      "ListFxRatesUpTo",
			file:      "portfolio.sql",
			wantScan:  []string{"fx_rates"},
			wantIndex: []string{"COVERING INDEX idx_fx_rates_currency_date_rate"},
			note:      "without sqlite_stat1 the planner scans the covering index instead of skip-scanning ANY(currency)",
		},
		{
			name:       "ListFxRatesRange",
			file:       "portfolio.sql",
			wantSearch: []string{"fx_rates"},
			wantScan:   []string{"c", "currencies"},
			wantIndex:  []string{"COVERING INDEX idx_fx_rates_currency_date_rate"},
			note:       "recursive CTE enumerates distinct currencies, then seeks the covering-index date range per currency",
		},
		{
			name:       "ListLatestFxRatesAsOf",
			file:       "portfolio.sql",
			wantSearch: []string{"fx_rates"},
			wantScan:   []string{"c", "currencies"},
			wantIndex:  []string{"COVERING INDEX idx_fx_rates_currency_date_rate"},
			note:       "recursive CTE enumerates distinct currencies, then seeks the latest covering-index row per currency",
		},
		{
			name:      "GetMinTransactionTradeDate",
			file:      "fx_rates.sql",
			wantScan:  []string{"transactions"},
			wantIndex: []string{"COVERING INDEX idx_transactions_trade_date"},
			note:      "global earliest trade date is an index-ordered covering scan",
		},
		{
			name:      "GetMinCashBalanceDate",
			file:      "fx_rates.sql",
			wantScan:  []string{"cash_balances"},
			wantIndex: []string{"COVERING INDEX idx_cash_balances_date"},
			note:      "global earliest cash balance date is an index-ordered covering scan",
		},
		{
			name:      "GetMinBondPurchaseDate",
			file:      "fx_rates.sql",
			wantScan:  []string{"bond_purchases"},
			wantIndex: []string{"COVERING INDEX idx_bond_purchases_date"},
			note:      "global earliest bond purchase date is an index-ordered covering scan",
		},
	}
	for _, c := range cases {
		q, ok := readQueries[c.name]
		if !ok {
			t.Errorf("%s: no read query with that name in %s", c.name, c.file)
			continue
		}
		if q.file != c.file {
			t.Errorf("%s: declared in %s but defined in %s", c.name, c.file, q.file)
			continue
		}
		p := explainQueryPlan(t, mgr.DB(), q)
		assertQueryPlan(t, c, p)
		if strings.HasPrefix(c.name, "ListFxRates") || c.name == "ListLatestFxRatesAsOf" {
			assertFxRatesCoveringOnly(t, c.name, p)
		}
	}
}

func TestEffectivePricesQueryPlanWithoutAnalyze(t *testing.T) {
	ctx := context.Background()
	path, err := testdb.CreateIn(ctx, t.TempDir())
	if err != nil {
		t.Fatalf("seed test database: %v", err)
	}
	mgr, err := db.Open(path)
	if err != nil {
		t.Fatalf("open seeded database: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })
	scaleHotTables(t, mgr.DB())
	var statTables int
	if err := mgr.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'sqlite_stat1'").Scan(&statTables); err != nil {
		t.Fatalf("inspect sqlite_stat1: %v", err)
	}
	if statTables != 0 {
		t.Fatalf("sqlite_stat1 tables = %d, want 0", statTables)
	}
	var target *sqlQuery
	for _, q := range loadQueries(t, "prices.sql") {
		if q.name == "GetLatestEffectivePricesAsOf" {
			qc := q
			target = &qc
			break
		}
	}
	if target == nil {
		t.Fatal("GetLatestEffectivePricesAsOf not found in prices.sql")
	}
	p := explainQueryPlan(t, mgr.DB(), *target)
	assertQueryPlan(t, queryPlanCase{
		name:       "GetLatestEffectivePricesAsOf",
		file:       "prices.sql",
		wantSearch: []string{"mk", "mk2", "mp", "mp2"},
		wantScan:   []string{"i"},
		wantIndex:  []string{"idx_manual_prices_instrument_date", "sqlite_autoindex_market_prices_1"},
		allowTemp:  true,
		note:       "without sqlite_stat1 the planner still seeks per instrument without GROUP BY or automatic indexes",
	}, p)
	if strings.Contains(p.text(), "GROUP BY") {
		t.Errorf("GetLatestEffectivePricesAsOf: unexpected GROUP BY without ANALYZE\nplan:\n%s", p.text())
	}
}

func assertFxRatesCoveringOnly(t *testing.T, name string, p queryPlan) {
	t.Helper()
	text := p.text()
	for _, s := range p.steps {
		if strings.Contains(s.detail, "fx_rates") && !strings.Contains(s.detail, "USING COVERING INDEX idx_fx_rates_currency_date_rate") {
			t.Errorf("%s: fx_rates access is not covering-index-only: %s\nplan:\n%s", name, s.detail, text)
		}
		if strings.Contains(s.detail, "INDEX ") && !strings.Contains(s.detail, "USING COVERING INDEX idx_fx_rates_currency_date_rate") {
			t.Errorf("%s: non-covering index access: %s\nplan:\n%s", name, s.detail, text)
		}
	}
}

func assertQueryPlan(t *testing.T, c queryPlanCase, p queryPlan) {
	t.Helper()
	text := p.text()
	if got, want := p.targets("SCAN"), c.wantScan; !equalStrings(got, want) {
		t.Errorf("%s: SCAN targets = %v, want %v\nplan:\n%s", c.name, got, want, text)
	}
	searches := p.targets("SEARCH")
	for _, want := range c.wantSearch {
		if !containsString(searches, want) {
			t.Errorf("%s: no SEARCH on %q (searches: %v)\nplan:\n%s", c.name, want, searches, text)
		}
	}
	for _, index := range c.wantIndex {
		if !strings.Contains(text, index) {
			t.Errorf("%s: index %q not used\nplan:\n%s", c.name, index, text)
		}
	}
	if !c.allowTemp && strings.Contains(text, "TEMP B-TREE") {
		t.Errorf("%s: unexpected temp B-tree\nplan:\n%s", c.name, text)
	}
	if !c.allowAuto && strings.Contains(text, "AUTOMATIC") {
		t.Errorf("%s: unexpected automatic index\nplan:\n%s", c.name, text)
	}
	if (len(c.wantScan) > 0 || c.allowTemp || c.allowAuto) && c.note == "" && c.todo == "" {
		t.Errorf("%s: scan/temp/auto-index exceptions require an explanatory note", c.name)
	}
	if c.todo != "" {
		for _, fragment := range c.current {
			if !strings.Contains(text, fragment) {
				t.Errorf("%s: TODO assertion %q no longer matches the plan; tighten the case and remove the TODO (%s)\nplan:\n%s", c.name, fragment, c.todo, text)
			}
		}
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func containsString(haystack []string, needle string) bool {
	for _, s := range haystack {
		if s == needle {
			return true
		}
	}
	return false
}

func logPlanSummary(t *testing.T, plans []queryPlan, notes map[string]string, todos map[string]string) {
	t.Helper()
	t.Logf("query plan summary (%d hot read queries, ANALYZE on scaled seed)", len(plans))
	t.Logf("%-46s %-6s %-6s %-5s %-5s %s", "QUERY", "SEARCH", "SCAN", "TEMP", "AUTO", "STATUS")
	for _, p := range plans {
		text := p.text()
		status := "ok"
		if strings.Contains(text, "TEMP B-TREE") {
			status = "temp-b-tree"
		}
		if strings.Contains(text, "AUTOMATIC") {
			status = "auto-index"
		}
		if _, pinned := notes[p.query.name]; pinned && status == "ok" {
			status = "pinned"
		}
		if _, todo := todos[p.query.name]; todo {
			status = "TODO"
		}
		t.Logf("%-46s %-6d %-6d %-5t %-5t %s",
			p.query.name,
			len(p.targets("SEARCH")),
			len(p.targets("SCAN")),
			strings.Contains(text, "TEMP B-TREE"),
			strings.Contains(text, "AUTOMATIC"),
			status,
		)
	}
	for _, p := range plans {
		if note := notes[p.query.name]; note != "" {
			t.Logf("note %s: %s", p.query.name, note)
		}
	}
	for _, p := range plans {
		if todo := todos[p.query.name]; todo != "" {
			t.Logf("TODO %s: %s", p.query.name, todo)
		}
	}
	for _, p := range plans {
		t.Logf("--- %s (%s) ---", p.query.name, p.query.file)
		for _, s := range p.steps {
			t.Logf("  [%3d/%3d] %s", s.id, s.parent, s.detail)
		}
	}
}

func scaleHotTables(t *testing.T, handle *sql.DB) {
	t.Helper()
	ctx := context.Background()
	tx, err := handle.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin seed scaling: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := tx.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("scale seed: %v", err)
		}
	}
	start := time.Date(2022, 1, 3, 0, 0, 0, 0, time.UTC)
	day := func(offset int) string { return start.AddDate(0, 0, offset).Format("2006-01-02") }

	const days = 400
	for inst := int64(1); inst <= 10; inst++ {
		for i := 0; i < days; i++ {
			exec(`INSERT INTO market_prices (instrument_id, price_date, close_micros, currency, source)
				VALUES (?, ?, ?, 'PLN', 'YFINANCE') ON CONFLICT DO NOTHING`,
				inst, day(i), 1_000_000+inst*10_000+int64(i))
		}
		for i := 0; i < 20; i++ {
			exec(`INSERT INTO manual_prices (instrument_id, price_date, price_micros, currency)
				VALUES (?, ?, ?, 'PLN') ON CONFLICT DO NOTHING`,
				inst, day(i*20), 2_000_000+int64(i))
		}
	}
	for _, currency := range []string{"USD", "EUR", "GBP", "CHF"} {
		for i := 0; i < days; i++ {
			exec(`INSERT INTO fx_rates (rate_date, currency, rate_e6, table_no, source)
				VALUES (?, ?, ?, '001/A/NBP/2024', 'NBP') ON CONFLICT DO NOTHING`,
				day(i), currency, 4_000_000+int64(i))
		}
	}
	for i := 0; i < 3000; i++ {
		exec(`INSERT INTO transactions (account_id, instrument_id, tx_type, trade_date, currency)
			VALUES (?, ?, 'BUY', ?, 'PLN')`,
			int64(i%8+1), int64(i%10+1), day(i%days))
	}
	var lots []int64
	for i := 0; i < 200; i++ {
		var id int64
		if err := tx.QueryRowContext(ctx, `INSERT INTO bond_purchases (
				account_id, emission_code, series_type, purchase_date, quantity,
				purchase_price_minor, tax_wrapper, first_period_rate_bps, margin_bps,
				early_redemption_fee_minor)
			VALUES (2, ?, 'EDO', ?, 10, 10000, 'IKE', 500, 100, 0) RETURNING id`,
			fmt.Sprintf("EDO%04d", i), day(i)).Scan(&id); err != nil {
			t.Fatalf("scale bond purchases: %v", err)
		}
		lots = append(lots, id)
	}
	for i, id := range lots {
		exec(`INSERT INTO bond_redemptions (lot_id, redemption_date, redemption_type, quantity)
			VALUES (?, ?, 'EARLY', 1)`, id, day(i))
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit seed scaling: %v", err)
	}
}
