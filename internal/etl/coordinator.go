// Package etl implements PingFin's market-data ETL: single-flight flock
// coordination over etl_runs, the NBP Table A FX and GUS DBW CPI fetchers,
// and the `pingfin etl` CLI. It mirrors the etl package in the Python
// prototype (ADR 8); market price providers live in pin-hyva.
package etl

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"pingfin/internal/db"
	"pingfin/internal/db/sqlcdb"
)

// Job types recorded in etl_runs.job_type.
const (
	JobAll      = "ALL"
	JobNBP      = "NBP"
	JobCPI      = "CPI"
	JobPrices   = "PRICES"
	JobYfinance = "YFINANCE"
	JobStooq    = "STOOQ"
)

// Run statuses recorded in etl_runs.status.
const (
	RunRunning   = "running"
	RunSucceeded = "succeeded"
	RunFailed    = "failed"
)

// Trigger sources recorded in etl_runs.trigger_source.
const (
	TriggerScheduled = "SCHEDULED"
	TriggerUI        = "UI"
	TriggerCLI       = "CLI"
)

// StaleLockErrorMessage is written to orphaned running rows during recovery.
const StaleLockErrorMessage = "Marked failed after stale lock recovery (process terminated unexpectedly)"

var validJobTypes = map[string]bool{
	JobAll: true, JobNBP: true, JobCPI: true,
	JobPrices: true, JobYfinance: true, JobStooq: true,
}

var validTriggerSources = map[string]bool{
	TriggerScheduled: true, TriggerUI: true, TriggerCLI: true,
}

// AlreadyRunningError reports that another ETL run holds the flock.
// It matches Python's EtlAlreadyRunningError (message + lock path).
type AlreadyRunningError struct {
	LockPath string
}

func (e *AlreadyRunningError) Error() string {
	return fmt.Sprintf("Another ETL run is already in progress (lock held: %s)", e.LockPath)
}

// IsAlreadyRunning reports whether err is an AlreadyRunningError.
func IsAlreadyRunning(err error) bool {
	var target *AlreadyRunningError
	return errors.As(err, &target)
}

// UtcNowISO returns the current UTC timestamp as YYYY-MM-DDTHH:MM:SSZ.
func UtcNowISO() string {
	return time.Now().UTC().Format("2006-01-02T15:04:05Z")
}

// EtlLockPath derives the deterministic lockfile path for a database path.
func EtlLockPath(dbPath string) string {
	return dbPath + ".etl.lock"
}

func isFlockHeld(lockPath string) bool {
	if _, err := os.Stat(lockPath); err != nil {
		return false
	}
	f, err := os.OpenFile(lockPath, os.O_RDWR, 0)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if err != nil {
		return errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EACCES)
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return false
}

func tryAcquireFlock(lockPath string) (*os.File, bool, error) {
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o755); err != nil {
		return nil, false, fmt.Errorf("create lock dir: %w", err)
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, false, fmt.Errorf("open lock file %s: %w", lockPath, err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EACCES) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("flock %s: %w", lockPath, err)
	}
	_ = f.Truncate(0)
	_, _ = f.Seek(0, 0)
	_, _ = fmt.Fprintf(f, "%d\n", os.Getpid())
	return f, true, nil
}

func releaseFlock(fp **os.File) {
	if *fp == nil {
		return
	}
	f := *fp
	*fp = nil
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	_ = f.Close()
}

func IsEtlLockHeld(dbPath string) bool {
	return isFlockHeld(EtlLockPath(dbPath))
}

type EtlLock struct {
	DBPath   string
	LockPath string
	file     *os.File
}

func NewEtlLock(dbPath string) *EtlLock {
	return &EtlLock{DBPath: dbPath, LockPath: EtlLockPath(dbPath)}
}

func (l *EtlLock) Acquire() error {
	if l.file != nil {
		return nil
	}
	f, ok, err := tryAcquireFlock(l.LockPath)
	if err != nil {
		return err
	}
	if !ok {
		return &AlreadyRunningError{LockPath: l.LockPath}
	}
	l.file = f
	return nil
}

