package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"pingfin/internal/config"
	"pingfin/internal/db"
)

const testPageSrc = `{{define "content"}}<p>{{t "dashboard.net_worth_ccy" "ccy" .Ccy}}|{{t "nav.dashboard"}}</p>{{end}}
{{define "head_extra"}}<meta name="test-head" content="1">{{end}}
{{define "scripts"}}<script>window.empty = {{t "dashboard.chart_empty" | tojson}};</script>{{end}}`

func testTemplates(t *testing.T) *Templates {
	t.Helper()
	translator := mustTranslator(t)
	ts, err := NewTemplates(translator, "9.9.9-test")
	if err != nil {
		t.Fatalf("NewTemplates: %v", err)
	}
	if err := ts.ParsePage("testpage", testPageSrc); err != nil {
		t.Fatalf("ParsePage: %v", err)
	}
	return ts
}

func langRequest(lang string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	return req.WithContext(contextWithLang(req.Context(), lang))
}

func TestBasePageRenderEN(t *testing.T) {
	t.Parallel()
	ts := testTemplates(t)
	req := langRequest("en")
	rec := httptest.NewRecorder()
	data := map[string]any{"Ccy": "PLN", "Title": "Dash"}
	if err := ts.RenderPageOrPartial(rec, req, "testpage", "content", data, http.StatusOK); err != nil {
		t.Fatalf("render: %v", err)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`<html lang="en">`, `<title>Dash</title>`,
		"/static/css/tokens.css?v=9.9.9-test", "/static/css/app.css?v=9.9.9-test",
		"Net Worth (PLN)", "Dashboard", "Sync data",
		`<meta name="test-head" content="1">`,
		`window.empty = "No Net Worth history recorded yet.";`,
		`aria-current="page"`, "v9.9.9-test",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("body missing %q\n---\n%s", want, body)
		}
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
}

func TestBasePageRenderPLAndHtmxPartial(t *testing.T) {
	t.Parallel()
	ts := testTemplates(t)

	// Full page in Polish.
	req := langRequest("pl")
	rec := httptest.NewRecorder()
	if err := ts.RenderPageOrPartial(rec, req, "testpage", "content", map[string]any{"Ccy": "PLN"}, http.StatusOK); err != nil {
		t.Fatalf("render PL: %v", err)
	}
	body := rec.Body.String()
	for _, want := range []string{`<html lang="pl">`, "Wartość netto (PLN)", "Pulpit", "Synchronizuj dane"} {
		if !strings.Contains(body, want) {
			t.Errorf("PL body missing %q", want)
		}
	}
	if strings.Contains(body, "Net Worth (PLN)") {
		t.Errorf("PL body contains English net worth")
	}

	// HTMX: partial (content define) only, no full html shell.
	htmxReq := langRequest("en")
	htmxReq.Header.Set("HX-Request", "true")
	rec = httptest.NewRecorder()
	if err := ts.RenderPageOrPartial(rec, htmxReq, "testpage", "content", map[string]any{"Ccy": "USD"}, http.StatusAccepted); err != nil {
		t.Fatalf("render HTMX partial: %v", err)
	}
	body = rec.Body.String()
	if strings.Contains(body, "<html") || !strings.Contains(body, "Net Worth (USD)") {
		t.Fatalf("HTMX partial body = %q", body)
	}
	if rec.Code != http.StatusAccepted {
		t.Fatalf("HTMX partial status = %d, want 202", rec.Code)
	}
}

