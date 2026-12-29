# /// script
# requires-python = ">=3.11"
# dependencies = ["yfinance>=0.2.50"]
# ///
"""Standalone PEP 723 yfinance fetch helper invoked by the Go binary.

History mode (default): <cmd> <symbol> [--start YYYY-MM-DD] [--end YYYY-MM-DD]
(e.g. ``uv run scripts/yfinance_fetch.py AAPL --start 2026-01-01``).

Fundamentals mode: <cmd> --mode fundamentals [--force] SYMBOL [SYMBOL...]
Symbols may also be comma-separated.

Stdout is a single clean JSON value: the Go RawYFinanceHistory object for
history mode, or an array of normalized fundamentals objects for
fundamentals mode. Failed symbols are omitted from the fundamentals array,
with diagnostics written to stderr. In fundamentals mode dividend_yield and
expense_ratio are normalized fractions (0.0055 means 0.55%); the Go caller
scales those fraction fields to basis points by multiplying by 10000.
Staleness gating (24h) is performed by the Go caller, which passes --force
to bypass it.
"""

from __future__ import annotations

import argparse
import json
import sys
from datetime import date, datetime, timedelta, timezone
from typing import Any


def _jsonable(value: object) -> int | float | str | None:
    """Return a JSON-safe scalar, or None for missing/non-finite values."""
    if value is None:
        return None
    if isinstance(value, bool):
        return None
    if isinstance(value, int):
        return value
    if isinstance(value, float):
        if value != value or value in (float("inf"), float("-inf")):
            return None
        return value
    if isinstance(value, str):
        return value
    item_fn = getattr(value, "item", None)
    if callable(item_fn):
        try:
            return _jsonable(item_fn())
        except (ValueError, TypeError):
            return None
    return None


def _iso_date(raw: object) -> str | None:
    if isinstance(raw, str):
        cleaned = raw.strip()[:10]
        try:
            date.fromisoformat(cleaned)
        except ValueError:
            return None
        return cleaned
    if isinstance(raw, date):
        return raw.isoformat()
    date_fn = getattr(raw, "date", None)
    if callable(date_fn):
        candidate = date_fn()
        if isinstance(candidate, date):
            return candidate.isoformat()
    return None


def fetch_history(symbol: str, start: str | None, end: str | None) -> dict[str, Any]:
    """Fetch raw OHLCV/dividends/splits for *symbol* via yfinance."""
    import yfinance as yf

    ticker = yf.Ticker(symbol)
    history_kwargs: dict[str, Any] = {
        "interval": "1d",
        "auto_adjust": False,
        "actions": True,
    }
    if start is None:
        history_kwargs["period"] = "max"
    else:
        history_kwargs["start"] = start
    if end is not None:
        end_date = date.fromisoformat(end)
        history_kwargs["end"] = (end_date + timedelta(days=1)).isoformat()

    df = ticker.history(**history_kwargs)

    raw_currency: str | None = None
    try:
        fast_info = ticker.fast_info
        candidate = fast_info.get("currency") if hasattr(fast_info, "get") else None
        if isinstance(candidate, str) and candidate.strip():
            raw_currency = candidate.strip()
    except Exception:
        raw_currency = None
    if not raw_currency:
        try:
            info = getattr(ticker, "info", None)
            if isinstance(info, dict):
                for key in ("currency", "financialCurrency"):
                    value = info.get(key)
                    if isinstance(value, str) and value.strip():
                        raw_currency = value.strip()
                        break
        except Exception:
            pass
    if not raw_currency:
        try:
            history_metadata = getattr(ticker, "history_metadata", None)
            if isinstance(history_metadata, dict):
                for key in ("currency",):
                    value = history_metadata.get(key)
                    if isinstance(value, str) and value.strip():
                        raw_currency = value.strip()
                        break
        except Exception:
            pass

    prices: list[dict[str, Any]] = []
    dividends: list[dict[str, Any]] = []
    splits: list[dict[str, Any]] = []
    if df is not None and not getattr(df, "empty", True):
        for idx, row in df.iterrows():
            iso_date = _iso_date(idx)
            if iso_date is None:
                continue
            prices.append(
                {
                    "date": iso_date,
                    "open": _jsonable(row.get("Open")),
                    "high": _jsonable(row.get("High")),
                    "low": _jsonable(row.get("Low")),
                    "close": _jsonable(row.get("Close")),
                    "volume": _jsonable(row.get("Volume")),
                }
            )
            div_val = _jsonable(row.get("Dividends"))
            if div_val is not None:
                dividends.append({"date": iso_date, "amount": div_val})
            split_val = _jsonable(row.get("Stock Splits"))
            if split_val is not None:
                splits.append({"date": iso_date, "ratio": split_val})

    if not prices and start is None:
        raise ValueError(f"No price history returned for symbol {symbol!r}")

    return {
        "prices": prices,
        "dividends": dividends,
        "splits": splits,
        "currency": raw_currency,
    }


