package papertrade

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiraemon/japan-stock-trading-lab/internal/marketdata"
	"github.com/kiraemon/japan-stock-trading-lab/internal/strategy"
)

func TestRecoveryFixtureStopsAtRejectedEventOrUnexpectedFill(t *testing.T) {
	for _, tc := range []struct {
		stage, reason string
		attempts      []string
		openQuantity  int64
	}{
		{"entry-accepted", "合成注文を台帳に記録できません", []string{"entry-intent", "entry-accepted"}, 0},
		{"fixture-fill", "最初の仮想決済を記録できません", []string{"entry-intent", "entry-accepted", "entry-fill", "exit-intent", "exit-accepted", "fixture-fill"}, 100},
		{"exit-unknown", "合成停止を台帳に記録できません", []string{"entry-intent", "entry-accepted", "entry-fill", "exit-intent", "exit-accepted", "fixture-fill", "exit-unknown"}, 60},
	} {
		t.Run(tc.stage, func(t *testing.T) {
			s, err := New(strategy.Long)
			if err != nil {
				t.Fatal(err)
			}
			var actions []string
			executor := NewQuoteExecution(s)
			err = seedRecoveryDemo(s, func(e Event) Outcome {
				actions = append(actions, e.ID)
				if tc.stage == e.ID {
					return Outcome{Reason: "synthetic event rejection"}
				}
				return s.Apply(e)
			}, func(id string, at time.Time, quote marketdata.Quote) QuoteFill {
				actions = append(actions, "fixture-fill")
				if tc.stage == "fixture-fill" {
					return QuoteFill{Filled: true, Delta: 39}
				}
				return executor.TryFill(id, at, quote)
			})
			if err == nil || err.Error() != tc.reason || !slices.Equal(actions, tc.attempts) {
				t.Fatalf("fixture continued after failure: %v, %v", actions, err)
			}
			if state := s.Snapshot(); state.Halted || state.OpenQuantity != tc.openQuantity {
				t.Fatalf("incomplete fixture reported an incorrect position or halt: %+v", state)
			}
		})
	}
}

func TestRecoveryCloseNeverClaimsARejectedAcknowledgementOrMissingFill(t *testing.T) {
	for _, tc := range []struct {
		stage, reason string
		calls         []string
	}{
		{"accepted", "復旧時の仮想決済を受理できません", []string{"close_intent", "accepted"}},
		{"fill", "復旧時の合成気配で指定数量を決済できません", []string{"close_intent", "accepted", "fill"}},
	} {
		t.Run(tc.stage, func(t *testing.T) {
			s, err := StartRecoveryDemo()
			if err != nil {
				t.Fatal(err)
			}
			const remaining = 30
			observed := int64(remaining)
			r, err := s.ApplyRecovery(RecoveryRequest{ID: "observed", Kind: "reconcile", OrderID: "exit",
				CumulativeFilled: 70, AveragePrice: 99 * marketdata.PriceScale, ResolvedState: "canceled",
				ObservedPosition: &observed})
			if err != nil || !r.Accepted {
				t.Fatalf("fixture reconciliation failed: %+v, %v", r, err)
			}
			var calls []string
			at := s.lastAt.Add(time.Second)
			r, err = s.closeDuringRecoveryWith(at, remaining, func(e Event) Outcome {
				calls = append(calls, e.Kind)
				if tc.stage == e.Kind {
					return Outcome{Reason: "synthetic acknowledgement rejection"}
				}
				return s.Apply(e)
			}, func(_ string, _ time.Time, _ marketdata.Quote, allowHalted bool) QuoteFill {
				calls = append(calls, "fill")
				if !allowHalted {
					t.Fatal("explicit recovery did not use the recovery-only fill path")
				}
				return QuoteFill{Reason: "synthetic quote unavailable"}
			})
			if err == nil || err.Error() != tc.reason || r.Accepted || r.Fill != nil || !slices.Equal(calls, tc.calls) {
				t.Fatalf("incomplete virtual close was certified: %+v, calls=%v, err=%v", r, calls, err)
			}
			if state := s.Snapshot(); !state.Halted || state.OpenQuantity != remaining || state.CleanFinish {
				t.Fatalf("failed virtual close changed the confirmed position: %+v", state)
			}
			restored(t, s)
		})
	}
}

func TestRecoveryRejectsInvalidRequestBeforeMutatingStoppedLedger(t *testing.T) {
	s, err := StartRecoveryDemo()
	if err != nil {
		t.Fatal(err)
	}
	before := s.Snapshot()
	for _, tc := range []struct {
		request RecoveryRequest
		reason  string
	}{
		{RecoveryRequest{Kind: "close", Quantity: 1}, "一意のID"},
		{RecoveryRequest{ID: "unknown-kind", Kind: "unsupported"}, "reconcile / repeat_fill / open / close"},
	} {
		result, err := s.ApplyRecovery(tc.request)
		after := s.Snapshot()
		if err == nil || !strings.Contains(err.Error(), tc.reason) || result.Accepted || result.Fill != nil ||
			!slices.Equal(after.Records, before.Records) || !slices.Equal(after.Orders, before.Orders) {
			t.Fatalf("invalid request reached the ledger: %+v, %v", result, err)
		}
	}
}
