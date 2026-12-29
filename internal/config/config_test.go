package config

import "testing"

func TestFromMapDefaults(t *testing.T) {
	t.Parallel()
	cfg, err := FromMap(nil)
	if err != nil {
		t.Fatalf("FromMap(nil): %v", err)
	}
	if cfg.Bind != LoopbackHost || cfg.Port != DefaultPort || cfg.DBPath != DefaultDBPath {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
}

func TestFromMapOverrides(t *testing.T) {
	t.Parallel()
	cfg, err := FromMap([]string{
		"PINGFIN_BIND=127.0.0.1",
		"PINGFIN_PORT=4000",
		"PINGFIN_DB_PATH=/tmp/test.db",
	})
	if err != nil {
		t.Fatalf("FromMap: %v", err)
	}
	if cfg.Port != 4000 || cfg.DBPath != "/tmp/test.db" {
		t.Fatalf("unexpected config: %+v", cfg)
	}
}

func TestFromMapLiveQuotesOverrides(t *testing.T) {
	t.Parallel()
	cfg, err := FromMap([]string{
		"PINGFIN_LIVE_QUOTES_ENABLED=true",
		"PINGFIN_LIVE_QUOTES_INTERVAL_MINUTES=15",
		"PINGFIN_MARKET_HOURS_ONLY=0",
	})
	if err != nil {
		t.Fatalf("FromMap: %v", err)
	}
	if cfg.LiveQuotesEnabled == nil || !*cfg.LiveQuotesEnabled {
		t.Fatalf("LiveQuotesEnabled = %v", cfg.LiveQuotesEnabled)
	}
	if cfg.LiveQuotesIntervalMinutes == nil || *cfg.LiveQuotesIntervalMinutes != 15 {
		t.Fatalf("LiveQuotesIntervalMinutes = %v", cfg.LiveQuotesIntervalMinutes)
	}
	if cfg.MarketHoursOnly == nil || *cfg.MarketHoursOnly {
		t.Fatalf("MarketHoursOnly = %v", cfg.MarketHoursOnly)
	}
	for _, env := range [][]string{
		{"PINGFIN_LIVE_QUOTES_ENABLED=maybe"},
		{"PINGFIN_LIVE_QUOTES_INTERVAL_MINUTES=0"},
		{"PINGFIN_LIVE_QUOTES_INTERVAL_MINUTES=abc"},
		{"PINGFIN_MARKET_HOURS_ONLY=maybe"},
	} {
		if _, err := FromMap(env); err == nil {
			t.Fatalf("expected error for %v", env)
		}
	}
}

func TestFromMapRejectsNonLoopback(t *testing.T) {
	t.Parallel()
	if _, err := FromMap([]string{"PINGFIN_BIND=0.0.0.0"}); err == nil {
		t.Fatal("expected error for non-loopback bind")
	}
}

func TestFromMapRejectsInvalidPort(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{"not-a-port", "0", "65536", "-1"} {
		if _, err := FromMap([]string{"PINGFIN_PORT=" + raw}); err == nil {
			t.Fatalf("expected error for PINGFIN_PORT=%q", raw)
		}
	}
}

func TestFromMapLoggingConfig(t *testing.T) {
	t.Parallel()
	def, err := FromMap(nil)
	if err != nil {
		t.Fatalf("FromMap(nil): %v", err)
	}
	if def.LogLevel != DefaultLogLevel || def.LogFormat != DefaultLogFormat || def.LogFile != "" {
		t.Fatalf("unexpected default logging config: %+v", def)
	}

	cfg, err := FromMap([]string{
		"PINGFIN_LOG_LEVEL=DEBUG",
		"PINGFIN_LOG_FORMAT=JSON",
		"PINGFIN_LOG_FILE=/tmp/pingfin.log",
	})
	if err != nil {
		t.Fatalf("FromMap logging overrides: %v", err)
	}
	if cfg.LogLevel != "debug" || cfg.LogFormat != "json" || cfg.LogFile != "/tmp/pingfin.log" {
		t.Fatalf("unexpected logging overrides: %+v", cfg)
	}

	for _, env := range [][]string{
		{"PINGFIN_LOG_LEVEL=trace"},
		{"PINGFIN_LOG_FORMAT=yaml"},
	} {
		if _, err := FromMap(env); err == nil {
			t.Fatalf("expected error for %v", env)
		}
	}
}
