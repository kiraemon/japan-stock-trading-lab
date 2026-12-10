package replaysignals

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/kiraemon/japan-stock-trading-lab/internal/marketdata"
	"github.com/kiraemon/japan-stock-trading-lab/internal/strategy/r001"
)

func TestReplayRejectsUnknownRulesBeforeReadingMinutes(t *testing.T) {
	d := fixture(r001.Long)
	for _, tc := range []struct {
		direction r001.Direction
		variant   r001.Variant
	}{
		{"unknown", r001.A},
		{r001.Long, "unknown"},
	} {
		r, err := Run(t.Context(), d, tc.direction, tc.variant)
		if err == nil || !strings.Contains(err.Error(), "方向・版") || len(r.Days) != 0 {
			t.Fatalf("an unrecognized rule produced a replay: %+v, %v", r, err)
		}
	}
}

func TestReplayRejectsMalformedDatasetBeforeEvaluatingAnyDay(t *testing.T) {
	d := fixture(r001.Long)
	d.PriceScale = 0
	r, err := Run(t.Context(), d, r001.Long, r001.A)
	if err == nil || !strings.Contains(err.Error(), "分足データ") || len(r.Days) != 0 {
		t.Fatalf("an invalid dataset produced replay results: %+v, %v", r, err)
	}
}

func TestReplayDistinguishesBadMinuteFromKnownVolumeRejection(t *testing.T) {
	d := fixture(r001.Long)
	d.Days[0].Bars[16].Issues = []string{"synthetic_unverified"}
	r, err := Run(t.Context(), d, r001.Long, r001.A)
	if err != nil || len(r.Days) != 1 {
		t.Fatalf("quality rejection lost its day: %+v, %v", r, err)
	}
	first := r.Days[0]
	if first.Status != "unevaluable" || first.Observed != 16 || !slices.Equal(first.Reasons, []string{"minute_order_or_quality_invalid"}) ||
		len(first.Events) != 1 || !first.Events[0].Decision.Accepted || r.ExecutionIncluded {
		t.Fatalf("bad minute changed the already observed signal: %+v", first)
	}
	d = fixture(r001.Long)
	volume := int64(149)
	d.Days[0].Bars[15].Volume = &volume
	r, err = Run(t.Context(), d, r001.Long, r001.B)
	if err != nil || len(r.Days) != 1 {
		t.Fatalf("known-volume replay failed: %+v, %v", r, err)
	}
	second := r.Days[0]
	if second.Status != "completed" || second.Observed != 111 || len(second.Reasons) != 0 || len(second.Events) != 1 ||
		second.Events[0].Decision.Accepted || second.Events[0].Decision.Reason != "volume_below_1_5x_previous_5" {
		t.Fatalf("known volume gate was not reported as a regular rejection: %+v", second)
	}
}

type cancelDuringReplay struct {
	context.Context
	cancel context.CancelFunc
	checks int
	after  int
}

func (c *cancelDuringReplay) Err() error {
	c.checks++
	if c.checks > c.after {
		c.cancel()
	}
	return c.Context.Err()
}

func TestReplayCancellationKeepsOnlyCompletedDays(t *testing.T) {
	input := fixture(r001.Long)
	later := fixture(r001.Long).Days[0]
	later.Date = marketdata.Date(later.Bars[0].Start.AddDate(0, 0, 3))
	for i := range later.Bars {
		later.Bars[i].Start = later.Bars[i].Start.AddDate(0, 0, 3)
	}
	input.Days = append(input.Days, later)
	input.Source.ReceivedAt = input.Source.ReceivedAt.AddDate(0, 0, 3)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	// Allow the first day plus initialization and three minutes of the second.
	controlled := &cancelDuringReplay{Context: ctx, cancel: cancel, after: 1 + len(input.Days[0].Bars) + 1 + 3}
	r, err := Run(controlled, input, r001.Long, r001.A)
	if err == nil || !strings.Contains(err.Error(), "中断") || len(r.Days) != 1 ||
		r.Days[0].Date != input.Days[0].Date || r.Days[0].Status != "completed" || r.Days[0].Observed != 111 {
		t.Fatalf("cancellation emitted a partial day or lost the completed day: %+v, %v", r, err)
	}
}
