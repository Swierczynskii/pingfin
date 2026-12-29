package etl

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"pingfin/internal/db"
	"pingfin/internal/db/sqlcdb"
	"pingfin/internal/filelock"
	"pingfin/internal/sqlutil"
	"pingfin/internal/timeutil"
)

const (
	JobAll      = "ALL"
	JobNBP      = "NBP"
	JobCPI      = "CPI"
	JobPrices   = "PRICES"
	JobYfinance = "YFINANCE"
	JobQuotes   = "QUOTES"
)

const (
	RunRunning   = "running"
	RunSucceeded = "succeeded"
	RunFailed    = "failed"
)

const (
	TriggerScheduled = "SCHEDULED"
	TriggerUI        = "UI"
	TriggerCLI       = "CLI"
)

const StaleLockErrorMessage = "Marked failed after stale lock recovery (process terminated unexpectedly)"

var validJobTypes = map[string]bool{
	JobAll: true, JobNBP: true, JobCPI: true,
	JobPrices: true, JobYfinance: true, JobQuotes: true,
}

var validTriggerSources = map[string]bool{
	TriggerScheduled: true, TriggerUI: true, TriggerCLI: true,
}

type AlreadyRunningError = filelock.AlreadyRunningError

func IsAlreadyRunning(err error) bool {
	return filelock.IsAlreadyRunning(err)
}

func UtcNowISO() string {
	return timeutil.UTCNowISO(time.Time{})
}

func EtlLockPath(dbPath string) string {
	return dbPath + ".etl.lock"
}

func IsEtlLockHeld(dbPath string) bool {
	return filelock.IsHeld(EtlLockPath(dbPath))
}

type EtlLock struct {
	DBPath   string
	LockPath string
	lock     *filelock.Lock
	acquired bool
}

func NewEtlLock(dbPath string) *EtlLock {
	lockPath := EtlLockPath(dbPath)
	return &EtlLock{DBPath: dbPath, LockPath: lockPath, lock: filelock.New(lockPath)}
}

func (l *EtlLock) Acquire() error {
	if l.lock == nil {
		l.lock = filelock.New(l.LockPath)
	}
	ok, err := l.lock.TryAcquire()
	if err != nil {
		return err
	}
	if !ok {
		return &AlreadyRunningError{LockPath: l.LockPath}
	}
	l.acquired = true
	return nil
}

func (l *EtlLock) Release() {
	l.acquired = false
	if l.lock != nil {
		l.lock.Release()
	}
}

func ParseSummary(run sqlcdb.EtlRun) map[string]any {
	var parsed map[string]any
	if err := json.Unmarshal([]byte(run.SummaryJson), &parsed); err != nil || parsed == nil {
		return map[string]any{}
	}
	return parsed
}

type Status struct {
	IsRunning bool
	ActiveRun *sqlcdb.EtlRun
	LatestRun *sqlcdb.EtlRun
}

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
	reconciled := sqlutil.RowsAffected(res)
	if reconciled > 0 {
		slog.Warn("reconciled stale etl runs", "count", reconciled)
	}
	return reconciled, nil
}

type ActiveRun struct {
	Coordinator *Coordinator
	Lock        *EtlLock
	quoteLock   *QuoteLock
	Run         sqlcdb.EtlRun
	finished    bool
}

func (a *ActiveRun) UpdateProgress(ctx context.Context, currentSource *string, rowsWritten *int64) error {
	if rowsWritten != nil && *rowsWritten < 0 {
		return fmt.Errorf("rows_written must be >= 0 (got %d)", *rowsWritten)
	}
	if currentSource == nil && rowsWritten == nil {
		return nil
	}
	params := sqlcdb.UpdateEtlRunProgressParams{
		ID:            a.Run.ID,
		CurrentSource: sqlutil.NullString(currentSource),
		RowsWritten:   sqlutil.NullInt64(rowsWritten),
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

type FinishOptions struct {
	RowsWritten  *int64
	Summary      map[string]any
	ErrorMessage *string
}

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
		Status:       status,
		FinishedAt:   sql.NullString{String: UtcNowISO(), Valid: true},
		ID:           a.Run.ID,
		RowsWritten:  sqlutil.NullInt64(opts.RowsWritten),
		ErrorMessage: sqlutil.NullString(opts.ErrorMessage),
	}
	if opts.Summary != nil {
		raw, err := json.Marshal(opts.Summary)
		if err != nil {
			return fmt.Errorf("marshal etl summary: %w", err)
		}
		params.SummaryJson = sql.NullString{String: string(raw), Valid: true}
	}
	if _, err := a.Coordinator.q.FinishEtlRun(ctx, params); err != nil {
		return fmt.Errorf("finish etl run: %w", err)
	}
	if row, err := a.Coordinator.q.GetEtlRun(ctx, a.Run.ID); err == nil {
		a.Run = row
	}
	a.finished = true
	if status == RunFailed {
		errMsg := ""
		if opts.ErrorMessage != nil {
			errMsg = *opts.ErrorMessage
		}
		slog.Error("etl run failed", "run_id", a.Run.ID, "job_type", a.Run.JobType, "rows_written", a.Run.RowsWritten, "error", errMsg)
	} else {
		slog.Info("etl run finished", "run_id", a.Run.ID, "job_type", a.Run.JobType, "status", status, "rows_written", a.Run.RowsWritten)
	}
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
	slog.Info("etl run started", "run_id", run.ID, "job_type", jobType, "trigger", triggerSource)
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
	slog.Info("etl run started", "run_id", run.ID, "job_type", jobType, "trigger", triggerSource)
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

func getLatestStatus(ctx context.Context, dbPath string, readQ, writeQ *sqlcdb.Queries) (Status, error) {
	locked := IsEtlLockHeld(dbPath)
	read := NewCoordinator(dbPath, readQ)
	active, latest, err := read.fetchSnapshot(ctx)
	if err != nil {
		if sqlutil.IsNoSuchTable(err) {
			return Status{IsRunning: locked}, nil
		}
		return Status{}, fmt.Errorf("get latest etl status: %w", err)
	}
	if locked {
		return Status{IsRunning: true, ActiveRun: active, LatestRun: latest}, nil
	}
	if active != nil && active.JobType == JobQuotes && IsLiveQuoteLockHeld(dbPath) {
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

func GetLatestStatusForPath(ctx context.Context, dbPath string) (Status, error) {
	locked := IsEtlLockHeld(dbPath)
	if _, err := os.Stat(dbPath); err != nil {
		return Status{IsRunning: locked}, nil
	}
	mgr, err := db.Open(dbPath)
	if err != nil {
		if sqlutil.IsNoSuchTable(err) {
			return Status{IsRunning: locked}, nil
		}
		return Status{}, err
	}
	defer func() { _ = mgr.Close() }()
	c := NewCoordinator(dbPath, mgr.Queries())
	st, err := c.GetLatestStatus(ctx)
	if err != nil && sqlutil.IsNoSuchTable(err) {
		return Status{IsRunning: locked}, nil
	}
	return st, err
}
