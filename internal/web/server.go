// PingFin Go web server (port of web/app.py): Go 1.22+ net/http ServeMux
// bound strictly to 127.0.0.1 via internal/config, embedded static assets
// under /static/, GET /health, and the middleware stack
// SameOrigin -> UiLanguage -> EtlWriteGuard around every route.
package web

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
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

// StatusFunc returns the latest ETL status for dbPath. Injectable for tests.
type StatusFunc func(ctx context.Context, dbPath string) (etl.Status, error)

// Options carries injectable dependencies for NewServer (zero values get
// production defaults).
type Options struct {
	AppVersion string
	EtlRunner  EtlRunner
	LockHeld   func(dbPath string) bool
	UILanguage UILanguageFunc
	StatusFunc StatusFunc
	// YFinanceAvailable reports whether yfinance is runnable at request
	// time; nil falls back to PINGFIN_YFINANCE_CMD probing. Injectable so
	// settings tests can render both states without mutating the env.
	YFinanceAvailable func() bool
	// DBManager, when set, serves the UI language from the manager's
	// pooled connection + cache instead of opening a fresh read-only
	// connection per request. Route registration (Register*Routes)
	// also supplies its manager via setDBManager.
	DBManager *db.DBManager
	// RegisterRoutes, when set, is called with the Server before the
	// handler is served so page tickets can mount extra routes.
	RegisterRoutes     func(s *Server)
	Now                func() time.Time
	LiveQuoteRefresher LiveQuoteRefresher
}

// Server is the PingFin HTTP server.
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

	mux *http.ServeMux

	// dbMgr is the manager used for cached UI language + analytics
	// write-generation bumps; set from Options or the first Register* call.
	dbMgr atomic.Pointer[db.DBManager]

	// analytics caches dashboard/investments computations (see
	// analytics_cache.go); keyed by DBManager write/data versions.
	analytics *analyticsCache

	mu       sync.Mutex
	listener net.Listener
	httpSrv  *http.Server
}

