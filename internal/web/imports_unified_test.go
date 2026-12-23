package web

import (
	"bytes"
	"context"
	"html"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"pingfin/internal/db"
	"pingfin/internal/etl"
	"pingfin/internal/imports/testxlsx"
)

type unifiedTestFile struct {
	field    string
	filename string
	content  []byte
}

type unifiedWebEnv struct {
	t       *testing.T
	handler http.Handler
	mgr     *db.DBManager
	runner  *fakeRunner
	lang    string
	status  etl.Status
}

func newUnifiedWebEnv(t *testing.T) *unifiedWebEnv {
	t.Helper()
	path := filepath.Join(t.TempDir(), "pingfin.db")
	mgr, _, err := db.OpenInitialized(path)
	if err != nil {
		t.Fatalf("OpenInitialized: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })
	env := &unifiedWebEnv{t: t, mgr: mgr, runner: &fakeRunner{}, lang: "en"}
	srv, err := NewServer(testConfig(path), Options{
		AppVersion: "test-version",
		DBManager:  mgr,
		LockHeld:   func(string) bool { return false },
		EtlRunner:  env.runner.run,
		StatusFunc: func(context.Context, string) (etl.Status, error) { return env.status, nil },
		UILanguage: func(context.Context) string { return env.lang },
		RegisterRoutes: func(s *Server) {
			RegisterCRUDRoutes(s, mgr)
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	env.handler = srv.Handler()
	return env
}

func (e *unifiedWebEnv) postFiles(target string, files []unifiedTestFile, values url.Values) *httptest.ResponseRecorder {
	e.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for _, f := range files {
		field := f.field
		if field == "" {
			field = "files"
		}
		fw, err := mw.CreateFormFile(field, f.filename)
		if err != nil {
			e.t.Fatal(err)
		}
		if _, err := fw.Write(f.content); err != nil {
			e.t.Fatal(err)
		}
	}
	for k, vs := range values {
		for _, v := range vs {
			if err := mw.WriteField(k, v); err != nil {
				e.t.Fatal(err)
			}
		}
	}
	if err := mw.Close(); err != nil {
		e.t.Fatal(err)
	}
	headers := map[string]string{
		"Content-Type":   mw.FormDataContentType(),
		"HX-Request":     "true",
		"Origin":         "http://127.0.0.1:3000",
		"Sec-Fetch-Site": "same-origin",
	}
	return doRequest(e.handler, http.MethodPost, target, headers, &buf)
}

func (e *unifiedWebEnv) postForm(target string, form url.Values) *httptest.ResponseRecorder {
	e.t.Helper()
	headers := map[string]string{
		"Content-Type":   "application/x-www-form-urlencoded",
		"HX-Request":     "true",
		"Origin":         "http://127.0.0.1:3000",
		"Sec-Fetch-Site": "same-origin",
	}
	return doRequest(e.handler, http.MethodPost, target, headers, strings.NewReader(form.Encode()))
}

func unifiedBossaCSV() []byte {
	lines := []string{
		"Data;Rachunek;Waluta;Tytuł operacji;Wartość",
		"02.01.2025;RACHUNEK 999999;PLN;Przelew do DM BOŚ;5000,00",
		"05.01.2025;RACHUNEK 999999;PLN;Rozliczenie transakcji kupna: KETY (PLKETY000011) KTY 10.000000 x 120.000000 PLN nr 100000000001;-1205,00",
	}
	return []byte(strings.Join(lines, "\n") + "\n")
}

func unifiedXTBWorkbook(t *testing.T) []byte {
	t.Helper()
	f := testxlsx.New()
	defer func() { _ = f.Close() }()
	if err := f.SetSheetName("Sheet1", "Cash Operations"); err != nil {
		t.Fatal(err)
	}
	setRow := func(rowNum int, values []any) {
		for i, v := range values {
			if v == nil {
				continue
			}
			if err := f.SetCellValue("Cash Operations", testxlsx.ColumnLetter(i+1)+strconv.Itoa(rowNum), v); err != nil {
				t.Fatal(err)
			}
		}
	}
	at := func(y int, m time.Month, d, hh, mm int) time.Time {
		return time.Date(y, m, d, hh, mm, 0, 0, time.UTC)
	}
	setRow(1, []any{"Account number", "99900001"})
	setRow(2, []any{"Open Positions"})
	setRow(6, []any{"Type", "Instrument", "Ticker", "Category", "Time", "Amount", "ID", "Comment", "Product", "Position ID"})
	setRow(7, []any{"stock purchase", "Acme Corp", "ACME.US", "STOCK", at(2025, 2, 10, 10, 0), -1000.00, "900000001", "OPEN BUY 5 @ 200.00", "My Trades", "800000001"})
	setRow(8, []any{"Transfer", "", "", "", at(2025, 1, 5, 10, 0), 5000.00, "900000004", "", "", ""})
	buf, err := f.WriteToBuffer()
	if err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func unifiedExtractFilesPayload(t *testing.T, body string) string {
	t.Helper()
	re := regexp.MustCompile(`name="files_payload" value="([^"]*)"`)
	m := re.FindStringSubmatch(body)
	if m == nil || strings.TrimSpace(m[1]) == "" {
		t.Fatalf("files_payload hidden input not found in response")
	}
	return html.UnescapeString(m[1])
}

func TestUnifiedImportPageRendersENAndPL(t *testing.T) {
	env := newUnifiedWebEnv(t)
	rec := doRequest(env.handler, http.MethodGet, "/import", sameOriginHeaders, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /import EN status = %d body %.300s", rec.Code, rec.Body.String())
	}
	enBody := rec.Body.String()
	if !strings.Contains(enBody, "Upload files") || !strings.Contains(enBody, "DM BOŚ (BOSSA CSV)") || !strings.Contains(enBody, "XTB (Excel .xlsx)") {
		t.Errorf("EN /import missing expected content: %.500s", enBody)
	}
	if !strings.Contains(enBody, `name="files" type="file" multiple`) {
		t.Errorf("EN /import missing multi-file input")
	}
	env.lang = "pl"
	rec = doRequest(env.handler, http.MethodGet, "/import", sameOriginHeaders, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /import PL status = %d body %.300s", rec.Code, rec.Body.String())
	}
	plBody := rec.Body.String()
	if !strings.Contains(plBody, "Prześlij pliki") || !strings.Contains(plBody, "BOSSA CSV") {
		t.Errorf("PL /import missing Polish content: %.500s", plBody)
	}
}

func TestUnifiedBossaPreviewCommitAndPriceSync(t *testing.T) {
	env := newUnifiedWebEnv(t)
	csv := unifiedBossaCSV()
	file := unifiedTestFile{field: "files", filename: "bossa.csv", content: csv}

	preview := env.postFiles("/import/preview", []unifiedTestFile{file}, nil)
	if preview.Code != http.StatusOK {
		t.Fatalf("preview status = %d body %.800s", preview.Code, preview.Body.String())
	}
	previewBody := preview.Body.String()
	if strings.Contains(previewBody, "<!DOCTYPE html>") {
		t.Errorf("HTMX preview should render partial only")
	}
	for _, want := range []string{"DM BOŚ (BOSSA CSV)", "KETY", "Preview"} {
		if !strings.Contains(previewBody, want) {
			t.Errorf("preview body missing %q: %.1000s", want, previewBody)
		}
	}
	payload := unifiedExtractFilesPayload(t, previewBody)

	commit := env.postFiles("/import/commit", []unifiedTestFile{file}, nil)
	if commit.Code != http.StatusOK {
		t.Fatalf("commit status = %d body %.800s", commit.Code, commit.Body.String())
	}
	commitBody := commit.Body.String()
	if !strings.Contains(commitBody, "Imported 2 transaction(s)") {
		t.Errorf("commit body missing success banner: %.800s", commitBody)
	}
	if !strings.Contains(commitBody, "Market-data price sync started") {
		t.Errorf("commit body missing price sync notice: %.800s", commitBody)
	}
	var txCount int
	if err := env.mgr.DB().QueryRow("SELECT COUNT(*) FROM transactions WHERE source='BOSSA'").Scan(&txCount); err != nil || txCount != 2 {
		t.Fatalf("BOSSA tx count = %d err=%v, want 2", txCount, err)
	}
	if len(env.runner.calls) != 1 || env.runner.calls[0].jobType != etl.JobPrices || env.runner.calls[0].source != etl.TriggerUI || env.runner.calls[0].dbPath != env.mgr.Path() {
		t.Fatalf("runner calls after commit = %+v", env.runner.calls)
	}

	recommit := env.postForm("/import/commit", url.Values{"files_payload": {payload}})
	if recommit.Code != http.StatusOK {
		t.Fatalf("re-commit status = %d body %.800s", recommit.Code, recommit.Body.String())
	}
	recommitBody := recommit.Body.String()
	if !strings.Contains(recommitBody, "No new transactions imported") || !strings.Contains(recommitBody, "Skipped 2 duplicate(s)") {
		t.Errorf("re-commit body missing no-change banner: %.800s", recommitBody)
	}
	if len(env.runner.calls) != 1 {
		t.Errorf("runner calls after idempotent re-commit = %+v, want 1", env.runner.calls)
	}
	var after int
	if err := env.mgr.DB().QueryRow("SELECT COUNT(*) FROM transactions WHERE source='BOSSA'").Scan(&after); err != nil || after != 2 {
		t.Fatalf("BOSSA tx count after re-commit = %d err=%v, want 2", after, err)
	}
}

func TestUnifiedXTBPreviewCommitAndPriceSync(t *testing.T) {
	env := newUnifiedWebEnv(t)
	workbook := unifiedXTBWorkbook(t)
	file := unifiedTestFile{field: "files", filename: "PLN_xtb_99900001_2025.xlsx", content: workbook}

	preview := env.postFiles("/import/preview", []unifiedTestFile{file}, nil)
	if preview.Code != http.StatusOK {
		t.Fatalf("XTB preview status = %d body %.800s", preview.Code, preview.Body.String())
	}
	previewBody := preview.Body.String()
	for _, want := range []string{"XTB (Excel .xlsx)", "ACME", "99900001"} {
		if !strings.Contains(previewBody, want) {
			t.Errorf("XTB preview body missing %q: %.1000s", want, previewBody)
		}
	}
	payload := unifiedExtractFilesPayload(t, previewBody)

	commit := env.postForm("/import/commit", url.Values{"files_payload": {payload}})
	if commit.Code != http.StatusOK {
		t.Fatalf("XTB commit status = %d body %.800s", commit.Code, commit.Body.String())
	}
	if !strings.Contains(commit.Body.String(), "Imported 2 transaction(s)") {
		t.Errorf("XTB commit body missing success banner: %.800s", commit.Body.String())
	}
	var txCount int
	if err := env.mgr.DB().QueryRow("SELECT COUNT(*) FROM transactions WHERE source='XTB'").Scan(&txCount); err != nil || txCount != 2 {
		t.Fatalf("XTB tx count = %d err=%v, want 2", txCount, err)
	}
	if len(env.runner.calls) != 1 || env.runner.calls[0].jobType != etl.JobPrices {
		t.Fatalf("runner calls = %+v", env.runner.calls)
	}

	recommit := env.postForm("/import/commit", url.Values{"files_payload": {payload}})
	if recommit.Code != http.StatusOK {
		t.Fatalf("XTB re-commit status = %d body %.800s", recommit.Code, recommit.Body.String())
	}
	if !strings.Contains(recommit.Body.String(), "No new transactions imported") {
		t.Errorf("XTB re-commit body missing no-change banner: %.800s", recommit.Body.String())
	}
	if len(env.runner.calls) != 1 {
		t.Errorf("runner calls after idempotent re-commit = %+v, want 1", env.runner.calls)
	}
}

func TestUnifiedCommitSkipsPriceSyncWhenEtlRunning(t *testing.T) {
	env := newUnifiedWebEnv(t)
	lock := etl.NewEtlLock(env.mgr.Path())
	if err := lock.Acquire(); err != nil {
		t.Fatalf("acquire ETL lock: %v", err)
	}
	t.Cleanup(lock.Release)
	file := unifiedTestFile{field: "files", filename: "bossa.csv", content: unifiedBossaCSV()}
	commit := env.postFiles("/import/commit", []unifiedTestFile{file}, nil)
	if commit.Code != http.StatusOK {
		t.Fatalf("commit status = %d body %.800s", commit.Code, commit.Body.String())
	}
	if len(env.runner.calls) != 0 {
		t.Errorf("runner calls = %+v, want none while ETL running", env.runner.calls)
	}
	if !strings.Contains(commit.Body.String(), "price sync skipped") {
		t.Errorf("commit body missing skipped price sync notice: %.800s", commit.Body.String())
	}
}

func TestUnifiedMBankCombinedTradesAndCashPreviewCommit(t *testing.T) {
	env := newUnifiedWebEnv(t)
	trades := []byte("Czas transakcji;Papier;Giełda;K/S;Liczba;Kurs;Waluta;Prowizja;Waluta;Wartość;Waluta\n" +
		"29.12.2025 12:49;IZ0836;WWA-GPW;K;3;990,29;PLN;5,64;PLN;2 970,87;PLN\n")
	cash := []byte("Data operacji;Opis operacji;Kwota operacji;Waluta;Podatek;Papier;Szczegóły\n" +
		"15.01.2026;Dywidenda;180,00;PLN;30,00;CDR;Dywidenda CDR\n")
	files := []unifiedTestFile{
		{field: "files", filename: "mbank_trades.csv", content: trades},
		{field: "files", filename: "mbank_cash.csv", content: cash},
	}
	preview := env.postFiles("/import/preview", files, nil)
	if preview.Code != http.StatusOK {
		t.Fatalf("preview status = %d body %.800s", preview.Code, preview.Body.String())
	}
	previewBody := preview.Body.String()
	for _, want := range []string{"mBank", "IZ0836", "CDR"} {
		if !strings.Contains(previewBody, want) {
			t.Errorf("combined preview missing %q: %.1000s", want, previewBody)
		}
	}
	payload := unifiedExtractFilesPayload(t, previewBody)
	commit := env.postForm("/import/commit", url.Values{"files_payload": {payload}})
	if commit.Code != http.StatusOK {
		t.Fatalf("commit status = %d body %.800s", commit.Code, commit.Body.String())
	}
	var count, accounts int
	if err := env.mgr.DB().QueryRow("SELECT COUNT(*) FROM transactions WHERE source='MBANK'").Scan(&count); err != nil || count != 2 {
		t.Fatalf("MBANK tx count = %d err=%v, want 2", count, err)
	}
	if err := env.mgr.DB().QueryRow("SELECT COUNT(*) FROM accounts WHERE name='mBank eMakler'").Scan(&accounts); err != nil || accounts != 1 {
		t.Fatalf("mBank account count = %d err=%v, want 1", accounts, err)
	}
	if len(env.runner.calls) != 1 || env.runner.calls[0].jobType != etl.JobPrices {
		t.Errorf("runner calls = %+v, want one prices sync", env.runner.calls)
	}
	recommit := env.postForm("/import/commit", url.Values{"files_payload": {payload}})
	if recommit.Code != http.StatusOK || !strings.Contains(recommit.Body.String(), "Skipped 2 duplicate(s)") {
		t.Errorf("combined re-commit status=%d body %.600s", recommit.Code, recommit.Body.String())
	}
	if len(env.runner.calls) != 1 {
		t.Errorf("runner calls after re-commit = %+v, want 1", env.runner.calls)
	}
}

func TestReviewGenericMapperFiltersMixedUploadTarget(t *testing.T) {
	env := newUnifiedWebEnv(t)
	customCSV := []byte("Broker export metadata\nTrade Date;Side;Symbol;Qty;Price;Amount;Fee;Ccy\n2026-01-15;Buy;XYZ;5;20.00;100.00;1.00;PLN\n")
	bossa := unifiedTestFile{field: "files", filename: "bossa.csv", content: unifiedBossaCSV()}
	custom := unifiedTestFile{field: "files", filename: "custom.csv", content: customCSV}

	upload := env.postFiles("/import/preview", []unifiedTestFile{bossa, custom}, nil)
	if upload.Code != http.StatusOK {
		t.Fatalf("mixed preview status = %d body %.800s", upload.Code, upload.Body.String())
	}
	body := upload.Body.String()
	for _, want := range []string{"Unrecognized CSV file", "custom.csv", `name="target_file" value="custom.csv"`, "Trade Date"} {
		if !strings.Contains(body, want) {
			t.Errorf("mixed preview missing %q: %.1200s", want, body)
		}
	}
	payload := unifiedExtractFilesPayload(t, body)
	form := url.Values{
		"files_payload":    {payload},
		"target_file":      {"custom.csv"},
		"date_col":         {"Trade Date"},
		"date_layout":      {"YYYY-MM-DD"},
		"decimal_locale":   {"en"},
		"action_col":       {"Side"},
		"ticker_col":       {"Symbol"},
		"quantity_col":     {"Qty"},
		"unit_price_col":   {"Price"},
		"gross_amount_col": {"Amount"},
		"fee_col":          {"Fee"},
		"currency_col":     {"Ccy"},
		"default_currency": {"PLN"},
		"source_slug":      {"mixed_upload"},
	}
	preview := env.postForm("/import/generic/preview", form)
	if preview.Code != http.StatusOK {
		t.Fatalf("generic preview status = %d body %.800s", preview.Code, preview.Body.String())
	}
	previewBody := preview.Body.String()
	if !strings.Contains(previewBody, "XYZ") {
		t.Errorf("generic preview missing target row: %.1200s", previewBody)
	}
	if strings.Contains(previewBody, "KETY") {
		t.Errorf("generic preview should not include BOSSA rows: %.1200s", previewBody)
	}
	commit := env.postForm("/import/generic/commit", form)
	if commit.Code != http.StatusOK {
		t.Fatalf("generic commit status = %d body %.800s", commit.Code, commit.Body.String())
	}
	var customCount, bossaCount int
	if err := env.mgr.DB().QueryRow("SELECT COUNT(*) FROM transactions WHERE source='MIXED_UPLOAD'").Scan(&customCount); err != nil || customCount != 1 {
		t.Fatalf("MIXED_UPLOAD tx count = %d err=%v, want 1", customCount, err)
	}
	if err := env.mgr.DB().QueryRow("SELECT COUNT(*) FROM transactions WHERE source='BOSSA'").Scan(&bossaCount); err != nil || bossaCount != 0 {
		t.Fatalf("BOSSA tx count = %d err=%v, want 0", bossaCount, err)
	}
}

func TestUnifiedPreviewUnrecognizedCSVShowsSamples(t *testing.T) {
	env := newUnifiedWebEnv(t)
	csv := []byte("Custom Date;Custom Value;Memo\n2026-01-02;100;hello\n2026-01-03;200;world\n")
	file := unifiedTestFile{field: "files", filename: "unknown.csv", content: csv}
	preview := env.postFiles("/import/preview", []unifiedTestFile{file}, nil)
	if preview.Code != http.StatusOK {
		t.Fatalf("preview status = %d body %.800s", preview.Code, preview.Body.String())
	}
	body := preview.Body.String()
	for _, want := range []string{"Unrecognized CSV file", "Custom Date", "hello"} {
		if !strings.Contains(body, want) {
			t.Errorf("unrecognized body missing %q: %.1000s", want, body)
		}
	}
}
