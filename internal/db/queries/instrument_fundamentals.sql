-- name: UpsertInstrumentFundamentals :execresult
INSERT INTO instrument_fundamentals (
    instrument_id, pe_trailing_e4, pe_forward_e4, pb_ratio_e4,
    dividend_yield_bps, market_cap_minor, market_cap_currency,
    week52_low_micros, week52_high_micros, beta_e4, expense_ratio_bps,
    sector, industry, category, next_earnings_date, source, fetched_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (instrument_id) DO UPDATE SET
    pe_trailing_e4 = excluded.pe_trailing_e4,
    pe_forward_e4 = excluded.pe_forward_e4,
    pb_ratio_e4 = excluded.pb_ratio_e4,
    dividend_yield_bps = excluded.dividend_yield_bps,
    market_cap_minor = excluded.market_cap_minor,
    market_cap_currency = excluded.market_cap_currency,
    week52_low_micros = excluded.week52_low_micros,
    week52_high_micros = excluded.week52_high_micros,
    beta_e4 = excluded.beta_e4,
    expense_ratio_bps = excluded.expense_ratio_bps,
    sector = excluded.sector,
    industry = excluded.industry,
    category = excluded.category,
    next_earnings_date = excluded.next_earnings_date,
    source = excluded.source,
    fetched_at = excluded.fetched_at;

-- name: GetInstrumentFundamentals :one
SELECT instrument_id, pe_trailing_e4, pe_forward_e4, pb_ratio_e4,
       dividend_yield_bps, market_cap_minor, market_cap_currency,
       week52_low_micros, week52_high_micros, beta_e4, expense_ratio_bps,
       sector, industry, category, next_earnings_date, source, fetched_at
FROM instrument_fundamentals
WHERE instrument_id = ?;

-- name: ListInstrumentFundamentals :many
SELECT instrument_id, pe_trailing_e4, pe_forward_e4, pb_ratio_e4,
       dividend_yield_bps, market_cap_minor, market_cap_currency,
       week52_low_micros, week52_high_micros, beta_e4, expense_ratio_bps,
       sector, industry, category, next_earnings_date, source, fetched_at
FROM instrument_fundamentals
ORDER BY instrument_id ASC;
