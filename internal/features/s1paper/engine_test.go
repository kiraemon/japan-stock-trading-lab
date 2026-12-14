package s1paper

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

const candidate = "TEST@1"
const priceUnit = 10_000

func plan() Plan {
	return Plan{
		Version: Version, Session: "2027-01-08", Prior: "2027-01-07", ExitOn: "2027-01-15",
		HoldingSessions: []string{"2027-01-08", "2027-01-12", "2027-01-13", "2027-01-14", "2027-01-15"},
		Candidates:      []string{candidate}, PriorClose: map[string]int64{candidate: 1000 * priceUnit},
		EvidenceSHA: strings.Repeat("a", 64), SealedAt: Day("2027-01-08").Add(8 * time.Hour),
	}
}

func clock(p Plan, hour, minute, second int) time.Time {
	return Day(p.Session).Add(time.Duration(hour*3600+minute*60+second) * time.Second)
}

func TestPlanValidation(t *testing.T) {
	if err := plan().Validate(); err != nil {
		t.Fatal(err)
	}
	tests := map[string]func(*Plan){
		"version":          func(p *Plan) { p.Version = "other" },
		"session":          func(p *Plan) { p.Session = "2027-02-29" },
		"prior":            func(p *Plan) { p.Prior = p.Session },
		"evidence":         func(p *Plan) { p.EvidenceSHA = "x" },
		"premature seal":   func(p *Plan) { p.SealedAt = clock(*p, 0, 59, 59) },
		"late seal":        func(p *Plan) { p.SealedAt = clock(*p, 8, 45, 0) },
		"seal other day":   func(p *Plan) { p.SealedAt = p.SealedAt.AddDate(0, 0, 1) },
		"duplicate day":    func(p *Plan) { p.HoldingSessions[2] = p.HoldingSessions[1] },
		"calendar length":  func(p *Plan) { p.HoldingSessions = p.HoldingSessions[:4] },
		"wrong first day":  func(p *Plan) { p.HoldingSessions[0] = p.Prior },
		"wrong fifth day":  func(p *Plan) { p.ExitOn = p.HoldingSessions[3] },
		"duplicate symbol": func(p *Plan) { p.Candidates = append(p.Candidates, candidate) },
		"wrong symbol":     func(p *Plan) { p.Candidates = []string{"TEST@2"} },
		"no prior close":   func(p *Plan) { p.PriorClose = map[string]int64{"STUB@1": priceUnit} },
		"bad price":        func(p *Plan) { p.PriorClose["STUB@1"] = -1 },
		"probe has trades": func(p *Plan) { p.Observation = true },
	}
	for name, change := range tests {
		t.Run(name, func(t *testing.T) {
			p := plan()
			change(&p)
			if !errors.Is(p.Validate(), ErrInput) {
				t.Fatalf("accepted invalid plan: %+v", p)
			}
		})
	}
}

func openBook(p Plan, quantity int64) *Book {
	return &Book{Version: Version, Session: p.Prior, Cash: InitialCash - 1000*priceUnit*quantity,
		Positions: map[string]Position{candidate: {
			Quantity: quantity, Cost: 1000 * priceUnit * quantity, Entry: "2026-12-30", Due: p.Session,
		}}}
}