def _fast_number(fast_info: Any, keys: tuple[str, ...]) -> int | float | None:
    for key in keys:
        value: Any = None
        try:
            if hasattr(fast_info, "get"):
                value = fast_info.get(key)
        except Exception:
            value = None
        if value is None:
            try:
                value = getattr(fast_info, key, None)
            except Exception:
                value = None
        converted = _jsonable(value)
        if isinstance(converted, bool) or not isinstance(converted, (int, float)):
            continue
        return converted
    return None


def _fast_text(fast_info: Any, keys: tuple[str, ...]) -> str | None:
    for key in keys:
        value: Any = None
        try:
            if hasattr(fast_info, "get"):
                value = fast_info.get(key)
        except Exception:
            value = None
        if value is None:
            try:
                value = getattr(fast_info, key, None)
            except Exception:
                value = None
        converted = _jsonable(value)
        if isinstance(converted, str):
            cleaned = converted.strip()
            if cleaned:
                return cleaned
    return None


def _timestamp_from_epoch(raw: Any) -> str | None:
    value = _jsonable(raw)
    if isinstance(value, bool) or not isinstance(value, (int, float)):
        return None
    stamp = float(value)
    if stamp <= 0:
        return None
    if stamp > 1e12:
        stamp /= 1000
    try:
        return datetime.fromtimestamp(stamp, tz=timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")
    except (ValueError, OSError, OverflowError):
        return None


def _timestamp_from_index(raw: Any) -> str | None:
    if hasattr(raw, "astimezone") and hasattr(raw, "tzinfo") and hasattr(raw, "replace"):
        value = raw if raw.tzinfo is not None else raw.replace(tzinfo=timezone.utc)
        try:
            return value.astimezone(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")
        except Exception:
            return None
    if isinstance(raw, date):
        return raw.isoformat()[:10] + "T00:00:00Z"
    return None


def _quote_timestamp(fast_info: Any) -> str | None:
    raw = _fast_number(fast_info, ("last_update", "lastUpdate", "quoteTime", "regularMarketTime"))
    return _timestamp_from_epoch(raw)


def _history_quote_data(ticker: Any) -> tuple[list[tuple[Any, str, int | float]], dict[str, Any]]:
    try:
        history = ticker.history(period="5d", interval="1d", auto_adjust=False, actions=False)
    except Exception:
        return [], {}
    metadata: dict[str, Any] = {}
    attrs = getattr(history, "attrs", None)
    if isinstance(attrs, dict):
        metadata.update(attrs)
    history_metadata = getattr(ticker, "history_metadata", None)
    if isinstance(history_metadata, dict):
        metadata.update(history_metadata)
    rows: list[tuple[Any, str, int | float]] = []
    if history is not None and not getattr(history, "empty", True):
        try:
            iterrows = history.iterrows()
        except Exception:
            iterrows = []
        for idx, row in iterrows:
            try:
                close = _jsonable(row.get("Close"))
            except Exception:
                continue
            iso_date = _iso_date(idx)
            if (
                iso_date is not None
                and isinstance(close, (int, float))
                and not isinstance(close, bool)
                and close > 0
            ):
                rows.append((idx, iso_date, close))
    return rows, metadata


def fetch_quote(symbol: str) -> dict[str, Any]:
    import yfinance as yf

    ticker = yf.Ticker(symbol)
    price: int | float | None = None
    previous_close: int | float | None = None
    currency: str | None = None
    quoted_at: str | None = None
    try:
        fast_info = ticker.fast_info
        price = _fast_number(fast_info, ("last_price", "lastPrice"))
        previous_close = _fast_number(fast_info, ("previous_close", "previousClose"))
        currency = _fast_text(fast_info, ("currency",))
        quoted_at = _quote_timestamp(fast_info)
    except Exception:
        price = None
    info_loaded = False
    info: dict[str, Any] = {}

    def load_info() -> dict[str, Any]:
        nonlocal info_loaded, info
        if info_loaded:
            return info
        info_loaded = True
        try:
            raw_info = ticker.info
        except Exception:
            raw_info = None
        if isinstance(raw_info, dict):
            info = raw_info
        return info

    if currency is None or quoted_at is None:
        data = load_info()
        if currency is None:
            currency = _text_value(data, ("currency", "financialCurrency"))
        if quoted_at is None:
            quoted_at = _timestamp_from_epoch(data.get("regularMarketTime"))
    rows: list[tuple[Any, str, int | float]] = []
    metadata: dict[str, Any] = {}
    if price is None or price <= 0 or quoted_at is None:
        rows, metadata = _history_quote_data(ticker)
    if (price is None or price <= 0) and rows:
        price = rows[-1][2]
        if previous_close is None and len(rows) >= 2:
            previous_close = rows[-2][2]
    if quoted_at is None:
        quoted_at = _timestamp_from_epoch(metadata.get("regularMarketTime"))
    if quoted_at is None and rows:
        quoted_at = _timestamp_from_index(rows[-1][0])
        if quoted_at is None:
            quoted_at = rows[-1][1] + "T00:00:00Z"
    if currency is None:
        data = load_info()
        currency = _text_value(data, ("currency", "financialCurrency"))
    if quoted_at is None:
        quoted_at = datetime.now(tz=timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")
    return {
        "symbol": symbol,
        "price": _jsonable(price),
        "previous_close": _jsonable(previous_close),
        "currency": currency,
        "quoted_at": quoted_at,
    }


def _first_value(info: dict[str, Any], keys: tuple[str, ...]) -> Any:
    for key in keys:
        if key in info:
            value = _jsonable(info[key])
            if value is not None:
                return value
    return None


def _text_value(info: dict[str, Any], keys: tuple[str, ...]) -> str | None:
    value = _first_value(info, keys)
    if isinstance(value, str):
        cleaned = value.strip()
        return cleaned or None
    return None


def _first_number(info: dict[str, Any], keys: tuple[str, ...]) -> int | float | None:
    for key in keys:
        value = _jsonable(info.get(key))
        if isinstance(value, bool) or not isinstance(value, (int, float)):
            continue
        return value
    return None


def _dividend_yield(info: dict[str, Any]) -> float | None:
    direct = _first_number(info, ("dividendYield",))
    if direct is not None:
        return direct / 100
    trailing = _first_number(info, ("trailingAnnualDividendYield",))
    if trailing is not None:
        return trailing
    return None


def _expense_ratio(info: dict[str, Any]) -> float | None:
    fraction = _first_number(
        info,
        ("annualReportExpenseRatio", "totalExpenseRatio", "expenseRatio"),
    )
    if fraction is not None:
        return abs(fraction)
    net = _first_number(info, ("netExpenseRatio",))
    if net is not None:
        return abs(net) / 100
    return None


def _earnings_date(info: dict[str, Any]) -> str | None:
    today = datetime.now(tz=timezone.utc).date()
    candidates: list[date] = []
    for key in ("earningsTimestampStart", "earningsTimestamp", "earningsTimestampEnd"):
        raw = info.get(key)
        if isinstance(raw, (list, tuple)) and raw:
            raw = raw[0]
        try:
            stamp = int(float(raw))
        except (TypeError, ValueError):
            continue
        if stamp <= 0:
            continue
        candidates.append(datetime.fromtimestamp(stamp, tz=timezone.utc).date())
    upcoming = sorted(day for day in candidates if day >= today)
    if upcoming:
        return upcoming[0].isoformat()
    return None


def empty_fundamentals(symbol: str) -> dict[str, Any]:
    """Return a fundamentals object with every metric field null."""
    return {
        "symbol": symbol,
        "pe_trailing": None,
        "pe_forward": None,
        "pb_ratio": None,
        "dividend_yield": None,
        "market_cap": None,
        "market_cap_currency": None,
        "week52_low": None,
        "week52_high": None,
        "beta": None,
        "expense_ratio": None,
        "sector": None,
        "industry": None,
        "category": None,
        "next_earnings_date": None,
    }


def fetch_fundamentals(symbol: str) -> dict[str, Any]:
    """Fetch and normalize yfinance ``Ticker.info`` fundamentals."""
    import yfinance as yf

    ticker = yf.Ticker(symbol)
    info = ticker.info
    if not isinstance(info, dict):
        info = {}

    payload = empty_fundamentals(symbol)
    payload.update(
        {
            "pe_trailing": _first_value(info, ("trailingPE",)),
            "pe_forward": _first_value(info, ("forwardPE",)),
            "pb_ratio": _first_value(info, ("priceToBook",)),
            "dividend_yield": _dividend_yield(info),
            "market_cap": _first_value(info, ("marketCap",)),
            "market_cap_currency": _text_value(
                info, ("currency", "financialCurrency")
            ),
            "week52_low": _first_value(info, ("fiftyTwoWeekLow",)),
            "week52_high": _first_value(info, ("fiftyTwoWeekHigh",)),
            "beta": _first_value(info, ("beta",)),
            "expense_ratio": _expense_ratio(info),
            "sector": _text_value(info, ("sector",)),
            "industry": _text_value(info, ("industry",)),
            "category": _text_value(info, ("category",)),
            "next_earnings_date": _earnings_date(info),
        }
    )
    return payload


def _split_symbols(args: list[str]) -> list[str]:
    symbols: list[str] = []
    seen: set[str] = set()
    for arg in args:
        for part in arg.split(","):
            symbol = part.strip()
            if symbol and symbol not in seen:
                seen.add(symbol)
                symbols.append(symbol)
    return symbols


def main(argv: list[str] | None = None) -> int:
    """CLI entry point: print one JSON value to stdout."""
    parser = argparse.ArgumentParser(prog="yfinance_fetch.py")
    parser.add_argument(
        "symbols",
        nargs="*",
        metavar="symbol",
        help="Yahoo Finance symbol(s) (resolved by Go)",
    )
    parser.add_argument(
        "--mode",
        choices=("history", "quote", "fundamentals"),
        default="history",
        help="history (default), quote, or fundamentals",
    )
    parser.add_argument("--start", default=None, help="Start date YYYY-MM-DD")
    parser.add_argument("--end", default=None, help="End date YYYY-MM-DD (inclusive)")
    parser.add_argument(
        "--force",
        action="store_true",
        help="Bypass the Go caller's 24h staleness gate",
    )
    args = parser.parse_args(argv)

    symbols = _split_symbols(args.symbols)
    if not symbols:
        parser.error("at least one symbol is required")

    if args.mode == "history":
        if len(symbols) != 1:
            parser.error("history mode accepts exactly one symbol")
        try:
            payload = fetch_history(symbols[0], args.start, args.end)
        except Exception as exc:
            print(f"yfinance_fetch: {exc}", file=sys.stderr)
            return 1
        json.dump(payload, sys.stdout, separators=(",", ":"))
        sys.stdout.write("\n")
        return 0

    if args.mode == "quote":
        if len(symbols) != 1:
            parser.error("quote mode accepts exactly one symbol")
        try:
            payload = fetch_quote(symbols[0])
        except Exception as exc:
            print(f"yfinance_fetch: {exc}", file=sys.stderr)
            return 1
        json.dump(payload, sys.stdout, separators=(",", ":"))
        sys.stdout.write("\n")
        return 0

    payloads: list[dict[str, Any]] = []
    for symbol in symbols:
        try:
            payloads.append(fetch_fundamentals(symbol))
        except Exception as exc:
            print(f"yfinance_fetch: fundamentals {symbol}: {exc}", file=sys.stderr)
    json.dump(payloads, sys.stdout, separators=(",", ":"))
    sys.stdout.write("\n")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
