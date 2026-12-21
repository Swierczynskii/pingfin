-- PingFin declarative SQLite schema (embedded in Go binary and applied by internal/db/schema.go).
--
-- Conventions:
--   * All tables are STRICT for runtime type safety.
--   * All dates are ISO-8601 TEXT ('YYYY-MM-DD'); year-months are 'YYYY-MM';
--     timestamps are UTC ISO-8601 TEXT ('YYYY-MM-DDTHH:MM:SSZ').
--   * Currencies are 3-letter uppercase ISO-4217 codes (e.g. 'PLN', 'USD', 'EUR').
--   * Integer scaling factors (no floating-point storage):
--       - *_minor  : 10^2 (minor currency units: 100 = 1.00 PLN / USD / EUR)
--       - *_bps    : basis points (100 = 1.00%, 1 = 0.01%)
--       - *_micros : 10^6 (unit prices & dividends: 1_000_000 = 1.000000)
--       - *_e6     : 10^6 (FX rates & split ratios: 1_000_000 = 1.000000)
--       - *_e8     : 10^8 (fractional share quantities: 100_000_000 = 1.00000000)
--
-- Ownership boundaries:
--   Section 1: User-owned tables (written exclusively by pingfin.web).
--   Section 2: ETL-owned tables (written exclusively by pingfin.etl).
--   Section 3: Coordination table (etl_runs, shared between web and ETL).

-- ============================================================================
-- SECTION 1: USER-OWNED TABLES (written exclusively by pingfin.web)
-- ============================================================================

CREATE TABLE accounts (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT NOT NULL UNIQUE CHECK (length(trim(name)) > 0),
    broker TEXT NOT NULL CHECK (length(trim(broker)) > 0),
    account_type TEXT NOT NULL CHECK (account_type IN ('BROKERAGE', 'BOND', 'CASH', 'OTHER')),
    tax_wrapper TEXT NOT NULL DEFAULT 'STANDARD' CHECK (tax_wrapper IN ('STANDARD', 'IKE', 'IKZE', 'OKI')),
    currency TEXT NOT NULL DEFAULT 'PLN' CHECK (length(currency) = 3 AND currency = upper(currency)),
    notes TEXT NOT NULL DEFAULT '',
    is_archived INTEGER NOT NULL DEFAULT 0 CHECK (is_archived IN (0, 1)),
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
) STRICT;

CREATE TABLE instruments (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    isin TEXT CHECK (isin IS NULL OR length(isin) = 12),
    exchange_mic TEXT NOT NULL CHECK (length(exchange_mic) = 4 AND exchange_mic = upper(exchange_mic)),
    ticker TEXT NOT NULL CHECK (length(trim(ticker)) > 0),
    name TEXT NOT NULL CHECK (length(trim(name)) > 0),
    asset_class TEXT NOT NULL CHECK (asset_class IN ('EQUITY', 'ETF', 'BOND_ETF', 'REIT', 'COMMODITY', 'OTHER')),
    currency TEXT NOT NULL CHECK (length(currency) = 3 AND currency = upper(currency)),
    yfinance_symbol TEXT,
    stooq_symbol TEXT,
    preferred_provider TEXT NOT NULL DEFAULT 'AUTO' CHECK (preferred_provider IN ('AUTO', 'YFINANCE', 'STOOQ', 'MANUAL')),
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    UNIQUE (exchange_mic, ticker)
) STRICT;

CREATE INDEX idx_instruments_isin ON instruments (isin);