// TestAllTemplatesParseEagerly registers every production page exactly
// as cmd/pingfin does and forces all lazy parses, so template syntax
// errors still fail CI even though startup no longer parses eagerly
// (pin-o9af). Rendering with real data is covered by the per-page
// handler tests, which now exercise the same lazy first-render path.
func TestAllTemplatesParseEagerly(t *testing.T) {
	t.Parallel()
	mgr, _, err := db.OpenInitialized(filepath.Join(t.TempDir(), "eager.db"))
	if err != nil {
		t.Fatalf("OpenInitialized: %v", err)
	}
	defer func() { _ = mgr.Close() }()
	srv, err := NewServer(config.Config{Bind: "127.0.0.1", Port: 0, DBPath: mgr.Path()}, Options{
		RegisterRoutes: func(s *Server) {
			RegisterInvestmentsRoutes(s, mgr)
			RegisterBondsRoutes(s, mgr)
			RegisterSettingsOpsRoutes(s, mgr)
			RegisterDashboardRoutes(s, mgr)
			RegisterCRUDRoutes(s, mgr)
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	ts := srv.Templates()
	if err := ts.ensureAllParsed(); err != nil {
		t.Fatalf("eager parse: %v", err)
	}
	if len(ts.pages) < 30 {
		t.Fatalf("registered entries = %d, want >= 30 (2 langs x pages+partials)", len(ts.pages))
	}
	for key, entry := range ts.pages {
		tmpl, err := entry.resolve()
		if err != nil {
			t.Fatalf("%s: %v", key, err)
		}
		if tmpl.Lookup(entry.root) == nil {
			t.Errorf("%s: root template %q not defined", key, entry.root)
		}
	}
	for _, name := range []string{"dashboard", "investments", "bonds_index", "crud_accounts", "settings", "ops", "import_bossa", "import_xtb"} {
		for _, lang := range templateLangs {
			entry, ok := ts.pages[templateKey(lang, name)]
			if !ok {
				t.Errorf("missing entry %s/%s", lang, name)
				continue
			}
			tmpl, _ := entry.resolve()
			if tmpl.Lookup("content") == nil {
				t.Errorf("%s/%s: no \"content\" define", lang, name)
			}
		}
	}
}

// TestLazyParseErrorSurfacesAtRender documents the pin-o9af trade-off:
// a syntactically broken page no longer fails registration, but the
// error surfaces on first render (and via ensureAllParsed in CI).
func TestLazyParseErrorSurfacesAtRender(t *testing.T) {
	t.Parallel()
	ts, err := NewTemplates(mustTranslator(t), "test")
	if err != nil {
		t.Fatalf("NewTemplates: %v", err)
	}
	if err := ts.ParsePage("broken", `{{define "content"}}{{if}}{{end}}`); err != nil {
		t.Fatalf("ParsePage (lazy) err = %v, want nil", err)
	}
	if err := ts.ensureAllParsed(); err == nil {
		t.Fatal("ensureAllParsed: want parse error, got nil")
	}
	rec := httptest.NewRecorder()
	if err := ts.RenderPageOrPartial(rec, langRequest("en"), "broken", "", map[string]any{}, http.StatusOK); err == nil {
		t.Fatal("render broken page: want error, got nil")
	}
}

// TestIdenticalSourcesShareParsedSet locks the dedup: pages registered
// with identical sources (CRUD sections) share one parsed set per lang.
func TestIdenticalSourcesShareParsedSet(t *testing.T) {
	t.Parallel()
	ts := testTemplates(t)
	if err := ts.ParsePage("testpage2", testPageSrc); err != nil {
		t.Fatalf("ParsePage2: %v", err)
	}
	a, _ := ts.lookupEntry(langRequest("en"), "testpage", nil)
	b, _ := ts.lookupEntry(langRequest("en"), "testpage2", nil)
	if a.tmpl != b.tmpl {
		t.Error("identical sources: entries do not share the parsed template set")
	}
}

func TestBasePagePrivacyToggleAndPrepaintScript(t *testing.T) {
	t.Parallel()
	ts := testTemplates(t)

	for _, tc := range []struct {
		lang  string
		label string
	}{
		{"en", "Privacy"},
		{"pl", "Prywatność"},
	} {
		req := langRequest(tc.lang)
		rec := httptest.NewRecorder()
		if err := ts.RenderPageOrPartial(rec, req, "testpage", "content", map[string]any{"Ccy": "PLN"}, http.StatusOK); err != nil {
			t.Fatalf("render %s: %v", tc.lang, err)
		}
		body := rec.Body.String()
		for _, want := range []string{
			`localStorage.getItem('pingfin_privacy')==='1'`,
			`document.documentElement.dataset.privacy='on'`,
			`aria-label="` + tc.label + `"`,
			`aria-pressed="false"`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("%s body missing %q", tc.lang, want)
			}
		}
		if got := strings.Count(body, `class="btn btn-sm privacy-toggle"`); got != 2 {
			t.Errorf("%s privacy toggle buttons = %d, want 2", tc.lang, got)
		}
	}
}

func TestBannerPartialLevels(t *testing.T) {
	t.Parallel()
	ts := testTemplates(t)

	req := langRequest("en")
	rec := httptest.NewRecorder()
	data := map[string]any{"Banner": Banner{Level: "bogus", Title: "T", Message: "M", Dismissible: true}}
	if err := ts.RenderPartial(rec, req, "banner", data, http.StatusConflict); err != nil {
		t.Fatalf("render banner: %v", err)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "banner-info") || !strings.Contains(body, "banner-title") {
		t.Fatalf("bogus level banner = %q", body)
	}
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", rec.Code)
	}

	// Standalone partial registered entry via RenderPageOrPartial path:
	// "banner" as partialKey renders the banner entry for HTMX.
	htmxReq := langRequest("en")
	htmxReq.Header.Set("HX-Request", "true")
	rec = httptest.NewRecorder()
	data = map[string]any{"Banner": Banner{Level: "warning", Title: "Warn", Message: "", Dismissible: false}}
	if err := ts.RenderPageOrPartial(rec, htmxReq, "base", "banner", data, http.StatusConflict); err != nil {
		t.Fatalf("render banner via pageOrPartial: %v", err)
	}
	body = rec.Body.String()
	if !strings.Contains(body, "banner-warning") || strings.Contains(body, "banner-dismiss") {
		t.Fatalf("warning banner = %q", body)
	}
	_ = context.Background()
}
