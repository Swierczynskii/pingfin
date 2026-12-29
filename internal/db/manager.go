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

	_ "modernc.org/sqlite"

	"pingfin/internal/db/sqlcdb"
)

const DefaultBusyTimeoutMS = 5000

type options struct {
	busyTimeoutMS int
	readOnly      bool
}

type Option func(*options)

func WithBusyTimeoutMS(ms int) Option {
	return func(o *options) { o.busyTimeoutMS = ms }
}

const (
	readPoolMaxOpen = 4
	readPoolMaxIdle = 2
)

type DBManager struct {
	mu   sync.RWMutex
	path string
	opts options
	db   *sql.DB
	q    *sqlcdb.Queries
	rdb  *sql.DB
	rq   *sqlcdb.Queries

	writeGen atomic.Uint64

	uiMu         sync.RWMutex
	uiLang       string
	uiLangGen    uint64
	uiLangLoaded bool
}

func (m *DBManager) WriteGeneration() uint64 { return m.writeGen.Load() }

func (m *DBManager) NotifyWrite() { m.writeGen.Add(1) }

func (m *DBManager) DataVersion(ctx context.Context) (int64, error) {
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

func (m *DBManager) SetCachedUILanguage(lang string) {
	m.uiMu.Lock()
	m.uiLang, m.uiLangGen, m.uiLangLoaded = NormalizeUILanguage(lang), m.writeGen.Load(), true
	m.uiMu.Unlock()
}

const driverName = "sqlite"

func BuildDSN(dbPath string, readOnly bool, busyTimeoutMS int) (string, error) {
	if busyTimeoutMS < 0 {
		return "", fmt.Errorf("busy_timeout_ms must be >= 0 (got %d)", busyTimeoutMS)
	}
	q := url.Values{}
	q.Add("_pragma", fmt.Sprintf("busy_timeout(%d)", busyTimeoutMS))
	q.Add("_pragma", "foreign_keys(1)")
	if !readOnly {
		q.Set("_txlock", "immediate")
		q.Add("_pragma", "journal_mode(WAL)")
		q.Add("_pragma", "synchronous(NORMAL)")
	}
	if dbPath == ":memory:" || dbPath == "" {
		return "file::memory:?" + q.Encode(), nil
	}
	resolved, err := filepath.Abs(dbPath)
	if err != nil {
		return "", fmt.Errorf("resolve db path %q: %w", dbPath, err)
	}
	if readOnly {
		q.Set("mode", "ro")
		q.Add("_pragma", "query_only(1)")
	}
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
	handle.SetConnMaxLifetime(0)
	if err := handle.PingContext(context.Background()); err != nil {
		_ = handle.Close()
		return nil, fmt.Errorf("ping sqlite %q: %w", path, err)
	}
	return handle, nil
}

func (m *DBManager) splitReadPool() bool {
	return !m.opts.readOnly && m.path != ":memory:" && m.path != ""
}

func (m *DBManager) openPoolsLocked() error {
	writeCfg := poolConfig{maxOpen: 1, maxIdle: 1}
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

func Open(path string, opts ...Option) (*DBManager, error) {
	return openManager(path, false, opts)
}

func OpenReadOnly(path string, opts ...Option) (*DBManager, error) {
	return openManager(path, true, opts)
}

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

func (m *DBManager) Path() string { return m.path }

func (m *DBManager) DB() *sql.DB {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.db
}

func (m *DBManager) ReadDB() *sql.DB {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.rdb != nil {
		return m.rdb
	}
	return m.db
}

func (m *DBManager) Queries() *sqlcdb.Queries {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.q
}

func (m *DBManager) ReadQueries() *sqlcdb.Queries {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.rq != nil {
		return m.rq
	}
	return m.q
}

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

func (m *DBManager) WithWriteTx(ctx context.Context, fn func(*sqlcdb.Queries) error) error {
	return m.WithTx(ctx, func(tx *sql.Tx) error {
		return fn(sqlcdb.New(tx))
	})
}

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

func (m *DBManager) Swap(replaceFn func() error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	defer m.writeGen.Add(1)
	_ = m.closePoolsLocked()
	reopen := func() error {
		_ = m.closePoolsLocked()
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

func (m *DBManager) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.closePoolsLocked()
}
