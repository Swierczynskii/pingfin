# PingFin Repository Navigation Map (`ROUTE.md`)

Quick-reference map of packages, entrypoints, routes, storage, analytics, shared helpers, UI assets, and tooling. Keep this file in sync whenever packages, folders, HTTP routes, or major entrypoints change.

## Entrypoints & CLI

- `cmd/pingfin/main.go` — single binary entrypoint (`var version` is the SemVer and prerelease source of truth):
  - `pingfin -V|--version` — print version
  - `pingfin web [--host --port --db --live-quotes --quotes-interval --market-hours-only --log-level --log-format --log-file]` — initializes `logging.SetupDefault`, opens SQLite via `db.OpenInitialized`, wires `web.Server` routes, starts `etl.StartLiveQuotesLoop`, serves HTTP on `127.0.0.1`
  - `pingfin etl [--log-level --log-format --log-file] [subcommand]` — delegates to `etl.RunETLArgs` (`sync`, `fx`, `cpi`, `prices`, `quotes`)
- `cmd/pingfin/pprof.go` / `cmd/pingfin/pprof_disabled.go` — optional `//go:build pprof` profiler hook
- `internal/config/config.go` — env/CLI config (`PINGFIN_BIND`, `PINGFIN_PORT`, `PINGFIN_DB_PATH`, `PINGFIN_LOG_LEVEL`, `PINGFIN_LOG_FORMAT`, `PINGFIN_LOG_FILE`, live-quotes overrides); enforces loopback-only binding

## Shared Thematic Helper Packages (Leaf Packages)

Reuse these before adding new helpers or duplicating logic. All are cycle-safe leaf packages (no dependencies on `db`, `bonds`, `portfolio`, `etl`, `imports`, `ops`, or `web`):

| Package | Files | Responsibility |
|---|---|---|
| `internal/money` | `money.go`, `parse.go` | Fixed-point scales (`ScaleMinor`, `ScaleBps`, `ScaleMicros`, `ScaleE6`, `ScaleE8`), `RoundHalfUp`, minor/decimal conversion, quantizers (`QuantizeMoney`, `QuantizePct`, `QuantizeRate`, `SafePct`), ISO-4217 currency validation, string/`any` decimal parsing, exact scaling, fixed-place formatting |
| `internal/timeutil` | `date.go`, `yearmonth.go` | `DateLayout` (`2006-01-02`), `TimestampUTCLayout`, UTC `Date`/`DateOnly`, `ParseISODate`/`ValidISODate`/`FormatISODate`, `UTCNowISO`, `AddMonths`/`AddYears`, `DaysBetween`, `MinTime`/`MaxTime`, `BisectRight`, `SleepContext`, `YearMonth` calendar math |
| `internal/sqlutil` | `sqlutil.go`, `pagination.go`, `sqlite_files.go` | `Executor` interface, `sql.Null*`/pointer converters, `RowsAffected`, `QuoteIdentifier`, `IsNoSuchTable`, `IsConstraintErr`, SQL pagination (`PageParams`, `NormalizePage`, `ClampPage`, `Opt*Arg`), SQLite sidecar cleanup & file copy |
| `internal/filelock` | `filelock.go`, `filelock_unix.go`, `filelock_windows.go` | Non-blocking cross-platform file lock wrapper (`flock` on Unix, `LockFileEx` on Windows; `Lock`, `New`, `IsHeld`, `TryAcquire`, `Release`), shared `AlreadyRunningError` / `IsAlreadyRunning` (used by both `etl` and `ops`) |
| `internal/xlsx` | `workbook.go`, `styles.go`, `sheet.go` | Stdlib `archive/zip` + `encoding/xml` OOXML `.xlsx` reader with XML size caps, row/column/cell allocation bounds (`ErrSheetBounds`), date style detection (1900/1904), and formatted/raw cell grids |
| `internal/importspec` | `schema.go`, `validate.go` | Import profile schema types and validation shared by `imports` and `db` (profile ID/slug/header/selector/date-layout/currency-transform/skip-row/sign-rule validation) |
| `internal/benchmarks` | `catalog.go` | Curated benchmark index definitions (`All`, `DefaultKeys`, `IsValidKey`, `FilterByKeys`, `NormalizeKeys`, `Lookup`, tickers, provider symbols, localized label keys, aliases) shared by `db`, `portfolio`, `etl`, and `web` |
| `internal/marketsymbols` | `crypto.go` | Cryptocurrency alias/base-symbol lookup, crypto pair parsing, and quote-currency extraction shared by `imports` and `etl` |
| `internal/logging` | `logging.go` | Centralized `log/slog` initialization (`New`, `SetupDefault`), level/format parsing (`debug\|info\|warn\|error`, `text\|json`), optional log file output, and automatic secret-key redaction (`RedactAttr`, `IsSensitiveKey`) |

