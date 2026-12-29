package web

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"pingfin/internal/config"
	"pingfin/internal/db"
	"pingfin/internal/etl"
)

//go:embed static
var staticFS embed.FS

type StatusFunc func(ctx context.Context, dbPath string) (etl.Status, error)

type Options struct {
	AppVersion         string
	EtlRunner          EtlRunner
	LockHeld           func(dbPath string) bool
	UILanguage         UILanguageFunc
	StatusFunc         StatusFunc
	YFinanceAvailable  func() bool
	DBManager          *db.DBManager
	RegisterRoutes     func(s *Server)
	Now                func() time.Time
	LiveQuoteRefresher LiveQuoteRefresher
	Logger             *slog.Logger
}

type Server struct {
	cfg                config.Config
	appVersion         string
	translator         *Translator
	templates          *Templates
	etlRunner          EtlRunner
	lockHeld           func(dbPath string) bool
	uiLanguage         UILanguageFunc
	statusFunc         StatusFunc
	yfinanceAvailable  func() bool
	now                func() time.Time
	liveQuoteRefresher LiveQuoteRefresher
	logger             *slog.Logger

	mux *http.ServeMux

	dbMgr     atomic.Pointer[db.DBManager]
	analytics *analyticsCache

	mu       sync.Mutex
	listener net.Listener
	httpSrv  *http.Server
}