func engine(t *testing.T, p Plan, prior *Book) *Engine {
	t.Helper()
	e, err := New(p, prior)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func quote(p Plan, at time.Time) Quote {
	return Quote{
		Symbol: candidate, Received: at, Source: at, VolumeTime: at,
		Price: 1000 * priceUnit, CumVolume: 1000, TradeValid: true, CountersKnown: true,
		PaperAsk: 1001 * priceUnit, PaperAskQuantity: 1000, AskAt: at, BidAt: at,
		First: 1000 * priceUnit, FirstAt: clock(p, 9, 0, 15), PreviousClose: p.PriorClose[candidate],
		PreviousAt: Day(p.Prior).Add(15*time.Hour + 30*time.Minute), PriceStatus: 1,
	}
}

func observe(t *testing.T, e *Engine, at time.Time, q Quote) {
	t.Helper()
	if err := e.Apply(e.Applied+1, Frame{At: at, Received: q.Received, Kind: "quote"}, &q); err != nil {
		t.Fatal(err)
	}
}

func tick(t *testing.T, e *Engine, at time.Time) {
	t.Helper()
	if err := e.Apply(e.Applied+1, Frame{At: at, Kind: "tick"}, nil); err != nil {
		t.Fatal(err)
	}
}

func TestBuyOnlyInNextMinuteAndConsumeQuoteOnce(t *testing.T) {
	p := plan()
	e := engine(t, p, nil)
	open := clock(p, 9, 0, 15)
	observe(t, e, open, quote(p, open))
	if e.Decisions[candidate] != "opening_observed" || e.EntryFills != 0 {
		t.Fatal(e.Report)
	}
	firstFill := clock(p, 9, 1, 1)
	tick(t, e, firstFill.Add(-time.Second))
	q := quote(p, firstFill)
	q.PaperAskQuantity = 149
	observe(t, e, firstFill, q)
	observe(t, e, firstFill.Add(time.Second), q)
	if e.EntryFills != 1 || e.Book.Positions[candidate].Quantity != 100 || e.Decisions[candidate] != "entry_partially_filled" {
		t.Fatal(e.Report)
	}
	nextFill := firstFill.Add(2 * time.Second)
	observe(t, e, nextFill, quote(p, nextFill))
	r := e.Finish()
	want := Position{Quantity: 500, Cost: 500 * 1001 * priceUnit, Entry: p.Session, Due: p.ExitOn}
	if r.Book.Positions[candidate] != want || r.Book.Cash != InitialCash-want.Cost || r.EntryFills != 2 || r.RealOrders || r.Unresolved() != 0 || r.Decisions[candidate] != "entry_filled" {
		t.Fatal(r)
	}
}

func TestEntryExpiryAndUnfinishedSession(t *testing.T) {
	cases := []struct {
		name, want                 string
		opening, nextMinute, limit bool
		quantity                   int64
	}{
		{"no opening", "opening_unobserved", false, false, false, 0},
		{"stopped after opening", "entry_window_unfinished", true, false, false, 0},
		{"no fill", "next_minute_no_fill", true, true, true, 0},
		{"expired partial", "partial_fill_remainder_expired", true, true, true, 100},
		{"stopped after partial", "partial_fill_remainder_expired", true, true, false, 100},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := plan()
			e := engine(t, p, nil)
			if tc.opening {
				open := clock(p, 9, 0, 15)
				observe(t, e, open, quote(p, open))
			}
			if tc.nextMinute {
				at := clock(p, 9, 1, 0)
				q := quote(p, at)
				q.PaperAskQuantity = tc.quantity
				observe(t, e, at, q)
			}
			if tc.limit {
				tick(t, e, clock(p, 9, 2, 0))
			}
			if r := e.Finish(); r.Decisions[candidate] != tc.want || r.Book.Positions[candidate].Quantity != tc.quantity {
				t.Fatal(r)
			}
		})
	}
}

func TestClosingPrintAndPartialQuantity(t *testing.T) {
	for _, tc := range []struct{ volume, sold int64 }{{1099, 0}, {1150, 100}, {1500, 300}} {
		t.Run(fmt.Sprint(tc.volume), func(t *testing.T) {
			p := plan()
			prior := openBook(p, 300)
			e := engine(t, p, prior)
			pre := clock(p, 15, 25, 0)
			observe(t, e, pre, quote(p, pre))
			auction := clock(p, 15, 30, 0)
			q := quote(p, auction)
			q.CumVolume, q.ChangeStatus = tc.volume, "0061"
			observe(t, e, auction, q)
			observe(t, e, auction.Add(time.Second), q)
			r := e.Finish()
			remaining := int64(300) - tc.sold
			if r.Book.Cash != prior.Cash+tc.sold*q.Price || r.Book.Positions[candidate].Quantity != remaining || prior.Positions[candidate].Quantity != 300 {
				t.Fatal(r)
			}
			if remaining > 0 && r.Unresolved() != 1 || remaining == 0 && r.Unresolved() != 0 {
				t.Fatal(r)
			}
			if tc.sold > 0 && (r.ExitFills != 1 || r.Fills[0].Quantity != tc.sold) {
				t.Fatal(r)
			}
		})
	}
}

