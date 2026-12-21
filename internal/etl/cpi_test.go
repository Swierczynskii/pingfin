package etl

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
)

func makeGUSRow(wartosc string) string {
	return fmt.Sprintf(`{"id-pozycja-1":33617,"id-pozycja-2":6656078,"id-pozycja-3":6902025,"id-sposob-prezentacji-miara":5,"wartosc":%s}`, wartosc)
}

func makeGUSRow2018(wartosc string) string {
	return fmt.Sprintf(`{"id-pozycja-1":33617,"id-pozycja-2":14916914,"id-pozycja-3":6902025,"id-sposob-prezentacji-miara":5,"wartosc":%s}`, wartosc)
}

func makeGUSPayload(rows []string, pageCount int) []byte {
	return []byte(fmt.Sprintf(`{"data":[%s],"page-count":%d}`, strings.Join(rows, ","), pageCount))
}

func TestYearMonthHelpers(t *testing.T) {
	ym, err := ParseYearMonth("2025-03")
	if err != nil || ym != (YearMonth{2025, 3}) {
		t.Fatalf("parse = %v %v", ym, err)
	}
	if ym.String() != "2025-03" || FormatYearMonth(2025, 3) != "2025-03" {
		t.Fatalf("format = %s", ym.String())
	}
	if ShiftYearMonth(ym, 1) != (YearMonth{2025, 4}) ||
		ShiftYearMonth(ym, -3) != (YearMonth{2024, 12}) ||
		ShiftYearMonth(YearMonth{2025, 1}, -1) != (YearMonth{2024, 12}) {
		t.Fatal("shift mismatch")
	}
	months := IterYearMonths(YearMonth{2024, 11}, YearMonth{2025, 2})
	if len(months) != 4 || months[0].String() != "2024-11" || months[3].String() != "2025-02" {
		t.Fatalf("iter = %v", months)
	}
	for _, bad := range []string{"2025-13", "2025-00", "1899-01", "2025/03", "2025-3", "abcd-ef"} {
		if _, err := ParseYearMonth(bad); err == nil {
			t.Errorf("ParseYearMonth(%q) must error", bad)
		}
	}
	if _, err := ParseYearMonth("2025-03"); err != nil {
		t.Error(err)
	}
}

func TestCpiIndexToYoyBps(t *testing.T) {
	cases := []struct {
		in   string
		want int64
	}{
		{"104.9", 490}, {"98.6", -140}, {"100", 0}, {"104.95", 495}, {"100.005", 1},
	}
	for _, c := range cases {
		d, _ := decimal.NewFromString(c.in)
		got, err := CpiIndexToYoyBps(d)
		if err != nil || got != c.want {
			t.Errorf("CpiIndexToYoyBps(%s) = %d %v want %d", c.in, got, err, c.want)
		}
	}
	if _, err := CpiIndexToYoyBps(decimal.Zero); err == nil {
		t.Fatal("zero index must error")
	}
	if _, err := CpiIndexToYoyBps(decimal.NewFromInt(-5)); err == nil {
		t.Fatal("negative index must error")
	}
}

func TestBuildGUSCpiURLParams(t *testing.T) {
	u, err := BuildGUSCpiURL("", 2025, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	parsed, _ := url.Parse(u)
	q := parsed.Query()
	if q.Get("id-zmienna") != "305" || q.Get("id-przekroj") != "736" ||
		q.Get("id-rok") != "2025" || q.Get("id-okres") != "247" || q.Get("lang") != "pl" {
		t.Fatalf("2025 url params = %v", q)
	}
	u26, _ := BuildGUSCpiURL("", 2026, 3, 2)
	p26, _ := url.Parse(u26)
	if p26.Query().Get("id-przekroj") != "1698" || p26.Query().Get("id-okres") != "249" ||
		p26.Query().Get("numer-strony") != "2" {
		t.Fatalf("2026 url params = %v", p26.Query())
	}
	if _, err := BuildGUSCpiURL("", 2025, 13, 0); err == nil {
		t.Fatal("month 13 must error")
	}
}

func TestGUSHTTPFetcherRetryViaHTTPTestServer(t *testing.T) {
	attempts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		if attempts < 3 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write(makeGUSPayload([]string{makeGUSRow("104.9")}, 0))
	}))
	defer srv.Close()

	fetcher := NewGUSHTTPFetcher()
	var sleeps []time.Duration
	fetcher.Sleep = func(d time.Duration) { sleeps = append(sleeps, d) }
	body, err := fetcher.Fetch(context.Background(), srv.URL+"?x=1")
	if err != nil || body == nil {
		t.Fatalf("fetch after retries = %v %v attempts=%d", body, err, attempts)
	}
	if attempts != 3 || len(sleeps) != 2 {
		t.Fatalf("attempts=%d sleeps=%v", attempts, sleeps)
	}

	// 404 -> nil,nil without retries.
	attempts = 0
	srv404 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		attempts++
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv404.Close()
	body, err = fetcher.Fetch(context.Background(), srv404.URL)
	if err != nil || body != nil || attempts != 1 {
		t.Fatalf("404 fetch = %v %v attempts=%d", body, err, attempts)
	}
}

