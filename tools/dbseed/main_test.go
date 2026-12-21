package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunCreatesSeededDatabase(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "seed.db")
	var out bytes.Buffer
	if err := run(context.Background(), []string{path}, &out); err != nil {
		t.Fatalf("run: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("seeded db missing: %v", err)
	}
	if !strings.Contains(out.String(), path) {
		t.Errorf("stdout = %q, want mention of %s", out.String(), path)
	}
}

func TestRunIfMissingKeepsExisting(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "seed.db")
	if err := os.WriteFile(path, []byte("placeholder"), 0o600); err != nil {
		t.Fatalf("write placeholder: %v", err)
	}
	var out bytes.Buffer
	if err := run(context.Background(), []string{"--if-missing", path}, &out); err != nil {
		t.Fatalf("run: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(data) != "placeholder" {
		t.Errorf("existing database was overwritten despite --if-missing")
	}
	if !strings.Contains(out.String(), "already exists") {
		t.Errorf("stdout = %q", out.String())
	}
}

func TestRunRejectsExtraArgs(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	if err := run(context.Background(), []string{"a.db", "b.db"}, &out); err == nil {
		t.Fatal("run with two paths = nil, want error")
	}
}