// NewServer validates the loopback bind, loads i18n/templates, and wires
// routes + middleware. Port 0 is accepted and means an ephemeral port
// (config.Config.Validate in main still enforces a concrete port there).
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
		mux:                http.NewServeMux(),
		analytics:          newAnalyticsCache(),
	}
	if uiLanguage == nil {
		// Prefer the DBManager's cached language (pooled connection);
		// fall back to the legacy per-request read-only open when no
		// manager has been supplied (tests constructing bare servers).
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

// setDBManager records the manager backing this server (first non-nil
// wins) so the UI-language middleware and analytics cache can use its
// pooled connection, write generation, and data_version. Called from
// Options.DBManager and from each Register*Routes helper.
func (s *Server) setDBManager(mgr *db.DBManager) {
	if mgr != nil && s.dbMgr.Load() == nil {
		s.dbMgr.CompareAndSwap(nil, mgr)
	}
}

// Config returns the server's (validated) config.
func (s *Server) Config() config.Config { return s.cfg }

func (s *Server) nowTime() time.Time {
	if s == nil || s.now == nil {
		return time.Now()
	}
	return s.now()
}

// AppVersion returns the injected template version string.
func (s *Server) AppVersion() string { return s.appVersion }

// Translator returns the server translator.
func (s *Server) Translator() *Translator { return s.translator }

// YFinanceAvailable reports whether yfinance can run in this process.
func (s *Server) YFinanceAvailable() bool {
	if s.yfinanceAvailable == nil {
		return etl.YFinanceAvailable(etl.YFinanceCmdFromEnv())
	}
	return s.yfinanceAvailable()
}

// Templates returns the template registry (page tickets use RegisterPage
// / ParsePage and RenderPageOrPartial).
func (s *Server) Templates() *Templates { return s.templates }

// RenderPageOrPartial renders partial for HTMX, the full page otherwise.
func (s *Server) RenderPageOrPartial(w http.ResponseWriter, r *http.Request, fullKey string, partialKey string, data map[string]any, statusCode int) {
	if err := s.templates.RenderPageOrPartial(w, r, fullKey, partialKey, data, statusCode); err != nil {
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
	}
}

// RenderPartial renders a registered partial entry.
func (s *Server) RenderPartial(w http.ResponseWriter, r *http.Request, name string, data map[string]any, statusCode int) {
	if err := s.templates.RenderPartial(w, r, name, data, statusCode); err != nil {
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
	}
}

// Handle registers a handler on the mux. Call before ListenAndServe.
func (s *Server) Handle(pattern string, handler http.Handler) {
	s.mux.Handle(pattern, handler)
}

// HandleFunc registers a handler func on the mux. Call before serving.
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

// staticHandler serves embedded /static/ assets with cache headers.
// embed.FS files have a zero ModTime, so FileServerFS alone sends no
// Cache-Control/ETag and every navigation re-downloads CSS/JS.
//
//   - Versioned assets (?v=... present) and /static/fonts/: long-lived
//     immutable caching in release builds; in dev (AppVersion "dev")
//     no-cache + ETag so local CSS edits reload immediately.
//   - Unversioned assets: public, max-age=86400 with an ETag derived
//     from AppVersion and 304 handling on If-None-Match.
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
				// The dev ETag is constant, so honoring it would mask
				// local edits; revalidation falls through to a 200.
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

// staticETag builds a weak ETag from the app version.
func staticETag(version string) string {
	if version == "" {
		version = "dev"
	}
	version = strings.NewReplacer(`"`, "-", `\`, "-", "\n", "-", "\r", "-").Replace(version)
	return fmt.Sprintf(`W/"%s"`, version)
}

// ifNoneMatchMatches reports whether an If-None-Match header value
// (a comma-separated list of entity tags, weak comparison) matches etag.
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

// etlStatus polls ETL state through the shared DBManager pools when
// one is configured (RO pool for snapshots; pin-9293), falling back to
// the injectable StatusFunc only for manager-less servers/tests.
func (s *Server) etlStatus(ctx context.Context) (etl.Status, error) {
	if mgr := s.dbMgr.Load(); mgr != nil {
		return etl.GetLatestStatusForManager(ctx, mgr)
	}
	return s.statusFunc(ctx, s.cfg.DBPath)
}

func (s *Server) handleEtlStatus(w http.ResponseWriter, r *http.Request) {
	status, err := s.etlStatus(r.Context())
	if err != nil {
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
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	if status.IsRunning {
		w.Header().Set("HX-Retarget", "#status-banner")
		w.Header().Set("HX-Reswap", "innerHTML")
		data := EtlStatusData(status, false, true, jobType)
		data["Lang"] = LangFromContext(r.Context())
		s.RenderPartial(w, r, "etl_status", data, http.StatusConflict)
		return
	}
	if _, err := s.etlRunner(s.cfg.DBPath, jobType, etlTriggerSourceUI); err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	data := EtlStatusData(status, true, false, jobType)
	data["Lang"] = LangFromContext(r.Context())
	s.RenderPartial(w, r, "etl_status", data, http.StatusAccepted)
}

// Handler returns the full middleware chain around the mux:
// SameOrigin (outermost) -> UiLanguage -> EtlWriteGuard -> mux.
func (s *Server) Handler() http.Handler {
	writeGuard := EtlWriteGuardMiddleware(s.bumpGenerationOnWrite(s.mux), WriteGuardOptions{
		DBPath:     s.cfg.DBPath,
		LockHeld:   s.lockHeld,
		Translator: s.translator,
		Templates:  s.templates,
		UILanguage: s.uiLanguage,
	})
	uiLanguage := UiLanguageMiddleware(writeGuard, s.uiLanguage)
	return SameOriginMiddleware(uiLanguage)
}

// Addr returns the configured listen address, or the actual listener
// address once serving (ephemeral Port 0 resolves there).
func (s *Server) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.listener != nil {
		return s.listener.Addr().String()
	}
	return net.JoinHostPort(s.cfg.Bind, fmt.Sprint(s.cfg.Port))
}

// ListenAndServe binds 127.0.0.1:Port and serves until Shutdown.
// Loopback is re-validated here (defense in depth against mutated Config).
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

// Shutdown gracefully stops the server (nil-safe when not serving).
func (s *Server) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	srv := s.httpSrv
	s.mu.Unlock()
	if srv == nil {
		return nil
	}
	return srv.Shutdown(ctx)
}
