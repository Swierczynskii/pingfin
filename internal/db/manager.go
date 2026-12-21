// Package db is PingFin's SQLite persistence layer: connection lifecycle
// (manager.go), embedded schema management (schema.go), app_settings
// (app_settings.go), and validated CRUD over sqlc-generated queries
// (crud.go). It mirrors the db package in the Python prototype (ADR 8).
package db

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	_ "modernc.org/sqlite" // registers the "sqlite" driver

	"pingfin/internal/db/sqlcdb"
)

// DefaultBusyTimeoutMS mirrors connection.py DEFAULT_BUSY_TIMEOUT_MS.
const DefaultBusyTimeoutMS = 5000

// options holds connection settings shared across Swap reopenings.
type options struct {
	busyTimeoutMS int
	readOnly      bool
}

// Option customizes Open / OpenReadOnly.
type Option func(*options)

// WithBusyTimeoutMS sets PRAGMA busy_timeout (default 5000; must be >= 0).
func WithBusyTimeoutMS(ms int) Option {
	return func(o *options) { o.busyTimeoutMS = ms }
}

// Pool sizing (pin-9293): writes stay on a single RW connection
// (eliminates SQLITE_BUSY serialization), while reads use a small
// read-only WAL pool so concurrent GETs no longer queue behind the
// one RW connection. The RO pool is mode=ro + query_only, so a stray
// write through ReadQueries/ReadDB fails instead of corrupting.
const (
	readPoolMaxOpen = 4
	readPoolMaxIdle = 2
)

// DBManager wraps *sql.DB pools behind a RWMutex so /ops/restore can
// safely swap the underlying file (Swap) without serving a stale handle.
//
// A read-write manager holds two pools on the same file: db/q for the
// single-connection write path (DB/Queries/WithQueries, unchanged API)
// and rdb/rq for read-only queries (ReadDB/ReadQueries/WithReadQueries).
// Swap/Close close and reopen both pools atomically under mu. For
// :memory: databases (where a second connection would be a *different*
// database) and for OpenReadOnly managers there is no second pool and
// the read accessors fall back to the sole pool.
type DBManager struct {
	mu   sync.RWMutex
	path string
	opts options
	db   *sql.DB
	q    *sqlcdb.Queries
	rdb  *sql.DB // read-only pool; nil when reads fall back to db
	rq   *sqlcdb.Queries

	// writeGen counts in-process writes performed through this manager's
	// owner (web handlers call NotifyWrite after a successful mutation;
	// Swap bumps it for restores). Analytics caches key on it together
	// with PRAGMA data_version (which only observes *other* connections).
	writeGen atomic.Uint64

	// Cached ui_language, tagged with the writeGen at load time so any
	// NotifyWrite/Swap automatically invalidates it.
	uiMu         sync.RWMutex
	uiLang       string
	uiLangGen    uint64
	uiLangLoaded bool
}

// WriteGeneration returns the current in-process write generation.
func (m *DBManager) WriteGeneration() uint64 { return m.writeGen.Load() }

// NotifyWrite records a successful in-process write: it invalidates the
// cached UI language and any analytics keyed on WriteGeneration.
func (m *DBManager) NotifyWrite() { m.writeGen.Add(1) }

// DataVersion returns SQLite's per-connection data_version counter, which
// changes when another connection (e.g. an ETL subprocess) writes to the
// same database file. Cheap single PRAGMA on the pooled connection.
func (m *DBManager) DataVersion(ctx context.Context) (int64, error) {
	// Hold the read lock across the query (not just the handle grab) so a
	// concurrent Swap cannot close the RW pool mid-scan. The RW pool's
	// single connection gives data_version a stable per-connection
	// counter: it moves when *other* connections write (ETL subprocess),
	// while in-process writes are covered by WriteGeneration.
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.db == nil {
		return 0, fmt.Errorf("db manager for %q is closed", m.path)
	}
	var v int64
	if err := m.db.QueryRowContext(ctx, "PRAGMA data_version").Scan(&v); err != nil {
		return 0, fmt.Errorf("pragma data_version: %w", err)
	}
	return v, nil
}

// CachedUILanguage returns the ui_language setting, served from the
// in-manager cache when the write generation is unchanged. A cache miss
// loads it once through the pooled connection (never a fresh connection).
func (m *DBManager) CachedUILanguage(ctx context.Context) string {
	gen := m.writeGen.Load()
	m.uiMu.RLock()
	if m.uiLangLoaded && m.uiLangGen == gen {
		lang := m.uiLang
		m.uiMu.RUnlock()
		return lang
	}
	m.uiMu.RUnlock()
	var lang string
	err := m.WithReadQueries(func(q *sqlcdb.Queries) error {
		var qerr error
		lang, qerr = GetUILanguage(ctx, q)
		return qerr
	})
	if err != nil {
		return DefaultUILanguage
	}
	m.uiMu.Lock()
	m.uiLang, m.uiLangGen, m.uiLangLoaded = lang, gen, true
	m.uiMu.Unlock()
	return lang
}