CREATE TABLE transactions (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    account_id INTEGER NOT NULL REFERENCES accounts(id) ON DELETE RESTRICT,
    instrument_id INTEGER REFERENCES instruments(id) ON DELETE RESTRICT,
    tx_type TEXT NOT NULL CHECK (tx_type IN (
        'BUY',
        'SELL',
        'DIVIDEND',
        'DIVIDEND_REVERSAL',
        'FEE',
        'TAX',
        'DEPOSIT',
        'WITHDRAWAL',
        'FX_IN',
        'FX_OUT',
        'INTEREST',
        'ADJUSTMENT'
    )),
    trade_date TEXT NOT NULL CHECK (length(trade_date) = 10),
    settlement_date TEXT CHECK (settlement_date IS NULL OR length(settlement_date) = 10),
    quantity_e8 INTEGER NOT NULL DEFAULT 0,
    unit_price_micros INTEGER NOT NULL DEFAULT 0 CHECK (unit_price_micros >= 0),
    gross_amount_minor INTEGER NOT NULL DEFAULT 0,
    fee_minor INTEGER NOT NULL DEFAULT 0 CHECK (fee_minor >= 0),
    tax_minor INTEGER NOT NULL DEFAULT 0 CHECK (tax_minor >= 0),
    net_amount_minor INTEGER NOT NULL DEFAULT 0,
    currency TEXT NOT NULL CHECK (length(currency) = 3 AND currency = upper(currency)),
    fx_rate_e6 INTEGER CHECK (fx_rate_e6 IS NULL OR fx_rate_e6 > 0),
    source TEXT NOT NULL DEFAULT 'MANUAL' CHECK (source IN ('MANUAL', 'BOSSA', 'XTB')),
    external_id TEXT,
    import_hash TEXT,
    notes TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
) STRICT;

CREATE UNIQUE INDEX uq_transactions_account_external_id ON transactions (account_id, external_id);
CREATE UNIQUE INDEX uq_transactions_account_import_hash ON transactions (account_id, import_hash);
CREATE INDEX idx_transactions_account_date ON transactions (account_id, trade_date);
CREATE INDEX idx_transactions_instrument_date ON transactions (instrument_id, trade_date);
CREATE INDEX idx_transactions_trade_date ON transactions (trade_date);

CREATE TABLE cash_balances (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    account_id INTEGER NOT NULL REFERENCES accounts(id) ON DELETE RESTRICT,
    as_of_date TEXT NOT NULL CHECK (length(as_of_date) = 10),
    currency TEXT NOT NULL CHECK (length(currency) = 3 AND currency = upper(currency)),
    balance_minor INTEGER NOT NULL,
    notes TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    UNIQUE (account_id, currency, as_of_date)
) STRICT;

CREATE INDEX idx_cash_balances_account_date ON cash_balances (account_id, as_of_date);
CREATE INDEX idx_cash_balances_date ON cash_balances (as_of_date);

CREATE TABLE manual_prices (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    instrument_id INTEGER NOT NULL REFERENCES instruments(id) ON DELETE CASCADE,
    price_date TEXT NOT NULL CHECK (length(price_date) = 10),
    price_micros INTEGER NOT NULL CHECK (price_micros > 0),
    currency TEXT NOT NULL CHECK (length(currency) = 3 AND currency = upper(currency)),
    notes TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    UNIQUE (instrument_id, price_date)
) STRICT;

CREATE INDEX idx_manual_prices_instrument_date ON manual_prices (instrument_id, price_date);

CREATE TABLE bond_purchases (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    account_id INTEGER REFERENCES accounts(id) ON DELETE RESTRICT,
    emission_code TEXT NOT NULL CHECK (length(trim(emission_code)) > 0),
    series_type TEXT NOT NULL CHECK (series_type IN ('EDO', 'TOS', 'OTS')),
    purchase_date TEXT NOT NULL CHECK (length(purchase_date) = 10),
    quantity INTEGER NOT NULL CHECK (quantity > 0),
    purchase_price_minor INTEGER NOT NULL DEFAULT 10000 CHECK (purchase_price_minor > 0),
    tax_wrapper TEXT NOT NULL DEFAULT 'STANDARD' CHECK (tax_wrapper IN ('STANDARD', 'IKE', 'IKZE', 'OKI')),
    first_period_rate_bps INTEGER NOT NULL CHECK (first_period_rate_bps >= 0),
    margin_bps INTEGER NOT NULL DEFAULT 0 CHECK (margin_bps >= 0),
    early_redemption_fee_minor INTEGER NOT NULL CHECK (early_redemption_fee_minor >= 0),
    notes TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
) STRICT;

