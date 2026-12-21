package sqlutil

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestNullAndIdentifierHelpers(t *testing.T) {
	if got := QuoteIdentifier(`my"table`); got != `"my""table"` {
		t.Fatalf("QuoteIdentifier = %q", got)
	}
	if !IsNoSuchTable(errors.New("SQL logic error: no such table: app_settings")) {
		t.Fatal("expected IsNoSuchTable true")
	}
	if !IsConstraintErr(errors.New("UNIQUE constraint failed: accounts.name")) {
		t.Fatal("expected IsConstraintErr true")
	}
	s := "abc"
	ns := NullString(&s)
	if !ns.Valid || ns.String != "abc" || *StringPtr(ns) != "abc" {
		t.Fatalf("unexpected NullString roundtrip: %+v", ns)
	}
	if NullStringValue("   ").Valid {
		t.Fatal("expected blank NullStringValue to be invalid")
	}
	v := int64(42)
	ni := NullInt64(&v)
	if NullInt64Value(ni) != 42 || *Int64Ptr(ni) != 42 {
		t.Fatalf("unexpected NullInt64 roundtrip: %+v", ni)
	}
	if NullInt64Value(sql.NullInt64{}) != 0 {
		t.Fatal("expected invalid NullInt64Value to be 0")
	}
}

func TestPaginationAndFiles(t *testing.T) {
	p := NormalizePage(PageParams{Page: 0, PerPage: 500})
	if p.Page != 1 || p.PerPage != MaxPerPage {
		t.Fatalf("NormalizePage = %+v", p)
	}
	if got := (PageParams{Page: 9, PerPage: 10}).ClampToTotal(25); got != 3 {
		t.Fatalf("ClampToTotal = %d, want 3", got)
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "a.db")
	dst := filepath.Join(dir, "b.db")
	if err := os.WriteFile(src, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := CopyFile(src, dst); err != nil {
		t.Fatalf("CopyFile: %v", err)
	}
	_ = os.WriteFile(dst+"-wal", []byte("w"), 0o600)
	_ = os.WriteFile(dst+"-shm", []byte("s"), 0o600)
	CleanupSQLiteSidecars(dst)
	if _, err := os.Stat(dst + "-wal"); !os.IsNotExist(err) {
		t.Fatal("expected -wal sidecar removed")
	}
}
