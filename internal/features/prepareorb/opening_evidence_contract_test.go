package prepareorb

import (
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/kiraemon/japan-stock-trading-lab/internal/marketdata"
)

func TestTurnoverOpeningRetainsFixedVolumeWindowAndProvenance(t *testing.T) {
	d, date, previous := providerFixture()
	d.Days[0].Bars = d.Days[0].Bars[3:]
	d.Days[14].Bars = d.Days[14].Bars[1:]
	legacy, err := CheckWithPolicy(t.Context(), d, date, previous, JQuantsPrefixPolicy)
	if err != nil || !legacy.CalculationAvailable {
		t.Fatalf("the reference calculation did not run: %+v, %v", legacy, err)
	}
	if _, err := CheckTurnoverJQuants(t.Context(), d, date, previous); err == nil {
		t.Fatal("a source without turnover used the turnover input contract")
	}
	d.Source.Format = marketdata.JQuantsTurnoverJoinedFormat
	for i := range d.Days {
		for j := range d.Days[i].Bars {
			b := &d.Days[i].Bars[j]
			b.TurnoverJPY = strconv.FormatInt(b.Open*(*b.Volume)/marketdata.PriceScale, 10)
		}
	}
	report, err := CheckTurnoverJQuants(t.Context(), d, date, previous)
	legacy.Source.Format = d.Source.Format
	if err != nil || !reflect.DeepEqual(report, legacy) || report.QualityPromoted || report.TradingEligible {
		t.Fatalf("turnover changed the diagnostic or promoted its eligibility: %+v, %v", report, err)
	}
	d.Days[14].Bars[0].TurnoverJPY = ""
	if invalid, err := CheckTurnoverJQuants(t.Context(), d, date, previous); err == nil || invalid.CalculationAvailable {
		t.Fatalf("invalid turnover reached opening calculation: %+v, %v", invalid, err)
	}
}

func TestNoTradingVolumeCannotCertifyMissingOpeningAsZero(t *testing.T) {
	d, date, previous, daily := pastVolumeFixture()
	daily[0].Volume = 0
	daily[0].HasTrades = false
	evidence, err := BuildPriorZeroVolumeEvidence(t.Context(), d, daily)
	if err != nil {
		t.Fatal(err)
	}
	r, err := CheckWithPriorZeroVolume(t.Context(), d, date, previous, evidence)
	if err != nil || r.CalculationAvailable || len(r.PriorZeroEvidence) != 0 ||
		len(r.PriorZeroUnavailable) != 1 || r.PriorZeroUnavailable[0].Date != previous[0] ||
		!slices.Contains(r.PriorZeroUnavailable[0].Reasons, "daily_reference_without_positive_trading_volume") {
		t.Fatalf("missing opening did not preserve the missing-volume reason: %+v, %v", r, err)
	}
	if _, err := CheckWithPriorZeroVolume(t.Context(), d, date, previous[1:], evidence); err == nil {
		t.Fatal("an incomplete reference window supplied a result")
	}
}

func TestPriorZeroEvidenceRejectsNonSessionDateFromDailyReconciliation(t *testing.T) {
	d, _, _, daily := pastVolumeFixture()
	const sunday = "2026-05-31"
	d.Days[0].Date = sunday
	d.Days[0].Bars[0].Start = marketdata.Clock(sunday, 9, 6)
	daily[0].Date = sunday
	evidence, err := BuildPriorZeroVolumeEvidence(t.Context(), d, daily)
	if err == nil || !strings.Contains(err.Error(), "営業日") || evidence.days != nil || evidence.rejected != nil {
		t.Fatalf("non-session input returned usable prior evidence: %+v, %v", evidence, err)
	}
}