// SetCachedUILanguage stores lang as the cached ui_language at the current
// write generation (used after SaveUILanguage persists a new value).
func (m *DBManager) SetCachedUILanguage(lang string) {
	m.uiMu.Lock()
	m.uiLang, m.uiLangGen, m.uiLangLoaded = NormalizeUILanguage(lang), m.writeGen.Load(), true
	m.uiMu.Unlock()
}

// driverName is the modernc.org/sqlite driver registration name.
const driverName = "sqlite"

// BuildDSN builds the DSN URI carrying PRAGMAs so every pooled connection
// enforces them: busy_timeout, foreign_keys=1, and (read-write only)
// journal_mode=WAL + synchronous=NORMAL, matching connection.py.
func BuildDSN(dbPath string, readOnly bool, busyTimeoutMS int) (string, error) {
	if busyTimeoutMS < 0 {
		return "", fmt.Errorf("busy_timeout_ms must be >= 0 (got %d)", busyTimeoutMS)
	}
	q := url.Values{}
	q.Add("_pragma", fmt.Sprintf("busy_timeout(%d)", busyTimeoutMS))
	q.Add("_pragma", "foreign_keys(1)")
	if !readOnly {
		q.Add("_pragma", "journal_mode(WAL)")
		q.Add("_pragma", "synchronous(NORMAL)")
	}
	if dbPath == ":memory:" || dbPath == "" {
		// In-memory / temp databases: pragmas still apply via _pragma.
		return "file::memory:?" + q.Encode(), nil
	}
	resolved, err := filepath.Abs(dbPath)
	if err != nil {
		return "", fmt.Errorf("resolve db path %q: %w", dbPath, err)
	}
	if readOnly {
		q.Set("mode", "ro")
		// Belt and braces on top of mode=ro: reject writes at the
		// connection level (also covers any future DSN reuse).
		q.Add("_pragma", "query_only(1)")
	}
	// url.PathEscape per segment keeps '/' separators intact.
	return "file:" + escapePath(resolved) + "?" + q.Encode(), nil
}

func escapePath(p string) string {
	parts := strings.Split(p, "/")
	for i, seg := range parts {
		parts[i] = url.PathEscape(seg)
	}
	return strings.Join(parts, "/")
}

type poolConfig struct {
	maxOpen, maxIdle int
}

// openHandle opens one pool with the given sizing and verifies it answers.
func openHandle(path string, o options, cfg poolConfig) (*sql.DB, error) {
	if !o.readOnly && path != ":memory:" && path != "" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, fmt.Errorf("create db parent dir: %w", err)
		}
	}
	dsn, err := BuildDSN(path, o.readOnly, o.busyTimeoutMS)
	if err != nil {
		return nil, err
	}
	handle, err := sql.Open(driverName, dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite %q: %w", path, err)
	}
	handle.SetMaxOpenConns(cfg.maxOpen)
	handle.SetMaxIdleConns(cfg.maxIdle)
	handle.SetConnMaxLifetime(0) // never recycle WAL readers by age
	if err := handle.PingContext(context.Background()); err != nil {
		_ = handle.Close()
		return nil, fmt.Errorf("ping sqlite %q: %w", path, err)
	}
	return handle, nil
}

// splitReadPool reports whether a separate read-only pool should be
// opened alongside the write pool: only for file-backed read-write
// managers. :memory: databases have one connection namespace, and an
// OpenReadOnly manager's sole pool is already read-only (and pooled).
func (m *DBManager) splitReadPool() bool {
	return !m.opts.readOnly && m.path != ":memory:" && m.path != ""
}

// openPoolsLocked (re)opens the write pool and, when splitReadPool
// applies, the read-only pool. Caller must hold mu (or the manager must
// not be published yet). On error every partially opened pool is closed
// and the fields are left nil, so the manager never serves one pool
// from the new file and the other from the old.
func (m *DBManager) openPoolsLocked() error {
	writeCfg := poolConfig{maxOpen: 1, maxIdle: 1} // single RW conn eliminates SQLITE_BUSY
	if m.opts.readOnly {
		writeCfg = poolConfig{maxOpen: readPoolMaxOpen, maxIdle: readPoolMaxIdle}
	}
	handle, err := openHandle(m.path, m.opts, writeCfg)
	if err != nil {
		return err
	}
	m.db, m.q = handle, sqlcdb.New(handle)
	if m.splitReadPool() {
		roOpts := m.opts
		roOpts.readOnly = true
		rhandle, err := openHandle(m.path, roOpts, poolConfig{maxOpen: readPoolMaxOpen, maxIdle: readPoolMaxIdle})
		if err != nil {
			_ = handle.Close()
			m.db, m.q = nil, nil
			return fmt.Errorf("open read-only pool: %w", err)
		}
		m.rdb, m.rq = rhandle, sqlcdb.New(rhandle)
	}
	return nil
}

