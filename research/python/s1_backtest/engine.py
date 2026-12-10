"""Cash and inventory replay for the two S1 opening-entry models."""

from collections import Counter, defaultdict
from dataclasses import dataclass
from datetime import date
from decimal import Decimal, ROUND_CEILING

from .inputs import Candidate, Inputs, Minute


LOT = 100
MAX_POSITIONS = 10
HOLD_SESSIONS = 5
MORNING_START, MORNING_END = 9 * 60, 11 * 60 + 30
PRICE_BANDS = (
    (100, 30), (200, 50), (500, 80), (700, 100), (1000, 150), (1500, 300),
    (2000, 400), (3000, 500), (5000, 700), (7000, 1000), (10000, 1500),
    (15000, 3000), (20000, 4000), (30000, 5000), (50000, 7000), (70000, 10000),
    (100000, 15000), (150000, 30000), (200000, 40000), (300000, 50000),
    (500000, 70000), (700000, 100000), (1000000, 150000), (1500000, 300000),
    (2000000, 400000), (3000000, 500000), (5000000, 700000), (7000000, 1000000),
    (10000000, 1500000), (15000000, 3000000), (20000000, 4000000),
    (30000000, 5000000), (50000000, 7000000),
)


@dataclass(frozen=True)
class Order:
    candidate: Candidate
    exit_on: date
    quantity: int
    cap: Decimal
    reserved: Decimal
    first: Minute | None


@dataclass
class Holding:
    candidate: Candidate
    exit_on: date
    quantity: int
    basis: Decimal
    known: bool = True


def reservation_price(previous_close: Decimal) -> Decimal:
    width = next((width for ceiling, width in PRICE_BANDS if previous_close < ceiling), 10000000)
    return (previous_close + width).to_integral_value(rounding=ROUND_CEILING)


