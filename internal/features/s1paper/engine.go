// Package s1paper owns the S1 virtual cash book and strategy. It has no broker
// or persistence dependency and does not open, cancel, or close real orders.
package s1paper

import (
	"errors"
	"regexp"
	"sort"
	"time"

	"github.com/kiraemon/japan-stock-trading-lab/internal/marketdata"
)

const Version = "s1-observed-paper-v1"
const FirstSession = "2026-12-11"
const InitialCash int64 = 5_000_000 * 10_000
const maxCash int64 = 1_000_000_000 * 10_000
const lot int64 = 100

var JST = time.FixedZone("JST", 9*3600)
var symbolPattern = regexp.MustCompile(`^[0-9A-Z]{4}@1$`)
var shaPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)
var ErrInput = errors.New("S1 paper plan, book or event is invalid")

type Plan struct {
	Version         string           `json:"version"`
	Session         string           `json:"session"`
	Prior           string           `json:"prior"`
	ExitOn          string           `json:"exit_on"`
	HoldingSessions []string         `json:"holding_sessions"`
	Candidates      []string         `json:"candidates"`
	PriorClose      map[string]int64 `json:"prior_close"`
	EvidenceSHA     string           `json:"evidence_sha256"`
	SealedAt        time.Time        `json:"sealed_at"`
	Observation     bool             `json:"observation_only,omitempty"`
}

func dateOK(day string) bool {
	t, err := time.Parse("2006-01-02", day)
	return err == nil && t.Format("2006-01-02") == day
}

func Day(day string) time.Time {
	t, _ := time.ParseInLocation("2006-01-02", day, JST)
	return t
}

func ValidSymbol(s string) bool { return symbolPattern.MatchString(s) }

func (p Plan) Validate() error {
	if p.Version != Version || !dateOK(p.Session) || p.Session < FirstSession || !dateOK(p.Prior) || p.Prior >= p.Session || !shaPattern.MatchString(p.EvidenceSHA) || p.SealedAt.Before(Day(p.Session).Add(time.Hour)) || p.SealedAt.In(JST).Format("2006-01-02") != p.Session {
		return ErrInput
	}
	if p.Observation {
		if len(p.Candidates) != 0 || len(p.PriorClose) != 0 || len(p.HoldingSessions) != 0 || p.ExitOn != "" {
			return ErrInput
		}
		return nil
	}
	if !p.SealedAt.Before(Day(p.Session).Add(525*time.Minute)) || len(p.Candidates) > 50 || len(p.PriorClose) == 0 || len(p.PriorClose) > 20000 || len(p.HoldingSessions) != 5 || p.HoldingSessions[0] != p.Session || p.HoldingSessions[4] != p.ExitOn {
		return ErrInput
	}
	for i, day := range p.HoldingSessions {
		if !dateOK(day) || i > 0 && day <= p.HoldingSessions[i-1] {
			return ErrInput
		}
	}
	seen := map[string]bool{}
	for _, s := range p.Candidates {
		if !ValidSymbol(s) || seen[s] || p.PriorClose[s] <= 0 {
			return ErrInput
		}
		seen[s] = true
	}
	for s, price := range p.PriorClose {
		if !ValidSymbol(s) || price <= 0 || price > marketdata.MaxPrice {
			return ErrInput
		}
	}
	return nil
}

type Position struct {
	Quantity int64  `json:"quantity"`
	Cost     int64  `json:"cost_scaled"`
	Entry    string `json:"entry"`
	Due      string `json:"due"`
	Frozen   bool   `json:"frozen"`
}

type Book struct {
	Version   string              `json:"version"`
	Session   string              `json:"session"`
	Cash      int64               `json:"cash_scaled"`
	Positions map[string]Position `json:"positions"`
}

func (b Book) valid() bool {
	if b.Version != Version || !dateOK(b.Session) || b.Session < FirstSession || b.Cash < 0 || b.Cash > maxCash || b.Positions == nil || len(b.Positions) > 10 {
		return false
	}
	for symbol, h := range b.Positions {
		if !ValidSymbol(symbol) || h.Quantity < lot || h.Quantity > 100000 || h.Quantity%lot != 0 || h.Cost <= 0 || h.Cost > maxCash || !dateOK(h.Entry) || !dateOK(h.Due) || h.Entry > b.Session || h.Due <= h.Entry {
			return false
		}
	}
	return true
}