func TestParseAndFetchGUSCpiMonthFilteringAndPagination(t *testing.T) {
	ctx := context.Background()
	noise := `{"id-pozycja-1":1,"id-pozycja-2":6656078,"id-pozycja-3":6902025,"id-sposob-prezentacji-miara":5,"wartosc":999}`
	match := makeGUSRow("104.9")
	fetcher := FetcherFunc(func(_ context.Context, u string) ([]byte, error) {
		parsed, _ := url.Parse(u)
		if parsed.Query().Get("numer-strony") == "0" {
			return makeGUSPayload([]string{noise}, 2), nil
		}
		return makeGUSPayload([]string{noise, match}, 2), nil
	})
	rec, err := FetchGUSCpiMonth(ctx, fetcher, "", 2025, 2)
	if err != nil || rec == nil || rec.YearMonth != "2025-02" || rec.YoyBps != 490 || rec.Notes != "GUS DBW" {
		t.Fatalf("record = %+v %v", rec, err)
	}

	// 2026 COICOP 2018: goods pos 14916914 required.
	fetcher26 := FetcherFunc(func(_ context.Context, _ string) ([]byte, error) {
		// 1999 goods pos must be ignored for 2026.
		return makeGUSPayload([]string{makeGUSRow("104.9"), makeGUSRow2018("103.1")}, 0), nil
	})
	rec, err = FetchGUSCpiMonth(ctx, fetcher26, "", 2026, 1)
	if err != nil || rec == nil || rec.YoyBps != 310 {
		t.Fatalf("2026 record = %+v %v", rec, err)
	}

	// Absent on all pages -> nil.
	empty := FetcherFunc(func(_ context.Context, _ string) ([]byte, error) {
		return makeGUSPayload([]string{noise}, 0), nil
	})
	rec, err = FetchGUSCpiMonth(ctx, empty, "", 2025, 2)
	if err != nil || rec != nil {
		t.Fatalf("absent = %+v %v", rec, err)
	}
}

