package web

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pingfin/internal/db"
	"pingfin/internal/etl"
	"pingfin/internal/ops"
)

const soSecret = "super-secret-stooq-token-98765"

func soSeed(t *testing.T, mgr *db.DBManager, accountName string) {
	t.Helper()
	ctx := context.Background()
	handle := mgr.DB()
	mustExec := func(query string, args ...any) {
		t.Helper()
		if _, err := handle.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("seed exec %q: %v", query, err)
		}
	}
	mustExec(`INSERT INTO accounts (name, broker, account_type, tax_wrapper, currency, notes) VALUES (?, 'DM', 'BROKERAGE', 'IKE', 'PLN', 'Konto główne żółć')`, accountName)
	var accountID int64
	if err := handle.QueryRowContext(ctx, "SELECT id FROM accounts WHERE name = ?", accountName).Scan(&accountID); err != nil {
		t.Fatalf("seed account id: %v", err)
	}
	mustExec(`INSERT INTO instruments (isin, exchange_mic, ticker, name, asset_class, currency) VALUES ('IE00BK5BQT80', 'XETR', 'VWCE', 'Vanguard', 'ETF', 'EUR')`)
	mustExec(`INSERT INTO app_settings ("key", "value", is_secret, updated_at) VALUES ('base_currency', 'PLN', 0, '2026-01-01T00:00:00Z'), ('stooq_api_key', ?, 1, '2026-01-01T00:00:00Z'), ('webhook_secret', 'raw-webhook-secret-xyz', 0, '2026-01-01T00:00:00Z'), ('opaque_private_flag', 'hidden-by-flag-abc', 1, '2026-01-01T00:00:00Z'), ('reporting_currency', 'PLN', 0, '2026-01-01T00:00:00Z')`, soSecret)
}

func soBackupBytes(t *testing.T, accountName string) []byte {
	t.Helper()
	dir := t.TempDir()
	srcPath := filepath.Join(dir, "source.db")
	srcMgr := soOpenInitialized(t, srcPath)
	soSeed(t, srcMgr, accountName)
	// distinct reporting currency to prove swap via settings/export
	_, _ = srcMgr.DB().ExecContext(context.Background(), `UPDATE app_settings SET value='USD' WHERE "key"='reporting_currency'`)
	backupPath := filepath.Join(dir, "backup.db")
	if _, err := ops.CreateOnlineBackup(context.Background(), srcMgr, backupPath); err != nil {
		t.Fatalf("CreateOnlineBackup: %v", err)
	}
	data, err := os.ReadFile(backupPath)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func soPostRestore(handler http.Handler, body []byte, filename string, htmx bool) (int, http.Header, string) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", filename)
	if err != nil {
		panic(err)
	}
	_, _ = fw.Write(body)
	_ = mw.Close()
	headers := map[string]string{"Content-Type": mw.FormDataContentType()}
	for k, v := range sameOriginHeaders {
		headers[k] = v
	}
	if htmx {
		headers["HX-Request"] = "true"
	}
	rec := doRequest(handler, http.MethodPost, "/ops/restore", headers, &buf)
	return rec.Code, rec.Header(), rec.Body.String()
}

