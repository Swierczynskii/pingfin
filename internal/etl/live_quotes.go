package etl

import "pingfin/internal/filelock"

func LiveQuoteLockPath(dbPath string) string {
	return dbPath + ".quotes.lock"
}

func IsLiveQuoteLockHeld(dbPath string) bool {
	return filelock.IsHeld(LiveQuoteLockPath(dbPath))
}

type QuoteLock struct {
	LockPath string
	lock     *filelock.Lock
}

func NewQuoteLock(dbPath string) *QuoteLock {
	lockPath := LiveQuoteLockPath(dbPath)
	return &QuoteLock{LockPath: lockPath, lock: filelock.New(lockPath)}
}

func (l *QuoteLock) TryAcquire() (bool, error) {
	if l.lock == nil {
		l.lock = filelock.New(l.LockPath)
	}
	return l.lock.TryAcquire()
}

func (l *QuoteLock) Release() {
	if l.lock != nil {
		l.lock.Release()
	}
}
