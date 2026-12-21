package etl

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEmbeddedYFinanceScriptMatchesRepo(t *testing.T) {
	repoScript, err := os.ReadFile(filepath.Join("..", "..", "scripts", "yfinance_fetch.py"))
	if err != nil {
		t.Fatalf("read repo script: %v", err)
	}
	if !bytes.Equal(embeddedYFinanceScript, repoScript) {
		t.Fatalf("embedded yfinance_fetch.py differs from scripts/yfinance_fetch.py")
	}
}

func TestYFinanceCmdFromEnvAutoDetectsWhenUnset(t *testing.T) {
	t.Setenv(YFinanceCmdEnv, "")
	if err := os.Unsetenv(YFinanceCmdEnv); err != nil {
		t.Fatalf("unset %s: %v", YFinanceCmdEnv, err)
	}
	uvPath := findUVBinary()
	cmd := YFinanceCmdFromEnv()
	if uvPath == "" {
		if cmd != "" {
			t.Fatalf("cmd = %q, want empty when uv unavailable", cmd)
		}
		return
	}
	if cmd == "" {
		t.Fatalf("YFinanceCmdFromEnv() returned empty string when uv is at %q", uvPath)
	}
	if !strings.Contains(cmd, "run --quiet") {
		t.Fatalf("cmd = %q, expected 'run --quiet'", cmd)
	}
	if !YFinanceAvailable(cmd) {
		t.Fatalf("YFinanceAvailable(%q) = false, want true", cmd)
	}
}

func TestYFinanceCmdFromEnvRespectsEmptyDisableAndOverride(t *testing.T) {
	t.Setenv(YFinanceCmdEnv, "")
	if got := YFinanceCmdFromEnv(); got != "" {
		t.Fatalf("empty env gave %q, want empty string", got)
	}
	t.Setenv(YFinanceCmdEnv, "custom-cmd --flag")
	if got := YFinanceCmdFromEnv(); got != "custom-cmd --flag" {
		t.Fatalf("override env gave %q, want %q", got, "custom-cmd --flag")
	}
}

func TestEnsureYFinanceScriptMaterializesEmbedded(t *testing.T) {
	cacheDir := t.TempDir()
	workDir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheDir)
	prevWD, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(workDir); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	t.Cleanup(func() {
		_ = os.Chdir(prevWD)
	})
	path, err := ensureYFinanceScript()
	if err != nil {
		t.Fatalf("ensureYFinanceScript: %v", err)
	}
	wantPrefix := filepath.Join(cacheDir, "pingfin", "yfinance_fetch.py")
	if path != wantPrefix {
		t.Fatalf("path = %q, want %q", path, wantPrefix)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read materialized script: %v", err)
	}
	if !bytes.Equal(data, embeddedYFinanceScript) {
		t.Fatalf("materialized script content does not match embedded script")
	}
}
