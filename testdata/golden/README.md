# Golden-master oracles (pin-dsa4)

Deterministic parity oracles exported from the frozen Python prototype
(tag `v0.1.6-python-prototype`) by its (now retired) golden exporter.

These files are frozen oracles for the Go tests; they are no longer
regenerated in this repo. To regenerate, check out the prototype tag in a
scratch clone and run its exporter there (synthetic data only — never commit
real broker exports here); the JSON files above plus
`internal/web/locales/{en,pl}.json` are its outputs.

Notes for downstream Go tickets:

- Money/decimals are JSON strings (exact), dates are ISO strings.
- `bonds.json`: `cpi_map_effective` applies MF preliminary-January
  substitution for GUS-sourced January rows (2025-01: 490→530, 2026-01:
  340→220) while the manual 2027-01 row is preserved; EDO0625 exercises the
  missing-CPI freeze; EDO1034 exercises a per-lot period-rate override with
  rollover pricing; TOS1027 has a partial early redemption; OTS0725 a
  maturity redemption.
- `portfolio.json`: Python's engine does not consume `market_splits`
  (reference data, ADR 4) — splits are exported raw under `market_splits`;
  see ADR 8. AAPL is bought after its split; MSFT is fully sold before its.
- `net_worth.json`: `history[].cost_basis` is nominal cost basis;
  inflation adjustment is derived frontend-side from `cpi_monthly`
  (derived frontend-side in the prototype's dashboard routes), exported per reporting currency.
- `bossa.json`: trades carry `external_id` with null `import_hash`;
  non-trade rows carry SHA-256 `import_hash` values.
- `xtb.json`: includes case-insensitive (`stock purchase`, `CASHBACK`) and
  extended types (`Transfer`, `Close trade`).
