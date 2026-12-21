import io
import json
import os
import sys
import types
import unittest
from datetime import datetime, timezone
from unittest import mock

sys.path.insert(0, os.path.dirname(__file__))
import yfinance_fetch


class FixedDateTime(datetime):
    fixed = datetime(2026, 12, 19, 12, 0, tzinfo=timezone.utc)

    @classmethod
    def now(cls, tz=None):
        if tz is None:
            return cls.fixed.replace(tzinfo=None)
        return cls.fixed.astimezone(tz)


def fake_yfinance(infos):
    module = types.ModuleType("yfinance")

    class Ticker:
        def __init__(self, symbol):
            self.symbol = symbol

        @property
        def info(self):
            value = infos[self.symbol]
            if isinstance(value, Exception):
                raise value
            return value

    module.Ticker = Ticker
    return module


class YfinanceFundamentalsTests(unittest.TestCase):
    def fetch_with_info(self, info, symbol="TEST"):
        with mock.patch.dict(sys.modules, {"yfinance": fake_yfinance({symbol: info})}):
            with mock.patch.object(yfinance_fetch, "datetime", FixedDateTime):
                return yfinance_fetch.fetch_fundamentals(symbol)

    def test_dividend_yield_normalizes_percentage_and_fraction_fields(self):
        future = datetime(2027, 1, 28, tzinfo=timezone.utc)
        payload = self.fetch_with_info(
            {
                "dividendYield": 0.55,
                "trailingAnnualDividendYield": 0.005,
                "earningsTimestampStart": int(future.timestamp()),
            },
            "AAPL",
        )
        self.assertAlmostEqual(payload["dividend_yield"], 0.0055)
        self.assertEqual(payload["next_earnings_date"], "2027-01-28")

        trailing = self.fetch_with_info({"trailingAnnualDividendYield": 0.025})
        self.assertAlmostEqual(trailing["dividend_yield"], 0.025)

        percent = self.fetch_with_info({"dividendYield": 3.54})
        self.assertAlmostEqual(percent["dividend_yield"], 0.0354)

    def test_expense_ratio_normalizes_fraction_and_percentage_fields(self):
        cases = [
            ({"annualReportExpenseRatio": 0.0012, "netExpenseRatio": 0.12}, 0.0012),
            ({"totalExpenseRatio": 0.0009, "netExpenseRatio": 0.12}, 0.0009),
            ({"expenseRatio": 0.0004}, 0.0004),
            ({"netExpenseRatio": 0.12}, 0.0012),
            ({"netExpenseRatio": 0.75}, 0.0075),
            ({"netExpenseRatio": 0.03}, 0.0003),
        ]
        for info, expected in cases:
            with self.subTest(info=info):
                payload = self.fetch_with_info(info)
                self.assertAlmostEqual(payload["expense_ratio"], expected)

    def test_next_earnings_date_is_null_when_all_candidates_are_past(self):
        info = {
            "earningsTimestampStart": int(datetime(2025, 1, 1, tzinfo=timezone.utc).timestamp()),
            "earningsTimestamp": int(datetime(2025, 1, 2, tzinfo=timezone.utc).timestamp()),
            "earningsTimestampEnd": int(datetime(2025, 1, 3, tzinfo=timezone.utc).timestamp()),
        }
        payload = self.fetch_with_info(info)
        self.assertIsNone(payload["next_earnings_date"])

    def test_main_omits_failed_symbols_and_preserves_stderr(self):
        infos = {
            "GOOD": {"dividendYield": 1.5, "sector": "Technology"},
            "BAD": RuntimeError("transient timeout"),
        }
        stdout = io.StringIO()
        stderr = io.StringIO()
        with mock.patch.dict(sys.modules, {"yfinance": fake_yfinance(infos)}):
            with mock.patch.object(yfinance_fetch, "datetime", FixedDateTime):
                with mock.patch.object(sys, "stdout", stdout):
                    with mock.patch.object(sys, "stderr", stderr):
                        code = yfinance_fetch.main(
                            ["--mode", "fundamentals", "GOOD,BAD"]
                        )
        self.assertEqual(code, 0)
        payloads = json.loads(stdout.getvalue())
        self.assertEqual([item["symbol"] for item in payloads], ["GOOD"])
        self.assertAlmostEqual(payloads[0]["dividend_yield"], 0.015)
        self.assertIn("fundamentals BAD: transient timeout", stderr.getvalue())

        all_failed_stdout = io.StringIO()
        all_failed_stderr = io.StringIO()
        with mock.patch.dict(
            sys.modules, {"yfinance": fake_yfinance({"BAD": RuntimeError("boom")})}
        ):
            with mock.patch.object(yfinance_fetch, "datetime", FixedDateTime):
                with mock.patch.object(sys, "stdout", all_failed_stdout):
                    with mock.patch.object(sys, "stderr", all_failed_stderr):
                        code = yfinance_fetch.main(["--mode", "fundamentals", "BAD"])
        self.assertEqual(code, 0)
        self.assertEqual(json.loads(all_failed_stdout.getvalue()), [])
        self.assertIn("fundamentals BAD: boom", all_failed_stderr.getvalue())


