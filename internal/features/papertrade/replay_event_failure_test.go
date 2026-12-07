package papertrade

import (
	"context"
	"strings"
	"testing"

	"github.com/kiraemon/japan-stock-trading-lab/internal/features/backtest"
	"github.com/kiraemon/japan-stock-trading-lab/internal/marketdata"
	"github.com/kiraemon/japan-stock-trading-lab/internal/strategy/r001"
)

func TestReplayRejectsFailedLedgerEventsWithoutReportingAnIncompleteDay(t *testing.T) {
	for _, tc := range []struct {
		name, kind, order string
		model             FillModel
		variant           r001.Variant
		change            func(*marketdata.Day)
	}{
		{"entry intent", "open_intent", "entry", FullFill, r001.A, nil},
		{"entry acknowledgment", "accepted", "entry", FullFill, r001.A, nil},
		{"entry fill", "fill", "entry", FullFill, r001.A, nil},
		{"unknown entry", "transport_unknown", "entry", UnknownFill, r001.A, nil},
		{"entry cancellation request", "cancel_requested", "entry", PartialFill, r001.A, nil},
		{"entry cancellation confirmation", "canceled", "entry", PartialFill, r001.A, nil},
		{"exit intent", "close_intent", "exit", FullFill, r001.A, nil},
		{"exit acknowledgment", "accepted", "exit", FullFill, r001.A, nil},
		{"exit fill", "fill", "exit", FullFill, r001.A, nil},
		{"unverified day stop", "stop", "", FullFill, r001.A, func(day *marketdata.Day) {
			day.Issues = []string{"synthetic quality pending"}
		}},
		{"missing minute stop", "stop", "", FullFill, r001.A, func(day *marketdata.Day) {
			day.Bars = day.Bars[:17]
		}},
		{"unverified bar stop", "stop", "", FullFill, r001.A, func(day *marketdata.Day) {
			day.Bars[17].Issues = []string{"synthetic unfinished bar"}
		}},
		{"unavailable volume stop", "stop", "", FullFill, r001.B, func(day *marketdata.Day) {
			day.Bars[15].Volume = nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := backtest.Synthetic(r001.Long)
			if tc.change != nil {
				tc.change(&d.Days[0])
			}
			var rejected bool
			report, err := replayWithEventSink(t.Context(), d, r001.Long, tc.variant, tc.model, func(s *Simulator, event Event) Outcome {
				if rejected {
					t.Fatalf("failed event was followed by another event: %+v", event)
				}
				if event.Kind == tc.kind && event.OrderID == tc.order {
					rejected = true
					return Outcome{Reason: "synthetic rejected event"}
				}
				result := s.Apply(event)
				if !result.Accepted {
					t.Fatalf("unexpected rejection before injected failure: %+v, %+v", event, result)
				}
				return result
			})
			if !rejected || err == nil || !strings.Contains(err.Error(), "合成イベントが拒否") ||
				len(report.Days) != 0 || report.ForwardTest || report.LiveSubmissionCapability {
				t.Fatalf("failed ledger produced a completed result: %+v, %v; injected=%v", report, err, rejected)
			}
		})
	}
}

func TestReplayCancellationBetweenIntentAndNextOpenPreventsAnyFill(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var events []string
	d := backtest.Synthetic(r001.Long)
	report, err := replayWithEventSink(ctx, d, r001.Long, r001.A, FullFill, func(s *Simulator, event Event) Outcome {
		events = append(events, event.Kind)
		out := s.Apply(event)
		if event.Kind == "accepted" && event.OrderID == "entry" {
			cancel()
		}
		return out
	})
	if err == nil || !strings.Contains(err.Error(), "中断") || len(report.Days) != 0 ||
		len(events) != 2 || events[0] != "open_intent" || events[1] != "accepted" {
		t.Fatalf("cancelled replay continued through next-open processing: events=%v report=%+v error=%v", events, report, err)
	}
}
