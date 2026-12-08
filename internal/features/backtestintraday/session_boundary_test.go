package backtestintraday

import (
	"strings"
	"testing"

	"github.com/kiraemon/japan-stock-trading-lab/internal/strategy/round3"
)

func TestDiagnosePropagatesInvalidTargetSessionBeforeAnyTrade(t *testing.T) {
	d, previous, refs, _ := fixture()
	const saturday = "2026-07-04"
	current := &d.Days[len(d.Days)-1]
	current.Date = saturday
	for i := range current.Bars {
		current.Bars[i].Start = current.Bars[i].Start.AddDate(0, 0, 4)
	}
	d.Source.ReceivedAt = d.Source.ReceivedAt.AddDate(0, 0, 4)
	refs[len(refs)-1].Date = saturday
	r, err := Diagnose(t.Context(), d, saturday, previous, refs, round3.NoiseRule)
	if err == nil || !strings.Contains(err.Error(), "営業日") || r.Status != "unevaluable" ||
		r.Window.Eligible || len(r.History) != 0 || r.Trade != nil || r.Noise != nil {
		t.Fatalf("target date without a session reached replay: %+v, %v", r, err)
	}
}