Package-local shared files to reuse within their domains:
- `internal/web/http_helpers.go` — `formValues`, form/path/as-of/currency parsers, `writeJSON*`, HTMX status banner responder, multipart upload reader
- `internal/web/format.go` — money, signed money, quantity (with `g`/`oz` unit suffix helpers), percent, bps, pp, delta CSS class, and date formatters
- `internal/imports/common.go` — SHA-256 hash, currency normalization, dedup set loader, shared `transactions` insert helper
- `internal/etl/retry.go` — generic backoff retry helper, 429/rate-limit detection, yfinance command resolution

## Database & `sqlc` Layout (`internal/db/`)

- Schema & migrations:
  - `schema.sql` — declarative SQLite STRICT schema (embedded via `//go:embed`), including `benchmark_prices` for curated index histories and `instruments.quantity_unit` (`UNIT`/`GRAM`/`TROY_OZ`) with `GOLD` asset class support
  - `schema.go` — `ApplySchema`, `ApplySchemaWithOptions`, `SchemaUserVersion`
  - `schema_sql.go` — SQL statement splitter and idempotent DDL helpers
  - `schema_migrations.go` — targeted migrations (`etl_runs` CPI check, `transactions.source` v6 slug check with scoped FK checks and safe FK/handle restoration, `benchmark_prices.symbol` column, `instruments.quantity_unit` column) and `BackupVacuumInto` (defaults beside the SQLite DB file)
- Connection pool & lifecycle:
  - `manager.go` — `DBManager` (separate writer/reader WAL pools, `OpenInitialized`, `WithReadQueries`, `WithWriteTx`, write generation counter `NotifyWrite`)
- Generated `sqlc` layer (configured in `sqlc.yaml`, verified by `sqlc diff`):
  - `queries/*.sql` — 16 domain query files (`accounts`, `app_settings`, `benchmarks`, `bonds`, `cash_balances`, `cpi`, `etl_runs`, `fx_rates`, `instrument_fundamentals`, `instruments`, `live_quotes`, `manual_prices`, `nbp_reference_rates`, `portfolio`, `prices`, `transactions`)
  - `sqlcdb/*.go` — generated `sqlcdb.Queries` and row models (do not hand-edit; run `mise run sqlc`)
- Domain CRUD & settings:
  - `crud_common.go` — sentinels (`ErrNotFound`, `ErrConflict`, `ErrValidation`), enum slices (including `AssetClasses` with `GOLD` and `QuantityUnits`), validators, pagination helper
  - `crud_accounts.go`, `crud_instruments.go` (unit validation and cache clear on quantity-unit change), `crud_transactions.go`, `crud_cash_balances.go`, `crud_prices.go`
  - `settings_common.go`, `settings_market.go`, `settings_allocation.go`, `settings_import_profiles.go` — `app_settings` typed readers/writers (UI language, market data providers, enabled comparison benchmarks, custom contribution limits, target allocation, custom import presets)
  - `live_quotes.go` — upsert/list helpers for `live_quotes`

## Analytics Engines

