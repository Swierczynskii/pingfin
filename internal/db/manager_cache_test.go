package db

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestCachedUILanguageCachesAndNotifyWriteInvalidates(t *testing.T) {
	ctx := context.Background()
	mgr, _ := newTestManager(t)

	if lang := mgr.CachedUILanguage(ctx); lang != DefaultUILanguage {
		t.Fatalf("initial lang = %q, want %q", lang, DefaultUILanguage)
	}
	if _, err := SaveUILanguage(ctx, mgr, "pl"); err != nil {
		t.Fatalf("SaveUILanguage: %v", err)
	}
	if lang := mgr.CachedUILanguage(ctx); lang != "pl" {
		t.Fatalf("lang after save = %q, want pl", lang)
	}
	// Bypass the cache with a direct write on the same pool: the cached
	// value must still be served (proving no per-request DB read).
	if _, err := mgr.DB().ExecContext(ctx,
		"UPDATE app_settings SET value = 'en' WHERE key = ?", KeyUILanguage); err != nil {
		t.Fatalf("direct update: %v", err)
	}
	if lang := mgr.CachedUILanguage(ctx); lang != "pl" {
		t.Fatalf("cached lang = %q, want pl (cache not consulted)", lang)
	}
	gen := mgr.WriteGeneration()
	mgr.NotifyWrite()
	if mgr.WriteGeneration() <= gen {
		t.Fatal("NotifyWrite did not bump generation")
	}
	if lang := mgr.CachedUILanguage(ctx); lang != "en" {
		t.Fatalf("lang after NotifyWrite = %q, want en", lang)
	}
}

func TestSwapInvalidatesCachedUILanguageAndBumpsGeneration(t *testing.T) {
	ctx := context.Background()
	mgr, path := newTestManager(t)
	if _, err := SaveUILanguage(ctx, mgr, "pl"); err != nil {
		t.Fatalf("SaveUILanguage: %v", err)
	}
	if lang := mgr.CachedUILanguage(ctx); lang != "pl" {
		t.Fatalf("lang = %q, want pl", lang)
	}
	gen := mgr.WriteGeneration()

	// Replacement database with the default (en) language.
	altPath := filepath.Join(t.TempDir(), "alt.db")
	alt, _, err := OpenInitialized(altPath)
	if err != nil {
		t.Fatalf("OpenInitialized alt: %v", err)
	}
	if _, err := SaveUILanguage(ctx, alt, "en"); err != nil {
		t.Fatalf("alt SaveUILanguage: %v", err)
	}
	if _, err := alt.DB().ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		t.Fatalf("checkpoint alt: %v", err)
	}
	if err := alt.Close(); err != nil {
		t.Fatalf("close alt: %v", err)
	}

	err = mgr.Swap(func() error {
		for _, suffix := range []string{"-wal", "-shm"} {
			_ = os.Remove(path + suffix)
		}
		src, err := os.Open(altPath)
		if err != nil {
			return err
		}
		defer func() { _ = src.Close() }()
		dst, err := os.Create(path)
		if err != nil {
			return err
		}
		defer func() { _ = dst.Close() }()
		_, err = io.Copy(dst, src)
		return err
	})
	if err != nil {
		t.Fatalf("Swap: %v", err)
	}
	if mgr.WriteGeneration() <= gen {
		t.Fatal("Swap did not bump generation")
	}
	if lang := mgr.CachedUILanguage(ctx); lang != "en" {
		t.Fatalf("lang after Swap = %q, want en (stale cache served)", lang)
	}
}

func TestDataVersionChangesOnExternalWrite(t *testing.T) {
	ctx := context.Background()
	mgr, path := newTestManager(t)
	dv1, err := mgr.DataVersion(ctx)
	if err != nil {
		t.Fatalf("DataVersion: %v", err)
	}
	// Write through an independent connection (the "ETL subprocess" case).
	other, err := Open(path)
	if err != nil {
		t.Fatalf("Open other: %v", err)
	}
	defer func() { _ = other.Close() }()
	if _, err := SaveUILanguage(ctx, other, "pl"); err != nil {
		t.Fatalf("other SaveUILanguage: %v", err)
	}
	dv2, err := mgr.DataVersion(ctx)
	if err != nil {
		t.Fatalf("DataVersion after external write: %v", err)
	}
	if dv2 == dv1 {
		t.Fatalf("data_version unchanged (%d) after external write", dv1)
	}
}
