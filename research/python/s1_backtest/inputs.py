"""Normalized local inputs for the S1 comparison."""

from dataclasses import dataclass
from datetime import date
from decimal import Decimal
import json
from pathlib import Path
import re


@dataclass(frozen=True)
class Candidate:
    session: date
    symbol: str
    disclosed_on: date
    score: Decimal


@dataclass(frozen=True)
class Daily:
    open: Decimal | None
    close: Decimal | None
    volume: int
    factor: Decimal | None
    opening_locked: bool
    closing_locked: bool


@dataclass(frozen=True)
class Minute:
    minute: int
    open: Decimal
    volume: int


@dataclass(frozen=True)
class Inputs:
    sessions: tuple[date, ...]
    candidates: dict[date, list[Candidate]]
    daily: dict[tuple[date, str], Daily]
    minutes: dict[tuple[date, str], list[Minute]]


def read_rows(path: Path) -> list:
    def unique_fields(pairs):
        fields = dict(pairs)
        if len(fields) != len(pairs):
            raise ValueError("duplicate JSON field")
        return fields

    try:
        rows = json.loads(path.read_text(encoding="utf-8-sig"), parse_float=Decimal,
                          object_pairs_hook=unique_fields)
        if not isinstance(rows, list):
            raise ValueError("expected a JSON array")
    except ValueError as exc:
        raise ValueError(f"{path.name}: {exc}") from exc
    return rows


def session_date(value) -> date:
    if not isinstance(value, str) or not re.fullmatch(r"[0-9]{4}-[0-9]{2}-[0-9]{2}", value):
        raise ValueError("expected YYYY-MM-DD")
    return date.fromisoformat(value)


def row_key(row, sessions) -> tuple[date, str]:
    day, symbol = session_date(row["session"]), row["symbol"]
    if day not in sessions:
        raise ValueError("row date outside the supplied trading calendar")
    if not isinstance(symbol, str) or not re.fullmatch(r"[0-9A-Z]{4,5}", symbol):
        raise ValueError("expected a four- or five-character symbol")
    return day, symbol


def decimal(value, *, positive=False, nullable=False) -> Decimal | None:
    if value is None and nullable:
        return None
    if isinstance(value, bool) or not isinstance(value, (str, int, Decimal)):
        raise ValueError("expected a decimal number")
    result = Decimal(value)
    if not result.is_finite() or (positive and result <= 0):
        raise ValueError("invalid decimal value")
    return result


def volume(value, *, minimum=0) -> int:
    if type(value) is not int or value < minimum:
        raise ValueError("invalid share volume")
    return value


def boolean(value) -> bool:
    if type(value) is not bool:
        raise ValueError("expected a boolean")
    return value


def minute_number(value) -> int:
    if not isinstance(value, str) or not re.fullmatch(r"(?:[01][0-9]|2[0-3]):[0-5][0-9]", value):
        raise ValueError("expected JST time in HH:MM")
    hour, minute = map(int, value.split(":"))
    return hour * 60 + minute


def load_inputs(calendar: Path, candidates: Path, daily: Path, minutes: Path) -> Inputs:
    sessions = tuple(map(session_date, read_rows(calendar)))
    if not sessions or tuple(sorted(set(sessions))) != sessions:
        raise ValueError("sessions must be unique and in increasing order")
    previous = dict(zip(sessions[1:], sessions))
    session_set = set(sessions)

    candidate_rows = {}
    for row in read_rows(candidates):
        day, symbol = row_key(row, session_set)
        disclosed = session_date(row["disclosed_on"])
        # A weekend or other non-session disclosure can map to the next session.
        if day not in previous or not previous[day] <= disclosed < day:
            raise ValueError("candidate must come from a prior disclosure for the next session")
        key = day, symbol
        if key in candidate_rows:
            raise ValueError("duplicate candidate for a symbol and session")
        candidate_rows[key] = Candidate(day, symbol, disclosed, decimal(row["score"]))
    grouped = {}
    for candidate in sorted(candidate_rows.values(), key=lambda c: (c.session, c.disclosed_on, -c.score, c.symbol)):
        grouped.setdefault(candidate.session, []).append(candidate)

    daily_rows = {}
    for row in read_rows(daily):
        key = row_key(row, session_set)
        if key in daily_rows:
            raise ValueError("duplicate daily observation")
        daily_rows[key] = Daily(
            decimal(row["open"], positive=True, nullable=True),
            decimal(row["close"], positive=True, nullable=True),
            volume(row["volume"]),
            decimal(row["factor"], positive=True, nullable=True),
            boolean(row["opening_locked"]),
            boolean(row["closing_locked"]),
        )

    minute_rows = {}
    seen = set()
    for row in read_rows(minutes):
        key = row_key(row, session_set)
        clock = minute_number(row["time"])
        if (*key, clock) in seen:
            raise ValueError("duplicate minute observation")
        seen.add((*key, clock))
        minute_rows.setdefault(key, []).append(
            Minute(clock, decimal(row["open"], positive=True), volume(row["volume"], minimum=1)))
    for bars in minute_rows.values():
        bars.sort(key=lambda bar: bar.minute)
    return Inputs(sessions, grouped, daily_rows, minute_rows)
