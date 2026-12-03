package papertrade

import (
	"slices"
	"testing"

	"github.com/kiraemon/japan-stock-trading-lab/internal/marketdata"
	"github.com/kiraemon/japan-stock-trading-lab/internal/strategy"
)

func TestConflictingOrderEventsKeepExposureAndRequireReconciliation(t *testing.T) {
	price := int64(100 * marketdata.PriceScale)
	for _, tc := range []struct {
		name, reason string
		change       func(*Event)
	}{
		{"reversed_clock", "event_time_reversed", func(e *Event) { e.At = event("", "", "", 0).At }},
		{"conflicting_intent_quantity", "intent_id_conflict", func(e *Event) { e.Kind, e.Quantity = "open_intent", 99 }},
		{"missing_order", "unknown_virtual_order", func(e *Event) { e.OrderID = "other" }},
		{"same_fill_different_price", "same_quantity_price_conflict", func(e *Event) { e.AveragePrice++ }},
		{"unsolicited_cancel", "unexpected_cancel_confirmation", func(e *Event) { e.Kind = "canceled" }},
		{"rejection_after_fill", "reject_after_fill", func(e *Event) { e.Kind = "rejected" }},
		{"unsupported_event", "unknown_event_kind", func(e *Event) { e.Kind = "unknown-kind" }},
		{"terminal_quantity_mismatch", "invalid_reconciliation", func(e *Event) {
			e.Kind, e.ResolvedState, e.ObservedPosition = "reconciled", "filled", 40
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := New(strategy.Long)
			if err != nil {
				t.Fatal(err)
			}
			intent := event("entry", "open_intent", "open", 0)
			intent.Quantity = 100
			apply(t, s, intent)
			fill := event("fill", "fill", "open", 1)
			fill.CumulativeFilled, fill.AveragePrice = 40, price
			apply(t, s, fill)
			before := s.Snapshot()
			invalid := fill
			invalid.ID = "invalid"
			tc.change(&invalid)
			if out := s.Apply(invalid); out.Accepted || out.Reason != tc.reason {
				t.Fatalf("conflicting event = %+v, want %s", out, tc.reason)
			}
			state := restored(t, s).Snapshot()
			if state.OpenQuantity != before.OpenQuantity || state.RemainingQuantity != before.RemainingQuantity ||
				!slices.Equal(state.Orders, before.Orders) || !state.Halted || state.PositionKnown || !state.ReconcileRequired || state.CleanFinish {
				t.Fatalf("conflicting event changed quantities or was treated as reconciled: %+v", state)
			}
		})
	}
}

func TestReconciliationStaysRequiredUntilBothUnknownClosesAreResolved(t *testing.T) {
	s, err := New(strategy.Long)
	if err != nil {
		t.Fatal(err)
	}
	price := int64(100 * marketdata.PriceScale)
	entry := event("enter", "open_intent", "entry", 0)
	entry.Quantity = 100
	apply(t, s, entry)
	fill := event("entry_fill", "fill", "entry", 1)
	fill.CumulativeFilled, fill.AveragePrice = 100, price
	apply(t, s, fill)
	first, second := event("first_close", "close_intent", "first", 2), event("second_close", "close_intent", "second", 3)
	first.Quantity, second.Quantity = 40, 60
	apply(t, s, first)
	apply(t, s, second)
	apply(t, s, event("first_unknown", "transport_unknown", "first", 4))
	apply(t, s, event("second_unknown", "transport_unknown", "second", 5))
	firstResult := event("first_result", "reconciled", "first", 6)
	firstResult.ResolvedState, firstResult.CumulativeFilled, firstResult.AveragePrice, firstResult.ObservedPosition = "filled", 40, price, 60
	apply(t, s, firstResult)
	s = restored(t, s)
	if state := s.Snapshot(); state.PositionKnown || !state.ReconcileRequired || state.OpenQuantity != 60 || state.ActiveOrders != 1 {
		t.Fatalf("resolving only one close incorrectly established the position: %+v", state)
	}
	secondResult := event("second_result", "reconciled", "second", 7)
	secondResult.ResolvedState, secondResult.ObservedPosition = "rejected", 60
	apply(t, s, secondResult)
	if state := restored(t, s).Snapshot(); !state.PositionKnown || state.ReconcileRequired || !state.Halted || state.OpenQuantity != 60 || state.ActiveOrders != 0 {
		t.Fatalf("reconciling the remaining close did not preserve the stopped position: %+v", state)
	}
}
