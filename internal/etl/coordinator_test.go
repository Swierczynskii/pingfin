package etl

import (
	"context"
	"errors"
	"os"
	"testing"
)

func TestSingleFlightFlockRejectsConcurrentAcquisition(t *testing.T) {
	mgr, path := newTestManager(t)
	_ = mgr
	if IsEtlLockHeld(path) {
		t.Fatal("lock should not be held initially")
	}
	if _, err := os.Stat(EtlLockPath(path)); !os.IsNotExist(err) {
		t.Fatal("probe must not create a lockfile")
	}

	first := NewEtlLock(path)
	if err := first.Acquire(); err != nil {
		t.Fatalf("acquire first: %v", err)
	}
	defer first.Release()
	if first.file == nil {
		t.Fatal("first lock should be acquired")
	}
	if !IsEtlLockHeld(path) {
		t.Fatal("lock should read as held")
	}

	second := NewEtlLock(path)
	err := second.Acquire()
	var already *AlreadyRunningError
	if !errors.As(err, &already) {
		t.Fatalf("second acquire error = %v, want AlreadyRunningError", err)
	}
	if second.file != nil {
		t.Fatal("second lock must not be acquired")
	}

	coord := NewCoordinator(path, mgr.Queries())
	if _, err := coord.StartRun(context.Background(), JobAll, TriggerCLI); !IsAlreadyRunning(err) {
		t.Fatalf("StartRun while locked = %v, want AlreadyRunning", err)
	}
}

func TestStaleLockRecoveryOnGetLatestStatus(t *testing.T) {
	mgr, path := newTestManager(t)
	exec(t, mgr, `INSERT INTO etl_runs (job_type, status, trigger_source, current_source, pid)
		VALUES ('NBP', 'running', 'SCHEDULED', 'NBP', 999999)`)

	coord := NewCoordinator(path, mgr.Queries())
	status, err := coord.GetLatestStatus(context.Background())
	if err != nil {
		t.Fatalf("GetLatestStatus: %v", err)
	}
	if status.IsRunning {
		t.Fatal("stale run must not read as running after recovery")
	}
	if status.ActiveRun != nil {
		t.Fatal("active run should be reconciled away")
	}
	if status.LatestRun == nil {
		t.Fatal("latest run missing")
	}
	if status.LatestRun.Status != RunFailed {
		t.Fatalf("latest status = %q, want failed", status.LatestRun.Status)
	}
	if !status.LatestRun.ErrorMessage.Valid || status.LatestRun.ErrorMessage.String != StaleLockErrorMessage {
		t.Fatalf("error message = %v, want stale message", status.LatestRun.ErrorMessage)
	}
}

func TestStaleLockRecoveryOnNextStartRun(t *testing.T) {
	mgr, path := newTestManager(t)
	exec(t, mgr, `INSERT INTO etl_runs (job_type, status, trigger_source, current_source, pid)
		VALUES ('ALL', 'running', 'CLI', 'PRICES', 888888)`)
	var staleID int64
	if err := mgr.DB().QueryRowContext(context.Background(),
		"SELECT MAX(id) FROM etl_runs").Scan(&staleID); err != nil {
		t.Fatalf("read stale id: %v", err)
	}

	coord := NewCoordinator(path, mgr.Queries())
	active, err := coord.StartRun(context.Background(), JobNBP, TriggerUI)
	if err != nil {
		t.Fatalf("StartRun: %v", err)
	}
	defer active.Release()
	defer func() { _ = active.Finish(context.Background(), RunSucceeded, FinishOptions{}) }()
	if active.Run.Status != RunRunning || active.Run.JobType != JobNBP || active.Run.TriggerSource != TriggerUI {
		t.Fatalf("active run = %+v", active.Run)
	}
	if active.Run.ID == staleID {
		t.Fatal("new run must have a fresh id")
	}
	var status, finishedAt, errMsg string
	if err := mgr.DB().QueryRowContext(context.Background(),
		"SELECT status, finished_at, error_message FROM etl_runs WHERE id = ?", staleID).
		Scan(&status, &finishedAt, &errMsg); err != nil {
		t.Fatalf("read stale row: %v", err)
	}
	if status != RunFailed || finishedAt == "" || errMsg != StaleLockErrorMessage {
		t.Fatalf("stale row = %q %q %q", status, finishedAt, errMsg)
	}
}

