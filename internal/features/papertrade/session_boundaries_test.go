package papertrade

import (
	"slices"
	"testing"
	"time"

	"github.com/kiraemon/japan-stock-trading-lab/internal/marketdata"
	"github.com/kiraemon/japan-stock-trading-lab/internal/strategy"
)

func TestExitTimeoutPreservesTheOutstandingCloseAtTheExactDeadline(t *testing.T) {
	const date = "2026-06-22"
	decisionAt := marketdata.Clock(date, 9, 16)
	gate := &sessionTestGate{delivery: MinuteDelivery{Accepted: true,
		Decision: &strategy.Decision{At: decisionAt, Accepted: true, Boundary: 100 * marketdata.PriceScale}}}
	config := SessionConfig{Date: date, Symbol: "0000@1", Environment: "test", Origin: "synthetic", Direction: strategy.Long}
	session, err := NewQuoteSession(config, "fixture", gate, shortHoldTestExit{})
	if err != nil {
		t.Fatal(err)
	}
	bar := marketdata.Bar{Start: decisionAt.Add(-time.Minute)}
	if out := session.Step(decisionAt, SessionInput{Kind: "minute", ReceivedAt: decisionAt, Bar: &bar}); !out.Accepted {
		t.Fatalf("entry decision rejected: %+v", out)
	}
	entryQuote := quoteFixture(decisionAt.Add(time.Second), 40)
	if out := session.Step(entryQuote.ReceivedAt, SessionInput{Kind: "quote", Quote: &entryQuote}); out.Fill == nil || out.Fill.Delta != 40 {
		t.Fatalf("partial entry was not filled: %+v", out)
	}
	closeAt := entryQuote.ReceivedAt.Add(5 * time.Second)
	if out := session.Step(closeAt, SessionInput{Kind: "tick"}); !out.Accepted || !session.Snapshot().ExitIntentAt.Equal(closeAt) {
		t.Fatalf("exit intent was not sent at the hold boundary: %+v", out)
	}
	deadline := closeAt.Add(SyntheticEntryTTLSeconds * time.Second)
	if out := session.Step(deadline.Add(-time.Nanosecond), SessionInput{Kind: "tick"}); !out.Accepted || session.Snapshot().Halted {
		t.Fatalf("exit stopped before the deadline: %+v", out)
	}
	before := session.Snapshot()
	closingQuote := quoteFixture(deadline.Add(-100*time.Millisecond), 40)
	if out := session.Step(deadline, SessionInput{Kind: "quote", Quote: &closingQuote}); out.Accepted || out.Fill != nil || out.Reason != "exit_fill_timeout" {
		t.Fatalf("quote at the deadline bypassed the stop: %+v", out)
	}
	state := session.Snapshot()
	if !state.Halted || state.Complete || state.Final.OpenQuantity != 40 || state.Final.ActiveOrders != 1 ||
		state.Final.RemainingQuantity != 40 || state.Final.CleanFinish || !slices.Equal(before.Final.Orders, state.Final.Orders) {
		t.Fatalf("timeout changed the outstanding order: %+v", state)
	}
	restored(t, session.ledger)
}

type rejectingSessionClockGate struct{ sessionTestGate }

func (*rejectingSessionClockGate) Tick(time.Time) MinuteDelivery {
	return MinuteDelivery{Reason: "missing_closed_minute"}
}

func TestSessionStopsOnRejectedObservationTimeAndMalformedInput(t *testing.T) {
	for _, tc := range []struct {
		name, reason string
		input        SessionInput
		change       func(time.Time) time.Time
	}{
		{"missing_clock", "observation_clock_reversed_or_invalid", SessionInput{Kind: "tick"}, func(time.Time) time.Time { return time.Time{} }},
		{"before_open", "observation_clock_reversed_or_invalid", SessionInput{Kind: "tick"}, func(at time.Time) time.Time { return at.Add(-time.Hour) }},
		{"missing_minute_payload", "invalid_session_input", SessionInput{Kind: "minute"}, nil},
		{"missing_quote_payload", "invalid_session_input", SessionInput{Kind: "quote"}, nil},
		{"unknown_input", "invalid_session_input", SessionInput{Kind: "unsupported"}, nil},
		{"unknown_ack_without_order", "execution_unknown_without_working_order", SessionInput{Kind: "fault", Fault: "execution_unknown"}, nil},
		{"known_authentication_loss", "authentication_lost", SessionInput{Kind: "fault", Fault: "authentication_lost"}, nil},
		{"unknown_fault", "unknown_source_failure", SessionInput{Kind: "fault", Fault: "unexpected"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			session, now := testQuoteSession(t, &sessionTestGate{})
			if tc.change != nil {
				now = tc.change(now)
			}
			if out := session.Step(now, tc.input); out.Accepted || out.Reason != tc.reason {
				t.Fatalf("rejected input returned %+v, want %s", out, tc.reason)
			}
			if state := session.Snapshot(); !state.Halted || state.Complete || state.Observed != 0 || state.Signal != nil || len(state.Final.Orders) != 0 {
				t.Fatalf("invalid input reached the ledger: %+v", state)
			}
		})
	}
}

func TestMinuteGateCanStopAtTheTimerOrDeduplicateACompletedBar(t *testing.T) {
	t.Run("timer_checks_absence", func(t *testing.T) {
		fixture, at := testQuoteSession(t, &sessionTestGate{})
		session, err := NewQuoteSession(fixture.Snapshot().Config, "fixture", &rejectingSessionClockGate{}, sessionTestExit{})
		if err != nil {
			t.Fatal(err)
		}
		if result := session.Step(at, SessionInput{Kind: "tick"}); result.Reason != "missing_closed_minute" || !session.Snapshot().Halted {
			t.Fatalf("timer missed the gate stop: %+v", result)
		}
	})
	t.Run("minute_duplicate_never_creates_a_second_order", func(t *testing.T) {
		gate := &sessionTestGate{}
		session, at := testQuoteSession(t, gate)
		decision := &strategy.Decision{At: at, Accepted: true, Boundary: 100 * marketdata.PriceScale}
		gate.delivery = MinuteDelivery{Accepted: true, Decision: decision}
		bar := marketdata.Bar{Start: at.Add(-time.Minute)}
		input := SessionInput{Kind: "minute", ReceivedAt: at, Bar: &bar}
		if result := session.Step(at, input); !result.Accepted {
			t.Fatal(result)
		}
		gate.delivery = MinuteDelivery{Accepted: true, Duplicate: true}
		if result := session.Step(at.Add(time.Second), input); !result.Accepted || !result.Duplicate {
			t.Fatalf("duplicate delivery did not stay a duplicate: %+v", result)
		}
		state := session.Snapshot()
		if state.Observed != 1 || len(state.Final.Orders) != 1 || len(state.Final.Records) != 2 || state.Signal == nil {
			t.Fatalf("the minute was processed twice: %+v", state)
		}
	})
}
