package prepareorb

import (
	"context"
	"strings"
	"testing"
)

type cancelAfterORBChecks struct {
	context.Context
	cancel context.CancelFunc
	skip   int
}

func (c *cancelAfterORBChecks) Err() error {
	if c.skip == 0 {
		c.cancel()
	} else {
		c.skip--
	}
	return c.Context.Err()
}

func orbContext(t *testing.T, skip int) context.Context {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	return &cancelAfterORBChecks{Context: ctx, cancel: cancel, skip: skip}
}

func TestOpeningCheckCancellationKeepsPartialHistoryUnevaluable(t *testing.T) {
	d, date, previous := providerFixture()
	// Allow the target and one historical opening to be checked.
	got, err := CheckWithPolicy(orbContext(t, 2), d, date, previous, JQuantsPrefixPolicy)
	if err == nil || !strings.Contains(err.Error(), "ORB入力検査を中断") ||
		got.Target.Volume == nil || len(got.Previous) != 1 || got.Previous[0].Date != previous[0] ||
		got.CalculationAvailable || got.RelativeVolume != nil {
		t.Fatalf("partial opening history was treated as a completed check: %+v, %v", got, err)
	}
}

func TestPriorZeroEvidenceDropsPartialScanOnCancellation(t *testing.T) {
	d, _, _, daily := pastVolumeFixture()
	// The first reference is classified before cancellation interrupts the scan.
	daily[0].HasTrades = false
	got, err := BuildPriorZeroVolumeEvidence(orbContext(t, 2), d, daily)
	if err == nil || !strings.Contains(err.Error(), "過去出来高の照合を中断") || got.days != nil || got.rejected != nil {
		t.Fatalf("canceled build leaked partial evidence: %+v, %v", got, err)
	}
}

func TestPriorVolumeCalculationStopsBeforePublishingRatio(t *testing.T) {
	d, date, previous, daily := pastVolumeFixture()
	evidence, err := BuildPriorZeroVolumeEvidence(t.Context(), d, daily)
	if err != nil {
		t.Fatal(err)
	}
	// Allow the preliminary opening checks and application of the first
	// historical zero-volume proof, then stop before the next history date.
	got, err := CheckWithPriorZeroVolume(orbContext(t, 2+len(previous)), d, date, previous, evidence)
	if err == nil || !strings.Contains(err.Error(), "過去出来高の計算を中断") ||
		got.CalculationAvailable || got.RelativeVolume != nil || got.PreviousMean != nil || got.AtLeastOne != nil ||
		len(got.PriorZeroEvidence) != 1 || got.PriorZeroEvidence[0].Date != previous[0] {
		t.Fatalf("partial zero-volume history was treated as a complete ratio: %+v, %v", got, err)
	}
}
