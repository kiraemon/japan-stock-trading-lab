package streamsignals_test

import (
	"context"
	"testing"

	"github.com/kiraemon/japan-stock-trading-lab/internal/features/backtest"
	"github.com/kiraemon/japan-stock-trading-lab/internal/features/streamsignals"
	"github.com/kiraemon/japan-stock-trading-lab/internal/marketdata"
	"github.com/kiraemon/japan-stock-trading-lab/internal/strategy/r001"
)

func TestStreamDemoRejectsUnsupportedSourcesAndInvalidFixtures(t *testing.T) {
	for _, tc := range []struct {
		name   string
		update func(*marketdata.Dataset)
	}{
		{"observed source", func(d *marketdata.Dataset) { d.Origin = "observed" }},
		{"unsupported symbol", func(d *marketdata.Dataset) { d.Symbol = "0001@1" }},
		{"production environment", func(d *marketdata.Dataset) { d.Environment = "production" }},
		{"missing day", func(d *marketdata.Dataset) { d.Days = nil }},
		{"incomplete day", func(d *marketdata.Dataset) { d.Days[0].Bars = d.Days[0].Bars[:110] }},
		{"invalid bar", func(d *marketdata.Dataset) { d.Days[0].Bars[0].Low = 0 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := backtest.Synthetic(r001.Long)
			tc.update(&d)
			inputs, report, err := streamsignals.Demo(t.Context(), d, r001.Long, r001.A)
			if err == nil || len(inputs) != 0 || len(report.Cases) != 0 || report.ExecutionIncluded || report.ForwardTest {
				t.Fatalf("invalid fixture produced replay inputs or results: %d, %+v, %v", len(inputs), report, err)
			}
		})
	}
}

func TestStreamDemoStopsBeforeCasesOnInvalidRuleOrCancellation(t *testing.T) {
	d := backtest.Synthetic(r001.Long)
	if inputs, report, err := streamsignals.Demo(t.Context(), d, r001.Long, "invalid"); err == nil ||
		len(inputs) != 0 || len(report.Cases) != 0 {
		t.Fatalf("unsupported rule returned replay inputs or results: %d, %+v, %v", len(inputs), report, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if inputs, report, err := streamsignals.Demo(ctx, d, r001.Long, r001.A); err == nil ||
		len(inputs) != 0 || len(report.Cases) != 0 {
		t.Fatalf("canceled demo returned replay inputs or results: %d, %+v, %v", len(inputs), report, err)
	}
}