CREATE INDEX idx_bond_purchases_date ON bond_purchases (purchase_date);
CREATE INDEX idx_bond_purchases_series_wrapper ON bond_purchases (series_type, tax_wrapper);

CREATE TABLE bond_redemptions (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    lot_id INTEGER NOT NULL REFERENCES bond_purchases(id) ON DELETE CASCADE,
    redemption_date TEXT NOT NULL CHECK (length(redemption_date) = 10),
    redemption_type TEXT NOT NULL CHECK (redemption_type IN ('EARLY', 'MATURITY')),
    quantity INTEGER NOT NULL CHECK (quantity > 0),
    payout_net_minor INTEGER CHECK (payout_net_minor IS NULL OR payout_net_minor >= 0),
    notes TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
) STRICT;

CREATE INDEX idx_bond_redemptions_lot_date ON bond_redemptions (lot_id, redemption_date);

CREATE TABLE bond_period_rates (
    lot_id INTEGER NOT NULL REFERENCES bond_purchases(id) ON DELETE CASCADE,
    period_no INTEGER NOT NULL CHECK (period_no >= 1 AND period_no <= 10),
    rate_bps INTEGER NOT NULL CHECK (rate_bps >= 0),
    notes TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    PRIMARY KEY (lot_id, period_no)
) STRICT;

CREATE TABLE cpi_monthly (
    "year_month" TEXT PRIMARY KEY CHECK (length("year_month") = 7),
    yoy_bps INTEGER NOT NULL,
    notes TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
) STRICT;

CREATE TABLE app_settings (
    "key" TEXT PRIMARY KEY CHECK (length(trim("key")) > 0),
    "value" TEXT NOT NULL,
    is_secret INTEGER NOT NULL DEFAULT 0 CHECK (is_secret IN (0, 1)),
    updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
) STRICT;

-- ============================================================================
-- SECTION 2: ETL-OWNED TABLES (written exclusively by pingfin.etl)
-- ============================================================================

CREATE TABLE fx_rates (
    rate_date TEXT NOT NULL CHECK (length(rate_date) = 10),
    currency TEXT NOT NULL CHECK (length(currency) = 3 AND currency = upper(currency)),
    rate_e6 INTEGER NOT NULL CHECK (rate_e6 > 0),
    table_no TEXT NOT NULL DEFAULT '',
    source TEXT NOT NULL DEFAULT 'NBP' CHECK (source IN ('NBP')),
    fetched_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    PRIMARY KEY (rate_date, currency)
) STRICT;

CREATE INDEX idx_fx_rates_currency_date_rate ON fx_rates (currency, rate_date, rate_e6);

CREATE TABLE market_prices (
    instrument_id INTEGER NOT NULL REFERENCES instruments(id) ON DELETE CASCADE,
    price_date TEXT NOT NULL CHECK (length(price_date) = 10),
    open_micros INTEGER CHECK (open_micros IS NULL OR open_micros >= 0),
    high_micros INTEGER CHECK (high_micros IS NULL OR high_micros >= 0),
    low_micros INTEGER CHECK (low_micros IS NULL OR low_micros >= 0),
    close_micros INTEGER NOT NULL CHECK (close_micros > 0),
    volume INTEGER CHECK (volume IS NULL OR volume >= 0),
    currency TEXT NOT NULL CHECK (length(currency) = 3 AND currency = upper(currency)),
    source TEXT NOT NULL CHECK (source IN ('YFINANCE', 'STOOQ')),
    fetched_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    PRIMARY KEY (instrument_id, price_date)
) STRICT;

