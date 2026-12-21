# PingFin

PingFin (`/ˈpɪŋ.fɪn/`) - a play on the Polish words: *pingwin* ("penguin") and *finanse* ("finance"). 🐧

Self-hosted, single-user personal net worth and investment tracker designed to run 24/7 on a small Linux home server (ARM64 or x86_64).

## Architecture

PingFin is a single static Go binary behind Caddy:

- **Caddy**: reverse proxy handling HTTP/TLS and edge AuthN/AuthZ (Basic Auth on LAN; Cloudflare Access or Tailscale for remote access).
- **Go Web App**: single static binary (`./cmd/pingfin`) bound strictly to `127.0.0.1`, serving server-rendered HTML pages, HTMX partial fragments, vendored static assets, and read-only JSON endpoints for browser charts (`Lightweight Charts`).
- **SQLite (WAL mode + `busy_timeout`)**: primary storage and analytical engine on local disk, with SQL-first views/CTEs and a declarative `schema.sql` embedded in the binary.
- **Go ETL (`pingfin etl`)**: short-lived batch jobs in the same binary (scheduled via systemd timer/cron or triggered on demand from the Web UI) that fetch and normalize end-of-day market data without modifying user-owned tables. Stooq/NBP/GUS are built in; `yfinance` mode shells out to the optional PEP 723 helper `scripts/yfinance_fetch.py` when `PINGFIN_YFINANCE_CMD` is set.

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
mise run build        # Build ./pingfin (static, version injected via -ldflags)
mise run build-linux-amd64 / build-linux-arm64   # Cross-build to dist/ (CGO_ENABLED=0)
mise run bump -- patch   # Bump version in cmd/pingfin/main.go (--dry-run in any position)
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

### 5. Production deployment (Linux home server)

Build the static binary for the target architecture and run it behind Caddy and systemd — no Python required for Stooq/NBP/GUS modes:

```bash
mise run build-linux-arm64    # or build-linux-amd64; -> dist/pingfin-linux-<arch>
scp dist/pingfin-linux-arm64 host:/tmp/pingfin
```

Install the binary to `/usr/local/bin/pingfin`, run `pingfin web` bound to `127.0.0.1:3000` fronted by Caddy (HTTPS + AuthN/AuthZ), and schedule `pingfin etl sync` via a systemd timer. The web service applies the embedded SQLite schema on startup.

## License

PingFin is licensed under the [GNU Affero General Public License v3.0](LICENSE).

Third-party vendored assets (including [TradingView Lightweight Charts™](https://www.tradingview.com/lightweight-charts/), [htmx](https://htmx.org/), and [IBM Plex](https://github.com/IBM/plex)) are documented in [THIRD_PARTY_LICENSES.md](THIRD_PARTY_LICENSES.md).
