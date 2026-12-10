package backtest

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/kiraemon/japan-stock-trading-lab/internal/strategy/r001"
)

func TestDiagnosticCannotProceedWithInvalidPricesOrUnserializableSource(t *testing.T) {
	for _, tc := range []struct{ name, want string }{
		{"invalid prices", "OHLC"},
		{"CSV timestamp outside JSON range", "出典ハッシュ"},
		{"history timestamp outside JSON range", "出典ハッシュ"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			csv, history := diagnosticFixture(r001.Long)
			outsideJSONRange := time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
			switch tc.name {
			case "invalid prices":
				csv.Days[0].Bars[0].High = csv.Days[0].Bars[0].Low - 1
			case "CSV timestamp outside JSON range":
				csv.Source.ReceivedAt = outsideJSONRange
			case "history timestamp outside JSON range":
				history.Source.ReceivedAt = outsideJSONRange
			}
			r, err := Diagnose(t.Context(), csv, history, r001.Long)
			if err == nil || !strings.Contains(err.Error(), tc.want) || len(r.Days) != 0 || r.Diagnostic != nil {
				t.Fatalf("an invalid input produced a diagnostic: %+v, %v", r, err)
			}
		})
	}
}

type cancelDuringMinuteComparison struct {
	context.Context
	cancel context.CancelFunc
	checks int
}

func (c *cancelDuringMinuteComparison) Err() error {
	c.checks++
	// The day gate and the first minute pass before cancellation during
	// comparison, even though the inputs are otherwise eligible.
	if c.checks == 3 {
		c.cancel()
	}
	return c.Context.Err()
}

func TestDiagnosticCancellationDuringComparisonPublishesNoPartialDay(t *testing.T) {
	csv, history := diagnosticFixture(r001.Short)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	controlled := &cancelDuringMinuteComparison{Context: ctx, cancel: cancel}
	r, err := Diagnose(controlled, csv, history, r001.Short)
	if err == nil || err.Error() != "価格パターン診断を中断しました" || ctx.Err() != context.Canceled ||
		controlled.checks != 3 || len(r.Days) != 0 || r.Diagnostic != nil {
		t.Fatalf("mid-comparison cancellation leaked a partial result: %+v, %v, checks=%d", r, err, controlled.checks)
	}
}
