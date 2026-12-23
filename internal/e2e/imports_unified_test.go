package e2e

import (
	"html"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

func e2eExtractFilesPayload(t *testing.T, body string) string {
	t.Helper()
	re := regexp.MustCompile(`name="files_payload" value="([^"]*)"`)
	m := re.FindStringSubmatch(body)
	if m == nil || strings.TrimSpace(m[1]) == "" {
		t.Fatalf("files_payload hidden input not found in response")
	}
	return html.UnescapeString(m[1])
}

func e2eCustomCSV() []byte {
	lines := []string{
		"Trade Date;Side;Symbol;Qty;Price;Amount;Fee;Ccy;Memo",
		"2026-01-15;Buy;XYZ;5;20.00;100.00;1.00;PLN;First",
		"2026-01-16;Sell;XYZ;2;25.00;50.00;0.50;PLN;Second",
	}
	return []byte(strings.Join(lines, "\n") + "\n")
}

func e2eCustomMappingForm(t *testing.T, payload string) url.Values {
	t.Helper()
	return url.Values{
		"files_payload":    {payload},
		"preset_name":      {"Custom Broker E2E"},
		"broker_name":      {"Custom Broker"},
		"source_slug":      {"custom_e2e"},
		"save_preset":      {"1"},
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
		"notes_col":        {"Memo"},
	}
}

func TestUnifiedImportBossaRoundTripE2E(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	csv := bossaSampleCSV()

	preview := e.mustPostMultipart("/import/preview", "files", "bossa.csv", csv, nil)
	e.assertContains(preview, "DM BOŚ (BOSSA CSV)")
	e.assertContains(preview, "KETY")
	payload := e2eExtractFilesPayload(t, preview.text())

	before := e.importCount("BOSSA")
	commit := e.mustStatus(e.postForm("/import/commit", url.Values{"files_payload": {payload}}), 200)
	e.assertContains(commit, "Imported 2 transaction(s)")
	if got, want := e.importCount("BOSSA"), before+2; got != want {
		t.Fatalf("BOSSA transactions after unified commit = %d, want %d", got, want)
	}

	repreview := e.mustPostMultipart("/import/preview", "files", "bossa.csv", csv, nil)
	e.assertContains(repreview, "DUPLICATE")
	payload2 := e2eExtractFilesPayload(t, repreview.text())
	recommit := e.mustStatus(e.postForm("/import/commit", url.Values{"files_payload": {payload2}}), 200)
	e.assertContains(recommit, "No new transactions imported")
	e.assertContains(recommit, "Skipped 2 duplicate(s)")
	if got := e.importCount("BOSSA"); got != before+2 {
		t.Fatalf("BOSSA transactions after unified re-commit = %d, want %d", got, before+2)
	}
}

func TestUnifiedImportGenericCSVMapperAndPresetE2E(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	csv := e2eCustomCSV()

	unrecognized := e.mustPostMultipart("/import/preview", "files", "custom.csv", csv, nil)
	e.assertContains(unrecognized, "Unrecognized CSV file")
	e.assertContains(unrecognized, `action="/import/generic/preview"`)
	e.assertContains(unrecognized, "Trade Date")
	payload := e2eExtractFilesPayload(t, unrecognized.text())

	form := e2eCustomMappingForm(t, payload)
	preview := e.mustPostForm("/import/generic/preview", form)
	e.assertContains(preview, "Custom Broker E2E")
	e.assertContains(preview, "XYZ")
	e.assertContains(preview, `action="/import/generic/commit"`)
	previewPayload := e2eExtractFilesPayload(t, preview.text())
	form.Set("files_payload", previewPayload)
	commit := e.mustPostForm("/import/generic/commit", form)
	e.assertContains(commit, "Imported 2 transaction(s)")
	if got := e.importCount("CUSTOM_E2E"); got != 2 {
		t.Fatalf("CUSTOM_E2E transactions = %d, want 2", got)
	}

	saved := e.mustGet("/import")
	e.assertContains(saved, "Custom Broker E2E")
	delRe := regexp.MustCompile(`action="/import/profiles/([^"]+)/delete"`)
	dm := delRe.FindStringSubmatch(saved.text())
	if dm == nil {
		t.Fatalf("saved preset delete form not found on /import")
	}
	presetID := html.UnescapeString(dm[1])

	redetected := e.mustPostMultipart("/import/preview", "files", "custom.csv", csv, nil)
	e.assertContains(redetected, "Custom Broker E2E")
	e.assertContains(redetected, "DUPLICATE")
	e.assertNotContains(redetected, `action="/import/generic/preview"`)
	payload2 := e2eExtractFilesPayload(t, redetected.text())
	recommit := e.mustStatus(e.postForm("/import/commit", url.Values{"files_payload": {payload2}}), 200)
	e.assertContains(recommit, "No new transactions imported")
	e.assertContains(recommit, "Skipped 2 duplicate(s)")
	if got := e.importCount("CUSTOM_E2E"); got != 2 {
		t.Fatalf("CUSTOM_E2E transactions after re-commit = %d, want 2", got)
	}

	del := e.mustPostForm("/import/profiles/"+url.PathEscape(presetID)+"/delete", url.Values{})
	e.assertNotContains(del, `action="/import/profiles/`)
	afterDelete := e.mustGet("/import")
	e.assertNotContains(afterDelete, `action="/import/profiles/`)
	removed := e.scalar("SELECT COUNT(*) FROM app_settings WHERE \"key\" = 'custom_import_profiles' AND value LIKE ?", "%"+presetID+"%")
	if removed != 0 {
		t.Fatalf("deleted preset still stored in app_settings (%d)", removed)
	}

	fallback := e.mustPostMultipart("/import/preview", "files", "custom.csv", csv, nil)
	e.assertContains(fallback, "Unrecognized CSV file")
	e.assertContains(fallback, `action="/import/generic/preview"`)
}
