package researchbook

import (
	"context"
	"strings"
	"testing"
)

func TestConditionalSORScenarioKeepsNoTradeAndUnavailableSeparate(t *testing.T) {
	a := testTrade("0000@1", 1, 6, 5000, 5050)
	sessions := []string{a.Date}
	s := standard()
	s.Commission = "sor_conditional_zero"
	cases := []Case{
		a,
		{Date: a.Date, Symbol: "0001@1", Rank: 2, Status: "no_trade", Common: true},
		{Date: a.Date, Symbol: "0002@1", Rank: 3, Status: "unevaluable"},
	}
	r, err := Run(t.Context(), cases, sessions, sessions, s)
	if err != nil || r.Cases != 3 || r.NoTrade != 1 || r.Unevaluable != 1 ||
		r.Executed != 1 || len(r.Ledger) != 1 || r.Commission != "0" || r.Gross != "5000" ||
		r.Net != "4461" || r.EndEquity != "404461" || r.Ledger[0].Costs.EntryBudget != "300539" ||
		r.TradingEligible || r.BorrowingVerified {
		t.Fatalf("unexpected zero-commission model result: %+v, %v", r, err)
	}
}

func TestBookRejectsInvalidCalendarDuplicateRanksAndUnrecognizedClock(t *testing.T) {
	a := testTrade("0000@1", 1, 6, 5000, 5050)
	b := testTrade("0001@1", 1, 7, 5000, 5050)
	for _, tc := range []struct {
		name  string
		all   []string
		cases []Case
	}{
		{"non-session date", []string{"2026-06-28", a.Date}, []Case{a}},
		{"calendar order", []string{a.Date, "2026-06-29"}, []Case{a}},
		{"duplicate calendar date", []string{a.Date, a.Date}, []Case{a}},
		{"duplicate same-day rank with different entries", []string{a.Date}, []Case{a, b}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := Run(t.Context(), tc.cases, tc.all, []string{a.Date}, standard())
			if err == nil || r.Executed != 0 || len(r.Ledger) != 0 || r.EndEquity != "" {
				t.Fatalf("invalid book inputs yielded a settled result: %+v, %v", r, err)
			}
		})
	}
	if r, err := RunTimedMorning(t.Context(), []Case{a}, []string{a.Date}, []string{a.Date}, standard(), "custom"); err == nil || !strings.Contains(err.Error(), "価格再生時刻") || len(r.Ledger) != 0 {
		t.Fatalf("unrecognized replay clock admitted: %+v, %v", r, err)
	}
}

type cancelAtAccounting struct {
	context.Context
	cancel context.CancelFunc
	checks int
}

func (c *cancelAtAccounting) Err() error {
	c.checks++
	// After the single case has been validated, cancel before evaluating it
	// against equity or creating a ledger entry.
	if c.checks == 2 {
		c.cancel()
	}
	return c.Context.Err()
}

func TestBookCancellationAfterValidationDoesNotCreateLedgerEntry(t *testing.T) {
	a := testTrade("0000@1", 1, 6, 5000, 5050)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	controlled := &cancelAtAccounting{Context: ctx, cancel: cancel}
	r, err := Run(controlled, []Case{a}, []string{a.Date}, []string{a.Date}, standard())
	if err == nil || !strings.Contains(err.Error(), "研究ブックを中断") || r.Cases != 1 ||
		r.Candidates != 0 || len(r.Ledger) != 0 || r.EndEquity != "" {
		t.Fatalf("canceled book produced a settled result: %+v, %v", r, err)
	}
}

func TestBookOrdersSameInstantByDailyRankAndAllowsRankReuseAcrossDates(t *testing.T) {
	first := testTrade("0001@1", 1, 6, 5000, 5050)
	busy := testTrade("0000@1", 2, 6, 5000, 5050)
	next := testTrade("0002@1", 1, 6, 5000, 5050)
	next.Date = "2026-07-01"
	next.Trade.EntryAt = next.Trade.EntryAt.AddDate(0, 0, 1)
	next.Trade.ExitAt = next.Trade.ExitAt.AddDate(0, 0, 1)
	dates := []string{first.Date, next.Date}
	got, err := Run(t.Context(), []Case{next, busy, first}, dates, dates, standard())
	if err != nil || got.Executed != 2 || got.Busy != 1 || len(got.Ledger) != 3 ||
		got.Ledger[0].Symbol != first.Symbol || got.Ledger[1].Symbol != busy.Symbol ||
		got.Ledger[1].Status != "skipped_busy" || got.Ledger[2].Symbol != next.Symbol {
		t.Fatalf("date/rank ordering changed: %+v, %v", got, err)
	}
}
