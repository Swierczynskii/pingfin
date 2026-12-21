// Operations routes (port of web/ops_routes.py) plus settings routes
// registration: GET /ops, GET /ops/backup, GET /ops/export.json,
// GET /ops/export.zip, POST /ops/restore, GET /settings,
// POST /settings/market-data.
package web

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"pingfin/internal/db"
	"pingfin/internal/etl"
	"pingfin/internal/ops"
)

// RegisterSettingsOpsRoutes registers settings + ops templates and routes.
// mgr is the live DBManager; restore goes through mgr.Swap() so subsequent
// requests immediately read the restored file.
func RegisterSettingsOpsRoutes(s *Server, mgr *db.DBManager) {
	s.setDBManager(mgr)
	ts := s.Templates()
	// Registration errors surface on first render; still register routes so
	// tests report the template failure via 500 rather than 404. Panic is
	// avoided to keep the server constructible in tests.
	_ = ts.RegisterPage("settings", "templates/settings.html", "templates/partials/settings_form.html", "templates/partials/settings_tabs.html")
	_ = ts.RegisterPage("ops", "templates/ops.html", "templates/partials/settings_tabs.html")

	s.HandleFunc("GET /settings", handleGetSettings(s, mgr))
	s.HandleFunc("POST /settings/market-data", handlePostMarketData(s, mgr))
	s.HandleFunc("GET /ops", handleGetOps(s, mgr))
	s.HandleFunc("GET /ops/backup", handleGetBackup(mgr))
	s.HandleFunc("GET /ops/export.json", handleGetExportJSON(mgr))
	s.HandleFunc("GET /ops/export.zip", handleGetExportZIP(mgr))
	s.HandleFunc("POST /ops/restore", handlePostRestore(s, mgr))
}

func utcFilenameStamp() string {
	return time.Now().UTC().Format("20060102T150405Z")
}

func opsPageContext(s *Server, mgr *db.DBManager, r *http.Request, banner *Banner, result *ops.RestoreResult) map[string]any {
	lang := LangFromContext(r.Context())
	dbPath := ""
	if mgr != nil {
		dbPath = mgr.Path()
	}
	dbExists := false
	var size int64
	if dbPath != "" {
		if info, err := os.Stat(dbPath); err == nil {
			dbExists = true
			size = info.Size()
		}
	}
	data := map[string]any{
		"Title":             s.Translator().Translate(lang, "ops.page_title"),
		"ActiveNav":         "settings",
		"ActiveSettingsTab": "backups",
		"DBPath":            dbPath,
		"DBExists":          dbExists,
		"DBSizeBytes":       size,
		"EtlLocked":         dbPath != "" && etl.IsEtlLockHeld(dbPath),
		"UserTables":        ops.UserOwnedTables,
		"Lang":              lang,
	}
	if banner != nil {
		data["Banner"] = *banner
	}
	if result != nil {
		data["RestoreResult"] = result
	}
	return data
}

func handleGetOps(s *Server, mgr *db.DBManager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		data := opsPageContext(s, mgr, r, nil, nil)
		s.RenderPageOrPartial(w, r, "ops", "", data, http.StatusOK)
	}
}

func dbFileMissing(w http.ResponseWriter, mgr *db.DBManager) bool {
	if mgr == nil {
		writeJSONDetail(w, http.StatusNotFound, "Database file not found.")
		return true
	}
	if _, err := os.Stat(mgr.Path()); err != nil {
		writeJSONDetail(w, http.StatusNotFound, "Database file not found.")
		return true
	}
	return false
}

func writeAttachment(w http.ResponseWriter, contentType, filename string, data []byte) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func handleGetBackup(mgr *db.DBManager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if dbFileMissing(w, mgr) {
			return
		}
		filename := fmt.Sprintf("pingfin-backup-%s.db", utcFilenameStamp())
		tmpDir, err := os.MkdirTemp("", "pingfin-dl-backup-")
		if err != nil {
			writeJSONDetail(w, http.StatusInternalServerError, err.Error())
			return
		}
		defer func() { _ = os.RemoveAll(tmpDir) }()
		backupPath, err := ops.CreateOnlineBackup(r.Context(), mgr, filepath.Join(tmpDir, filename))
		if err != nil {
			writeJSONDetail(w, http.StatusInternalServerError, err.Error())
			return
		}
		data, err := os.ReadFile(backupPath)
		if err != nil {
			writeJSONDetail(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeAttachment(w, "application/x-sqlite3", filename, data)
	}
}

func handleGetExportJSON(mgr *db.DBManager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if dbFileMissing(w, mgr) {
			return
		}
		payload, err := ops.ExportUserDataJSON(r.Context(), mgr.ReadDB())
		if err != nil {
			writeJSONDetail(w, http.StatusInternalServerError, err.Error())
			return
		}
		filename := fmt.Sprintf("pingfin-export-%s.json", utcFilenameStamp())
		writeAttachment(w, "application/json; charset=utf-8", filename, []byte(payload))
	}
}