func (m *DBManager) closePoolsLocked() error {
	var first error
	if m.rdb != nil {
		if err := m.rdb.Close(); err != nil && first == nil {
			first = err
		}
		m.rdb, m.rq = nil, nil
	}
	if m.db != nil {
		if err := m.db.Close(); err != nil && first == nil {
			first = err
		}
		m.db, m.q = nil, nil
	}
	return first
}

func openManager(path string, readOnly bool, opts []Option) (*DBManager, error) {
	o := options{busyTimeoutMS: DefaultBusyTimeoutMS, readOnly: readOnly}
	for _, fn := range opts {
		fn(&o)
	}
	m := &DBManager{path: path, opts: o}
	if err := m.openPoolsLocked(); err != nil {
		return nil, err
	}
	return m, nil
}

// Open opens (creating if needed) the database at path for read-write use,
// plus a read-only pool for concurrent readers (see ReadQueries).
func Open(path string, opts ...Option) (*DBManager, error) {
	return openManager(path, false, opts)
}

// OpenReadOnly opens an existing database read-only (mode=ro). The sole
// pool is sized as a read pool; DB/Queries and ReadDB/ReadQueries all
// serve from it and writes are rejected by SQLite.
func OpenReadOnly(path string, opts ...Option) (*DBManager, error) {
	return openManager(path, true, opts)
}

// OpenInitialized opens the database and applies the embedded schema.
func OpenInitialized(path string, opts ...Option) (*DBManager, ApplyReport, error) {
	mgr, err := Open(path, opts...)
	if err != nil {
		return nil, ApplyReport{}, err
	}
	report, err := ApplySchema(context.Background(), mgr.db)
	if err != nil {
		_ = mgr.Close()
		return nil, ApplyReport{}, err
	}
	return mgr, report, nil
}

// Path returns the database file path this manager was opened with.
func (m *DBManager) Path() string { return m.path }

// DB returns the raw write pool. Callers must not retain it across Swap;
// prefer Queries / WithQueries which stay consistent with the current pool.
func (m *DBManager) DB() *sql.DB {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.db
}

// ReadDB returns the raw read-only pool (falling back to the write pool
// for :memory:/read-only managers). Same retention caveat as DB.
func (m *DBManager) ReadDB() *sql.DB {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.rdb != nil {
		return m.rdb
	}
	return m.db
}

// Queries returns sqlc queries bound to the write pool.
func (m *DBManager) Queries() *sqlcdb.Queries {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.q
}

// ReadQueries returns sqlc queries bound to the read-only pool (or the
// write pool when no separate pool exists). Use for every read-only
// handler/query path so concurrent GETs run in parallel on WAL readers
// instead of queueing behind the single write connection. Writes
// through a split pool's ReadQueries fail (mode=ro + query_only).
func (m *DBManager) ReadQueries() *sqlcdb.Queries {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.rq != nil {
		return m.rq
	}
	return m.q
}

// WithQueries runs fn with queries bound to the write pool while holding
// a read lock, so a concurrent Swap cannot close the pool mid-operation.
func (m *DBManager) WithQueries(fn func(*sqlcdb.Queries) error) error {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.db == nil {
		return fmt.Errorf("db manager for %q is closed", m.path)
	}
	return fn(m.q)
}

func (m *DBManager) WithTx(ctx context.Context, fn func(*sql.Tx) error) error {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.db == nil {
		return fmt.Errorf("db manager for %q is closed", m.path)
	}
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit tx: %w", err)
	}
	committed = true
	return nil
}

// WithReadQueries runs fn with queries bound to the read pool while
// holding a read lock, so a concurrent Swap cannot close the pool
// mid-operation.
func (m *DBManager) WithReadQueries(fn func(*sqlcdb.Queries) error) error {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.db == nil {
		return fmt.Errorf("db manager for %q is closed", m.path)
	}
	q := m.rq
	if q == nil {
		q = m.q
	}
	return fn(q)
}

// Swap closes both pools, runs replaceFn (e.g. atomically replacing the
// db file for /ops/restore), then reopens both pools. If replaceFn or
// the reopen fails, Swap attempts to reopen the previous file so the
// manager stays usable, and returns the original error. Both pools are
// swapped under the write lock, so readers via DB/Queries/ReadDB/
// ReadQueries/WithQueries/WithReadQueries never observe a mix of pools
// from the old and new files (handles retained across Swap are the
// caller's documented hazard and will fail as closed).
func (m *DBManager) Swap(replaceFn func() error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	defer m.writeGen.Add(1) // restore invalidates language/analytics caches
	_ = m.closePoolsLocked()
	reopen := func() error {
		_ = m.closePoolsLocked() // drop any partial reopen before retrying
		return m.openPoolsLocked()
	}
	if err := replaceFn(); err != nil {
		_ = reopen()
		return fmt.Errorf("swap db file: %w", err)
	}
	if err := reopen(); err != nil {
		return fmt.Errorf("reopen db after swap: %w", err)
	}
	return nil
}

// Close closes both pools. Safe to call more than once.
func (m *DBManager) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.closePoolsLocked()
}