type Frame struct {
	At, Received time.Time
	Kind         string
}

type Quote struct {
	Symbol                       string
	Received, Source, VolumeTime time.Time
	Price, CumVolume             int64
	TradeValid, CountersKnown    bool
	PaperAsk, PaperAskQuantity   int64
	AskAt, BidAt                 time.Time
	First                        int64
	FirstAt                      time.Time
	PreviousClose                int64
	PreviousAt                   time.Time
	PriceStatus                  int
	ChangeStatus                 string
}

type pending struct {
	Due, Used                time.Time
	Cap, Remaining, Observed int64
	CashAtObservation        int64
	SlotsAtObservation       int
}

type counter struct {
	At     time.Time
	Volume int64
}

type Report struct {
	Book         Book              `json:"book"`
	Decisions    map[string]string `json:"decisions"`
	EntryFills   int               `json:"entry_fills"`
	ExitFills    int               `json:"exit_fills"`
	QuoteFrames  uint64            `json:"quote_frames"`
	MarketFrames uint64            `json:"market_frames"`
	Fills        []Fill            `json:"fills"`
	Applied      uint64            `json:"applied"`
	RealOrders   bool              `json:"real_orders"`
}

func (r Report) Unresolved() int {
	count := 0
	for _, hold := range r.Book.Positions {
		if hold.Frozen || hold.Due <= r.Book.Session {
			count++
		}
	}
	return count
}

type Fill struct {
	At       time.Time `json:"at"`
	Symbol   string    `json:"symbol"`
	Side     string    `json:"side"`
	Quantity int64     `json:"quantity"`
	Price    int64     `json:"price_scaled"`
}

type Engine struct {
	Plan Plan
	Report
	Last         time.Time
	initEquity   int64
	pending      map[string]pending
	carryChecked map[string]bool
	counters     map[string]counter
	closed       map[string]bool
	recordQuotes map[string]bool
	minute       time.Time
	minuteCash   int64
	minuteSlots  int
}

func New(plan Plan, prior *Book) (*Engine, error) {
	if plan.Validate() != nil {
		return nil, ErrInput
	}
	book := Book{Version: Version, Session: plan.Session, Cash: InitialCash, Positions: map[string]Position{}}
	if prior != nil && (plan.Observation || !prior.valid() || prior.Session != plan.Prior) {
		return nil, ErrInput
	}
	if prior != nil {
		book.Cash = prior.Cash
		for key, h := range prior.Positions {
			book.Positions[key] = h
		}
	}
	e := &Engine{Plan: plan, Report: Report{Book: book, Decisions: map[string]string{}}, pending: map[string]pending{},
		carryChecked: map[string]bool{}, counters: map[string]counter{}, closed: map[string]bool{}, recordQuotes: map[string]bool{}}
	for _, s := range plan.Candidates {
		e.recordQuotes[s] = true
	}
	e.initEquity = book.Cash
	for s, h := range book.Positions {
		e.recordQuotes[s] = true
		mark := plan.PriorClose[s]
		if mark == 0 || h.Frozen || e.initEquity < 0 || mark > (maxCash-e.initEquity)/h.Quantity {
			e.initEquity = -1
			continue
		}
		e.initEquity += mark * h.Quantity
	}
	if len(e.recordQuotes) > 50 {
		return nil, ErrInput
	}
	return e, nil
}

func (e *Engine) Symbols() []string {
	symbols := make([]string, 0, len(e.recordQuotes))
	for symbol := range e.recordQuotes {
		symbols = append(symbols, symbol)
	}
	sort.Strings(symbols)
	return symbols
}

func (e *Engine) Watches(symbol string) bool { return e.recordQuotes[symbol] }

// EnableZeroCandidateProbe never adds a candidate or virtual position.
func (e *Engine) EnableZeroCandidateProbe() error {
	if len(e.recordQuotes) != 0 || e.Applied != 0 {
		return ErrInput
	}
	e.recordQuotes["7203@1"] = true
	return nil
}

