package etl

import (
	"context"
	"path/filepath"
	"testing"

	"pingfin/internal/db"
)

func newTestManager(t *testing.T) (*db.DBManager, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "pingfin.db")
	mgr, _, err := db.OpenInitialized(path)
	if err != nil {
		t.Fatalf("OpenInitialized: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })
	return mgr, path
}

func exec(t *testing.T, mgr *db.DBManager, query string, args ...any) {
	t.Helper()
	if _, err := mgr.DB().ExecContext(context.Background(), query, args...); err != nil {
		t.Fatalf("exec %q: %v", query, err)
	}
}

func str(p *string) string {
	if p == nil {
		return "<nil>"
	}
	return *p
}
