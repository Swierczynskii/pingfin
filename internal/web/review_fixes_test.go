package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"pingfin/internal/imports"
)

func TestReviewGenericPresetSavedOnlyOnCommitAndEditFlow(t *testing.T) {
	env := newUnifiedWebEnv(t)
	csv := []byte("Custom Date;Custom Value;Memo\n2026-01-02;100;hello\n")
	file := unifiedTestFile{field: "files", filename: "unknown.csv", content: csv}
	preview := env.postFiles("/import/preview", []unifiedTestFile{file}, nil)
	if preview.Code != 200 {
		t.Fatalf("unrecognized preview status = %d body %.300s", preview.Code, preview.Body.String())
	}
	payload := unifiedExtractFilesPayload(t, preview.Body.String())
	form := url.Values{
		"files_payload":    {payload},
		"date_col":         {"Custom Date"},
		"date_layout":      {"auto"},
		"decimal_locale":   {"auto"},
		"default_currency": {"PLN"},
		"default_tx_type":  {"DEPOSIT"},
		"net_amount_col":   {"Custom Value"},
		"preset_id":        {"custom_test_preset"},
		"preset_name":      {"Test Preset"},
		"broker_name":      {"Test Broker"},
		"source_slug":      {"TEST_BROKER"},
		"save_preset":      {"1"},
	}
	genericPreview := env.postForm("/import/generic/preview", form)
	if genericPreview.Code != 200 {
		t.Fatalf("generic preview status = %d body %.800s", genericPreview.Code, genericPreview.Body.String())
	}
	body := genericPreview.Body.String()
	if !strings.Contains(body, `name="date_col"`) {
		t.Error("generic preview should keep mapper form editable")
	}
	if !strings.Contains(body, `name="save_preset" value="1"`) {
		t.Error("generic preview commit form should preserve save_preset")
	}
	loaded, err := imports.LoadCustomProfiles(context.Background(), env.mgr.Queries())
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded) != 0 {
		t.Fatalf("preview must not persist presets: %+v", loaded)
	}
	commitPayload := unifiedExtractFilesPayload(t, body)
	commitForm := url.Values{}
	for k, v := range form {
		commitForm[k] = append([]string(nil), v...)
	}
	commitForm.Set("files_payload", commitPayload)
	failForm := url.Values{}
	for k, v := range commitForm {
		failForm[k] = append([]string(nil), v...)
	}
	failForm.Set("account_id", "999999")
	failed := env.postForm("/import/generic/commit", failForm)
	if failed.Code == 200 {
		t.Fatalf("commit with invalid account should fail, body %.400s", failed.Body.String())
	}
	loaded, err = imports.LoadCustomProfiles(context.Background(), env.mgr.Queries())
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded) != 0 {
		t.Fatalf("failed commit must not persist presets: %+v", loaded)
	}
	commit := env.postForm("/import/generic/commit", commitForm)
	if commit.Code != 200 || !strings.Contains(commit.Body.String(), "Imported 1 transaction(s)") {
		t.Fatalf("generic commit status=%d body %.800s", commit.Code, commit.Body.String())
	}
	loaded, err = imports.LoadCustomProfiles(context.Background(), env.mgr.Queries())
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded) != 1 || loaded[0].ID != "custom_test_preset" {
		t.Fatalf("commit should persist preset: %+v", loaded)
	}
}

func TestReviewPresetHTMXPartialAndDeleteForm(t *testing.T) {
	env := newUnifiedWebEnv(t)
	form := url.Values{
		"date_col":         {"Date"},
		"net_amount_col":   {"Amount"},
		"default_tx_type":  {"DEPOSIT"},
		"date_layout":      {"auto"},
		"decimal_locale":   {"auto"},
		"default_currency": {"PLN"},
		"preset_id":        {"custom_html_preset"},
		"preset_name":      {"HTML Preset"},
		"broker_name":      {"Test Broker"},
		"source_slug":      {"TEST_BROKER"},
	}
	saved := env.postForm("/import/profiles", form)
	if saved.Code != 200 {
		t.Fatalf("save status = %d body %.300s", saved.Code, saved.Body.String())
	}
	savedBody := saved.Body.String()
	if strings.Contains(savedBody, "<!DOCTYPE html>") {
		t.Error("HTMX preset save returned full page")
	}
	if !strings.Contains(savedBody, `hx-post="/import/profiles/custom_html_preset/delete"`) {
		t.Errorf("preset partial missing htmx delete form: %.500s", savedBody)
	}
	if !strings.Contains(savedBody, "Import preset saved") {
		t.Errorf("preset save partial missing success banner: %.500s", savedBody)
	}
	deleted := env.postForm("/import/profiles/custom_html_preset/delete", nil)
	if deleted.Code != 200 {
		t.Fatalf("delete status = %d body %.300s", deleted.Code, deleted.Body.String())
	}
	if !strings.Contains(deleted.Body.String(), "Import preset deleted") {
		t.Errorf("preset delete partial missing banner: %.400s", deleted.Body.String())
	}
	bad := env.postForm("/import/profiles", url.Values{"date_col": {"Date"}, "preset_name": {"Bad Preset"}})
	if bad.Code == 200 {
		t.Fatalf("invalid preset save should fail, body %.300s", bad.Body.String())
	}
	if !strings.Contains(bad.Body.String(), `id="unified-preset-region"`) || strings.Contains(bad.Body.String(), `id="unified-preview-region"`) {
		t.Errorf("preset error should render preset partial: %.500s", bad.Body.String())
	}
	fullBody := url.Values{"date_col": {"Date"}, "preset_name": {"Bad Preset"}}.Encode()
	full := doRequest(env.handler, http.MethodPost, "/import/profiles", map[string]string{
		"Content-Type":   "application/x-www-form-urlencoded",
		"Origin":         "http://127.0.0.1:3000",
		"Sec-Fetch-Site": "same-origin",
	}, strings.NewReader(fullBody))
	if full.Code != http.StatusUnprocessableEntity {
		t.Fatalf("full-page preset error status = %d body %.300s", full.Code, full.Body.String())
	}
	if got := strings.Count(full.Body.String(), "Could not save import preset"); got != 1 {
		t.Errorf("full-page error banner title count = %d, want 1", got)
	}
	if strings.Contains(deleted.Body.String(), "<!DOCTYPE html>") || strings.Contains(deleted.Body.String(), "HTML Preset") {
		t.Errorf("delete should refresh partial list without preset: %.500s", deleted.Body.String())
	}
}

