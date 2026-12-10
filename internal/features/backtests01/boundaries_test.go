package backtests01

import (
	"context"
	"math/big"
	"slices"
	"strings"
	"testing"

	"github.com/kiraemon/japan-stock-trading-lab/internal/marketdata"
	"github.com/kiraemon/japan-stock-trading-lab/internal/strategy/s01"
)

func TestTurnoverDiagnosisKeepsReconciliationBeforeReplay(t *testing.T) {
	ctx := context.Background()
	d, daily, opening := jqFixture(false)
	d.Source.Format = marketdata.JQuantsTurnoverJoinedFormat
	turnover := new(big.Rat)
	for i := range d.Days[0].Bars {
		bar := &d.Days[0].Bars[i]
		amount := big.NewRat(bar.Close**bar.Volume, marketdata.PriceScale)
		bar.TurnoverJPY = amount.RatString()
		turnover.Add(turnover, amount)
	}
	daily.Turnover = turnover.RatString()
	r, err := DiagnoseTurnoverJQuants(ctx, d, daily.Date, daily, opening, 100, "1")
	if err != nil || r.Diagnostic == nil || r.Diagnostic.TurnoverMatch == nil ||
		!*r.Diagnostic.TurnoverMatch || r.Status != "traded" || r.Trade == nil ||
		r.TradingEligible || r.QualityPromoted || r.StrategyAdopted {
		t.Fatalf("matching turnover did not produce a diagnostic-only replay: %+v, %v", r, err)
	}

	daily.Turnover = turnover.Add(turnover, big.NewRat(1, 1)).RatString()
	r, err = DiagnoseTurnoverJQuants(ctx, d, daily.Date, daily, opening, 100, "1")
	if err != nil || r.Diagnostic == nil || !r.Diagnostic.DailyMatch ||
		r.Diagnostic.TurnoverMatch == nil || *r.Diagnostic.TurnoverMatch ||
		r.Status != "unevaluable" || r.Decision != nil || r.Trade != nil ||
		!slices.Contains(r.Reasons, "same_provider_daily_turnover_mismatch") {
		t.Fatalf("turnover mismatch reached replay: %+v, %v", r, err)
	}

	ctx, cancel := context.WithCancel(ctx)
	cancel()
	if r, err := DiagnoseTurnoverJQuants(ctx, d, daily.Date, daily, opening, 100, "1"); err == nil || r.Trade != nil {
		t.Fatalf("cancelled reconciliation produced a replay: %+v, %v", r, err)
	}
}

func TestReplayRejectsUnavailableDayAndImpossibleStop(t *testing.T) {
	ctx := context.Background()
	d, opening := fixture(false)
	r, err := Run(ctx, d, "2026-07-01", opening, 100)
	if err != nil || r.Status != "unevaluable" || r.Decision != nil || r.Trade != nil ||
		!slices.Equal(r.Reasons, []string{"day_missing"}) {
		t.Fatalf("missing date used data from another session: %+v, %v", r, err)
	}

	date := d.Days[0].Date
	r, err = Run(ctx, d, date, opening, 1120)
	if err != nil || r.Status != "unevaluable" || r.Decision == nil || r.Trade != nil ||
		!slices.Equal(r.Reasons, []string{"stop_price_out_of_range"}) {
		t.Fatalf("entry whose stop would be zero was replayed: %+v, %v", r, err)
	}
}

func TestExitSimulationStopsOnCancellation(t *testing.T) {
	d, opening := fixture(false)
	day := d.Days[0]
	decision, err := s01.FirstBreakout(context.Background(), day.Date, opening, day.Bars)
	if err != nil || decision.Status != "candidate" {
		t.Fatalf("fixture did not create an entry candidate: %+v, %v", decision, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	trade, reason, err := execute(ctx, day.Bars, decision, 100)
	if err == nil || !strings.Contains(err.Error(), "仮想退出を中断") || trade != nil || reason != "" {
		t.Fatalf("cancelled execution yielded exit evidence: %+v, %q, %v", trade, reason, err)
	}
}
