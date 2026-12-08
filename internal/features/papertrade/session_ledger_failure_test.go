package papertrade

import (
	"slices"
	"testing"
	"time"

	"github.com/kiraemon/japan-stock-trading-lab/internal/marketdata"
	"github.com/kiraemon/japan-stock-trading-lab/internal/strategy"
)

type sessionCloseTestExit struct{ sessionTestExit }

func (sessionCloseTestExit) OnClose(int64, int64) string { return "fixture_close_crossed" }

func TestSessionLedgerRejectionStopsBeforeAnotherOrderOrFill(t *testing.T) {
	for _, tc := range []struct {
		name, trigger, event, reason string
		afterReject                  []string
		openQuantity                 int64
	}{
		{"entry intent rejected", "entry", "open_intent", "ledger_entry_rejected", []string{"open_intent", "stop"}, 0},
		{"entry acknowledgement rejected", "entry", "accepted", "ledger_entry_rejected", []string{"accepted", "stop"}, 0},
		{"entry expiry cancel request rejected", "expiry", "cancel_requested", "ledger_cancel_rejected", []string{"cancel_requested", "stop"}, 0},
		{"entry expiry cancel completion rejected", "expiry", "canceled", "ledger_cancel_rejected", []string{"canceled", "stop"}, 0},
		{"timer exit cannot cancel entry", "timer", "cancel_requested", "ledger_exit_rejected", []string{"cancel_requested", "stop"}, 40},
		{"timer exit intent rejected", "timer", "close_intent", "ledger_exit_rejected", []string{"close_intent", "stop"}, 40},
		{"bar exit acknowledgement rejected", "bar", "accepted", "ledger_exit_rejected", []string{"accepted", "stop"}, 40},
		{"unknown transport status rejected", "unknown", "transport_unknown", "execution_unknown_without_working_order", []string{"transport_unknown", "stop"}, 0},
		{"stop rejected", "stop", "stop", "ledger_stop_rejected", []string{"stop"}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gate := &sessionTestGate{}
			session, at := testQuoteSession(t, gate)
			bar := marketdata.Bar{Start: at.Add(-time.Minute)}
			gate.delivery = MinuteDelivery{Accepted: true, Decision: &strategy.Decision{
				At: at, Accepted: true, Boundary: 100 * marketdata.PriceScale,
			}}
			input := SessionInput{Kind: "minute", ReceivedAt: at, Bar: &bar}
			if tc.trigger != "entry" && tc.trigger != "stop" {
				if result := session.Step(at, input); !result.Accepted {
					t.Fatalf("setup could not open the entry: %+v", result)
				}
			}
			now := at
			if tc.trigger == "timer" || tc.trigger == "bar" {
				entryQuote := quoteFixture(at.Add(time.Second), 40)
				if result := session.Step(entryQuote.ReceivedAt, SessionInput{Kind: "quote", Quote: &entryQuote}); result.Fill == nil || result.Fill.Delta != 40 {
					t.Fatalf("setup could not fill part of the entry: %+v", result)
				}
			}
			switch tc.trigger {
			case "expiry":
				now, input = at.Add(SyntheticEntryTTLSeconds*time.Second), SessionInput{Kind: "tick"}
			case "timer":
				session.policy = shortHoldTestExit{}
				now, input = session.Snapshot().FirstFillAt.Add(5*time.Second), SessionInput{Kind: "tick"}
			case "bar":
				session.policy = sessionCloseTestExit{}
				gate.delivery = MinuteDelivery{Accepted: true}
				bar = marketdata.Bar{Start: at}
				now = at.Add(time.Minute)
				input = SessionInput{Kind: "minute", ReceivedAt: now, Bar: &bar}
			case "unknown":
				now, input = at.Add(time.Second), SessionInput{Kind: "fault", Fault: "execution_unknown"}
			case "stop":
				input = SessionInput{Kind: "fault", Fault: "storage_failure"}
			}
			var attempted []string
			rejected := false
			session.applyEvent = func(e Event) Outcome {
				if rejected {
					attempted = append(attempted, e.Kind)
				}
				if !rejected && e.Kind == tc.event {
					rejected = true
					attempted = append(attempted, e.Kind)
					return Outcome{Reason: "synthetic ledger rejected event"}
				}
				return session.ledger.Apply(e)
			}
			result := session.Step(now, input)
			if result.Accepted || result.Fill != nil || result.Reason != tc.reason || !slices.Equal(attempted, tc.afterReject) {
				t.Fatalf("session continued after a rejected event: %+v, attempted=%v", result, attempted)
			}
			stopped := session.Snapshot()
			if !stopped.Halted || stopped.Complete || stopped.Final.OpenQuantity != tc.openQuantity {
				t.Fatalf("stop lost exposure or certified completion: %+v", stopped)
			}
			q := quoteFixture(now.Add(time.Second), 100)
			result = session.Step(q.ReceivedAt, SessionInput{Kind: "quote", Quote: &q})
			if result.Accepted || result.Fill != nil || result.Reason != tc.reason ||
				!slices.Equal(attempted, tc.afterReject) || len(session.Snapshot().Final.Records) != len(stopped.Final.Records) {
				t.Fatalf("later quote mutated the stopped ledger: %+v, attempted=%v", result, attempted)
			}
			restored(t, session.ledger)
		})
	}
}