func TestOpsPageBackupAndExportsRedactSecrets(t *testing.T) {
	t.Parallel()
	mgr := soOpenInitialized(t, soTempDB(t))
	soSeed(t, mgr, "Export Account")
	srv := soNewServer(t, mgr)
	handler := srv.Handler()

	rec := doRequest(handler, http.MethodGet, "/ops", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /ops = %d %q", rec.Code, rec.Body.String())
	}
	for _, want := range []string{"/ops/backup", "/ops/export.json", "/ops/export.zip", `action="/ops/restore"`} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("/ops missing %q", want)
		}
	}

	// Backup download is an openable SQLite DB.
	rec = doRequest(handler, http.MethodGet, "/ops/backup", nil, nil)
	if rec.Code != http.StatusOK || !bytes.HasPrefix(rec.Body.Bytes(), []byte(ops.SQLiteHeaderMagic)) {
		t.Fatalf("backup = %d prefix %q", rec.Code, rec.Body.Bytes()[:min(16, rec.Body.Len())])
	}
	if !strings.Contains(rec.Header().Get("Content-Disposition"), "attachment;") {
		t.Errorf("backup disposition = %q", rec.Header().Get("Content-Disposition"))
	}
	backupFile := filepath.Join(t.TempDir(), "dl.db")
	if err := os.WriteFile(backupFile, rec.Body.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	bMgr, err := db.OpenReadOnly(backupFile)
	if err != nil {
		t.Fatalf("open backup: %v", err)
	}
	defer func() { _ = bMgr.Close() }()
	var integrity string
	if err := bMgr.DB().QueryRowContext(context.Background(), "PRAGMA integrity_check").Scan(&integrity); err != nil || integrity != "ok" {
		t.Fatalf("backup integrity = %q err=%v", integrity, err)
	}
	var name string
	if err := bMgr.DB().QueryRowContext(context.Background(), "SELECT name FROM accounts").Scan(&name); err != nil || name != "Export Account" {
		t.Fatalf("backup account = %q err=%v", name, err)
	}

	// JSON export redacts.
	rec = doRequest(handler, http.MethodGet, "/ops/export.json", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("export.json = %d %q", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, secret := range []string{soSecret, "raw-webhook-secret-xyz", "hidden-by-flag-abc"} {
		if strings.Contains(body, secret) {
			t.Errorf("export.json leaked %q", secret)
		}
	}
	var payload struct {
		ExportedAt string                      `json:"exported_at"`
		Tables     map[string][]map[string]any `json:"tables"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("export.json decode: %v", err)
	}
	if len(payload.Tables) != len(ops.UserOwnedTables) {
		t.Fatalf("export tables = %d want %d", len(payload.Tables), len(ops.UserOwnedTables))
	}
	byKey := map[string]any{}
	for _, row := range payload.Tables["app_settings"] {
		byKey[row["key"].(string)] = row["value"]
	}
	if byKey["base_currency"] != "PLN" || byKey["stooq_api_key"] != ops.RedactedValue || byKey["webhook_secret"] != ops.RedactedValue || byKey["opaque_private_flag"] != ops.RedactedValue {
		t.Fatalf("redaction map = %v", byKey)
	}

	// ZIP export redacts.
	rec = doRequest(handler, http.MethodGet, "/ops/export.zip", nil, nil)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/zip" {
		t.Fatalf("export.zip = %d ct=%q", rec.Code, rec.Header().Get("Content-Type"))
	}
	zr, err := zip.NewReader(bytes.NewReader(rec.Body.Bytes()), int64(rec.Body.Len()))
	if err != nil {
		t.Fatalf("zip open: %v", err)
	}
	if len(zr.File) != len(ops.UserOwnedTables) {
		t.Fatalf("zip files = %d", len(zr.File))
	}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(rc)
		_ = rc.Close()
		for _, secret := range []string{soSecret, "raw-webhook-secret-xyz", "hidden-by-flag-abc"} {
			if strings.Contains(string(data), secret) {
				t.Errorf("zip %s leaked %q", f.Name, secret)
			}
		}
		if f.Name == "app_settings.csv" {
			rows, err := csv.NewReader(strings.NewReader(string(data))).ReadAll()
			if err != nil {
				t.Fatalf("csv: %v", err)
			}
			found := false
			for _, r := range rows {
				if len(r) >= 2 && r[0] == "stooq_api_key" {
					found = true
					if r[1] != ops.RedactedValue {
						t.Errorf("csv stooq_api_key = %q", r[1])
					}
				}
			}
			if !found {
				t.Errorf("csv missing stooq_api_key row: %s", data)
			}
		}
	}
}

func TestOpsRestoreRoundTripViaSwap(t *testing.T) {
	t.Parallel()
	mgr := soOpenInitialized(t, soTempDB(t))
	soSeed(t, mgr, "Before Restore")
	srv := soNewServer(t, mgr)
	handler := srv.Handler()

	bytesToRestore := soBackupBytes(t, "After Restore")
	status, hdr, body := soPostRestore(handler, bytesToRestore, "backup.db", false)
	if status != http.StatusOK {
		t.Fatalf("restore = %d body %q", status, body)
	}
	if !strings.Contains(body, "Database restored successfully") {
		t.Errorf("restore body missing success banner: %q", body)
	}
	_ = hdr

	// Subsequent GET reflects restored rows immediately, without restart:
	// export goes through mgr.DB() (the swapped pool).
	rec := doRequest(handler, http.MethodGet, "/ops/export.json", nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "After Restore") || strings.Contains(rec.Body.String(), "Before Restore") {
		t.Fatalf("export after restore = %d body %q", rec.Code, rec.Body.String())
	}
	// Settings reflects restored reporting_currency=USD (selected option).
	rec = doRequest(handler, http.MethodGet, "/settings", nil, nil)
	if !strings.Contains(rec.Body.String(), `value="USD" selected`) {
		t.Fatalf("settings after restore missing USD selected: %q", rec.Body.String())
	}
	// Live mgr pool itself reads restored account (proves Swap, not just file).
	var name string
	if err := mgr.DB().QueryRowContext(context.Background(), "SELECT name FROM accounts").Scan(&name); err != nil || name != "After Restore" {
		t.Fatalf("mgr account after restore = %q err=%v", name, err)
	}
}

func TestOpsRestoreRejectsInvalidCorruptAndForeignKey(t *testing.T) {
	t.Parallel()
	mgr := soOpenInitialized(t, soTempDB(t))
	soSeed(t, mgr, "Protected Live")
	srv := soNewServer(t, mgr)
	handler := srv.Handler()

	cases := map[string][]byte{
		"bad-magic": []byte("not a sqlite database at all"),
	}
	// Corrupted valid backup.
	valid := soBackupBytes(t, "Corrupt Source")
	corrupted := append([]byte(nil), valid...)
	for i := 100; i < min(len(corrupted), 4096); i++ {
		corrupted[i] ^= 0xFF
	}
	cases["corrupt"] = corrupted

	// Valid SQLite missing required tables.
	foreignPath := filepath.Join(t.TempDir(), "foreign.db")
	fMgr, err := db.Open(foreignPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fMgr.DB().ExecContext(context.Background(), "CREATE TABLE unrelated (id INTEGER PRIMARY KEY, label TEXT)"); err != nil {
		t.Fatal(err)
	}
	_ = fMgr.Close()
	foreignBytes, _ := os.ReadFile(foreignPath)
	cases["missing-tables"] = foreignBytes

	// FK violation.
	fkPath := filepath.Join(t.TempDir(), "bad_fk.db")
	fkMgr := soOpenInitialized(t, fkPath)
	if _, err := fkMgr.DB().ExecContext(context.Background(), "PRAGMA foreign_keys = OFF"); err != nil {
		t.Fatal(err)
	}
	if _, err := fkMgr.DB().ExecContext(context.Background(), `INSERT INTO transactions (account_id, tx_type, trade_date, currency) VALUES (99999, 'DEPOSIT', '2026-02-01', 'PLN')`); err != nil {
		t.Fatal(err)
	}
	_ = fkMgr.Close()
	fkBytes, _ := os.ReadFile(fkPath)
	cases["fk-violation"] = fkBytes

	for name, payload := range cases {
		status, hdr, body := soPostRestore(handler, payload, "bad.db", true)
		if status != http.StatusBadRequest {
			t.Errorf("%s: restore status = %d want 400 body %q", name, status, body)
		}
		if hdr.Get("HX-Retarget") != "#status-banner" || hdr.Get("HX-Reswap") != "innerHTML" {
			t.Errorf("%s: HTMX headers = %v", name, hdr)
		}
	}
	var account string
	if err := mgr.DB().QueryRowContext(context.Background(), "SELECT name FROM accounts").Scan(&account); err != nil || account != "Protected Live" {
		t.Fatalf("live DB mutated by rejected restores: %q err=%v", account, err)
	}
}

func TestOpsRestoreBusy409(t *testing.T) {
	t.Parallel()
	mgr := soOpenInitialized(t, soTempDB(t))
	soSeed(t, mgr, "Locked Live")
	srv := soNewServer(t, mgr)
	handler := srv.Handler()
	payload := soBackupBytes(t, "Should Not Restore")

	lock := etl.NewEtlLock(mgr.Path())
	if err := lock.Acquire(); err != nil {
		t.Fatalf("acquire lock: %v", err)
	}
	defer lock.Release()

	// HTMX: 409 + retarget headers (write guard or handler).
	status, hdr, body := soPostRestore(handler, payload, "backup.db", true)
	if status != http.StatusConflict {
		t.Fatalf("busy HTMX restore = %d body %q", status, body)
	}
	if hdr.Get("HX-Retarget") != "#status-banner" || hdr.Get("HX-Reswap") != "innerHTML" {
		t.Fatalf("busy headers = %v body %q", hdr, body)
	}

	// Non-HTMX: 409 JSON detail (write-guard convention).
	status, _, body = soPostRestore(handler, payload, "backup.db", false)
	if status != http.StatusConflict || !strings.Contains(body, `"detail"`) {
		t.Fatalf("busy non-HTMX restore = %d body %q", status, body)
	}

	var account string
	if err := mgr.DB().QueryRowContext(context.Background(), "SELECT name FROM accounts").Scan(&account); err != nil || account != "Locked Live" {
		t.Fatalf("live DB mutated while locked: %q err=%v", account, err)
	}
}

func TestOpsBackup404WhenMissing(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "missing.db")
	mgr, err := db.Open(dbPath) // creates file; remove it to simulate missing
	if err != nil {
		t.Fatal(err)
	}
	_ = mgr.Close()
	_ = os.Remove(dbPath)
	mgr2, err := db.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = mgr2.Close() })
	_ = os.Remove(dbPath)
	srv := soNewServer(t, mgr2)
	rec := doRequest(srv.Handler(), http.MethodGet, "/ops/backup", nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("backup missing status = %d body %q", rec.Code, rec.Body.String())
	}
	// silence multipart import if optimized away in future edits
	_ = multipart.NewWriter
}
