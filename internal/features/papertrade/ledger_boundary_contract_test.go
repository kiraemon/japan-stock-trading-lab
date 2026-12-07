package papertrade

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiraemon/japan-stock-trading-lab/internal/marketdata"
	"github.com/kiraemon/japan-stock-trading-lab/internal/strategy"
)

func openSyntheticPositionForReconciliation(t *testing.T) *Simulator {
	t.Helper()
	s, err := New(strategy.Long)
	if err != nil {
		t.Fatal(err)
	}
	open := event("open", "open_intent", "entry", 0)
	open.Quantity = 100
	apply(t, s, open)
	fill := event("entry_fill", "fill", "entry", 1)
	fill.CumulativeFilled, fill.AveragePrice = 100, 100*marketdata.PriceScale
	apply(t, s, fill)
	return s
}

func TestNonterminalCloseReconciliationPreservesTheReservedQuantity(t *testing.T) {
	s := openSyntheticPositionForReconciliation(t)
	if result := s.Apply(event("cancel_completed_entry", "cancel_requested", "entry", 2)); result.Accepted || result.Reason != "terminal_order" {
		t.Fatalf("completed entry was cancelable: %+v", result)
	}
	closeOrder := event("close", "close_intent", "exit", 3)
	closeOrder.Quantity = 60
	apply(t, s, closeOrder)
	apply(t, s, event("uncertain", "transport_unknown", "exit", 4))
	for _, kind := range []string{"cancel_requested", "rejected"} {
		result := s.Apply(event("unknown_"+kind, kind, "exit", 5))
		if result.Accepted || result.Reason != "unknown_order_needs_reconciliation" {
			t.Fatalf("%s bypassed reconciliation: %+v", kind, result)
		}
	}
	check := func(s *Simulator, open, reserved int64) {
		t.Helper()
		got := s.Snapshot()
		if !got.Halted || !got.PositionKnown || got.ReconcileRequired || got.CleanFinish ||
			got.OpenQuantity != open || got.ActiveOrders != 1 || got.RemainingQuantity != reserved {
			t.Fatalf("incorrect restored exposure or reservation: %+v", got)
		}
	}
	working := event("working", "reconciled", "exit", 6)
	working.ResolvedState, working.ObservedPosition = "working", 100
	apply(t, s, working)
	s = restored(t, s)
	check(s, 100, 60)
	apply(t, s, event("uncertain_again", "transport_unknown", "exit", 7))
	partial := event("partial", "reconciled", "exit", 8)
	partial.ResolvedState, partial.CumulativeFilled, partial.AveragePrice, partial.ObservedPosition = "partially_filled", 20, 100*marketdata.PriceScale, 80
	apply(t, s, partial)
	s = restored(t, s)
	check(s, 80, 40)
	overlap := event("extra", "close_intent", "another_exit", 9)
	overlap.Quantity = 41
	if out := s.Apply(overlap); out.Accepted || out.Reason != "close_exceeds_unreserved_position" {
		t.Fatalf("existing close reservation was spent again: %+v", out)
	}
	check(restored(t, s), 80, 40)
}

func TestLateCloseFillCannotTakeTheLedgerBelowZero(t *testing.T) {
	s := openSyntheticPositionForReconciliation(t)
	first := event("first", "close_intent", "old_exit", 2)
	first.Quantity = 100
	apply(t, s, first)
	apply(t, s, event("cancel", "cancel_requested", "old_exit", 3))
	apply(t, s, event("canceled", "canceled", "old_exit", 4))
	next := event("next", "close_intent", "current_exit", 5)
	next.Quantity = 95
	apply(t, s, next)
	filled := event("next_fill", "fill", "current_exit", 6)
	filled.CumulativeFilled, filled.AveragePrice = 95, 100*marketdata.PriceScale
	apply(t, s, filled)
	before := s.Snapshot()
	late := event("late", "fill", "old_exit", 7)
	late.CumulativeFilled, late.AveragePrice = 20, 100*marketdata.PriceScale
	if out := s.Apply(late); out.Accepted || out.Reason != "close_fill_exceeds_position" {
		t.Fatalf("late close exceeded exposure: %+v", out)
	}
	after := restored(t, s).Snapshot()
	if after.OpenQuantity != 5 || after.PositionKnown || !after.ReconcileRequired || !after.Halted || !slices.Equal(before.Orders, after.Orders) {
		t.Fatalf("uncertain close changed committed quantities: %+v", after)
	}
}

func TestSimulatorValidatesEventIdentityAndQuantityBeforeChangingOrders(t *testing.T) {
	s, err := New(strategy.Long)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		event  Event
		reason string
	}{
		{event("invalid event id", "stop", "", 0), "invalid_event_or_capacity"},
		{Event{ID: "missing_time", Kind: "stop"}, "invalid_event_or_capacity"},
		{Event{ID: "year_zero", Kind: "stop", At: time.Date(0, 1, 1, 0, 0, 0, 0, time.UTC)}, "invalid_event_or_capacity"},
		{Event{ID: "future_year", Kind: "stop", At: time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)}, "invalid_event_or_capacity"},
		{event("invalid_order_id", "open_intent", "order with spaces", 0), "invalid_virtual_order_id"},
		{event("zero_quantity", "open_intent", "order", 0), "invalid_synthetic_quantity"},
	} {
		if out := s.Apply(tc.event); out.Accepted || out.Reason != tc.reason {
			t.Fatalf("input %q returned %+v, want %s", tc.event.ID, out, tc.reason)
		}
	}
	got := restored(t, s).Snapshot()
	if got.OpenQuantity != 0 || got.Halted || got.ReconcileRequired || len(got.Orders) != 0 || len(got.Records) != 2 {
		t.Fatalf("invalid events altered the order book: %+v", got)
	}
}

func TestRestoreRejectsUnsupportedDirectionAndOversizedCheckpoint(t *testing.T) {
	badDirection, err := json.Marshal(checkpoint{Version: Version, Direction: "unsupported", Events: []Event{}})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		raw  []byte
		want string
	}{
		{badDirection, "合成台帳の方向"},
		{make([]byte, (8<<20)+1), "チェックポイントが大きすぎます"},
	} {
		if simulator, err := Restore(tc.raw); simulator != nil || err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("invalid checkpoint restored (%d bytes): %v", len(tc.raw), err)
		}
	}
}
