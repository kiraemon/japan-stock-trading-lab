package papertrade

import (
	"slices"
	"testing"
	"time"

	"github.com/kiraemon/japan-stock-trading-lab/internal/marketdata"
	"github.com/kiraemon/japan-stock-trading-lab/internal/strategy"
)

func TestRecoveryRejectsEvidenceForAnUnresolvedOrDifferentOrder(t *testing.T) {
	s, err := StartRecoveryDemo()
	if err != nil {
		t.Fatal(err)
	}
	s = restored(t, s)
	before := s.Snapshot()
	remaining := int64(30)
	requests := []struct {
		request RecoveryRequest
		reason  string
	}{
		{RecoveryRequest{ID: "unknown-fill", Kind: "repeat_fill", FillEventID: "pending-fill"}, "processed_fill_not_found"},
		{RecoveryRequest{ID: "not-a-fill", Kind: "repeat_fill", FillEventID: "exit-accepted"}, "processed_fill_not_found"},
		{RecoveryRequest{ID: "wrong-order", Kind: "reconcile", OrderID: "entry", ResolvedState: "filled", ObservedPosition: &remaining}, "unknown_close_and_terminal_result_required"},
		{RecoveryRequest{ID: "still-working", Kind: "reconcile", OrderID: "exit", ResolvedState: "partially_filled", ObservedPosition: &remaining}, "unknown_close_and_terminal_result_required"},
		{RecoveryRequest{ID: "no-balance", Kind: "reconcile", OrderID: "exit", ResolvedState: "canceled"}, "observed_position_required"},
		{RecoveryRequest{ID: "unresolved-close", Kind: "close", Quantity: 1}, "reconciliation_required"},
	}
	for _, tc := range requests {
		t.Run(tc.request.ID, func(t *testing.T) {
			out, err := s.ApplyRecovery(tc.request)
			if err != nil || out.Accepted || out.Fill != nil || out.Reason != tc.reason {
				t.Fatalf("outcome=%+v err=%v", out, err)
			}
			state := s.Snapshot()
			if state.OpenQuantity != 60 || !state.Halted || state.PositionKnown || !state.ReconcileRequired ||
				!slices.Equal(state.Orders, before.Orders) || !slices.Equal(state.Records, before.Records) {
				t.Fatalf("rejected recovery changed the stopped ledger: %+v", state)
			}
		})
	}
}

func TestRecoveryClosePreservesHaltAndRespectsOutstandingOrders(t *testing.T) {
	s, err := StartRecoveryDemo()
	if err != nil {
		t.Fatal(err)
	}
	remaining := int64(30)
	applyRequest := func(request RecoveryRequest) RecoveryResult {
		t.Helper()
		out, err := s.ApplyRecovery(request)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	confirmed := applyRequest(RecoveryRequest{ID: "observed", Kind: "reconcile", OrderID: "exit",
		CumulativeFilled: 70, AveragePrice: 99 * marketdata.PriceScale, ResolvedState: "canceled",
		ObservedPosition: &remaining})
	if !confirmed.Accepted {
		t.Fatalf("reconciliation failed: %+v", confirmed)
	}

	at := s.lastAt.Add(time.Second)
	apply(t, s, Event{ID: "separate-close", Kind: "close_intent", OrderID: "existing", At: at, Quantity: 5})
	apply(t, s, Event{ID: "accepted-existing", Kind: "accepted", OrderID: "existing", At: at})
	quote := recoveryQuote(at.Add(time.Second), 30)
	if fill := NewQuoteExecution(s).TryFill("existing", quote.ReceivedAt, quote); fill.Filled || fill.Reason != "ledger_halted_or_unknown" {
		t.Fatalf("ordinary execution filled a halted order: %+v", fill)
	}
	if out := applyRequest(RecoveryRequest{ID: "blocked-close", Kind: "close", Quantity: 1}); out.Accepted || out.Reason != "recovery_has_active_orders" {
		t.Fatalf("recovery added a second close while an order remained active: %+v", out)
	}
	if state := s.Snapshot(); state.OpenQuantity != 30 || state.ActiveOrders != 1 || len(state.Orders) != 3 {
		t.Fatalf("blocked close changed the available quantity or orders: %+v", state)
	}
	apply(t, s, Event{ID: "cancel-existing", Kind: "cancel_requested", OrderID: "existing", At: at})
	apply(t, s, Event{ID: "canceled-existing", Kind: "canceled", OrderID: "existing", At: at})
	if out := applyRequest(RecoveryRequest{ID: "oversize", Kind: "close", Quantity: 31}); out.Accepted || out.Reason != "close_exceeds_unreserved_position" {
		t.Fatalf("recovery allowed more than the reconciled balance: %+v", out)
	}
	out := applyRequest(RecoveryRequest{ID: "close-30", Kind: "close", Quantity: 30})
	if !out.Accepted || out.Fill == nil || !out.Fill.Filled || out.Fill.Delta != 30 || out.Fill.Price != 99*marketdata.PriceScale {
		t.Fatalf("explicit close did not fill on the synthetic bid: %+v", out)
	}
	if state := s.Snapshot(); state.OpenQuantity != 0 || !state.CleanFinish || !state.Halted || state.ActiveOrders != 0 {
		t.Fatalf("recovery failed to finish flat while halted: %+v", state)
	}
	if out := applyRequest(RecoveryRequest{ID: "reopen", Kind: "open", Quantity: 100}); out.Accepted || out.Reason != "new_entry_blocked" {
		t.Fatalf("flat recovery lifted the entry halt: %+v", out)
	}
	restored(t, s)
}

func TestRecoveryCannotActOnAnUnstoppedLedger(t *testing.T) {
	s, err := New(strategy.Long)
	if err != nil {
		t.Fatal(err)
	}
	out, err := s.ApplyRecovery(RecoveryRequest{ID: "unhalted", Kind: "open", Quantity: 100})
	if err == nil || out.Accepted || len(s.Snapshot().Records) != 0 {
		t.Fatalf("unstopped ledger accepted a recovery operation: %+v err=%v", out, err)
	}
}