func TestUpsertCpiRecordsPreservesManualOverrides(t *testing.T) {
	mgr, _ := newTestManager(t)
	q := mgr.Queries()
	ctx := context.Background()
	exec(t, mgr, `INSERT INTO cpi_monthly ("year_month", yoy_bps, notes, updated_at) VALUES
		('2025-01', 510, 'Manual override from GUS PDF', '2025-02-01T00:00:00Z'),
		('2025-02', 450, '', '2025-02-15T00:00:00Z'),
		('2025-03', 480, 'GUS DBW preliminary', '2025-03-15T00:00:00Z')`)
	written, err := UpsertCpiRecords(ctx, q, []GusCpiRecord{
		{YearMonth: "2025-01", YoyBps: 490, Notes: "GUS DBW"},
		{YearMonth: "2025-02", YoyBps: 490, Notes: "GUS DBW"},
		{YearMonth: "2025-03", YoyBps: 495, Notes: "GUS DBW"},
		{YearMonth: "2025-04", YoyBps: 430, Notes: "GUS DBW"},
	}, "2025-05-20T12:00:00Z")
	if err != nil {
		t.Fatal(err)
	}
	if written != 3 {
		t.Fatalf("written = %d want 3 (manual preserved)", written)
	}
	rows, err := q.ListCpiMonthlyAsc(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range rows {
		got = append(got, fmt.Sprintf("%s|%d|%s|%s", r.YearMonth, r.YoyBps, r.Notes, r.UpdatedAt))
	}
	want := []string{
		"2025-01|510|Manual override from GUS PDF|2025-02-01T00:00:00Z",
		"2025-02|490|GUS DBW|2025-05-20T12:00:00Z",
		"2025-03|495|GUS DBW|2025-05-20T12:00:00Z",
		"2025-04|430|GUS DBW|2025-05-20T12:00:00Z",
	}
	if strings.Join(got, ";") != strings.Join(want, ";") {
		t.Fatalf("rows = %v want %v", got, want)
	}
}

func TestResolveDefaultCPIStartMonth(t *testing.T) {
	mgr, _ := newTestManager(t)
	q := mgr.Queries()
	ctx := context.Background()
	ym, err := ResolveDefaultCPIStartMonth(ctx, q)
	if err != nil || ym != (YearMonth{2020, 1}) {
		t.Fatalf("empty = %v %v", ym, err)
	}
	exec(t, mgr, "INSERT INTO accounts (name, broker, account_type) VALUES ('Main','BOSSA','BROKERAGE')")
	exec(t, mgr, "INSERT INTO transactions (account_id, tx_type, trade_date, currency) VALUES (1,'DEPOSIT','2024-06-10','PLN')")
	ym, _ = ResolveDefaultCPIStartMonth(ctx, q)
	if ym != (YearMonth{2024, 6}) {
		t.Fatalf("tx = %v", ym)
	}
	exec(t, mgr, "INSERT INTO bond_purchases (emission_code, series_type, purchase_date, quantity, first_period_rate_bps, margin_bps, early_redemption_fee_minor) VALUES ('EDO0333','EDO','2023-03-15',10,725,125,200)")
	ym, _ = ResolveDefaultCPIStartMonth(ctx, q)
	if ym != (YearMonth{2023, 3}) {
		t.Fatalf("bond = %v", ym)
	}
}

func gusFetcherByPeriod(values map[string]*string, requested *[]string) Fetcher {
	return FetcherFunc(func(_ context.Context, u string) ([]byte, error) {
		*requested = append(*requested, u)
		parsed, _ := url.Parse(u)
		key := parsed.Query().Get("id-rok") + "/" + parsed.Query().Get("id-okres")
		v, ok := values[key]
		if !ok || v == nil {
			return nil, nil
		}
		row := makeGUSRow(*v)
		if parsed.Query().Get("id-rok") == "2026" {
			row = makeGUSRow2018(*v)
		}
		return makeGUSPayload([]string{row}, 0), nil
	})
}

func strPtr2(s string) *string { return &s }

func TestSyncGusCPIIncrementalLookbackAndPacing(t *testing.T) {
	mgr, _ := newTestManager(t)
	q := mgr.Queries()
	ctx := context.Background()
	exec(t, mgr, "INSERT INTO bond_purchases (emission_code, series_type, purchase_date, quantity, first_period_rate_bps, margin_bps, early_redemption_fee_minor) VALUES ('EDO0135','EDO','2025-01-10',10,655,200,300)")
	exec(t, mgr, "INSERT INTO cpi_monthly (\"year_month\", yoy_bps, notes) VALUES ('2025-03', 505, 'Custom override')")

	values := map[string]*string{
		"2025/247": strPtr2("104.9"), "2025/248": strPtr2("104.9"),
		"2025/249": strPtr2("104.9"), "2025/250": strPtr2("104.3"),
		"2025/251": strPtr2("104.0"), "2025/252": nil,
	}
	var requested []string
	var sleeps []time.Duration
	interval := 250 * time.Millisecond
	s1, err := SyncGUSCPI(ctx, q, CPISyncOptions{
		EndMonth:           "2025-06",
		Fetcher:            gusFetcherByPeriod(values, &requested),
		MinRequestInterval: &interval,
		Sleep:              func(d time.Duration) { sleeps = append(sleeps, d) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if s1.Status != "succeeded" || s1.MonthsRequested != 6 || s1.MonthsSkippedUnpublished != 1 || s1.RowsWritten != 4 {
		t.Fatalf("s1 = %+v", s1)
	}
	if len(sleeps) != 5 {
		t.Fatalf("sleeps = %v want 5 pacing pauses", sleeps)
	}

	// Run 2: revisions + lookback starts at 2025-03.
	values["2025/251"] = strPtr2("104.1")
	values["2025/252"] = strPtr2("104.1")
	values["2025/253"] = strPtr2("103.1")
	requested = nil
	s2, err := SyncGUSCPI(ctx, q, CPISyncOptions{
		EndMonth: "2025-07",
		Fetcher:  gusFetcherByPeriod(values, &requested),
	})
	if err != nil {
		t.Fatal(err)
	}
	if s2.Status != "succeeded" || s2.MonthsRequested != 5 || s2.RowsWritten != 4 {
		t.Fatalf("s2 = %+v", s2)
	}
	rows, _ := q.ListCpiMonthlyAsc(ctx)
	var got []string
	for _, r := range rows {
		got = append(got, fmt.Sprintf("%s=%d:%s", r.YearMonth, r.YoyBps, r.Notes))
	}
	want := "2025-01=490:GUS DBW;2025-02=490:GUS DBW;2025-03=505:Custom override;2025-04=430:GUS DBW;2025-05=410:GUS DBW;2025-06=410:GUS DBW;2025-07=310:GUS DBW"
	if strings.Join(got, ";") != want {
		t.Fatalf("rows = %s", strings.Join(got, ";"))
	}
}

func TestSyncGusCPIStopsOn429AndIsolatesErrors(t *testing.T) {
	mgr, _ := newTestManager(t)
	q := mgr.Queries()
	ctx := context.Background()

	f429 := FetcherFunc(func(_ context.Context, u string) ([]byte, error) {
		if strings.Contains(u, "id-okres=247") {
			return makeGUSPayload([]string{makeGUSRow("104.9")}, 0), nil
		}
		if strings.Contains(u, "id-okres=248") {
			return nil, &FetchError{Source: "GUS DBW", URL: u, StatusCode: 429, Err: fmt.Errorf("GUS DBW HTTP error 429")}
		}
		return nil, fmt.Errorf("should have stopped before %s", u)
	})
	s, err := SyncGUSCPI(ctx, q, CPISyncOptions{StartMonth: "2025-01", EndMonth: "2025-04", Fetcher: f429})
	if err != nil {
		t.Fatal(err)
	}
	if s.Status != "partial" || s.MonthsRequested != 2 || s.RowsWritten != 1 || len(s.Errors) != 1 ||
		s.Errors["2025-02"] == "" {
		t.Fatalf("429 summary = %+v", s)
	}

	fDate, err := SyncGUSCPI(ctx, q, CPISyncOptions{
		StartDate: "2025-04-15", EndDate: "2025-04-30",
		Fetcher: FetcherFunc(func(_ context.Context, _ string) ([]byte, error) {
			return makeGUSPayload([]string{makeGUSRow("104.3")}, 0), nil
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	if str(fDate.StartMonth) != "2025-04" || fDate.EndMonth != "2025-04" || fDate.MonthsRequested != 1 {
		t.Fatalf("date bounds = %+v", fDate)
	}

	f500 := FetcherFunc(func(_ context.Context, u string) ([]byte, error) {
		if strings.Contains(u, "id-okres=249") {
			return nil, &FetchError{Source: "GUS DBW", URL: u, StatusCode: 500, Err: fmt.Errorf("GUS DBW HTTP error 500")}
		}
		return makeGUSPayload([]string{makeGUSRow("104.2")}, 0), nil
	})
	s500, err := SyncGUSCPI(ctx, q, CPISyncOptions{StartMonth: "2025-03", EndMonth: "2025-04", Fetcher: f500})
	if err != nil {
		t.Fatal(err)
	}
	if s500.Status != "partial" || s500.MonthsRequested != 2 || s500.RowsWritten != 1 || len(s500.Errors) != 1 {
		t.Fatalf("500 summary = %+v", s500)
	}
}

func TestSyncGusCPISpansCoicopTransition(t *testing.T) {
	mgr, _ := newTestManager(t)
	q := mgr.Queries()
	ctx := context.Background()
	values := map[string]*string{
		"2025/258": strPtr2("104.0"), // 2025-12 COICOP 1999
		"2026/247": strPtr2("103.0"), // 2026-01 COICOP 2018
	}
	var requested []string
	s, err := SyncGUSCPI(ctx, q, CPISyncOptions{
		StartMonth: "2025-12", EndMonth: "2026-01",
		Fetcher: gusFetcherByPeriod(values, &requested),
	})
	if err != nil {
		t.Fatal(err)
	}
	if s.RowsWritten != 2 || s.Status != "succeeded" {
		t.Fatalf("summary = %+v", s)
	}
	if !strings.Contains(requested[0], "id-przekroj=736") || !strings.Contains(requested[1], "id-przekroj=1698") {
		t.Fatalf("urls = %v", requested)
	}
}