func (l *EtlLock) Release() {
	releaseFlock(&l.file)
}

// ParseSummary decodes an etl_runs.summary_json payload ({} on any error),
// mirroring EtlRun.summary in Python.
func ParseSummary(run sqlcdb.EtlRun) map[string]any {
	var parsed map[string]any
	if err := json.Unmarshal([]byte(run.SummaryJson), &parsed); err != nil || parsed == nil {
		return map[string]any{}
	}
	return parsed
}

// Status is a snapshot of lock state plus run metadata (EtlStatus).
type Status struct {
	IsRunning bool
	ActiveRun *sqlcdb.EtlRun
	LatestRun *sqlcdb.EtlRun
}

// Coordinator runs ETL jobs under the flock against one database.
type Coordinator struct {
	DBPath string
	q      *sqlcdb.Queries
}

func NewCoordinator(dbPath string, q *sqlcdb.Queries) *Coordinator {
	return &Coordinator{DBPath: dbPath, q: q}
}

func (c *Coordinator) ReconcileStaleRuns(ctx context.Context, lockHeldByCaller bool) (int64, error) {
	if !lockHeldByCaller && IsEtlLockHeld(c.DBPath) {
		return 0, nil
	}
	res, err := c.q.MarkStaleEtlRunsFailed(ctx, sqlcdb.MarkStaleEtlRunsFailedParams{
		FinishedAt:   sql.NullString{String: UtcNowISO(), Valid: true},
		ErrorMessage: sql.NullString{String: StaleLockErrorMessage, Valid: true},
	})
	if err != nil {
		return 0, fmt.Errorf("reconcile stale etl runs: %w", err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// ActiveRun is a handle to a lock-guarded running etl_runs row.
type ActiveRun struct {
	Coordinator *Coordinator
	Lock        *EtlLock
	quoteLock   *QuoteLock
	Run         sqlcdb.EtlRun
	finished    bool
}

// UpdateProgress persists live progress fields for this run.
func (a *ActiveRun) UpdateProgress(ctx context.Context, currentSource *string, rowsWritten *int64) error {
	if rowsWritten != nil && *rowsWritten < 0 {
		return fmt.Errorf("rows_written must be >= 0 (got %d)", *rowsWritten)
	}
	if currentSource == nil && rowsWritten == nil {
		return nil
	}
	params := sqlcdb.UpdateEtlRunProgressParams{ID: a.Run.ID}
	if currentSource != nil {
		params.CurrentSource = sql.NullString{String: *currentSource, Valid: true}
	}
	if rowsWritten != nil {
		params.RowsWritten = sql.NullInt64{Int64: *rowsWritten, Valid: true}
	}
	if _, err := a.Coordinator.q.UpdateEtlRunProgress(ctx, params); err != nil {
		return fmt.Errorf("update etl progress: %w", err)
	}
	if currentSource != nil {
		a.Run.CurrentSource = sql.NullString{String: *currentSource, Valid: true}
	}
	if rowsWritten != nil {
		a.Run.RowsWritten = *rowsWritten
	}
	return nil
}

// FinishOptions carries optional fields for ActiveRun.Finish.
type FinishOptions struct {
	RowsWritten  *int64
	Summary      map[string]any
	ErrorMessage *string
}

// Finish marks this run succeeded or failed. Idempotent.
func (a *ActiveRun) Finish(ctx context.Context, status string, opts FinishOptions) error {
	if a.finished {
		return nil
	}
	if status != RunSucceeded && status != RunFailed {
		return fmt.Errorf("invalid run status %q (choose succeeded or failed)", status)
	}
	if opts.RowsWritten != nil && *opts.RowsWritten < 0 {
		return fmt.Errorf("rows_written must be >= 0 (got %d)", *opts.RowsWritten)
	}
	params := sqlcdb.FinishEtlRunParams{
		Status:     status,
		FinishedAt: sql.NullString{String: UtcNowISO(), Valid: true},
		ID:         a.Run.ID,
	}
	if opts.RowsWritten != nil {
		params.RowsWritten = sql.NullInt64{Int64: *opts.RowsWritten, Valid: true}
	}
	if opts.Summary != nil {
		raw, err := json.Marshal(opts.Summary)
		if err != nil {
			return fmt.Errorf("marshal etl summary: %w", err)
		}
		params.SummaryJson = sql.NullString{String: string(raw), Valid: true}
	}
	if opts.ErrorMessage != nil {
		params.ErrorMessage = sql.NullString{String: *opts.ErrorMessage, Valid: true}
	}
	if _, err := a.Coordinator.q.FinishEtlRun(ctx, params); err != nil {
		return fmt.Errorf("finish etl run: %w", err)
	}
	if row, err := a.Coordinator.q.GetEtlRun(ctx, a.Run.ID); err == nil {
		a.Run = row
	}
	a.finished = true
	return nil
}

func (a *ActiveRun) Release() {
	if a.Lock != nil {
		a.Lock.Release()
	}
	if a.quoteLock != nil {
		a.quoteLock.Release()
	}
}

// StartRun acquires the flock, reconciles stale runs, and inserts a
// running row.
func (c *Coordinator) StartRun(ctx context.Context, jobType, triggerSource string) (*ActiveRun, error) {
	if !validJobTypes[jobType] {
		return nil, fmt.Errorf("invalid job_type %q", jobType)
	}
	if !validTriggerSources[triggerSource] {
		return nil, fmt.Errorf("invalid trigger_source %q", triggerSource)
	}
	lock := NewEtlLock(c.DBPath)
	if err := lock.Acquire(); err != nil {
		return nil, err
	}
	releaseOnErr := func(err error) (*ActiveRun, error) {
		lock.Release()
		return nil, err
	}
	if _, err := c.ReconcileStaleRuns(ctx, true); err != nil {
		return releaseOnErr(err)
	}
	run, err := c.q.InsertEtlRun(ctx, sqlcdb.InsertEtlRunParams{
		JobType:       jobType,
		TriggerSource: triggerSource,
		CurrentSource: sql.NullString{},
		Pid:           sql.NullInt64{Int64: int64(os.Getpid()), Valid: true},
	})
	if err != nil {
		return releaseOnErr(fmt.Errorf("insert etl_runs row: %w", err))
	}
	return &ActiveRun{Coordinator: c, Lock: lock, Run: run}, nil
}

func (c *Coordinator) reconcileStaleQuoteRuns(ctx context.Context) error {
	if err := c.q.MarkStaleQuoteRunsFailed(ctx, sqlcdb.MarkStaleQuoteRunsFailedParams{
		FinishedAt:   sql.NullString{String: UtcNowISO(), Valid: true},
		ErrorMessage: sql.NullString{String: StaleLockErrorMessage, Valid: true},
	}); err != nil {
		return fmt.Errorf("reconcile stale quote runs: %w", err)
	}
	return nil
}

func (c *Coordinator) StartQuoteRun(ctx context.Context, jobType, triggerSource string) (*ActiveRun, error) {
	if !validJobTypes[jobType] {
		return nil, fmt.Errorf("invalid job_type %q", jobType)
	}
	if !validTriggerSources[triggerSource] {
		return nil, fmt.Errorf("invalid trigger_source %q", triggerSource)
	}
	lock := NewQuoteLock(c.DBPath)
	ok, err := lock.TryAcquire()
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, &AlreadyRunningError{LockPath: lock.LockPath}
	}
	releaseOnErr := func(err error) (*ActiveRun, error) {
		lock.Release()
		return nil, err
	}
	if err := c.reconcileStaleQuoteRuns(ctx); err != nil {
		return releaseOnErr(err)
	}
	run, err := c.q.InsertEtlRun(ctx, sqlcdb.InsertEtlRunParams{
		JobType:       jobType,
		TriggerSource: triggerSource,
		CurrentSource: sql.NullString{},
		Pid:           sql.NullInt64{Int64: int64(os.Getpid()), Valid: true},
	})
	if err != nil {
		return releaseOnErr(fmt.Errorf("insert etl_runs row: %w", err))
	}
	return &ActiveRun{Coordinator: c, quoteLock: lock, Run: run}, nil
}

func (c *Coordinator) fetchSnapshot(ctx context.Context) (active, latest *sqlcdb.EtlRun, err error) {
	if row, err := c.q.GetActiveEtlRun(ctx); err == nil {
		r := row
		active = &r
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, nil, err
	}
	if row, err := c.q.GetLatestEtlRun(ctx); err == nil {
		r := row
		latest = &r
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, nil, err
	}
	return active, latest, nil
}

func isNoSuchTable(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "no such table")
}

func getLatestStatus(ctx context.Context, dbPath string, readQ, writeQ *sqlcdb.Queries) (Status, error) {
	locked := IsEtlLockHeld(dbPath)
	read := NewCoordinator(dbPath, readQ)
	active, latest, err := read.fetchSnapshot(ctx)
	if err != nil {
		if isNoSuchTable(err) {
			return Status{IsRunning: locked}, nil
		}
		return Status{}, fmt.Errorf("get latest etl status: %w", err)
	}
	if locked {
		return Status{IsRunning: true, ActiveRun: active, LatestRun: latest}, nil
	}
	if active != nil && active.JobType == JobStooq && IsLiveQuoteLockHeld(dbPath) {
		return Status{IsRunning: true, ActiveRun: active, LatestRun: latest}, nil
	}
	if active != nil {
		write := NewCoordinator(dbPath, writeQ)
		reconciled, err := write.ReconcileStaleRuns(ctx, false)
		if err != nil {
			return Status{}, err
		}
		active, latest, err = read.fetchSnapshot(ctx)
		if err != nil {
			return Status{}, fmt.Errorf("get latest etl status: %w", err)
		}
		if reconciled == 0 && IsEtlLockHeld(dbPath) {
			return Status{IsRunning: true, ActiveRun: active, LatestRun: latest}, nil
		}
	}
	return Status{IsRunning: false, LatestRun: latest}, nil
}

func (c *Coordinator) GetLatestStatus(ctx context.Context) (Status, error) {
	return getLatestStatus(ctx, c.DBPath, c.q, c.q)
}

func GetLatestStatusForManager(ctx context.Context, mgr *db.DBManager) (Status, error) {
	if mgr == nil {
		return Status{}, fmt.Errorf("etl status: nil db manager")
	}
	return getLatestStatus(ctx, mgr.Path(), mgr.ReadQueries(), mgr.Queries())
}

// GetLatestStatusForPath is the path-based entry point used by the web
// write guard / status endpoint: it opens a read-write handle when the
// database file exists (kept for callers without a DBManager; the web
// server prefers GetLatestStatusForManager when a manager is set).
func GetLatestStatusForPath(ctx context.Context, dbPath string) (Status, error) {
	locked := IsEtlLockHeld(dbPath)
	if _, err := os.Stat(dbPath); err != nil {
		return Status{IsRunning: locked}, nil
	}
	// Read-write handle: stale-run reconciliation writes (Python opens a
	// separate RW connection for that step).
	mgr, err := db.Open(dbPath)
	if err != nil {
		if isNoSuchTable(err) {
			return Status{IsRunning: locked}, nil
		}
		return Status{}, err
	}
	defer func() { _ = mgr.Close() }()
	c := NewCoordinator(dbPath, mgr.Queries())
	st, err := c.GetLatestStatus(ctx)
	if err != nil && isNoSuchTable(err) {
		return Status{IsRunning: locked}, nil
	}
	return st, err
}