### Portfolio (`internal/portfolio/`)
- Core & loaders: `engine.go` (types, enums, DTOs, normalizers), `fx.go` (FX carry-forward converter), `prices.go` (effective/historical price merge), `live_quotes.go` (fresh live quote overlay), `loaders.go` (bulk SQL loaders)
- Ledger & performance: `ledger.go` (FIFO cost basis & realized P&L), `shared.go` (shared ledger replay), `performance.go` (TWR chaining `chainTWRStep`, `cagrFromTWR`, `CalculateTWR`), `monthly_returns.go`, `benchmark.go`, `position_chart.go`
- Reports & planning: `report.go` (flat report orchestration), `report_groups.go` (grouping by account/wrapper/asset class), `position_detail.go` (per-instrument drill-down), `limits.go` (IKE/IKZE annual contribution limits & OKI tax-free asset thresholds), `rebalance.go` (target allocation drift & buy-only suggestions)
- Net worth dashboard: `net_worth.go` (types & entrypoints), `net_worth_data.go` (cash & bulk data), `net_worth_history.go` (daily timeline), `net_worth_performance.go` (whole-portfolio flows & TWR/CAGR), `net_worth_treemap.go` (squarified treemap & palettes), `net_worth_donut.go` (SVG donut & allocation breakdowns), `net_worth_snapshot.go` (snapshot assembly)

### Polish Treasury Bonds (`internal/bonds/`)
- `types.go` — series (`OTS`, `ROR`, `DOR`, `TOS`, `COI`, `EDO`, `ROS`, `ROD`), tax wrappers, valuation DTOs
- `rules.go` — maturity schedules, CPI lookup rules, Belka tax & early redemption fees
- `evaluator.go` — precomputed `BondLotEvaluator` for fast series generation
- `valuate.go` — full per-period lot valuation (`ValuateBondLot`, `ValuateBondLotWithOptions`)
- `series.go` — single-lot and portfolio daily time series (`GenerateBondSeries`, `GeneratePortfolioBondSeries`)
- `repo.go`, `repo_page.go` — SQLite CRUD and paginated queries for bond purchases, redemptions, period rates, and CPI

## ETL, Broker Imports & Ops

### ETL (`internal/etl/`)
- Coordination & CLI: `coordinator.go` (`etl_runs` lifecycle, stale-lock recovery, `EtlLock` via `filelock`), `cli.go` & `cli_flags.go` (`RunCLI`/`RunETLArgs`)
- HTTP & shared primitives: `http.go` (`HTTPFetcher`), `retry.go`, `market_models.go`, `market_hours.go`
- Macro & FX: `nbp_client.go`, `nbp_sync.go` (NBP Table A FX), `nbp_ref.go` (NBP reference rate archive XML), `cpi_client.go`, `cpi_sync.go` (GUS DBW monthly YoY CPI), `macro_baseline.go` & `baselines/` (`cpi_baseline_1998_2025.csv`, `nbp_ref_baseline_1998_2025.csv` embedded 1998–2025 baselines)
- Market prices & fundamentals: `market_sync.go`, `market_store.go`, `instrument_activity.go` (split-adjusted active holdings & closed holding window detection), `benchmark_sync.go` (curated index histories into `benchmark_prices`), `yfinance_provider.go` & `yfinance_subprocess.go` (embeds `yfinance_fetch.py`; converts per-gram instruments and skips fundamentals for non-`UNIT` quantity units), `fundamentals.go`
- Live quotes: `live_quotes.go` (`QuoteLock`), `live_quotes_loop.go` (background poller), `live_quotes_sync.go` & `live_quotes_parse.go` (per-gram quote conversion combined with pence scaling)

