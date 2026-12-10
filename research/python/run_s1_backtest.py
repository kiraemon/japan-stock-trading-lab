"""Command-line entry point. All input files are supplied by the caller."""

import argparse
from datetime import date
from decimal import Decimal
import json
from pathlib import Path

from s1_backtest.engine import compare
from s1_backtest.inputs import load_inputs, session_date


def json_value(value):
    if isinstance(value, date):
        return value.isoformat()
    if isinstance(value, Decimal):
        return format(value, "f")
    raise TypeError(f"unsupported output type: {type(value).__name__}")


def main() -> None:
    parser = argparse.ArgumentParser(description="Compare S1 opening and next-minute entry on local JSON inputs.")
    for flag in ("calendar", "candidates", "daily", "minutes", "out"):
        parser.add_argument(f"--{flag}", required=True, type=Path)
    parser.add_argument("--start", required=True, type=session_date, help="first entry session (inclusive)")
    parser.add_argument("--end", required=True, type=session_date, help="last entry session (inclusive)")
    parser.add_argument("--capital", default="5000000", help="initial cash in yen for each replay")
    args = parser.parse_args()
    try:
        data = load_inputs(args.calendar, args.candidates, args.daily, args.minutes)
        result = compare(data, Decimal(args.capital), args.start, args.end)
        payload = json.dumps(result, indent=2, sort_keys=True, default=json_value) + "\n"
        with args.out.open("x", encoding="utf-8", newline="\n") as stream:
            stream.write(payload)
    except (OSError, ArithmeticError, ValueError, KeyError, TypeError) as exc:
        parser.exit(2, f"S1 backtest: {exc}\n")


if __name__ == "__main__":
    main()
