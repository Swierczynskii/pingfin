package logging

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseLevelAndNormalizeFormat(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{"", "debug", "INFO", "warn", "warning", "error"} {
		if _, err := ParseLevel(raw); err != nil {
			t.Fatalf("ParseLevel(%q) unexpected error: %v", raw, err)
		}
	}
	if _, err := ParseLevel("verbose"); err == nil {
		t.Fatal("expected error for invalid level")
	}

	for _, raw := range []string{"", "text", "TEXT", "json", "JSON"} {
		if _, err := NormalizeFormat(raw); err != nil {
			t.Fatalf("NormalizeFormat(%q) unexpected error: %v", raw, err)
		}
	}
	if _, err := NormalizeFormat("xml"); err == nil {
		t.Fatal("expected error for invalid format")
	}
}

func TestNewRedactsSensitiveKeysInJSONAndText(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	logger, closer, err := New(Options{
		Level:  "debug",
		Format: "json",
		Output: &buf,
	})
	if err != nil {
		t.Fatalf("New json: %v", err)
	}
	defer func() { _ = closer() }()

	logger.Info("auth check",
		"password", "super-secret-pass",
		"session_token", "tok-12345",
		"cookie", "sid=abc",
		"api_key", "key-xyz",
		"user_id", 42,
		slog.Group("credentials", "value", "nested-secret"),
	)

	var record map[string]any
	if err := json.Unmarshal(buf.Bytes(), &record); err != nil {
		t.Fatalf("unmarshal log line: %v (%s)", err, buf.String())
	}
	for _, key := range []string{"password", "session_token", "cookie", "api_key"} {
		if got := record[key]; got != RedactedValue {
			t.Fatalf("key %q = %v, want %q", key, got, RedactedValue)
		}
	}
	if creds, ok := record["credentials"].(map[string]any); !ok || creds["value"] != RedactedValue {
		t.Fatalf("nested credentials not redacted: %+v", record["credentials"])
	}
	if got := record["user_id"]; got != float64(42) {
		t.Fatalf("user_id = %v, want 42", got)
	}
	if strings.Contains(buf.String(), "super-secret-pass") || strings.Contains(buf.String(), "tok-12345") || strings.Contains(buf.String(), "nested-secret") {
		t.Fatalf("secret leaked in log output: %s", buf.String())
	}
}

func TestNewLevelFiltering(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	logger, closer, err := New(Options{
		Level:  "warn",
		Format: "text",
		Output: &buf,
	})
	if err != nil {
		t.Fatalf("New text: %v", err)
	}
	defer func() { _ = closer() }()

	logger.Debug("debug-msg")
	logger.Info("info-msg")
	logger.Warn("warn-msg", "secret_key", "hide-me")
	logger.Error("error-msg")

	out := buf.String()
	if strings.Contains(out, "debug-msg") || strings.Contains(out, "info-msg") {
		t.Fatalf("debug/info should be filtered at warn level: %s", out)
	}
	if !strings.Contains(out, "warn-msg") || !strings.Contains(out, "error-msg") {
		t.Fatalf("warn/error missing from output: %s", out)
	}
	if strings.Contains(out, "hide-me") || !strings.Contains(out, RedactedValue) {
		t.Fatalf("expected secret redaction in text output: %s", out)
	}
}

func TestNewLogFile(t *testing.T) {
	t.Parallel()
	logPath := filepath.Join(t.TempDir(), "pingfin.log")
	logger, closer, err := New(Options{
		Level:    "info",
		Format:   "text",
		FilePath: logPath,
	})
	if err != nil {
		t.Fatalf("New with FilePath: %v", err)
	}
	logger.Info("file-log-entry", "path", "/health")
	if err := closer(); err != nil {
		t.Fatalf("closer: %v", err)
	}
	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if !strings.Contains(string(raw), "file-log-entry") {
		t.Fatalf("expected log entry in file, got: %s", string(raw))
	}
}
