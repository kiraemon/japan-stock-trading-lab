package backtest

import (
	"errors"
	"strings"
	"testing"

	"github.com/kiraemon/japan-stock-trading-lab/internal/marketdata"
	"github.com/kiraemon/japan-stock-trading-lab/internal/strategy/r001"
)

func TestBacktestScannerFailureDoesNotPublishPriceOrCostResults(t *testing.T) {
	for _, stage := range []string{"initialization", "observation"} {
		t.Run(stage, func(t *testing.T) {
			input := Synthetic(r001.Long)
			fault := errors.New("synthetic scanner initialization failed")
			got, err := runWithScanner(t.Context(), input, r001.Long, r001.A, nil,
				func(_ string, direction r001.Direction, variant r001.Variant) (*r001.Scanner, error) {
					if stage == "initialization" {
						return nil, fault
					}
					return r001.NewScanner("2026-06-01", direction, variant)
				})
			if err == nil || len(got.Days) != 0 || len(got.Costs) != 0 || len(got.BaselineCosts) != 0 {
				t.Fatalf("failed scanner published results: %+v, err=%v", got, err)
			}
			if stage == "initialization" && !errors.Is(err, fault) ||
				stage == "observation" && !strings.Contains(err.Error(), "シグナル入力の順序") {
				t.Fatalf("unexpected %s failure: %v", stage, err)
			}
		})
	}
}

func TestMissingMaximumHoldPriceDoesNotSettleTheTrade(t *testing.T) {
	d := Synthetic(r001.Long)
	deadline := marketdata.Clock(d.Days[0].Date, 9, 36)
	bars := d.Days[0].Bars
	for i, bar := range bars {
		if bar.Start.Equal(deadline) {
			d.Days[0].Bars = append(bars[:i:i], bars[i+1:]...)
			break
		}
	}
	r, err := Run(t.Context(), d, r001.Long)
	if err != nil || len(r.Days) != 1 || r.Days[0].Status != "unevaluable" ||
		r.Days[0].CandidateAt == nil || r.Days[0].Trade != nil ||
		len(r.Days[0].Reasons) != 1 || r.Days[0].Reasons[0] != "exit:required_minute_missing" {
		t.Fatalf("missing maximum-hold price produced a trade: %+v, err=%v", r.Days, err)
	}
}
