package etl

import "os"

func LiveQuoteLockPath(dbPath string) string {
	return dbPath + ".quotes.lock"
}

func IsLiveQuoteLockHeld(dbPath string) bool {
	return isFlockHeld(LiveQuoteLockPath(dbPath))
}

type QuoteLock struct {
	LockPath string
	file     *os.File
}

func NewQuoteLock(dbPath string) *QuoteLock {
	return &QuoteLock{LockPath: LiveQuoteLockPath(dbPath)}
}

func (l *QuoteLock) TryAcquire() (bool, error) {
	if l.file != nil {
		return true, nil
	}
	f, ok, err := tryAcquireFlock(l.LockPath)
	if err != nil || !ok {
		return false, err
	}
	l.file = f
	return true, nil
}

func (l *QuoteLock) Release() {
	releaseFlock(&l.file)
}
