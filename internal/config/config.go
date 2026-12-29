package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

const (
	LoopbackHost     = "127.0.0.1"
	DefaultPort      = 3000
	DefaultDBPath    = "pingfin.db"
	DefaultLogLevel  = "info"
	DefaultLogFormat = "text"
)

type Config struct {
	Bind                      string
	Port                      int
	DBPath                    string
	LogLevel                  string
	LogFormat                 string
	LogFile                   string
	LiveQuotesEnabled         *bool
	LiveQuotesIntervalMinutes *int
	MarketHoursOnly           *bool
}

func (c Config) Validate() error {
	if c.Bind != LoopbackHost {
		return fmt.Errorf("PINGFIN_BIND must be %q (got %q); PingFin must only listen on loopback behind Caddy", LoopbackHost, c.Bind)
	}
	if c.Port < 1 || c.Port > 65535 {
		return fmt.Errorf("port must be between 1 and 65535 (got %d)", c.Port)
	}
	if c.DBPath == "" {
		return fmt.Errorf("db path must not be empty")
	}
	if c.LogLevel != "" {
		switch strings.ToLower(strings.TrimSpace(c.LogLevel)) {
		case "debug", "info", "warn", "warning", "error":
		default:
			return fmt.Errorf("invalid log level %q (expected debug, info, warn, or error)", c.LogLevel)
		}
	}
	if c.LogFormat != "" {
		switch strings.ToLower(strings.TrimSpace(c.LogFormat)) {
		case "text", "json":
		default:
			return fmt.Errorf("invalid log format %q (expected text or json)", c.LogFormat)
		}
	}
	return nil
}

func FromEnv() (Config, error) {
	return FromMap(os.Environ())
}

func FromMap(env []string) (Config, error) {
	values := make(map[string]string, len(env))
	for _, entry := range env {
		if k, v, ok := strings.Cut(entry, "="); ok {
			values[k] = v
		}
	}
	cfg := Config{
		Bind:      LoopbackHost,
		Port:      DefaultPort,
		DBPath:    DefaultDBPath,
		LogLevel:  DefaultLogLevel,
		LogFormat: DefaultLogFormat,
	}
	if bind, ok := values["PINGFIN_BIND"]; ok {
		cfg.Bind = bind
	}
	if rawPort, ok := values["PINGFIN_PORT"]; ok {
		port, err := strconv.Atoi(rawPort)
		if err != nil {
			return Config{}, fmt.Errorf("invalid PINGFIN_PORT %q: %w", rawPort, err)
		}
		cfg.Port = port
	}
	if dbPath, ok := values["PINGFIN_DB_PATH"]; ok {
		cfg.DBPath = dbPath
	}
	if raw, ok := values["PINGFIN_LOG_LEVEL"]; ok && strings.TrimSpace(raw) != "" {
		cfg.LogLevel = strings.ToLower(strings.TrimSpace(raw))
	}
	if raw, ok := values["PINGFIN_LOG_FORMAT"]; ok && strings.TrimSpace(raw) != "" {
		cfg.LogFormat = strings.ToLower(strings.TrimSpace(raw))
	}
	if raw, ok := values["PINGFIN_LOG_FILE"]; ok {
		cfg.LogFile = strings.TrimSpace(raw)
	}
	if raw, ok := values["PINGFIN_LIVE_QUOTES_ENABLED"]; ok {
		parsed, err := parseEnvBool(raw)
		if err != nil {
			return Config{}, fmt.Errorf("invalid PINGFIN_LIVE_QUOTES_ENABLED %q: %w", raw, err)
		}
		cfg.LiveQuotesEnabled = &parsed
	}
	if raw, ok := values["PINGFIN_LIVE_QUOTES_INTERVAL_MINUTES"]; ok {
		minutes, err := strconv.Atoi(strings.TrimSpace(raw))
		if err != nil || minutes < 1 || minutes > 1440 {
			return Config{}, fmt.Errorf("invalid PINGFIN_LIVE_QUOTES_INTERVAL_MINUTES %q: must be between 1 and 1440", raw)
		}
		cfg.LiveQuotesIntervalMinutes = &minutes
	}
	if raw, ok := values["PINGFIN_MARKET_HOURS_ONLY"]; ok {
		parsed, err := parseEnvBool(raw)
		if err != nil {
			return Config{}, fmt.Errorf("invalid PINGFIN_MARKET_HOURS_ONLY %q: %w", raw, err)
		}
		cfg.MarketHoursOnly = &parsed
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func parseEnvBool(raw string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true, nil
	case "0", "false", "no", "off":
		return false, nil
	}
	return false, fmt.Errorf("expected a boolean value")
}
