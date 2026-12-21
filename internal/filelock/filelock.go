package filelock

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

type AlreadyRunningError struct {
	LockPath string
}

func (e *AlreadyRunningError) Error() string {
	return fmt.Sprintf("Another ETL run is already in progress (lock held: %s)", e.LockPath)
}

func IsAlreadyRunning(err error) bool {
	var target *AlreadyRunningError
	return errors.As(err, &target)
}

type Lock struct {
	Path string
	file *os.File
}

func New(lockPath string) *Lock {
	return &Lock{Path: lockPath}
}

func IsHeld(lockPath string) bool {
	if _, err := os.Stat(lockPath); err != nil {
		return false
	}
	f, err := os.OpenFile(lockPath, os.O_RDWR, 0)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	acquired, err := tryLockFile(f)
	if err != nil {
		return false
	}
	if !acquired {
		return true
	}
	unlockFile(f)
	return false
}

func (l *Lock) TryAcquire() (bool, error) {
	if l.file != nil {
		return true, nil
	}
	if err := os.MkdirAll(filepath.Dir(l.Path), 0o755); err != nil {
		return false, fmt.Errorf("create lock dir: %w", err)
	}
	f, err := os.OpenFile(l.Path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return false, fmt.Errorf("open lock file %s: %w", l.Path, err)
	}
	acquired, err := tryLockFile(f)
	if err != nil {
		_ = f.Close()
		return false, fmt.Errorf("lock %s: %w", l.Path, err)
	}
	if !acquired {
		_ = f.Close()
		return false, nil
	}
	_ = f.Truncate(0)
	_, _ = f.Seek(0, 0)
	_, _ = fmt.Fprintf(f, "%d\n", os.Getpid())
	l.file = f
	return true, nil
}

func (l *Lock) Release() {
	if l.file == nil {
		return
	}
	f := l.file
	l.file = nil
	unlockFile(f)
	_ = f.Close()
}