func TestPriorMismatchAndBudgetStop(t *testing.T) {
	p := plan()
	prior := openBook(p, 100)
	prior.Cash = 0
	prior.Positions["HOLD@1"] = prior.Positions[candidate]
	delete(prior.Positions, candidate)
	e := engine(t, p, prior)
	if !slices.Equal(e.Symbols(), []string{"HOLD@1", candidate}) || !e.Watches(candidate) || e.EnableZeroCandidateProbe() == nil {
		t.Fatal(e.Symbols())
	}
	at := clock(p, 9, 0, 15)
	q := quote(p, at)
	q.Symbol = "HOLD@1"
	observe(t, e, at, q)
	observe(t, e, at, quote(p, at))
	tick(t, e, clock(p, 9, 1, 0))
	if r := e.Finish(); !r.Book.Positions["HOLD@1"].Frozen || r.Decisions[candidate] != "entry_budget_or_inventory" || r.Decisions["HOLD@1"] != "carry_reference_mismatch" {
		t.Fatal(r)
	}
	e = engine(t, p, nil)
	q = quote(p, at)
	missing := q
	missing.PreviousAt = time.Time{}
	observe(t, e, at, missing)
	if e.Decisions[candidate] != "" {
		t.Fatal(e.Decisions)
	}
	q.PreviousClose++
	observe(t, e, at, q)
	if e.Decisions[candidate] != "prior_close_mismatch" {
		t.Fatal(e.Decisions)
	}
}

func TestOpeningWaitsForCarriedPositionReference(t *testing.T) {
	p := plan()
	p.PriorClose["HOLD@1"] = 1000 * priceUnit
	prior := openBook(p, 100)
	prior.Positions["HOLD@1"] = prior.Positions[candidate]
	delete(prior.Positions, candidate)
	e := engine(t, p, prior)
	at := clock(p, 9, 0, 15)
	observe(t, e, at, quote(p, at))
	tick(t, e, clock(p, 9, 1, 0))
	if r := e.Finish(); r.Decisions[candidate] != "entry_budget_or_inventory" || r.EntryFills != 0 {
		t.Fatal(r)
	}
}

func TestRejectInvalidBookOrEventAndObserveEmptyPlan(t *testing.T) {
	p := plan()
	prior := openBook(p, 101)
	if _, err := New(p, prior); !errors.Is(err, ErrInput) {
		t.Fatalf("accepted an odd lot: %v", err)
	}
	prior.Version = "other"
	if _, err := New(p, prior); !errors.Is(err, ErrInput) {
		t.Fatalf("accepted another version: %v", err)
	}
	bad := p
	bad.SealedAt = time.Time{}
	if _, err := New(bad, nil); !errors.Is(err, ErrInput) {
		t.Fatalf("accepted an unsealed plan: %v", err)
	}
	for i := 0; i < 49; i++ {
		s := fmt.Sprintf("%04d@1", i)
		p.Candidates = append(p.Candidates, s)
		p.PriorClose[s] = priceUnit
	}
	prior = openBook(p, 100)
	prior.Positions["HOLD@1"] = prior.Positions[candidate]
	if _, err := New(p, prior); !errors.Is(err, ErrInput) {
		t.Fatalf("accepted more than 50 subscriptions: %v", err)
	}
	p = plan()
	p.Candidates, p.HoldingSessions, p.PriorClose, p.ExitOn, p.Observation = nil, nil, nil, "", true
	e := engine(t, p, nil)
	if err := e.EnableZeroCandidateProbe(); err != nil {
		t.Fatal(err)
	}
	at := clock(p, 9, 0, 0)
	if e.Apply(2, Frame{At: at, Kind: "tick"}, nil) == nil ||
		e.Apply(1, Frame{At: at, Kind: "quote"}, nil) == nil ||
		e.Apply(1, Frame{At: at, Kind: "unknown"}, nil) == nil {
		t.Fatal("accepted an invalid frame")
	}
	q := quote(p, at)
	q.Symbol = e.Symbols()[0]
	observe(t, e, at, q)
	if r := e.Finish(); r.MarketFrames != 1 || r.EntryFills != 0 || len(r.Book.Positions) != 0 || r.RealOrders {
		t.Fatal(r)
	}
}
