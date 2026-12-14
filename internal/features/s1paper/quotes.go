package s1paper

import (
	"time"

	"github.com/kiraemon/japan-stock-trading-lab/internal/marketdata"
)

func (e *Engine) carriedPositionsKnown() bool {
	for s, h := range e.Book.Positions {
		if h.Frozen || h.Entry != e.Plan.Session && !e.carryChecked[s] {
			return false
		}
	}
	return true
}

func (e *Engine) onQuote(at time.Time, q Quote, day time.Time) {
	if len(e.Plan.Candidates) == 0 && len(e.Book.Positions) == 0 {
		return
	}
	s := q.Symbol
	if at.Sub(q.Received) > 2*time.Second || !e.checkPrior(q, s) {
		return
	}
	e.observeOpening(at, q, day)
	e.fillEntry(at, q)
	e.observeClose(at, q, day)
}

func (e *Engine) checkPrior(q Quote, s string) bool {
	if q.PreviousClose <= 0 || q.PreviousAt.IsZero() || q.PreviousAt.In(JST).Format("2006-01-02") != e.Plan.Prior {
		return false
	}
	if e.Plan.PriorClose[s] != q.PreviousClose {
		if h, held := e.Book.Positions[s]; held && h.Entry != e.Plan.Session {
			h.Frozen = true
			e.Book.Positions[s] = h
			e.Decisions[s] = "carry_reference_mismatch"
		} else if e.Decisions[s] == "" {
			e.Decisions[s] = "prior_close_mismatch"
		}
		return false
	}
	e.carryChecked[s] = true
	return true
}

func (e *Engine) observeOpening(at time.Time, q Quote, day time.Time) {
	s := q.Symbol
	if e.Decisions[s] != "" || e.Book.Positions[s].Quantity != 0 || q.First <= 0 || q.First > marketdata.MaxPrice ||
		(q.PriceStatus != 1 && q.PriceStatus != 3 && q.PriceStatus != 23) || !q.CountersKnown || q.CumVolume <= 0 ||
		q.VolumeTime.Before(q.FirstAt) || q.VolumeTime.After(q.Received) ||
		q.FirstAt.Before(day.Add(540*time.Minute)) || !q.FirstAt.Before(day.Add(689*time.Minute)) || q.FirstAt.After(q.Received) ||
		at.Sub(q.FirstAt) > 10*time.Second || !at.Truncate(time.Minute).Equal(q.FirstAt.Truncate(time.Minute)) {
		return
	}
	for _, symbol := range e.Plan.Candidates {
		if symbol == s {
			e.pending[s] = pending{Due: q.FirstAt.Truncate(time.Minute).Add(time.Minute), Observed: q.First,
				CashAtObservation: e.minuteCash, SlotsAtObservation: e.minuteSlots}
			e.Decisions[s] = "opening_observed"
			return
		}
	}
}

func (e *Engine) fillEntry(at time.Time, q Quote) {
	s := q.Symbol
	p, ok := e.pending[s]
	if !ok || p.Remaining == 0 || !e.carriedPositionsKnown() || (q.PriceStatus != 1 && q.PriceStatus != 23) {
		return
	}
	price, available, marketAt := q.PaperAsk, q.PaperAskQuantity, q.AskAt
	if price <= 0 || price >= p.Cap || !marketAt.After(p.Used) || marketAt.Before(p.Due) || q.BidAt.Before(p.Due) {
		return
	}
	qty := min(p.Remaining, available) / lot * lot
	if qty == 0 || price > e.Book.Cash/qty {
		return
	}
	h := e.Book.Positions[s]
	h.Entry, h.Due = e.Plan.Session, e.Plan.ExitOn
	h.Quantity += qty
	h.Cost += price * qty
	e.Book.Cash -= price * qty
	e.Book.Positions[s] = h
	e.EntryFills++
	e.Fills = append(e.Fills, Fill{At: at, Symbol: s, Side: "buy", Quantity: qty, Price: price})
	p.Remaining, p.Used = p.Remaining-qty, marketAt
	if p.Remaining == 0 {
		delete(e.pending, s)
		e.Decisions[s] = "entry_filled"
	} else {
		e.pending[s] = p
		e.Decisions[s] = "entry_partially_filled"
	}
}

func (e *Engine) observeClose(at time.Time, q Quote, day time.Time) {
	s := q.Symbol
	h, held := e.Book.Positions[s]
	if !held || h.Frozen || e.Plan.Session < h.Due || !q.CountersKnown || !q.TradeValid || q.VolumeTime.After(q.Received) || q.Source.After(q.Received) {
		return
	}
	auction := day.Add(930 * time.Minute)
	preClose := auction.Add(-5 * time.Minute)
	if q.PriceStatus == 1 && !q.Received.Before(preClose) && q.VolumeTime.After(preClose.Add(-time.Minute)) && !q.VolumeTime.After(preClose) &&
		q.VolumeTime.After(e.counters[s].At) && q.CumVolume >= e.counters[s].Volume && at.Before(auction) {
		e.counters[s] = counter{At: q.VolumeTime, Volume: q.CumVolume}
		return
	}
	base := e.counters[s]
	if e.closed[s] || base.At.IsZero() || q.CumVolume <= base.Volume || !q.Source.Equal(auction) || !q.VolumeTime.Equal(auction) || at.Sub(auction) > 10*time.Second ||
		(q.PriceStatus != 1 && q.PriceStatus != 8 && q.PriceStatus != 23) || q.ChangeStatus != "0061" {
		return
	}
	// This is the closing-print proxy. One observed increase is consumed at most once.
	qty := min(h.Quantity, q.CumVolume-base.Volume) / lot * lot
	if qty == 0 || q.Price <= 0 || q.Price > (maxCash-e.Book.Cash)/qty {
		return
	}
	e.closed[s] = true
	e.Book.Cash += qty * q.Price
	e.ExitFills++
	e.Fills = append(e.Fills, Fill{At: at, Symbol: s, Side: "sell", Quantity: qty, Price: q.Price})
	if qty == h.Quantity {
		delete(e.Book.Positions, s)
		e.Decisions[s] = "exit_auction_filled"
	} else {
		h.Cost = h.Cost/h.Quantity*(h.Quantity-qty) + (h.Cost%h.Quantity)*(h.Quantity-qty)/h.Quantity
		h.Quantity -= qty
		e.Book.Positions[s] = h
		e.Decisions[s] = "exit_auction_partial"
	}
}