func handleGetExportZIP(mgr *db.DBManager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if dbFileMissing(w, mgr) {
			return
		}
		archive, err := ops.ExportUserDataZipCSV(r.Context(), mgr.ReadDB())
		if err != nil {
			writeJSONDetail(w, http.StatusInternalServerError, err.Error())
			return
		}
		filename := fmt.Sprintf("pingfin-export-%s.zip", utcFilenameStamp())
		writeAttachment(w, "application/zip", filename, archive)
	}
}

func extractUploadedBytes(r *http.Request) ([]byte, error) {
	contentType := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.Contains(contentType, "multipart/form-data") {
		if err := r.ParseMultipartForm(64 << 20); err != nil && r.MultipartForm == nil {
			return nil, &ops.ValidationError{Message: "Malformed multipart/form-data upload payload."}
		}
		if r.MultipartForm != nil {
			if files, ok := r.MultipartForm.File["file"]; ok && len(files) > 0 {
				f, err := files[0].Open()
				if err != nil {
					return nil, err
				}
				defer func() { _ = f.Close() }()
				return io.ReadAll(f)
			}
			// Python fallback: first file part with a filename.
			for _, files := range r.MultipartForm.File {
				if len(files) == 0 {
					continue
				}
				f, err := files[0].Open()
				if err != nil {
					return nil, err
				}
				defer func() { _ = f.Close() }()
				return io.ReadAll(f)
			}
			// Python fallback payload: first non-file field value.
			for _, vals := range r.MultipartForm.Value {
				if len(vals) > 0 {
					return []byte(vals[0]), nil
				}
			}
		}
		return nil, &ops.ValidationError{Message: "Malformed multipart/form-data upload payload."}
	}
	return io.ReadAll(r.Body)
}

func renderRestoreResponse(s *Server, mgr *db.DBManager, r *http.Request, w http.ResponseWriter, banner Banner, status int, result *ops.RestoreResult) {
	if IsHtmxRequest(r) {
		w.Header().Set("HX-Retarget", "#status-banner")
		w.Header().Set("HX-Reswap", "innerHTML")
		data := map[string]any{"Lang": LangFromContext(r.Context()), "Banner": banner}
		if err := s.Templates().RenderPartial(w, r, "banner", data, status); err != nil {
			writeJSONDetail(w, status, banner.Message)
		}
		return
	}
	// Non-HTMX busy (409): JSON detail per write-guard conventions.
	if status == http.StatusConflict {
		writeJSONDetail(w, status, banner.Message)
		return
	}
	data := opsPageContext(s, mgr, r, &banner, result)
	s.RenderPageOrPartial(w, r, "ops", "", data, status)
}

func handlePostRestore(s *Server, mgr *db.DBManager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		uploaded, err := extractUploadedBytes(r)
		if err != nil {
			renderRestoreResponse(s, mgr, r, w, Banner{Level: "error", Title: "Invalid restore upload", Message: err.Error(), Dismissible: true}, http.StatusBadRequest, nil)
			return
		}
		if len(uploaded) == 0 {
			renderRestoreResponse(s, mgr, r, w, Banner{Level: "error", Title: "Restore failed", Message: "Please select a non-empty SQLite backup file to restore.", Dismissible: true}, http.StatusBadRequest, nil)
			return
		}
		result, err := ops.RestoreDatabase(r.Context(), mgr, uploaded, "")
		if err != nil {
			if etl.IsAlreadyRunning(err) {
				renderRestoreResponse(s, mgr, r, w, Banner{Level: "warning", Title: "Restore blocked by active ETL sync", Message: err.Error(), Dismissible: true}, http.StatusConflict, nil)
				return
			}
			var ve *ops.ValidationError
			if errors.As(err, &ve) {
				renderRestoreResponse(s, mgr, r, w, Banner{Level: "error", Title: "Backup validation failed", Message: ve.Message, Dismissible: true}, http.StatusBadRequest, nil)
				return
			}
			writeJSONDetail(w, http.StatusInternalServerError, err.Error())
			return
		}
		snapshotNote := ""
		if result.SnapshotPath != "" {
			snapshotNote = fmt.Sprintf(" Pre-restore snapshot saved at %s.", result.SnapshotPath)
		}
		msg := fmt.Sprintf("Validated %d tables (journal_mode=%s).%s", len(result.TableCounts), result.JournalMode, snapshotNote)
		renderRestoreResponse(s, mgr, r, w, Banner{Level: "success", Title: "Database restored successfully", Message: msg, Dismissible: true}, http.StatusOK, result)
	}
}
