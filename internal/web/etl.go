// ETL web routes (port of web/etl_routes.py): GET /etl/status renders
// partials/etl_status.html; POST /etl/trigger spawns `pingfin etl
// <subcommand> --db <path> --trigger-source ui` as a detached subprocess
// via the injectable EtlRunner (tests never spawn real processes).
package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"syscall"

	"pingfin/internal/db"
	"pingfin/internal/db/sqlcdb"
	"pingfin/internal/etl"
)

// EtlRunner spawns an ETL job and returns its PID. The default is
// SpawnEtlSubprocess; tests inject a fake.
type EtlRunner func(dbPath string, jobType string, triggerSource string) (int, error)

type LiveQuoteRefresher func(ctx context.Context, mgr *db.DBManager) (etl.LiveQuotesSyncSummary, error)

// Trigger sources passed to EtlRunner (etl_routes.py passes "UI").
const etlTriggerSourceUI = etl.TriggerUI

var jobTypeToSubcommand = map[string]string{
	etl.JobAll:      "sync",
	etl.JobNBP:      "fx",
	etl.JobCPI:      "cpi",
	etl.JobPrices:   "prices",
	etl.JobYfinance: "prices",
	etl.JobStooq:    "prices",
}

var triggerableJobTypes = map[string]string{
	"ALL":    etl.JobAll,
	"SYNC":   etl.JobAll,
	"NBP":    etl.JobNBP,
	"FX":     etl.JobNBP,
	"CPI":    etl.JobCPI,
	"PRICES": etl.JobPrices,
}

// JobTypeToSubcommand maps a resolved job type to its CLI subcommand.
func JobTypeToSubcommand(jobType string) (string, bool) {
	sub, ok := jobTypeToSubcommand[jobType]
	return sub, ok
}

// SpawnEtlSubprocess spawns `os.Executable() etl <sub> --db <path>
// --trigger-source ui` detached (Setsid, stdio to /dev/null) and
// returns its PID (etl.TriggerUI source).
func SpawnEtlSubprocess(dbPath string, jobType string, triggerSource string) (int, error) {
	exe, err := os.Executable()
	if err != nil {
		return 0, fmt.Errorf("resolve executable: %w", err)
	}
	sub, ok := JobTypeToSubcommand(jobType)
	if !ok {
		return 0, fmt.Errorf("invalid job_type %q", jobType)
	}
	source := strings.ToLower(strings.TrimSpace(triggerSource))
	if source == "" {
		source = strings.ToLower(etlTriggerSourceUI)
	}
	cmd := exec.Command(exe, "etl", sub, "--db", dbPath, "--trigger-source", source)
	devNull, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return 0, fmt.Errorf("open %s: %w", os.DevNull, err)
	}
	defer func() { _ = devNull.Close() }()
	cmd.Stdin = devNull
	cmd.Stdout = devNull
	cmd.Stderr = devNull
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return 0, fmt.Errorf("spawn etl subprocess: %w", err)
	}
	return cmd.Process.Pid, nil
}

// EtlRunView is the template-friendly projection of sqlcdb.EtlRun.
type EtlRunView struct {
	ID            int64
	JobType       string
	Status        string
	TriggerSource string
	CurrentSource string
	StartedAt     string
	FinishedAt    string
	RowsWritten   int64
	ErrorMessage  string
}

// EtlRunViewFrom converts a nullable sqlc row into a view ("" for NULLs).
func EtlRunViewFrom(run *sqlcdb.EtlRun) *EtlRunView {
	if run == nil {
		return nil
	}
	view := &EtlRunView{
		ID:            run.ID,
		JobType:       run.JobType,
		Status:        run.Status,
		TriggerSource: run.TriggerSource,
		StartedAt:     run.StartedAt,
		RowsWritten:   run.RowsWritten,
	}
	if run.CurrentSource.Valid {
		view.CurrentSource = run.CurrentSource.String
	}
	if run.FinishedAt.Valid {
		view.FinishedAt = run.FinishedAt.String
	}
	if run.ErrorMessage.Valid {
		view.ErrorMessage = run.ErrorMessage.String
	}
	return view
}