def quantity_for(price: Decimal, budget: Decimal) -> int:
    return LOT * int(budget // (price * LOT))


def clock_text(minute: int) -> str:
    return f"{minute // 60:02d}:{minute % 60:02d}"


class Book:
    def __init__(self, inputs: Inputs, capital: Decimal):
        self.inputs = inputs
        self.capital = self.cash = self.nav = capital
        self.holdings: dict[str, Holding] = {}
        self.orders: list[dict] = []
        self.trades: list[dict] = []
        self.daily: list[dict] = []

    def record(self, candidate: Candidate, reason: str, **fields):
        self.orders.append({"session": candidate.session, "symbol": candidate.symbol,
                            "disclosed_on": candidate.disclosed_on, "decision": reason, **fields})

    def reserve(self, candidate, previous, exit_on, claimed, available, first=None):
        prior = self.inputs.daily.get((previous, candidate.symbol))
        if exit_on is None:
            reason = "horizon_unavailable"
        elif candidate.symbol in claimed:
            reason = "already_held_or_reserved"
        elif len(claimed) >= MAX_POSITIONS:
            reason = "position_limit"
        elif self.nav is None:
            reason = "nav_unknown"
        elif prior is None or prior.close is None:
            reason = "prior_close_unavailable"
        else:
            cap = reservation_price(prior.close)
            target_budget = self.nav / MAX_POSITIONS
            if first is None:
                quantity = quantity_for(cap, min(target_budget, available))
                reason = "budget"
            else:
                desired = quantity_for(first.open, target_budget)
                quantity = min(desired, quantity_for(cap, available))
                reason = "cash_reservation" if desired else "unit_exceeds_target"
            if quantity:
                claimed.add(candidate.symbol)
                return Order(candidate, exit_on, quantity, cap, cap * quantity, first)
        self.record(candidate, reason)
        return None

    def minutes_for(self, candidate: Candidate) -> list[Minute]:
        return self.inputs.minutes.get((candidate.session, candidate.symbol), [])

    def fill(self, order: Order, price: Decimal | None, reason=None, volume=None):
        candidate = order.candidate
        day = self.inputs.daily.get((candidate.session, candidate.symbol))
        if reason is None:
            if day is None or day.factor != 1:
                reason = "entry_reference_unknown"
            elif price > order.cap:
                reason = "daily_cap_estimate_inconsistent"
            elif price == order.cap:
                reason = "daily_cap_allocation_unknown"
            elif volume is not None and volume < order.quantity:
                reason = "next_minute_volume_below_order"
            else:
                basis = price * order.quantity
                self.cash -= basis
                self.holdings[candidate.symbol] = Holding(candidate, order.exit_on, order.quantity, basis)
                reason = "modeled_fill"
        fields = {"quantity": order.quantity, "reserve_price": order.cap, "reserved": order.reserved,
                  "observed_price": price}
        if order.first is not None:
            fields.update(first_minute=clock_text(order.first.minute), first_open=order.first.open,
                          target_minute=clock_text(order.first.minute + 1), observed_volume=volume)
        self.record(candidate, reason, **fields)
        return reason == "modeled_fill"

    def opening_entries(self, candidates, previous, exit_on):
        claimed = set(self.holdings)
        available = self.cash
        orders = []
        # Reserve the entire batch without consulting today's prices or freeing failed reservations.
        for candidate in candidates:
            order = self.reserve(candidate, previous, exit_on, claimed, available)
            if order is not None:
                orders.append(order)
                available -= order.reserved
        for order in orders:
            candidate = order.candidate
            bars = self.minutes_for(candidate)
            daily = self.inputs.daily.get((candidate.session, candidate.symbol))
            if not bars:
                self.fill(order, None, "first_trade_unobserved")
            elif not MORNING_START <= bars[0].minute <= MORNING_END:
                self.fill(order, None, "no_morning_open")
            elif not daily or not daily.volume or daily.open is None or daily.opening_locked:
                self.fill(order, None, "entry_unavailable")
            elif daily.open != bars[0].open:
                self.fill(order, None, "opening_price_mismatch")
            else:
                self.fill(order, daily.open, None)

    def delayed_entries(self, candidates, previous, exit_on):
        observations = defaultdict(list)
        for candidate in candidates:
            bars = self.minutes_for(candidate)
            if not bars:
                self.record(candidate, "first_trade_unobserved")
            elif not MORNING_START <= bars[0].minute <= MORNING_END:
                self.record(candidate, "no_morning_open")
            else:
                observations[bars[0].minute].append((candidate, bars[0]))
        claimed = set(self.holdings)
        pending = defaultdict(list)
        reserved = Decimal(0)
        for minute in sorted(set(observations) | {minute + 1 for minute in observations}):
            # At the same clock minute, form new orders before resolving the previous minute's orders.
            for candidate, first in observations[minute]:
                order = self.reserve(candidate, previous, exit_on, claimed, self.cash - reserved, first)
                if order is not None:
                    pending[minute + 1].append(order)
                    reserved += order.reserved
            for order in pending.pop(minute, ()):
                bars = self.minutes_for(order.candidate)
                second = bars[1] if len(bars) > 1 and bars[1].minute == minute else None
                filled = False
                if second is None or minute > MORNING_END:
                    self.fill(order, None, "next_clock_minute_unobserved")
                else:
                    filled = self.fill(order, second.open, volume=second.volume)
                if not filled:
                    claimed.remove(order.candidate.symbol)
                reserved -= order.reserved

    def roll_holdings(self, day):
        for symbol, holding in self.holdings.items():
            bar = self.inputs.daily.get((day, symbol))
            if not holding.known or bar is None or bar.factor is None:
                holding.known = False
                continue
            quantity, remainder = divmod(Decimal(holding.quantity), bar.factor)
            if remainder:
                holding.known = False
            else:
                holding.quantity = int(quantity)

    def close_and_mark(self, day):
        for symbol, holding in sorted(self.holdings.items()):
            bar = self.inputs.daily.get((day, symbol))
            if day < holding.exit_on or not holding.known or not bar or not bar.volume:
                continue
            if bar.close is None or bar.closing_locked:
                continue
            proceeds = bar.close * holding.quantity
            self.cash += proceeds
            self.trades.append({"symbol": symbol, "entry": holding.candidate.session,
                                "disclosed_on": holding.candidate.disclosed_on,
                                "planned_exit": holding.exit_on, "exit": day,
                                "exit_quantity": holding.quantity, "exit_price": bar.close,
                                "basis": holding.basis, "pnl": proceeds - holding.basis})
            del self.holdings[symbol]

        self.nav = self.cash
        for symbol, holding in self.holdings.items():
            bar = self.inputs.daily.get((day, symbol))
            if not holding.known or not bar or bar.close is None:
                self.nav = None
                break
            self.nav += holding.quantity * bar.close
        self.daily.append({"session": day, "nav": self.nav, "cash": self.cash,
                           "open_positions": len(self.holdings)})

    def result(self):
        return {
            "orders": self.orders,
            "trades": self.trades,
            "daily": self.daily,
            "summary": {"pnl": self.nav - self.capital if self.nav is not None else None,
                        "closed_trades": len(self.trades),
                        "decisions": dict(Counter(order["decision"] for order in self.orders)),
                        "open_positions": [
                            {"symbol": symbol, "entry": holding.candidate.session,
                             "planned_exit": holding.exit_on,
                             "quantity": holding.quantity if holding.known else None,
                             "basis": holding.basis}
                            for symbol, holding in sorted(self.holdings.items())
                        ]},
        }


def compare(inputs: Inputs, capital: Decimal, start: date, end: date) -> dict:
    if not capital.is_finite() or capital <= 0:
        raise ValueError("capital must be positive")
    if start > end or start not in inputs.sessions or end not in inputs.sessions:
        raise ValueError("entry window must be ordered and within the trading calendar")
    opening, delayed = Book(inputs, capital), Book(inputs, capital)
    for index, day in enumerate(inputs.sessions):
        if day < start:
            continue
        if day > end and not (opening.holdings or delayed.holdings):
            break
        previous = inputs.sessions[index - 1] if index else None
        exit_index = index + HOLD_SESSIONS - 1
        exit_on = inputs.sessions[exit_index] if exit_index < len(inputs.sessions) else None
        candidates = inputs.candidates.get(day, ()) if day <= end else ()
        for book, enter in ((opening, opening.opening_entries), (delayed, delayed.delayed_entries)):
            book.roll_holdings(day)
            enter(candidates, previous, exit_on)
            book.close_and_mark(day)
    return {"schema_version": 1, "capital": capital, "fee_bps": 0, "entry_window": [start, end],
            "variants": {"market_on_open": opening.result(), "delay_1min": delayed.result()}}
