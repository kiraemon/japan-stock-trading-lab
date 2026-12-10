from dataclasses import replace
from datetime import date
from decimal import Decimal as D
import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

from .engine import compare
from .inputs import Candidate, Minute, load_inputs


FIXTURES = Path(__file__).with_name("synthetic")
NAMES = ("calendar", "candidates", "daily", "minutes")
PATHS = tuple(FIXTURES / f"{name}.json" for name in NAMES)
ENTRY = date(2030, 1, 7)
PRIOR = date(2030, 1, 4)
EXIT = date(2030, 1, 11)
LATER = date(2030, 1, 14)
SYMBOL = "ZZ01"


def first_orders(inputs):
    replay = compare(inputs, D(5000000), ENTRY, ENTRY)["variants"]
    return tuple(account["orders"][0] for account in replay.values())


class ReplayTests(unittest.TestCase):
    def setUp(self):
        self.inputs = load_inputs(*PATHS)

    def test_cli_deterministic_and_matches_independent_cash_and_nav(self):
        root = FIXTURES.parents[3]
        command = [sys.executable, "-B", "research/python/run_s1_backtest.py",
                   "--start", ENTRY.isoformat(), "--end", ENTRY.isoformat()]
        for name, path in zip(NAMES, PATHS):
            command.extend((f"--{name}", str(path)))
        with tempfile.TemporaryDirectory() as directory:
            first, second = (Path(directory) / name for name in ("first.json", "second.json"))
            for path in (first, second):
                subprocess.run([*command, "--out", str(path)], cwd=root, check=True, capture_output=True)
            self.assertEqual(first.read_bytes(), second.read_bytes())
            redo = subprocess.run([*command, "--out", str(first)], cwd=root, capture_output=True)
            self.assertEqual(redo.returncode, 2)
            self.assertEqual(first.read_bytes(), second.read_bytes())
            accounts = json.loads(first.read_text(encoding="utf-8"))["variants"]
        for variant, quantity, execution in (("market_on_open", 300, 1000), ("delay_1min", 500, 1010)):
            with self.subTest(variant=variant):
                account = accounts[variant]
                cash = 5000000 - quantity * execution
                closes = (1010, 990, 1030, 1020, 1060)
                expected_nav = [cash + quantity * close for close in closes]
                self.assertEqual([int(row["nav"]) for row in account["daily"]], expected_nav)
                self.assertEqual([int(row["cash"]) for row in account["daily"]], [cash] * 4 + expected_nav[-1:])
                self.assertEqual(int(account["trades"][0]["pnl"]), quantity * (1060 - execution))
                self.assertEqual(account["trades"][0]["exit"], EXIT.isoformat())
                self.assertEqual(account["orders"][0]["quantity"], quantity)
        self.assertEqual(accounts["delay_1min"]["orders"][0]["target_minute"], "09:04")

    def test_missing_afternoon_and_insufficient_minutes(self):
        first, second = self.inputs.minutes[ENTRY, SYMBOL]
        cases = (
            ([], "first_trade_unobserved", "first_trade_unobserved"),
            ([replace(first, minute=751)], "no_morning_open", "no_morning_open"),
            ([first, replace(second, minute=first.minute + 2)], "modeled_fill", "next_clock_minute_unobserved"),
            ([first, replace(second, volume=499)], "modeled_fill", "next_minute_volume_below_order"),
            ([replace(first, minute=690), replace(second, minute=691)], "modeled_fill", "next_clock_minute_unobserved"),
        )
        for minutes, market, delay in cases:
            with self.subTest(minutes=minutes):
                inputs = replace(self.inputs, minutes={(ENTRY, SYMBOL): minutes})
                self.assertEqual(tuple(row["decision"] for row in first_orders(inputs)), (market, delay))

    def test_price_at_reservation_cap_does_not_imply_fill(self):
        first, second = self.inputs.minutes[ENTRY, SYMBOL]
        self.inputs.minutes[ENTRY, SYMBOL] = [replace(first, open=D(1300)), replace(second, open=D(1300))]
        daily = self.inputs.daily[ENTRY, SYMBOL]
        self.inputs.daily[ENTRY, SYMBOL] = replace(daily, open=D(1300))
        market, delay = first_orders(self.inputs)
        self.assertEqual(market["decision"], "daily_cap_allocation_unknown")
        self.assertEqual(delay["decision"], "daily_cap_allocation_unknown")

    def test_reservations_hold_cash_until_after_decisions_at_same_minute(self):
        self.inputs.candidates[ENTRY] = [Candidate(ENTRY, symbol, PRIOR, D(1))
                                         for symbol in ("ZZ01", "ZZ02", "ZZ03")]
        first, second = self.inputs.minutes[ENTRY, SYMBOL]
        prior = replace(self.inputs.daily[PRIOR, SYMBOL], close=D(5000))
        for symbol in ("ZZ01", "ZZ02", "ZZ03"):
            self.inputs.daily[PRIOR, symbol] = prior
            self.inputs.daily[ENTRY, symbol] = self.inputs.daily[ENTRY, SYMBOL]
            self.inputs.minutes[ENTRY, symbol] = [first, second]
        self.inputs.minutes[ENTRY, "ZZ03"] = [second, replace(second, minute=second.minute + 1)]
        delayed = compare(self.inputs, D(5000000), ENTRY, ENTRY)["variants"]["delay_1min"]
        orders = {order["symbol"]: order for order in delayed["orders"]}
        self.assertEqual(orders["ZZ01"]["quantity"], 500)
        self.assertEqual(orders["ZZ02"]["quantity"], 300)
        self.assertEqual(orders["ZZ03"]["decision"], "cash_reservation")
        self.assertLessEqual(sum(row.get("reserved", 0) for row in orders.values()), 5000000)

    def test_split_consolidation_and_delayed_exit(self):
        tuesday, wednesday = date(2030, 1, 8), date(2030, 1, 9)
        bar = self.inputs.daily[EXIT, SYMBOL]
        self.inputs.daily[tuesday, SYMBOL] = replace(bar, factor=D("0.5"), close=D(505))
        self.inputs.daily[wednesday, SYMBOL] = replace(bar, factor=D(2))
        self.inputs.daily[EXIT, SYMBOL] = replace(bar, closing_locked=True)
        self.inputs.daily[LATER, SYMBOL] = replace(bar, close=D(1070))
        inputs = replace(self.inputs, sessions=(*self.inputs.sessions, LATER))
        market = compare(inputs, D(5000000), ENTRY, ENTRY)["variants"]["market_on_open"]
        self.assertEqual(market["daily"][1]["nav"], D(5003000))
        self.assertEqual(market["daily"][-2]["open_positions"], 1)
        self.assertEqual(market["trades"][0]["planned_exit"], EXIT)
        self.assertEqual(market["trades"][0]["exit"], LATER)
        self.assertEqual(market["trades"][0]["exit_quantity"], 300)
        self.assertEqual(market["trades"][0]["pnl"], D(21000))

    def test_missing_factor_stops_marking_and_new_entries(self):
        tuesday, thursday = date(2030, 1, 8), date(2030, 1, 10)
        del self.inputs.daily[tuesday, SYMBOL]
        calendar = (*self.inputs.sessions, LATER, date(2030, 1, 15), date(2030, 1, 16))
        self.inputs.candidates[thursday] = [Candidate(thursday, "ZZ02", date(2030, 1, 9), D(1))]
        inputs = replace(self.inputs, sessions=calendar)
        market = compare(inputs, D(5000000), ENTRY, thursday)["variants"]["market_on_open"]
        self.assertEqual(market["orders"][-1]["decision"], "nav_unknown")
        self.assertEqual(market["trades"], [])
        self.assertIsNone(market["summary"]["pnl"])
        self.assertIsNone(market["summary"]["open_positions"][0]["quantity"])

    def test_fifth_session_skips_the_weekend_and_a_market_holiday(self):
        days = tuple(date(2030, 1, day) for day in (3, 4, 7, 8, 10, 11))
        entry, exit_on = days[1], days[-1]
        original = self.inputs.daily[ENTRY, SYMBOL]
        daily = {(day, SYMBOL): original for day in days}
        inputs = replace(self.inputs, sessions=days,
                         candidates={entry: [Candidate(entry, SYMBOL, days[0], D(1))]},
                         daily=daily, minutes={(entry, SYMBOL): self.inputs.minutes[ENTRY, SYMBOL]})
        for account in compare(inputs, D(5000000), entry, entry)["variants"].values():
            self.assertEqual(account["trades"][0]["exit"], exit_on)

    def test_accept_consistent_five_character_symbols(self):
        with tempfile.TemporaryDirectory() as directory:
            paths = [Path(directory) / path.name for path in PATHS]
            for source, dest in zip(PATHS, paths):
                dest.write_text(source.read_text(encoding="utf-8").replace(SYMBOL, "ZZ010"), encoding="utf-8")
            market, delay = first_orders(load_inputs(*paths))
            self.assertEqual((market["symbol"], delay["symbol"]), ("ZZ010", "ZZ010"))
            self.assertEqual((market["decision"], delay["decision"]), ("modeled_fill", "modeled_fill"))

    def test_reject_duplicate_or_same_day_disclosure(self):
        candidate = json.loads(PATHS[1].read_text(encoding="utf-8"))[0]
        bad_inputs = ([candidate, candidate], [{**candidate, "disclosed_on": candidate["session"]}])
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "invalid.json"
            for bad in bad_inputs:
                path.write_text(json.dumps(bad), encoding="utf-8")
                with self.assertRaises(ValueError):
                    load_inputs(PATHS[0], path, *PATHS[2:])
