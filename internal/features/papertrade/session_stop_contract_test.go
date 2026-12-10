package papertrade

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/kiraemon/japan-stock-trading-lab/internal/marketdata"
	"github.com/kiraemon/japan-stock-trading-lab/internal/strategy"
)

func TestCompletedSessionCannotAcceptAnotherInput(t *testing.T) {
	gate := &sessionTestGate{delivery: MinuteDelivery{Accepted: true, Complete: true}}
	session, at := testQuoteSession(t, gate)
	bar := marketdata.Bar{Start: at.Add(-time.Minute)}
	if out := session.Step(at, SessionInput{Kind: "minute", Bar: &bar}); !out.Accepted {
		t.Fatalf("fixture minute did not complete: %+v", out)
	}
	before := session.Snapshot()
	if !before.Complete || before.Halted || !before.Final.CleanFinish {
		t.Fatalf("fixture did not complete flat: %+v", before)
	}
	out := session.Step(at.Add(time.Second), SessionInput{Kind: "fault", Fault: "source_disconnected"})
	if out.Accepted || out.Reason != "session_complete" || !reflect.DeepEqual(session.Snapshot(), before) {
		t.Fatalf("completed session mutated when handling another event: %+v", out)
	}
}

func TestExplicitStrategyStopDoesNotCreateSyntheticOrder(t *testing.T) {
	gate := &sessionTestGate{}
	session, at := testQuoteSession(t, gate)
	const reason = "fixture_strategy_cannot_continue"
	gate.delivery = MinuteDelivery{Accepted: true, Decision: &strategy.Decision{
		At: at, Boundary: 100 * marketdata.PriceScale, Stop: true, Reason: reason,
	}}
	bar := marketdata.Bar{Start: at.Add(-time.Minute)}
	out := session.Step(at, SessionInput{Kind: "minute", Bar: &bar})
	state := session.Snapshot()
	if out.Accepted || out.Reason != reason || !state.Halted || state.Complete ||
		state.Signal == nil || state.Signal.Decision.Reason != reason || len(state.Final.Orders) != 0 ||
		len(state.Final.Records) != 1 || state.Final.Records[0].Event.Kind != "stop" {
		t.Fatalf("strategy stop did not preserve its reason in the session and ledger: %+v, %+v", out, state)
	}
}

func TestQuoteFillRejectedByLedgerCannotReportExecution(t *testing.T) {
	ledger, exec, at := quotedLedger(t, strategy.Long)
	quote := quoteFixture(at.Add(time.Second), 40)
	if out := ledger.Apply(Event{ID: "later-ack", At: at.Add(2 * time.Second), Kind: "accepted", OrderID: "entry"}); !out.Accepted {
		t.Fatalf("later fixture event was rejected: %+v", out)
	}
	fill := exec.TryFill("entry", quote.ReceivedAt, quote)
	state := ledger.Snapshot()
	last := state.Records[len(state.Records)-1]
	if fill.Filled || fill.Reason != "ledger_fill_rejected" || fill.Delta != 0 || fill.Cumulative != 0 ||
		state.OpenQuantity != 0 || state.PositionKnown || !state.ReconcileRequired ||
		last.Outcome.Accepted || last.Outcome.Reason != "event_time_reversed" {
		t.Fatalf("rejected fill was treated as execution: %+v, %+v", fill, state)
	}
}

func TestQuoteRunnerRejectsIncompleteDependencies(t *testing.T) {
	session, at := testQuoteSession(t, &sessionTestGate{})
	clockCalled := false
	state, err := RunQuoteSession(t.Context(), session, nil, make(chan time.Time),
		func() time.Time {
			clockCalled = true
			return at
		},
		func(SessionState) error {
			t.Fatal("runner attempted persistence with no input channel")
			return nil
		})
	if err == nil || clockCalled || state.Version != "" || len(session.Snapshot().Final.Records) != 0 {
		t.Fatalf("invalid runner entry performed work: %+v, %v, clock called=%t", state, err, clockCalled)
	}
}

type cancelOnSelectContext struct {
	context.Context
	cancel context.CancelFunc
}

func (c cancelOnSelectContext) Done() <-chan struct{} {
	c.cancel()
	return c.Context.Done()
}

func TestQuoteRunnerPersistsCancellationWhenIdle(t *testing.T) {
	session, at := testQuoteSession(t, &sessionTestGate{})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var saved []SessionState
	state, err := RunQuoteSession(cancelOnSelectContext{ctx, cancel}, session,
		make(chan SessionInput), make(chan time.Time), func() time.Time { return at },
		func(state SessionState) error {
			saved = append(saved, state)
			return nil
		})
	if !errors.Is(err, context.Canceled) || state.StopReason != "context_canceled" ||
		!state.Halted || len(saved) != 1 || !reflect.DeepEqual(saved[0], state) ||
		len(state.Final.Records) != 1 || state.Final.Records[0].Event.Kind != "stop" {
		t.Fatalf("idle cancellation did not persist exactly one terminal snapshot: %+v, %v, saved=%d", state, err, len(saved))
	}
}

func TestLateVirtualFillPreservesUnknownStatusUntilExplicitReconciliation(t *testing.T) {
	ledger, _, at := quotedLedger(t, strategy.Long)
	events := []Event{
		{ID: "transport-result", At: at.Add(time.Second), Kind: "transport_unknown", OrderID: "entry"},
		{ID: "late-fill", At: at.Add(2 * time.Second), Kind: "fill", OrderID: "entry",
			CumulativeFilled: 40, AveragePrice: 100 * marketdata.PriceScale},
	}
	for _, event := range events {
		if out := ledger.Apply(event); !out.Accepted {
			t.Fatalf("%s did not reach the ledger: %+v", event.Kind, out)
		}
	}
	state := ledger.Snapshot()
	if state.PositionKnown || !state.ReconcileRequired || state.OpenQuantity != 40 ||
		len(state.Orders) != 1 || state.Orders[0].State != "unknown" {
		t.Fatalf("late fill incorrectly resolved an unknown order: %+v", state)
	}
	now := at.Add(3 * time.Second)
	reconcile := Event{
		ID: "ambiguous-reconciliation", At: now, Kind: "reconciled", OrderID: "entry", ResolvedState: "unknown",
		CumulativeFilled: 40, AveragePrice: 100 * marketdata.PriceScale, ObservedPosition: 40,
	}
	if out := ledger.Apply(reconcile); out.Accepted || out.Reason != "invalid_reconciliation" {
		t.Fatalf("an unresolved status was accepted as reconciliation: %+v", out)
	}
	reconcile.ID, reconcile.ResolvedState = "confirmed-reconciliation", "canceled"
	if out := ledger.Apply(reconcile); !out.Accepted {
		t.Fatalf("validated reconciliation was rejected: %+v", out)
	}
	state = ledger.Snapshot()
	if !state.Halted || !state.PositionKnown || state.ReconcileRequired || state.OpenQuantity != 40 ||
		state.Orders[0].State != "canceled" {
		t.Fatalf("reconciliation did not preserve the position and halt: %+v", state)
	}
}