func TestReviewImportPageLocaleHTMXAndDropzone(t *testing.T) {
	env := newUnifiedWebEnv(t)
	rec := doRequest(env.handler, "GET", "/import", sameOriginHeaders, nil)
	body := rec.Body.String()
	if strings.Contains(body, "import.") && (strings.Contains(body, "import.unified_tab") || strings.Contains(body, "import.bossa_tab")) {
		t.Error("raw missing locale keys rendered in import nav")
	}
	tabStart := strings.Index(body, `<nav class="tab-bar"`)
	if tabStart < 0 {
		t.Fatal("import page missing tab bar")
	}
	tabEnd := strings.Index(body[tabStart:], `</nav>`)
	if tabEnd < 0 {
		t.Fatal("import page tab bar not closed")
	}
	tabs := body[tabStart : tabStart+tabEnd+len(`</nav>`)]
	overviewIdx := strings.Index(tabs, `href="/operations"`)
	importIdx := strings.Index(tabs, `href="/import"`)
	txIdx := strings.Index(tabs, `href="/transactions"`)
	if overviewIdx < 0 || importIdx < 0 || txIdx < 0 || overviewIdx >= importIdx || importIdx >= txIdx {
		t.Errorf("operations tabs must follow Overview -> Import -> Transactions order (overview=%d, import=%d, tx=%d)", overviewIdx, importIdx, txIdx)
	}
	sidebarStart := strings.Index(body, `<nav class="sidebar-nav">`)
	if sidebarStart < 0 {
		t.Fatal("import page missing sidebar navigation")
	}
	sidebarEnd := strings.Index(body[sidebarStart:], `</nav>`)
	if sidebarEnd < 0 {
		t.Fatal("import page sidebar navigation not closed")
	}
	sidebar := body[sidebarStart : sidebarStart+sidebarEnd+len(`</nav>`)]
	if !strings.Contains(sidebar, `href="/operations"`) {
		t.Error("Operations sidebar link should land on /operations")
	}
	if strings.Contains(sidebar, `href="/import"`) {
		t.Error("Operations sidebar link should not point directly to /import")
	}
	if strings.Contains(body, `href="/import/bossa"`) || strings.Contains(body, `href="/import/xtb"`) {
		t.Error("legacy import tabs should be removed")
	}
	for _, legacy := range []string{"/import/bossa", "/import/bossa/", "/import/xtb", "/import/xtb/"} {
		rec := doRequest(env.handler, "GET", legacy, sameOriginHeaders, nil)
		if rec.Code != http.StatusMovedPermanently || rec.Header().Get("Location") != "/import" {
			t.Errorf("%s = status %d location %q, want redirect to /import", legacy, rec.Code, rec.Header().Get("Location"))
		}
	}
	for _, unknown := range []string{"/does-not-exist", "/import/bossa/preview", "/dashboard/nope", "/transactions/nope/extra"} {
		rec := doRequest(env.handler, "GET", unknown, sameOriginHeaders, nil)
		if rec.Code != http.StatusNotFound {
			t.Errorf("unknown GET %s = status %d, want 404 not dashboard", unknown, rec.Code)
		}
	}
	unknownPost := doRequest(env.handler, "POST", "/does-not-exist", sameOriginHeaders, nil)
	if unknownPost.Code != http.StatusNotFound {
		t.Errorf("unknown POST = status %d, want 404", unknownPost.Code)
	}
	if strings.Contains(body, `"code":"400","swap":true`) {
		t.Error("HTMX config should not globally swap 400 responses")
	}
	if !strings.Contains(body, `data-hint=`) || !strings.Contains(body, `list.getAttribute("data-hint")`) {
		t.Error("dropzone should clear file list back to hint")
	}

	env.lang = "pl"
	file := unifiedTestFile{field: "files", filename: "bossa.csv", content: unifiedBossaCSV()}
	commit := env.postFiles("/import/commit", []unifiedTestFile{file}, nil)
	if commit.Code != 200 {
		t.Fatalf("PL commit status = %d body %.500s", commit.Code, commit.Body.String())
	}
	plBody := commit.Body.String()
	if !strings.Contains(plBody, "Zaimportowano 2 transakcji") {
		t.Errorf("PL commit banner not localized: %.800s", plBody)
	}
	if got := strings.Count(plBody, "Uruchomiono synchronizację cen"); got != 1 {
		t.Errorf("price sync notice count = %d, want 1", got)
	}
}