### Broker Imports (`internal/imports/`)
- `common.go` — shared dedup, hashing, currency, and transaction insertion
- Universal extractors: `extract_encoding.go` (UTF-8/UTF-8 BOM/UTF-16/Windows-1250/ISO-8859-2 decoding), `extract_csv.go` (`ExtractCSV`/delimiter detection/row-number tracking/limits), `extract_xlsx.go` (`ExtractXLSX`/`ExtractFile`/zip & bounds limits)
- Canonical pipeline: `engine_types.go`, `engine_accounts.go` (account lookup/matching and create), `engine_resolve.go` (broker/instrument resolution + `yfinance_symbol` inference), `engine_commit.go` (`PreviewCanonicalRows`, `CommitCanonicalRows`)
- Declarative profiles: `profile_types.go` (aliases/wrappers over `internal/importspec`), `profile_parse.go`, `profile_decimal.go`, `profile_row.go`, `profile_eval.go` (`DeclarativeImporter`), `profiles/` embedded JSON (`mbank_trades.json`, `mbank_cash.json`)
- Registry & adapters: `registry.go` (`Importer`, `Registry`, `DefaultRegistry`, `SniffFile`, `BestMatch`), `adapter_bossa.go`, `adapter_xtb.go`
- Generic CSV mapper & custom presets: `generic_csv.go` (`GenericCSVMapping`, `BuildGenericCSVProfile`, `LoadCustomProfiles`, `SaveCustomProfile`, `DeleteCustomProfile`, `RegistryWithCustomProfiles`)
- BOSSA CSV: `bossa_types.go`, `bossa_classify.go`, `bossa_csv.go`, `bossa_resolve.go`
- XTB XLSX (uses `internal/xlsx`): `xtb_types.go`, `xtb_classify.go`, `xtb_parse.go`
- Test helper package: `internal/imports/testxlsx/testxlsx.go`

### Operations (`internal/ops/`)
- `backup_restore.go` — online `VACUUM INTO` backups, SQLite validation, restore with `filelock` ETL exclusion
- `export.go` — user-owned table JSON & ZIP CSV exports (secret settings redacted)

## Web Layer (`internal/web/`)

### Server, Middleware & Core Plumbing
- `server.go` — `Server`, `NewServer`, static file handler (`//go:embed static`), health/ETL wiring
- Middleware chain (outermost -> innermost): `LoggingMiddleware` (`logging_middleware.go`) -> `SameOriginMiddleware` (`csrf.go`) -> `UiLanguageMiddleware` (`i18n.go`) -> `EtlWriteGuardMiddleware` (`middleware.go`) -> `bumpGenerationOnWrite` (`analytics_cache.go`) -> `http.ServeMux`
- `templates.go` — embedded HTML template registry (`//go:embed templates`) & template helper functions
- `analytics_cache.go` — generation-keyed in-memory cache invalidated on writes
- `i18n.go` & `locales/` (`locales.go`, `en.json`, `pl.json`) — bilingual EN/PL translation loader
- `quote_freshness.go`, `heatmap_views.go`, `http_helpers.go`, `format.go`

### Feature Handlers & View Models
- Dashboard: `dashboard.go`, `dashboard_views.go`, `dashboard_rebalance.go`
- Investments: `investments_routes.go`, `investments_api.go`, `investments_views.go`, `investments_detail_views.go` (quantity unit suffixes on positions, lots & ledger), `investments_fundamentals.go`
- Bonds: `bonds_routes.go`, `bonds_views.go`, `bonds_crud.go`, `bonds_mutations.go`, `bonds_series.go`
- Manual CRUD & Operations: `operations_overview.go` (`GET /operations` summary & IKE/IKZE/OKI limits), `crud_specs.go`, `crud_handlers.go`, `crud_views.go`, `crud_parsers.go`, `crud_pagination.go` (instrument form includes `quantity_unit` and the Physical Gold (g) bullion preset; `GOLD` asset class & bullion units localized in EN/PL)
- Imports UI: `imports_ui.go`, `imports_unified.go`, `imports_unified_view.go`, `imports_generic.go`
- Settings, Ops & ETL: `settings.go`, `settings_benchmarks.go`, `ops_routes.go`, `etl.go`, `etl_proc_unix.go`, `etl_proc_windows.go`

### HTTP Routes