CREATE INDEX idx_market_prices_date ON market_prices (price_date);

-- Covering index for the per-instrument price-history range scans
-- (pin-k6cz): (instrument_id, price_date) range + close/currency
-- payload served index-only, avoiding a table lookup per row.
CREATE INDEX idx_market_prices_inst_date_close ON market_prices (instrument_id, price_date, close_micros, currency);

CREATE TABLE market_dividends (
    instrument_id INTEGER NOT NULL REFERENCES instruments(id) ON DELETE CASCADE,
    ex_date TEXT NOT NULL CHECK (length(ex_date) = 10),
    amount_micros INTEGER NOT NULL CHECK (amount_micros > 0),
    currency TEXT NOT NULL CHECK (length(currency) = 3 AND currency = upper(currency)),
    source TEXT NOT NULL CHECK (source IN ('YFINANCE', 'STOOQ')),
    fetched_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    PRIMARY KEY (instrument_id, ex_date)
) STRICT;

CREATE TABLE market_splits (
    instrument_id INTEGER NOT NULL REFERENCES instruments(id) ON DELETE CASCADE,
    split_date TEXT NOT NULL CHECK (length(split_date) = 10),
    ratio_e6 INTEGER NOT NULL CHECK (ratio_e6 > 0),
    source TEXT NOT NULL CHECK (source IN ('YFINANCE', 'STOOQ')),
    fetched_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    PRIMARY KEY (instrument_id, split_date)
) STRICT;

CREATE TABLE live_quotes (
    instrument_id INTEGER PRIMARY KEY REFERENCES instruments(id) ON DELETE CASCADE,
    price_micros INTEGER NOT NULL CHECK (price_micros > 0),
    prev_close_micros INTEGER CHECK (prev_close_micros IS NULL OR prev_close_micros > 0),
    currency TEXT NOT NULL CHECK (length(currency) = 3 AND currency = upper(currency)),
    source TEXT NOT NULL CHECK (source IN ('YFINANCE', 'STOOQ')),
    quoted_at TEXT NOT NULL,
    fetched_at TEXT NOT NULL
) STRICT;

CREATE TABLE instrument_fundamentals (
    instrument_id INTEGER PRIMARY KEY REFERENCES instruments(id) ON DELETE CASCADE,
    pe_trailing_e4 INTEGER,
    pe_forward_e4 INTEGER,
    pb_ratio_e4 INTEGER,
    dividend_yield_bps INTEGER,
    market_cap_minor INTEGER,
    market_cap_currency TEXT,
    week52_low_micros INTEGER,
    week52_high_micros INTEGER,
    beta_e4 INTEGER,
    expense_ratio_bps INTEGER,
    sector TEXT,
    industry TEXT,
    category TEXT,
    next_earnings_date TEXT,
    source TEXT NOT NULL,
    fetched_at TEXT NOT NULL
) STRICT;

-- ============================================================================
-- SECTION 3: COORDINATION TABLE (shared between pingfin.web and pingfin.etl)
-- ============================================================================

CREATE TABLE etl_runs (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    job_type TEXT NOT NULL CHECK (job_type IN ('ALL', 'NBP', 'CPI', 'PRICES', 'YFINANCE', 'STOOQ')),
    status TEXT NOT NULL CHECK (status IN ('running', 'succeeded', 'failed')),
    trigger_source TEXT NOT NULL CHECK (trigger_source IN ('SCHEDULED', 'UI', 'CLI')),
    current_source TEXT,
    started_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    finished_at TEXT,
    pid INTEGER CHECK (pid IS NULL OR pid > 0),
    rows_written INTEGER NOT NULL DEFAULT 0 CHECK (rows_written >= 0),
    summary_json TEXT NOT NULL DEFAULT '{}',
    error_message TEXT
) STRICT;

CREATE INDEX idx_etl_runs_status_started ON etl_runs (status, started_at);
