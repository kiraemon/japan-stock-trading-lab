package marketdata

import (
	"context"
	"encoding/json"
	"testing"
)

func TestCalendarRequiresCanonicalRequestedMonth(t *testing.T) {
	raw, err := json.Marshal(calendarFixture())
	if err != nil {
		t.Fatal(err)
	}
	for _, month := range []string{"2026-6", "2026-13", "2026-06-01", ""} {
		t.Run(month, func(t *testing.T) {
			sessions, err := JQuantsSessions(raw, month)
			if err == nil || len(sessions) != 0 {
				t.Fatalf("invalid requested month returned %v, %v", sessions, err)
			}
		})
	}
}

func TestTurnoverRequiresReducedFractionEvenAtExactPrice(t *testing.T) {
	volume := int64(20)
	price := int64(PriceScale / 2)
	if !ValidTurnover("10", &volume, price, price) {
		t.Fatal("the canonical amount within the exact price range was rejected")
	}
	if ValidTurnover("20/2", &volume, price, price) {
		t.Fatal("an equivalent noncanonical amount was accepted")
	}
}

func TestTurnoverContractKeepsLegacyAndPreCutoverDataSeparate(t *testing.T) {
	t.Run("legacy cannot carry exclusions", func(t *testing.T) {
		d, _ := windowFixture()
		d.ExcludedRows = []SourceExclusion{
			{Date: "2024-11-01", Rows: 1, Reason: "session_before_supported_20241105"},
		}
		if err := Validate(d); err == nil {
			t.Fatal("legacy data carried a turnover source exclusion")
		}
	})
	t.Run("legacy cannot carry auction turnover", func(t *testing.T) {
		d, _ := windowFixture()
		d.Days[0].Events[0].TurnoverJPY = "103/20"
		if err := Validate(d); err == nil {
			t.Fatal("legacy data carried a turnover amount on an auction")
		}
	})
	t.Run("unsupported day cannot contain turnover bars", func(t *testing.T) {
		d, _ := turnoverWindowFixture()
		d.Days[0].Date = "2024-11-01"
		for i := range d.Days[0].Bars {
			bar := &d.Days[0].Bars[i]
			bar.Start = Clock(d.Days[0].Date, bar.Start.Hour(), bar.Start.Minute())
		}
		d.Days[0].Events = nil
		if err := Validate(d); err == nil {
			t.Fatal("a day before the supported turnover session was accepted")
		}
	})
}

func TestDailyReconciliationRequiresCompleteAggregation(t *testing.T) {
	d, daily := windowFixture()
	day := d.Days[0]
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if matched, err := jquantsDailyMatch(ctx, day, daily); matched || err == nil {
		t.Fatalf("canceled reconciliation returned match=%v error=%v", matched, err)
	}
	day.Bars, day.Events = nil, nil
	if matched, err := jquantsDailyMatch(context.Background(), day, daily); matched || err != nil {
		t.Fatalf("empty reconciliation returned match=%v error=%v", matched, err)
	}
}