func TestProgressUpdatesAndCompletionLifecycle(t *testing.T) {
	mgr, path := newTestManager(t)
	coord := NewCoordinator(path, mgr.Queries())
	ctx := context.Background()
	active, err := coord.StartRun(ctx, JobAll, TriggerCLI)
	if err != nil {
		t.Fatalf("StartRun: %v", err)
	}
	src := "NBP"
	rows := int64(12)
	if err := active.UpdateProgress(ctx, &src, &rows); err != nil {
		t.Fatalf("UpdateProgress: %v", err)
	}
	running, err := coord.GetLatestStatus(ctx)
	if err != nil {
		t.Fatalf("GetLatestStatus while running: %v", err)
	}
	if !running.IsRunning || running.ActiveRun == nil {
		t.Fatal("expected running status with active run")
	}
	if !running.ActiveRun.CurrentSource.Valid || running.ActiveRun.CurrentSource.String != "NBP" ||
		running.ActiveRun.RowsWritten != 12 {
		t.Fatalf("active run progress = %+v", running.ActiveRun)
	}

	finalRows := int64(42)
	summary := map[string]any{"NBP": map[string]any{"rows": 12}, "PRICES": map[string]any{"rows": 30}}
	if err := active.Finish(ctx, RunSucceeded, FinishOptions{RowsWritten: &finalRows, Summary: summary}); err != nil {
		t.Fatalf("Finish: %v", err)
	}
	// Finish is idempotent.
	if err := active.Finish(ctx, RunFailed, FinishOptions{}); err != nil {
		t.Fatalf("second Finish: %v", err)
	}
	active.Release()

	done, err := coord.GetLatestStatus(ctx)
	if err != nil {
		t.Fatalf("GetLatestStatus done: %v", err)
	}
	if done.IsRunning || done.ActiveRun != nil || done.LatestRun == nil {
		t.Fatalf("done status = %+v", done)
	}
	if done.LatestRun.Status != RunSucceeded || done.LatestRun.RowsWritten != 42 ||
		!done.LatestRun.FinishedAt.Valid {
		t.Fatalf("latest = %+v", done.LatestRun)
	}
	parsed := ParseSummary(*done.LatestRun)
	nbp, _ := parsed["NBP"].(map[string]any)
	if nbp == nil || nbp["rows"] != float64(12) {
		t.Fatalf("summary = %v", parsed)
	}
}

func TestFailedRunCapturesErrorAndReleasesLock(t *testing.T) {
	mgr, path := newTestManager(t)
	coord := NewCoordinator(path, mgr.Queries())
	ctx := context.Background()
	active, err := coord.StartRun(ctx, JobNBP, TriggerScheduled)
	if err != nil {
		t.Fatalf("StartRun: %v", err)
	}
	src := "NBP"
	rows := int64(3)
	if err := active.UpdateProgress(ctx, &src, &rows); err != nil {
		t.Fatalf("UpdateProgress: %v", err)
	}
	runErr := errors.New("upstream NBP timeout")
	msg := runErr.Error()
	if ferr := active.Finish(ctx, RunFailed, FinishOptions{ErrorMessage: &msg}); ferr != nil {
		t.Fatalf("Finish: %v", ferr)
	}
	active.Release()
	if IsEtlLockHeld(path) {
		t.Fatal("lock must be released after managed run")
	}
	status, err := coord.GetLatestStatus(ctx)
	if err != nil {
		t.Fatalf("GetLatestStatus: %v", err)
	}
	if status.LatestRun == nil || status.LatestRun.Status != RunFailed ||
		status.LatestRun.RowsWritten != 3 ||
		!status.LatestRun.ErrorMessage.Valid || status.LatestRun.ErrorMessage.String != "upstream NBP timeout" {
		t.Fatalf("latest = %+v", status.LatestRun)
	}
}

func TestUpdateProgressRejectsNegativeRows(t *testing.T) {
	mgr, path := newTestManager(t)
	coord := NewCoordinator(path, mgr.Queries())
	active, err := coord.StartRun(context.Background(), JobNBP, TriggerCLI)
	if err != nil {
		t.Fatalf("StartRun: %v", err)
	}
	defer active.Release()
	neg := int64(-1)
	if err := active.UpdateProgress(context.Background(), nil, &neg); err == nil {
		t.Fatal("negative rows_written must error")
	}
}

func TestGetLatestStatusForPathMissingDB(t *testing.T) {
	path := t.TempDir() + "/missing.db"
	status, err := GetLatestStatusForPath(context.Background(), path)
	if err != nil {
		t.Fatalf("GetLatestStatusForPath: %v", err)
	}
	if status.IsRunning || status.LatestRun != nil {
		t.Fatalf("status = %+v", status)
	}
}
