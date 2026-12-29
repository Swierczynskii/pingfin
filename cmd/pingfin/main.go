package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"pingfin/internal/config"
	"pingfin/internal/db"
	"pingfin/internal/etl"
	"pingfin/internal/logging"
	"pingfin/internal/web"
)

var version = "1.0.0-alpha.12"

const usage = `PingFin - self-hosted personal net worth and investment tracker

Usage:
  pingfin -V|--version   Print version and exit
  pingfin web [options]  Start the web server (loopback only, behind Caddy)
  pingfin etl [options]  Run ETL jobs

Run "pingfin web --help" or "pingfin etl --help" for subcommand options.
`

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, usage)
		return 2
	}
	switch args[0] {
	case "-V", "--version", "-version", "version":
		fmt.Printf("pingfin %s\n", version)
		return 0
	case "-h", "--help", "help":
		fmt.Print(usage)
		return 0
	case "web":
		return runWeb(args[1:])
	case "etl":
		return runETL(args[1:])
	default:
		fmt.Fprintf(os.Stderr, "pingfin: unknown command %q\n\n%s", args[0], usage)
		return 2
	}
}

func runWeb(args []string) int {
	cfg, err := config.FromEnv()
	if err != nil {
		fmt.Fprintln(os.Stderr, "pingfin web:", err)
		return 2
	}
	fs := flag.NewFlagSet("web", flag.ContinueOnError)
	host := fs.String("host", cfg.Bind, "Bind address (must be 127.0.0.1; defaults to PINGFIN_BIND or 127.0.0.1)")
	port := fs.Int("port", cfg.Port, "Listening port (defaults to PINGFIN_PORT or 3000)")
	dbPath := fs.String("db", cfg.DBPath, "Path to SQLite database (defaults to PINGFIN_DB_PATH or pingfin.db)")
	liveQuotes := fs.Bool("live-quotes", false, "Enable background live quote polling (defaults to PINGFIN_LIVE_QUOTES_ENABLED or app_settings)")
	quotesInterval := fs.Int("quotes-interval", 0, "Live quote polling interval in minutes (defaults to PINGFIN_LIVE_QUOTES_INTERVAL_MINUTES or app_settings)")
	marketHoursOnly := fs.Bool("market-hours-only", false, "Poll live quotes only during market hours (defaults to PINGFIN_MARKET_HOURS_ONLY or app_settings)")
	logLevel := fs.String("log-level", cfg.LogLevel, "Log level: debug, info, warn, error (defaults to PINGFIN_LOG_LEVEL or info)")
	logFormat := fs.String("log-format", cfg.LogFormat, "Log format: text, json (defaults to PINGFIN_LOG_FORMAT or text)")
	logFile := fs.String("log-file", cfg.LogFile, "Optional log file path (defaults to PINGFIN_LOG_FILE or stderr)")
	fs.Usage = func() {
		_, _ = fmt.Fprintln(fs.Output(), "Usage: pingfin web [--host H] [--port P] [--db PATH] [--live-quotes] [--quotes-interval MINUTES] [--market-hours-only] [--log-level LEVEL] [--log-format FORMAT] [--log-file PATH]")
		_, _ = fmt.Fprintln(fs.Output(), "\nStart the PingFin web server (strictly bound to 127.0.0.1).")
		_, _ = fmt.Fprintln(fs.Output(), "\nNote: there is no --reload flag in Go; use go run or watchexec for development.")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	visited := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { visited[f.Name] = true })
	if visited["live-quotes"] {
		value := *liveQuotes
		cfg.LiveQuotesEnabled = &value
	}
	if visited["quotes-interval"] {
		if *quotesInterval < 1 || *quotesInterval > 1440 {
			fmt.Fprintln(os.Stderr, "pingfin web: --quotes-interval must be between 1 and 1440")
			return 2
		}
		value := *quotesInterval
		cfg.LiveQuotesIntervalMinutes = &value
	}
	if visited["market-hours-only"] {
		value := *marketHoursOnly
		cfg.MarketHoursOnly = &value
	}
	cfg.Bind, cfg.Port, cfg.DBPath = *host, *port, *dbPath
	cfg.LogLevel, cfg.LogFormat, cfg.LogFile = *logLevel, *logFormat, *logFile
	if err := cfg.Validate(); err != nil {
		fmt.Fprintln(os.Stderr, "pingfin web:", err)
		return 2
	}
	logger, closeLog, err := logging.SetupDefault(logging.Options{
		Level:    cfg.LogLevel,
		Format:   cfg.LogFormat,
		FilePath: cfg.LogFile,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "pingfin web:", err)
		return 2
	}
	defer func() { _ = closeLog() }()
	mgr, _, err := db.OpenInitialized(cfg.DBPath)
	if err != nil {
		logger.Error("failed to initialize database", "db", cfg.DBPath, "error", err)
		fmt.Fprintln(os.Stderr, "pingfin web:", err)
		return 1
	}
	defer func() { _ = mgr.Close() }()
	srv, err := web.NewServer(cfg, web.Options{
		AppVersion: version,
		DBManager:  mgr,
		Logger:     logger,
		RegisterRoutes: func(s *web.Server) {
			web.RegisterInvestmentsRoutes(s, mgr)
			web.RegisterBondsRoutes(s, mgr)
			web.RegisterSettingsOpsRoutes(s, mgr)
			web.RegisterDashboardRoutes(s, mgr)
			web.RegisterCRUDRoutes(s, mgr)
		},
	})
	if err != nil {
		logger.Error("failed to initialize web server", "error", err)
		fmt.Fprintln(os.Stderr, "pingfin web:", err)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	loop := etl.StartLiveQuotesLoop(ctx, etl.LiveQuotesLoopOptions{
		Manager: mgr,
		Overrides: etl.LiveQuotesOverrides{
			Enabled:         cfg.LiveQuotesEnabled,
			IntervalMinutes: cfg.LiveQuotesIntervalMinutes,
			MarketHoursOnly: cfg.MarketHoursOnly,
		},
	})
	defer loop.Stop()
	maybeStartPProf()
	logger.Info("pingfin web listening", "addr", fmt.Sprintf("http://%s:%d", cfg.Bind, cfg.Port), "db", cfg.DBPath, "version", version)
	fmt.Printf("pingfin web: listening on http://%s:%d (db=%s)\n", cfg.Bind, cfg.Port, cfg.DBPath)
	errCh := make(chan error, 1)
	go func() { errCh <- srv.ListenAndServe() }()
	select {
	case err := <-errCh:
		if err != nil {
			logger.Error("pingfin web exited with error", "error", err)
			fmt.Fprintln(os.Stderr, "pingfin web:", err)
			return 1
		}
		return 0
	case <-ctx.Done():
		logger.Info("pingfin web shutting down")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		_ = srv.Shutdown(shutdownCtx)
		cancel()
		if err := <-errCh; err != nil {
			logger.Error("pingfin web shutdown error", "error", err)
			fmt.Fprintln(os.Stderr, "pingfin web:", err)
			return 1
		}
		logger.Info("pingfin web stopped")
		return 0
	}
}

func runETL(args []string) int {
	return etl.RunETLArgs(args)
}