func NewServer(cfg config.Config, opts Options) (*Server, error) {
	if cfg.Bind != config.LoopbackHost {
		return nil, fmt.Errorf("pingfin web must bind %q only (got %q)", config.LoopbackHost, cfg.Bind)
	}
	if cfg.Port < 0 || cfg.Port > 65535 {
		return nil, fmt.Errorf("port must be between 0 and 65535 (got %d)", cfg.Port)
	}
	if cfg.DBPath == "" {
		cfg.DBPath = config.DefaultDBPath
	}
	translator, err := NewTranslator()
	if err != nil {
		return nil, err
	}
	appVersion := opts.AppVersion
	if appVersion == "" {
		appVersion = "dev"
	}
	templates, err := NewTemplates(translator, appVersion)
	if err != nil {
		return nil, err
	}
	runner := opts.EtlRunner
	if runner == nil {
		runner = SpawnEtlSubprocess
	}
	lockHeld := opts.LockHeld
	if lockHeld == nil {
		lockHeld = etl.IsEtlLockHeld
	}
	uiLanguage := opts.UILanguage
	statusFunc := opts.StatusFunc
	if statusFunc == nil {
		statusFunc = etl.GetLatestStatusForPath
	}
	yfinanceAvailable := opts.YFinanceAvailable
	if yfinanceAvailable == nil {
		yfinanceAvailable = func() bool { return etl.YFinanceAvailable(etl.YFinanceCmdFromEnv()) }
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	liveQuoteRefresher := opts.LiveQuoteRefresher
	if liveQuoteRefresher == nil {
		liveQuoteRefresher = func(ctx context.Context, mgr *db.DBManager) (etl.LiveQuotesSyncSummary, error) {
			return etl.SyncLiveQuotes(ctx, mgr, etl.LiveQuotesSyncOptions{
				MarketHoursOnly:    false,
				MinRequestInterval: etl.DefaultLiveQuoteRequestInterval,
				Now:                now,
			})
		}
	}

	s := &Server{
		cfg:                cfg,
		appVersion:         appVersion,
		translator:         translator,
		templates:          templates,
		etlRunner:          runner,
		lockHeld:           lockHeld,
		uiLanguage:         uiLanguage,
		statusFunc:         statusFunc,
		yfinanceAvailable:  yfinanceAvailable,
		now:                now,
		liveQuoteRefresher: liveQuoteRefresher,
		logger:             opts.Logger,
		mux:                http.NewServeMux(),
		analytics:          newAnalyticsCache(),
	}
	if uiLanguage == nil {
		pathFunc := defaultUILanguageFunc(cfg.DBPath)
		uiLanguage = func(ctx context.Context) string {
			if m := s.dbMgr.Load(); m != nil {
				return m.CachedUILanguage(ctx)
			}
			return pathFunc(ctx)
		}
		s.uiLanguage = uiLanguage
	}
	if opts.DBManager != nil {
		s.setDBManager(opts.DBManager)
	}
	s.registerRoutes()
	if opts.RegisterRoutes != nil {
		opts.RegisterRoutes(s)
	}
	return s, nil
}

func (s *Server) setDBManager(mgr *db.DBManager) {
	if mgr != nil && s.dbMgr.Load() == nil {
		s.dbMgr.CompareAndSwap(nil, mgr)
	}
}

func (s *Server) Config() config.Config { return s.cfg }

func (s *Server) nowTime() time.Time {
	if s == nil || s.now == nil {
		return time.Now()
	}
	return s.now()
}

func (s *Server) AppVersion() string { return s.appVersion }

func (s *Server) Translator() *Translator { return s.translator }

func (s *Server) YFinanceAvailable() bool {
	if s.yfinanceAvailable == nil {
		return etl.YFinanceAvailable(etl.YFinanceCmdFromEnv())
	}
	return s.yfinanceAvailable()
}

func (s *Server) Templates() *Templates { return s.templates }

func (s *Server) log() *slog.Logger {
	if s != nil && s.logger != nil {
		return s.logger
	}
	return slog.Default()
}

func (s *Server) RenderPageOrPartial(w http.ResponseWriter, r *http.Request, fullKey string, partialKey string, data map[string]any, statusCode int) {
	if err := s.templates.RenderPageOrPartial(w, r, fullKey, partialKey, data, statusCode); err != nil {
		s.log().Error("template render failed", "template", fullKey, "partial", partialKey, "method", r.Method, "path", r.URL.Path, "error", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
	}
}

func (s *Server) RenderPartial(w http.ResponseWriter, r *http.Request, name string, data map[string]any, statusCode int) {
	if err := s.templates.RenderPartial(w, r, name, data, statusCode); err != nil {
		s.log().Error("partial render failed", "partial", name, "method", r.Method, "path", r.URL.Path, "error", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
	}
}

func (s *Server) Handle(pattern string, handler http.Handler) {
	s.mux.Handle(pattern, handler)
}

func (s *Server) HandleFunc(pattern string, handler http.HandlerFunc) {
	s.mux.HandleFunc(pattern, handler)
}

func (s *Server) registerRoutes() {
	s.mux.HandleFunc("GET /health", s.handleHealth)

	staticRoot, err := fs.Sub(staticFS, "static")
	if err != nil {
		panic(fmt.Sprintf("embed static sub: %v", err))
	}
	s.mux.Handle("GET /static/", s.staticHandler(staticRoot))

	s.mux.HandleFunc("GET /etl/status", s.handleEtlStatus)
	s.mux.HandleFunc("POST /etl/trigger", s.handleEtlTrigger)
	s.mux.HandleFunc("POST /etl/quotes/refresh", s.handleEtlQuotesRefresh)
}

func (s *Server) staticHandler(root fs.FS) http.Handler {
	fileServer := http.StripPrefix("/static/", http.FileServerFS(root))
	isDev := s.appVersion == "" || s.appVersion == "dev"
	etag := staticETag(s.appVersion)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/static/")
		info, err := fs.Stat(root, name)
		if err != nil || info.IsDir() {
			fileServer.ServeHTTP(w, r)
			return
		}
		versioned := r.URL.Query().Has("v") || strings.HasPrefix(r.URL.Path, "/static/fonts/")
		honorNotModified := true
		if versioned {
			if isDev {
				w.Header().Set("Cache-Control", "no-cache")
				honorNotModified = false
			} else {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			}
		} else {
			w.Header().Set("Cache-Control", "public, max-age=86400")
		}
		w.Header().Set("ETag", etag)
		if honorNotModified && ifNoneMatchMatches(r.Header.Get("If-None-Match"), etag) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		fileServer.ServeHTTP(w, r)
	})
}

func staticETag(version string) string {
	if version == "" {
		version = "dev"
	}
	version = strings.NewReplacer(`"`, "-", `\`, "-", "\n", "-", "\r", "-").Replace(version)
	return fmt.Sprintf(`W/"%s"`, version)
}

func ifNoneMatchMatches(header, etag string) bool {
	if header == "" {
		return false
	}
	target := strings.TrimPrefix(etag, "W/")
	for _, part := range strings.Split(header, ",") {
		part = strings.TrimSpace(part)
		if part == "*" || strings.TrimPrefix(part, "W/") == target {
			return true
		}
	}
	return false
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) etlStatus(ctx context.Context) (etl.Status, error) {
	if mgr := s.dbMgr.Load(); mgr != nil {
		return etl.GetLatestStatusForManager(ctx, mgr)
	}
	return s.statusFunc(ctx, s.cfg.DBPath)
}

func (s *Server) handleEtlStatus(w http.ResponseWriter, r *http.Request) {
	status, err := s.etlStatus(r.Context())
	if err != nil {
		s.log().Error("etl status query failed", "error", err)
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	data := EtlStatusData(status, false, false, "")
	data["Lang"] = LangFromContext(r.Context())
	s.RenderPartial(w, r, "etl_status", data, http.StatusOK)
}

func (s *Server) handleEtlTrigger(w http.ResponseWriter, r *http.Request) {
	jobType, err := resolveRequestedJobType(r)
	if err != nil {
		writeJSONDetail(w, http.StatusBadRequest, err.Error())
		return
	}
	status, err := s.etlStatus(r.Context())
	if err != nil {
		s.log().Error("etl status query failed before trigger", "job_type", jobType, "error", err)
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	if status.IsRunning {
		setHTMXStatusBannerHeaders(w)
		data := EtlStatusData(status, false, true, jobType)
		data["Lang"] = LangFromContext(r.Context())
		s.RenderPartial(w, r, "etl_status", data, http.StatusConflict)
		return
	}
	if _, err := s.etlRunner(s.cfg.DBPath, jobType, etlTriggerSourceUI); err != nil {
		s.log().Error("etl trigger failed", "job_type", jobType, "error", err)
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.log().Info("etl triggered", "job_type", jobType, "trigger", etlTriggerSourceUI)
	data := EtlStatusData(status, true, false, jobType)
	data["Lang"] = LangFromContext(r.Context())
	s.RenderPartial(w, r, "etl_status", data, http.StatusAccepted)
}

func (s *Server) Handler() http.Handler {
	writeGuard := EtlWriteGuardMiddleware(s.bumpGenerationOnWrite(s.mux), WriteGuardOptions{
		DBPath:     s.cfg.DBPath,
		LockHeld:   s.lockHeld,
		Translator: s.translator,
		Templates:  s.templates,
		UILanguage: s.uiLanguage,
	})
	uiLanguage := UiLanguageMiddleware(writeGuard, s.uiLanguage)
	sameOrigin := SameOriginMiddleware(uiLanguage)
	return LoggingMiddleware(sameOrigin, s.logger)
}

func (s *Server) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.listener != nil {
		return s.listener.Addr().String()
	}
	return net.JoinHostPort(s.cfg.Bind, fmt.Sprint(s.cfg.Port))
}

func (s *Server) ListenAndServe() error {
	if s.cfg.Bind != config.LoopbackHost {
		return fmt.Errorf("pingfin web must bind %q only (got %q)", config.LoopbackHost, s.cfg.Bind)
	}
	addr := net.JoinHostPort(s.cfg.Bind, fmt.Sprint(s.cfg.Port))
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", addr, err)
	}
	s.mu.Lock()
	s.listener = listener
	s.httpSrv = &http.Server{Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second}
	srv := s.httpSrv
	s.mu.Unlock()

	if err := srv.Serve(listener); err != nil && err != http.ErrServerClosed {
		return fmt.Errorf("serve %s: %w", addr, err)
	}
	return nil
}

func (s *Server) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	srv := s.httpSrv
	s.mu.Unlock()
	if srv == nil {
		return nil
	}
	return srv.Shutdown(ctx)
}
