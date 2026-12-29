<p align="center">
  <img src="assets/pingfin-logo.webp" alt="PingFin logo" width="440">
</p>

# PingFin

PingFin (`/ˈpɪŋ.fɪn/`) - a play on the Polish words: *pingwin* ("penguin") and *finanse* ("finance"). 🐧

Local-first, single-user personal net worth and investment tracker distributed as a single static Go binary (Linux ARM64/x86_64, macOS Apple Silicon, Windows x86_64). Run it directly on your desktop or self-host it 24/7 on a small home server. Created with help from: Gemini Neon and Deepseek V4.1 Flash 1214.

> [!WARNING]
> **Active development:** PingFin is under heavy development. Breaking changes including database schema, settings, and CLI changes without backwards-compatibility or legacy migration guarantees may occur between releases.

## Architecture

PingFin is a standalone static Go binary with an embedded SQLite engine:

- **Go Web App**: single static binary (`./cmd/pingfin`) bound strictly to `127.0.0.1`, serving server-rendered HTML pages, HTMX partial fragments, vendored static assets, and read-only JSON endpoints for browser charts (`Lightweight Charts`).
- **SQLite (WAL mode + `busy_timeout`)**: primary storage and analytical engine on local disk, with SQL-first views/CTEs and a declarative `schema.sql` embedded in the binary.
- **Go ETL (`pingfin etl`)**: short-lived batch jobs in the same binary (triggered on demand from the Web UI or scheduled via systemd timer/cron) that fetch and normalize end-of-day market data without modifying user-owned tables. NBP FX and GUS CPI are built in; market prices, dividends, splits, live quotes, and fundamentals use `yfinance` via the embedded PEP 723 helper (`scripts/yfinance_fetch.py`) automatically when `uv` is available (or via `PINGFIN_YFINANCE_CMD`).
- **Reverse Proxy (optional, for remote self-hosting)**: PingFin does not bundle TLS or authentication. If you want to access it remotely rather than locally on `127.0.0.1`, put a reverse proxy such as **Caddy** (suggested) in front of it for HTTPS and edge AuthN/AuthZ (Basic Auth on LAN, or Cloudflare Access / Tailscale for remote access).

## Running PingFin

> Prebuilt binaries for Linux (`amd64`/`arm64`), macOS (Apple Silicon `arm64`), and Windows (`amd64`) will be published in GitHub Releases. Until then, build from source with `mise run build` (or `mise run build-all`).

### Local run (desktop)

Run the single binary directly on your machine, no reverse proxy, database server, or external runtime required:

```bash
# Linux / macOS:
./pingfin web

# Windows (PowerShell / CMD):
.\pingfin.exe web
```

Then open `http://127.0.0.1:3000` in your browser. PingFin creates and initializes `pingfin.db` in the working directory on first startup (override with `--db /path/to/pingfin.db` or `PINGFIN_DB_PATH`). Market data can be synced directly from the Web UI or via `./pingfin etl sync`.

### Self-hosting (optional, Linux home server)

For 24/7 home-server use, cross-build the static binary for your target architecture:

```bash
mise run build-linux-arm64    # or build-linux-amd64; -> dist/pingfin-linux-<arch>
scp dist/pingfin-linux-arm64 host:/tmp/pingfin
```

Install the binary to `/usr/local/bin/pingfin`, run `pingfin web` bound to `127.0.0.1:3000` under systemd, and schedule `pingfin etl sync` via a systemd timer. If you need HTTPS or remote access, fronting it with a reverse proxy such as Caddy (suggested) provides TLS and AuthN/AuthZ. The web service applies the embedded SQLite schema on startup.

## Local Development Setup

### 1. Provision project toolchains with `mise`

All project toolchains (`go`, `sqlc`, `golangci-lint`, `tk`) are pinned in [`mise.toml`](mise.toml):

```bash
mise trust
mise install
```

### 2. Verify your environment

```bash
mise run doctor
```

### 3. Common tasks

```bash
mise run dev          # Run the web server on 127.0.0.1:3000 against the seeded dev DB (data/dev.db)
mise run db-seed      # (Re)create the deterministic synthetic dev/test database (tools/dbseed)
mise run db-reset     # Drop and recreate an empty local SQLite DB from the schema (tools/dbreset)
mise run lint         # Run golangci-lint + gofmt check
mise run test         # Run Go tests with the race detector
mise run check        # Run build + vet + lint + sqlc diff + race tests
mise run build        # Build ./pingfin for the host platform (static, version injected via -ldflags)
mise run build-all    # Cross-build linux (amd64/arm64), windows (amd64), and macOS (arm64) into dist/
mise run build-linux-amd64 / build-linux-arm64 / build-windows-amd64 / build-darwin-arm64
mise run bump -- patch           # Bump version in cmd/pingfin/main.go (--dry-run in any position)
mise run bump -- --pre alpha     # Increment prerelease (e.g. 1.0.0-alpha.1 -> 1.0.0-alpha.2)
mise run bump -- release         # Promote prerelease to stable (e.g. 1.0.0-alpha.2 -> 1.0.0)
```

### 4. CLI entrypoints

```bash
go run ./cmd/pingfin web --help
go run ./cmd/pingfin etl --help
# or build once:
CGO_ENABLED=0 go build -o pingfin ./cmd/pingfin
./pingfin web
./pingfin etl sync
```

## License

PingFin is licensed under the [GNU Affero General Public License v3.0](LICENSE).

Third-party vendored assets (including [TradingView Lightweight Charts™](https://www.tradingview.com/lightweight-charts/), [htmx](https://htmx.org/), and [IBM Plex](https://github.com/IBM/plex)) and optional runtime dependencies (such as [yfinance](https://github.com/ranaroussi/yfinance)) are documented in [THIRD_PARTY_LICENSES.md](THIRD_PARTY_LICENSES.md).