var bands = []struct{ below, width int64 }{
	{100, 30}, {200, 50}, {500, 80}, {700, 100}, {1000, 150}, {1500, 300}, {2000, 400}, {3000, 500}, {5000, 700}, {7000, 1000}, {10000, 1500},
	{15000, 3000}, {20000, 4000}, {30000, 5000}, {50000, 7000}, {70000, 10000}, {100000, 15000}, {150000, 30000}, {200000, 40000}, {300000, 50000},
	{500000, 70000}, {700000, 100000}, {1000000, 150000}, {1500000, 300000}, {2000000, 400000}, {3000000, 500000}, {5000000, 700000}, {7000000, 1000000},
	{10000000, 1500000}, {15000000, 3000000}, {20000000, 4000000}, {30000000, 5000000}, {50000000, 7000000},
}

func reservePrice(previous int64) int64 {
	width := int64(10000000)
	for _, band := range bands {
		if previous < band.below*10000 {
			width = band.width
			break
		}
	}
	return (previous+9999)/10000*10000 + width*10000
}

func (e *Engine) advance(at time.Time) {
	available, occupied := e.Book.Cash, len(e.Book.Positions)
	for symbol, p := range e.pending {
		if !at.Before(p.Due.Add(time.Minute)) {
			delete(e.pending, symbol)
			if e.Book.Positions[symbol].Quantity == 0 {
				e.Decisions[symbol] = "next_minute_no_fill"
			} else {
				e.Decisions[symbol] = "partial_fill_remainder_expired"
			}
			continue
		}
		if p.Remaining > 0 {
			available -= p.Cap * p.Remaining
			if e.Book.Positions[symbol].Quantity == 0 {
				occupied++
			}
		}
	}
	allocated, slots := int64(0), 0
	for _, s := range e.Plan.Candidates {
		p, ok := e.pending[s]
		if !ok || at.Before(p.Due) || p.Cap > 0 {
			continue
		}
		reason := "entry_budget_or_inventory"
		if e.initEquity >= 0 && e.carriedPositionsKnown() && occupied < 10 && slots < p.SlotsAtObservation && e.Book.Positions[s].Quantity == 0 {
			cap := reservePrice(e.Plan.PriorClose[s])
			budget := min(available, p.CashAtObservation-allocated)
			qty := min(1000, e.initEquity/10/(p.Observed*lot), budget/(cap*lot)) * lot
			if qty > 0 {
				p.Cap, p.Remaining = cap, qty
				e.pending[s] = p
				available -= cap * qty
				allocated += cap * qty
				occupied++
				slots++
				e.Decisions[s] = "entry_reserved"
				continue
			}
		}
		delete(e.pending, s)
		e.Decisions[s] = reason
	}
	if m := at.Truncate(time.Minute); !m.Equal(e.minute) {
		e.minute, e.minuteCash, e.minuteSlots = m, available, 10-occupied
	}
}

func (e *Engine) Apply(sequence uint64, f Frame, q *Quote) error {
	day := Day(e.Plan.Session)
	if sequence != e.Applied+1 || f.At.Before(e.Last) || f.At.Before(day.Add(8*time.Hour+45*time.Minute)) || f.At.After(day.Add(930*time.Minute+30*time.Second)) {
		return ErrInput
	}
	if f.Kind == "quote" {
		if q == nil || !e.Watches(q.Symbol) || f.Received.IsZero() || f.Received.After(f.At) || !q.Received.Equal(f.Received) {
			return ErrInput
		}
	} else if f.Kind != "tick" || q != nil || !f.Received.IsZero() {
		return ErrInput
	}
	e.Last, e.Applied = f.At, sequence
	e.advance(f.At)
	if q != nil {
		e.QuoteFrames++
		if q.TradeValid && !q.Source.Before(day.Add(540*time.Minute)) && !q.Source.After(q.Received) && f.At.Sub(q.Source) <= 5*time.Second {
			e.MarketFrames++
		}
		e.onQuote(f.At, *q, day)
	}
	return nil
}

func (e *Engine) Finish() Report {
	for _, symbol := range e.Plan.Candidates {
		switch e.Decisions[symbol] {
		case "":
			e.Decisions[symbol] = "opening_unobserved"
		case "opening_observed", "entry_reserved":
			e.Decisions[symbol] = "entry_window_unfinished"
		case "entry_partially_filled":
			e.Decisions[symbol] = "partial_fill_remainder_expired"
		}
	}
	for symbol, h := range e.Book.Positions {
		if reason := e.Decisions[symbol]; e.Plan.Session >= h.Due && (reason == "" || reason == "opening_unobserved") {
			e.Decisions[symbol] = "exit_auction_unobserved"
		}
	}
	return e.Report
}