// EtlStatusData builds the template data map for partials/etl_status.html
// (mirrors _build_status_context in etl_routes.py).
func EtlStatusData(status etl.Status, justTriggered bool, conflict bool, requestedJobType string) map[string]any {
	active := status.ActiveRun
	latest := status.LatestRun
	isRunning := status.IsRunning || justTriggered

	jobType := etl.JobAll
	switch {
	case active != nil:
		jobType = active.JobType
	case requestedJobType != "":
		jobType = requestedJobType
	case latest != nil:
		jobType = latest.JobType
	}

	currentSource := ""
	var rowsWritten int64
	if active != nil {
		if active.CurrentSource.Valid {
			currentSource = active.CurrentSource.String
		}
		rowsWritten = active.RowsWritten
	}

	return map[string]any{
		"Status":        status,
		"IsRunning":     isRunning,
		"ActiveRun":     EtlRunViewFrom(active),
		"LatestRun":     EtlRunViewFrom(latest),
		"JustTriggered": justTriggered,
		"Conflict":      conflict,
		"JobType":       jobType,
		"CurrentSource": currentSource,
		"RowsWritten":   rowsWritten,
		"Lang":          "",
	}
}

// resolveRequestedJobType reads job_type from the query string first,
// then (like etl_routes.py) from a form-encoded body. Empty means ALL.
func resolveRequestedJobType(req *http.Request) (string, error) {
	raw, hasRaw := "", false
	if values, ok := req.URL.Query()["job_type"]; ok && len(values) > 0 {
		raw, hasRaw = values[0], true
	}
	if !hasRaw {
		contentType := strings.ToLower(req.Header.Get("Content-Type"))
		if strings.Contains(contentType, "application/x-www-form-urlencoded") {
			if err := req.ParseForm(); err == nil {
				if values := req.PostForm["job_type"]; len(values) > 0 {
					raw = values[0]
				}
			}
		}
	}
	key := strings.ToUpper(strings.TrimSpace(raw))
	if key == "" {
		key = etl.JobAll
	}
	jobType, ok := triggerableJobTypes[key]
	if !ok {
		return "", fmt.Errorf("invalid job_type %q. Allowed values: ALL, CPI, NBP, PRICES", raw)
	}
	return jobType, nil
}

func (s *Server) handleEtlQuotesRefresh(w http.ResponseWriter, r *http.Request) {
	mgr := s.dbMgr.Load()
	if mgr == nil {
		writeJSONDetail(w, http.StatusServiceUnavailable, "database manager is not configured")
		return
	}
	refresher := s.liveQuoteRefresher
	if refresher == nil {
		writeJSONDetail(w, http.StatusInternalServerError, "live quote refresher is not configured")
		return
	}
	summary, err := refresher(r.Context(), mgr)
	if err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !IsHtmxRequest(r) {
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "summary": summary})
		return
	}
	targetURL := r.URL
	if current := strings.TrimSpace(r.Header.Get("HX-Current-URL")); current != "" {
		if parsed, perr := url.Parse(current); perr == nil && parsed.Path != "" {
			targetURL = parsed
		}
	}
	renderReq := r.Clone(r.Context())
	renderReq.URL.Path = targetURL.Path
	renderReq.URL.RawQuery = targetURL.RawQuery
	if strings.HasPrefix(targetURL.Path, "/investments") {
		if !s.templates.hasPage("investments") {
			writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "summary": summary})
			return
		}
		invHandleOverview(s, mgr, w, renderReq)
		return
	}
	if !s.templates.hasPage("dashboard") {
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "summary": summary})
		return
	}
	dashHandleOverview(s, mgr, w, renderReq)
}
