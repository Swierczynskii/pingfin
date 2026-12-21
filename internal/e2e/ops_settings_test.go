package e2e

import (
	"archive/zip"
	"bytes"
	"database/sql"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// TestOpsBackupRestoreRoundTrip downloads an online backup, mutates the
// ledger, restores the backup through the UI, and verifies the mutation
// is gone afterwards.
func TestOpsBackupRestoreRoundTrip(t *testing.T) {
	t.Parallel()
	e := newEnv(t)

	e.assertContains(e.mustGet("/ops"), "Backup")

	backup := e.mustGet("/ops/backup")
	if ct := backup.header.Get("Content-Type"); ct != "application/x-sqlite3" {
		t.Errorf("backup Content-Type = %q, want application/x-sqlite3", ct)
	}
	if !strings.Contains(backup.header.Get("Content-Disposition"), "attachment;") {
		t.Errorf("backup Content-Disposition = %q", backup.header.Get("Content-Disposition"))
	}
	if !bytes.HasPrefix(backup.body, []byte("SQLite format 3\x00")) {
		t.Fatalf("backup is not a SQLite database (first bytes %q)", backup.body[:min(16, len(backup.body))])
	}

	original := e.history("PLN", asOf).lastPoint(t)

	e.assertContains(e.mustPostForm("/accounts", url.Values{
		"name": {"Ops Restore Victim"}, "broker": {"x"}, "account_type": {"OTHER"}, "currency": {"PLN"},
	}), "Account saved")
	e.assertContains(e.mustGet("/accounts"), "Ops Restore Victim")

	restored := e.mustPostMultipart("/ops/restore", "file", "backup.db", backup.body, nil)
	e.assertContains(restored, "Database restored successfully")
	e.assertNotContains(e.mustGet("/accounts"), "Ops Restore Victim")
	if n := e.scalar("SELECT COUNT(*) FROM accounts WHERE name = 'Ops Restore Victim'"); n != 0 {
		t.Errorf("restored database still contains the post-backup account")
	}
	if got, want := e.history("PLN", asOf).lastPoint(t).Total, original.Total; got != want {
		t.Errorf("total after restore = %v, want %v", got, want)
	}

	// Invalid uploads are rejected by backup validation.
	e.mustStatus(e.postMultipart("/ops/restore", "file", "junk.db", []byte("not a database"), nil), http.StatusBadRequest)
	empty := e.postMultipart("/ops/restore", "file", "empty.db", nil, nil)
	e.mustStatus(empty, http.StatusBadRequest)
	e.assertContains(empty, "Please select a non-empty SQLite backup file")
}

type exportPayload struct {
	ExportedAt string                              `json:"exported_at"`
	Tables     map[string][]map[string]interface{} `json:"tables"`
}

// TestOpsExportJSONAndZIP covers both user-data exports.
func TestOpsExportJSONAndZIP(t *testing.T) {
	t.Parallel()
	e := newEnv(t)

	jsonResp := e.mustGet("/ops/export.json")
	if ct := jsonResp.header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("export.json Content-Type = %q", ct)
	}
	var payload exportPayload
	jsonResp.json(t, &payload)
	if payload.ExportedAt == "" {
		t.Error("export.json has no exported_at")
	}
	if got := len(payload.Tables["accounts"]); got != 8 {
		t.Errorf("export.json accounts = %d, want 8", got)
	}
	if got := len(payload.Tables["transactions"]); got != 27 {
		t.Errorf("export.json transactions = %d, want 27", got)
	}

	zipResp := e.mustGet("/ops/export.zip")
	if ct := zipResp.header.Get("Content-Type"); ct != "application/zip" {
		t.Errorf("export.zip Content-Type = %q", ct)
	}
	reader, err := zip.NewReader(bytes.NewReader(zipResp.body), int64(len(zipResp.body)))
	if err != nil {
		t.Fatalf("export.zip is not a valid zip: %v", err)
	}
	found := map[string]bool{}
	for _, f := range reader.File {
		found[f.Name] = true
	}
	for _, want := range []string{"accounts.csv", "transactions.csv", "cash_balances.csv"} {
		if !found[want] {
			t.Errorf("export.zip missing %s (got %v)", want, found)
		}
	}
}

func TestSettingsPersistAndValidate(t *testing.T) {
	t.Parallel()
	e := newEnv(t)

	settingsPage := e.mustGet("/settings")
	e.assertContains(settingsPage, "Default reporting currency")
	e.assertContains(settingsPage, "Built-in default (not configurable)")
	e.assertNotContains(settingsPage, `name="market_data_provider"`)
	e.assertNotContains(settingsPage, `name="stooq_base_url"`)

	saved := e.mustPostForm("/settings/market-data", url.Values{
		"ui_language":          {"en"},
		"market_data_provider": {"stooq_with_yfinance_fallback"},
		"reporting_currency":   {"USD"},
	})
	e.assertContains(saved, "Settings saved")
	if got := e.settingValue("reporting_currency"); got != "USD" {
		t.Errorf("reporting_currency = %q, want USD", got)
	}
	if got := e.settingValue("market_data_provider"); got != "yfinance" {
		t.Errorf("market_data_provider = %q, want yfinance", got)
	}
	if got := e.settingValue("stooq_enabled"); got != "0" {
		t.Errorf("stooq_enabled = %q, want 0", got)
	}

	badCurrency := e.postForm("/settings/market-data", url.Values{
		"ui_language":        {"en"},
		"reporting_currency": {"CHF"},
	})
	e.mustStatus(badCurrency, http.StatusUnprocessableEntity)
	e.assertContains(badCurrency, "reporting_currency")

	badLang := e.postForm("/settings/market-data", url.Values{
		"ui_language":        {"de"},
		"reporting_currency": {"PLN"},
	})
	e.mustStatus(badLang, http.StatusUnprocessableEntity)
	e.assertContains(badLang, "ui_language")
}

func (e *env) settingValue(key string) string {
	e.t.Helper()
	var v string
	err := e.mgr.DB().QueryRow("SELECT value FROM app_settings WHERE key = ?", key).Scan(&v)
	if err == sql.ErrNoRows {
		return ""
	}
	if err != nil {
		e.t.Fatalf("read setting %s: %v", key, err)
	}
	return v
}