| Group | Method & Path | Registration / Handler File |
|---|---|---|
| Core & Static | `GET /health`, `GET /static/` | `server.go` |
| ETL | `GET /etl/status`, `POST /etl/trigger`, `POST /etl/quotes/refresh` | `server.go`, `etl.go` |
| Dashboard | `GET /`, `GET /dashboard/history.json`, `POST /dashboard/rebalance-targets`, `GET\|POST /dashboard/rebalance-preview` | `dashboard.go`, `dashboard_rebalance.go` |
| Investments | `GET /investments`, `GET /investments/performance.json`, `GET /investments/benchmarks.json`, `GET /investments/positions/{instrument_id}`, `GET /investments/positions/{instrument_id}/chart.json` | `investments_routes.go`, `investments_api.go` |
| Bonds | `GET /bonds`, `GET /bonds/{lot_id}`, `GET /bonds/portfolio-series.json`, `GET /bonds/{lot_id}/series.json`, `POST /bonds/purchases`, `GET\|POST /bonds/purchases/{lot_id}/edit`, `POST /bonds/purchases/{lot_id}/delete`, `DELETE /bonds/purchases/{lot_id}`, `POST /bonds/redemptions`, `POST /bonds/purchases/{lot_id}/redemptions`, `POST /bonds/redemptions/{redemption_id}/delete`, `DELETE /bonds/redemptions/{redemption_id}` | `bonds_routes.go`, `bonds_mutations.go`, `bonds_series.go` |
| Manual CRUD & Operations | `GET /operations`; for each `<section>` in `{accounts, instruments, transactions, cash-balances, manual-prices}`: `GET /<section>`, `GET /<section>/{item_id}/edit`, `POST /<section>`, `PUT\|POST /<section>/{item_id}`, `DELETE /<section>/{item_id}`, `POST /<section>/{item_id}/delete` (account deletion accepts `cascade=1`/`cascade=true` to atomically remove dependent transactions, cash balances, and bonds; instrument deletion accepts `cascade=1`/`cascade=true` to atomically remove dependent transactions, with remaining dependent rows removed by FK cascade); plus `GET /transactions/bonds` | `operations_overview.go`, `crud_specs.go`, `crud_handlers.go` |
| Imports | `GET /import`, `GET /import/bossa`, `GET /import/xtb` (redirect to `/import`), `POST /import/preview`, `POST /import/commit`, `POST /import/generic/preview`, `POST /import/generic/commit`, `POST /import/profiles`, `POST /import/profiles/{id}/delete` | `imports_ui.go`, `imports_unified.go`, `imports_unified_view.go`, `imports_generic.go` |
| Settings & Ops | `GET /settings`, `POST /settings/market-data`, `POST /settings/benchmarks`, `POST /settings/benchmarks/delete`, `GET /ops`, `GET /ops/backup`, `GET /ops/export.json`, `GET /ops/export.zip`, `POST /ops/restore` | `ops_routes.go`, `settings.go`, `settings_benchmarks.go` |

### Templates, Frontend TypeScript, Static Assets & Locales
- `internal/web/templates/` — `base.html`, `index.html`, `crud_page.html`, `ops.html`, `settings.html`, `bonds/` (`index.html`, `detail.html`, `partials/`), `investments/` (`index.html`, `position_detail.html`, `partials/`), `imports/` (`unified.html`, `partials/`), `partials/` (shared banners, CRUD forms/tables, dashboard/rebalance/settings/ETL fragments, including `settings_benchmarks.html` for the user-defined benchmarks section)
- `internal/web/frontend/` — strict TypeScript frontend sources (`tsconfig.json` at repo root):
  - `types/` (`api.ts` shared JSON API/chart/table DTOs, `globals.d.ts` ambient declarations for `LightweightCharts`, `htmx`, and `PingFinCharts`/`PingFinTableTools` globals)
  - Entrypoints & helpers: `charts.ts` + `charts_format.ts`, `dashboard.ts`, `dashboard-allocation.ts`, `investments-chart.ts` + `investments_chart_render.ts`, `investments-groups.ts`, `position-chart.ts`, `bonds-overview.ts`, `bond-detail.ts`, `crud.ts`, `table-tools.ts` + `table_pagination.ts`