class FakeHistory:
    def __init__(self, rows=None, empty=False, attrs=None):
        self.rows = rows or []
        self.empty = empty
        self.attrs = attrs or {}

    def iterrows(self):
        return iter(self.rows)


def fake_quote_yfinance(cfg):
    module = types.ModuleType("yfinance")

    class Ticker:
        def __init__(self, symbol):
            self.symbol = symbol

        @property
        def fast_info(self):
            value = cfg.get("fast_info", {})
            if isinstance(value, Exception):
                raise value
            return value

        @property
        def info(self):
            value = cfg.get("info", {})
            if isinstance(value, Exception):
                raise value
            return value

        @property
        def history_metadata(self):
            value = cfg.get("history_metadata", {})
            if isinstance(value, Exception):
                raise value
            return value

        def history(self, **kwargs):
            value = cfg.get("history", FakeHistory(empty=True))
            if isinstance(value, Exception):
                raise value
            if callable(value):
                return value(**kwargs)
            return value

    module.Ticker = Ticker
    return module


class YfinanceQuoteTests(unittest.TestCase):
    def fetch_quote_with(self, cfg, symbol="TEST"):
        module = fake_quote_yfinance(cfg)
        with mock.patch.dict(sys.modules, {"yfinance": module}):
            with mock.patch.object(yfinance_fetch, "datetime", FixedDateTime):
                return yfinance_fetch.fetch_quote(symbol)

    def test_normal_quote_uses_info_regular_market_time(self):
        stamp = datetime(2026, 1, 15, 15, 30, tzinfo=timezone.utc)
        payload = self.fetch_quote_with(
            {
                "fast_info": {
                    "last_price": 231.5,
                    "previous_close": 230.0,
                    "currency": "USD",
                },
                "info": {"regularMarketTime": int(stamp.timestamp())},
                "history": RuntimeError("history should not be needed"),
            }
        )
        self.assertEqual(payload["symbol"], "TEST")
        self.assertEqual(payload["price"], 231.5)
        self.assertEqual(payload["previous_close"], 230.0)
        self.assertEqual(payload["currency"], "USD")
        self.assertEqual(payload["quoted_at"], "2026-01-15T15:30:00Z")
        self.assertNotIn("NaN", json.dumps(payload, allow_nan=False))

    def test_nan_fast_info_values_are_dropped(self):
        stamp = datetime(2026, 1, 15, 15, 30, tzinfo=timezone.utc)
        payload = self.fetch_quote_with(
            {
                "fast_info": {
                    "last_price": float("nan"),
                    "previous_close": float("nan"),
                    "currency": "USD",
                },
                "info": {"regularMarketTime": int(stamp.timestamp())},
                "history": FakeHistory(empty=True),
            }
        )
        self.assertIsNone(payload["price"])
        self.assertIsNone(payload["previous_close"])
        self.assertEqual(payload["quoted_at"], "2026-01-15T15:30:00Z")
        json.dumps(payload, allow_nan=False)

    def test_gbp_currency_is_preserved(self):
        stamp = datetime(2026, 1, 15, 15, 30, tzinfo=timezone.utc)
        payload = self.fetch_quote_with(
            {
                "fast_info": {
                    "last_price": 1234.5,
                    "previous_close": 1200.0,
                    "currency": "GBp",
                },
                "info": {"regularMarketTime": int(stamp.timestamp())},
                "history": FakeHistory(empty=True),
            }
        )
        self.assertEqual(payload["currency"], "GBp")
        self.assertEqual(payload["price"], 1234.5)
        self.assertEqual(payload["quoted_at"], "2026-01-15T15:30:00Z")

    def test_fallback_to_history_and_metadata_timestamp(self):
        stamp = datetime(2026, 1, 15, 16, 45, tzinfo=timezone.utc)
        rows = [
            (datetime(2026, 1, 14, 20, 0, tzinfo=timezone.utc), {"Close": 100.5}),
            (datetime(2026, 1, 15, 20, 0, tzinfo=timezone.utc), {"Close": 102.5}),
        ]
        payload = self.fetch_quote_with(
            {
                "fast_info": RuntimeError("fast_info unavailable"),
                "info": RuntimeError("info unavailable"),
                "history": FakeHistory(rows=rows),
                "history_metadata": {"regularMarketTime": int(stamp.timestamp())},
            }
        )
        self.assertEqual(payload["price"], 102.5)
        self.assertEqual(payload["previous_close"], 100.5)
        self.assertEqual(payload["quoted_at"], "2026-01-15T16:45:00Z")

    def test_fallback_to_history_index_timestamp(self):
        rows = [
            (datetime(2026, 1, 14, 20, 0, tzinfo=timezone.utc), {"Close": 100.5}),
            (datetime(2026, 1, 15, 20, 0, tzinfo=timezone.utc), {"Close": 102.5}),
        ]
        payload = self.fetch_quote_with(
            {
                "fast_info": RuntimeError("fast_info unavailable"),
                "info": {},
                "history": FakeHistory(rows=rows),
            }
        )
        self.assertEqual(payload["price"], 102.5)
        self.assertEqual(payload["previous_close"], 100.5)
        self.assertEqual(payload["quoted_at"], "2026-01-15T20:00:00Z")

    def test_missing_timestamp_falls_back_to_now(self):
        payload = self.fetch_quote_with(
            {
                "fast_info": {"last_price": 200.0, "previous_close": 199.0, "currency": "USD"},
                "info": {},
                "history": RuntimeError("history unavailable"),
            }
        )
        self.assertEqual(payload["quoted_at"], "2026-12-19T12:00:00Z")

    def test_malformed_payload_returns_safe_json(self):
        payload = self.fetch_quote_with(
            {
                "fast_info": "broken",
                "info": ["not", "a", "dict"],
                "history": FakeHistory(
                    rows=[
                        (None, {"Close": float("nan")}),
                        (datetime(2026, 1, 15, 12, 0, tzinfo=timezone.utc), object()),
                    ]
                ),
            }
        )
        self.assertIsNone(payload["price"])
        self.assertIsNone(payload["previous_close"])
        self.assertIsNone(payload["currency"])
        self.assertEqual(payload["quoted_at"], "2026-12-19T12:00:00Z")
        json.dumps(payload, allow_nan=False)

    def test_main_quote_mode_outputs_single_json_object(self):
        stamp = datetime(2026, 1, 15, 15, 30, tzinfo=timezone.utc)
        module = fake_quote_yfinance(
            {
                "fast_info": {"last_price": 231.5, "previous_close": 230.0, "currency": "USD"},
                "info": {"regularMarketTime": int(stamp.timestamp())},
                "history": FakeHistory(empty=True),
            }
        )
        stdout = io.StringIO()
        with mock.patch.dict(sys.modules, {"yfinance": module}):
            with mock.patch.object(yfinance_fetch, "datetime", FixedDateTime):
                with mock.patch.object(sys, "stdout", stdout):
                    code = yfinance_fetch.main(["--mode", "quote", "TEST"])
        self.assertEqual(code, 0)
        payload = json.loads(stdout.getvalue())
        self.assertEqual(payload["price"], 231.5)
        self.assertEqual(payload["quoted_at"], "2026-01-15T15:30:00Z")


if __name__ == "__main__":
    unittest.main()
