package papertrade

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/kiraemon/japan-stock-trading-lab/internal/marketdata"
	"github.com/kiraemon/japan-stock-trading-lab/internal/strategy"
)

func TestRecoveryConstructorDiscardsPartiallyInitializedLedger(t *testing.T) {
	fault := errors.New("synthetic ledger initialization failure")
	result, err := startRecoveryDemo(func(ledger *Simulator) error {
		intent := syntheticIntent("entry-intent", "open_intent", "entry", 0, 100)
		if snapshot := ledger.Snapshot(); snapshot.Direction != strategy.Long || len(snapshot.Orders) != 0 {
			t.Fatalf("unexpected recovery ledger before seeding: %+v", snapshot)
		}
		if outcome := ledger.Apply(intent); !outcome.Accepted {
			t.Fatalf("cannot establish partial ledger: %+v", outcome)
		}
		return fault
	})
	if result != nil || !errors.Is(err, fault) {
		t.Fatalf("failed fixture exported its partial ledger: ledger=%v, err=%v", result, err)
	}
}

func TestPaperDemoDetectsUnexpectedlyAcceptedRetryAfterRestore(t *testing.T) {
	replaced := false
	report, err := demoWithCheckpoint(t.Context(), (*Simulator).Checkpoint, func(raw []byte) (*Simulator, error) {
		ledger, err := Restore(raw)
		if err != nil {
			return nil, err
		}
		if !replaced && !ledger.Snapshot().PositionKnown {
			replaced = true
			return New(strategy.Long)
		}
		return ledger, nil
	})
	if err != nil || !replaced {
		t.Fatalf("failed to exercise an incorrect restore: replaced=%t, err=%v", replaced, err)
	}
	for _, testCase := range report.Cases {
		if testCase.Name != "unknown_is_not_flat" {
			continue
		}
		for _, record := range testCase.Final.Records {
			if record.Event.ID == "retry" && record.Outcome.Accepted && !testCase.Passed && testCase.CheckpointVerified {
				return
			}
		}
		t.Fatalf("a repeat entry after restoration was certified: %+v", testCase)
	}
	t.Fatal("the unknown-order case was missing")
}

func TestSessionExitKeepsExistingIntentAndSkipsFlatLedger(t *testing.T) {
	gate := &sessionTestGate{}
	session, at := testQuoteSession(t, gate)
	if !session.exit(at, "flat") || !session.Snapshot().ExitIntentAt.IsZero() || len(session.Snapshot().Final.Records) != 0 {
		t.Fatal("a flat session created a close intent")
	}

	bar := marketdata.Bar{Start: at.Add(-time.Minute)}
	gate.delivery = MinuteDelivery{Accepted: true, Decision: &strategy.Decision{
		Accepted: true, At: at, Boundary: 100 * marketdata.PriceScale,
	}}
	if result := session.Step(at, SessionInput{Kind: "minute", ReceivedAt: at, Bar: &bar}); !result.Accepted {
		t.Fatalf("could not start the synthetic entry: %+v", result)
	}
	quote := quoteFixture(at.Add(time.Second), 40)
	if result := session.Step(quote.ReceivedAt, SessionInput{Kind: "quote", Quote: &quote}); result.Fill == nil || result.Fill.Delta != 40 {
		t.Fatalf("could not produce the synthetic partial fill: %+v", result)
	}
	now := quote.ReceivedAt.Add(time.Second)
	if !session.exit(now, "first_exit") {
		t.Fatal("could not create the initial exit")
	}
	before := session.Snapshot()
	if !session.exit(now.Add(time.Second), "duplicate_exit") {
		t.Fatal("duplicate exit returned failure")
	}
	after := session.Snapshot()
	if !after.ExitIntentAt.Equal(now) || after.ExitReason != "first_exit" || after.Final.OpenQuantity != 40 ||
		!slices.Equal(before.Final.Orders, after.Final.Orders) || !slices.Equal(before.Final.Records, after.Final.Records) {
		t.Fatalf("duplicate exit changed the position or close intent: %+v", after)
	}
}

func TestUnstoppedRecoveryStillValidatesRequestBeforeRejectingState(t *testing.T) {
	ledger, err := New(strategy.Long)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ledger.ApplyRecovery(RecoveryRequest{ID: "invalid-action", Kind: "unsupported"})
	if !errors.Is(err, errRecoveryKind) || got.Accepted || len(ledger.Snapshot().Records) != 0 {
		t.Fatalf("invalid operation reached an unstopped ledger: %+v, %v", got, err)
	}
}