- `internal/web/static/` — `css/` (`tokens.css`, `app.css`, `dashboard.css`, `investments.css`, `bonds.css`, `settings.css`), `js/` (generated IIFE bundles from `internal/web/frontend/` via `mise run ts-build` — do not hand-edit: `charts.js`, `dashboard.js`, `dashboard-allocation.js`, `investments-chart.js`, `investments-groups.js`, `position-chart.js`, `bonds-overview.js`, `bond-detail.js`, `crud.js`, `table-tools.js`), `img/` (`pingfin-mark.png`/`.webp`, `favicon.svg`, `favicon-16/32/48x48.png`, `favicon.ico`, `apple-touch-icon.png`), `fonts/` (IBM Plex Sans & Mono), `vendor/` (`htmx.min.js`, `lightweight-charts.standalone.production.js`)
- `assets/` — `pingfin-logo.webp` (README wordmark, not embedded in the binary)
- `internal/web/locales/` — `en.json`, `pl.json`, `locales.go`

## Tooling, Scripts & Testing

- `mise.toml` — pinned toolchains (`go`, `sqlc`, `golangci-lint`, `govulncheck`, `deadcode`, `aqua:boyter/scc`, `bun`, `npm:typescript`, `npm:jscpd`, `ruff`, `uv`, `pipx:sqlfluff`, `tk`) and tasks: `doctor`, `dev`, `db-seed`, `db-reset`, `lint`, `loc-check`, `test`, `test-e2e`, `sqlc`, `sqlc-diff`, `sql-lint`, `sql-fix`, `ts-build`, `ts-check`, `ts-diff`, `py-lint`, `vuln`, `deadcode`, `scc`, `jscpd`, `audit`, `check`, `build`, `build-all`, `build-linux-amd64`, `build-linux-arm64`, `build-windows-amd64`, `build-darwin-arm64`, `bench`, `bump`
- `.golangci.yml` — `golangci-lint` v2 configuration (standard linters + `bidichk`, `bodyclose`, `durationcheck`, `errname`, `gocyclo`, `makezero`, `misspell`, `nestif`, `nolintlint`)
- `.sqlfluff` — SQLite dialect + `placeholder` templater configuration for `sqlfluff` (handles `sqlc` `-- name:` annotations and `sqlc.arg`/`sqlc.narg`/`sqlc.slice` placeholders)
- `tsconfig.json` — strict TypeScript configuration (`noEmit`, `strict`, `noUnusedLocals`, `noUnusedParameters`, `noUncheckedIndexedAccess`) covering `internal/web/frontend/`
- `ruff.toml` — Python linter/formatter configuration (`target-version = "py311"`) for `yfinance_fetch.py` and its unit tests
- `.github/workflows/` — GitHub Actions CI/CD pipelines:
  - `ci.yml` — runs `mise run check` on pushes to `main` and pull requests using `mise.toml` pins
  - `audit.yml` — non-blocking `pull_request` / `workflow_dispatch` job running `deadcode`, `jscpd`, and `scc` (`mise run audit` tools) and posting a markdown summary to `$GITHUB_STEP_SUMMARY`
  - `security.yml` — runs `govulncheck` (source + `nethttpomithttp2` release binary) and Trivy filesystem (`vuln,secret`) scans on push, PR, weekly schedule, and manual dispatch
  - `release.yml` — on `v*` tags, validates tag vs `cmd/pingfin/main.go`, runs `mise run check`, cross-builds all 4 release binaries (`mise run build-all`), generates `dist/SHA256SUMS`, and publishes a GitHub Release (marking prerelease tags)
- `tools/bench/` (`main.go`, `measure.go`, `server.go`, `report.go`, `proc.go`, `scaled.go`) — HTTP/memory/CPU/binary-size benchmark harness
- `tools/dbseed/main.go` — deterministic synthetic dev/test DB seeder
- `tools/dbreset/main.go` — drops and recreates empty SQLite DB from embedded schema
- `scripts/` — `build_ts.sh`, `bump_version.sh`, `check_loc.sh`, `doctor.sh`, `yfinance_fetch.py`, `test_yfinance_fetch.py`
- `internal/testdb/testdb.go` — shared synthetic SQLite fixture builder for tests
- `internal/e2e/` — full-stack HTTP + SQLite WAL end-to-end test suite
- `testdata/` — golden fixtures (e.g. `testdata/golden/fixture.db`)
