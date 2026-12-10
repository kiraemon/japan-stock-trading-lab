package comparebars

import (
	"context"
	"reflect"
	"testing"
)

func TestComparisonCancellationDiscardsReferenceOnlyReport(t *testing.T) {
	input, reference := fixture(), fixture()
	input.Days[0].Bars = nil

	// Reference-only minutes still produce a report when there is no cancellation.
	report, err := Compare(context.Background(), input, reference)
	if err != nil || len(report.Days) != 1 || report.Days[0].OnlyReference != len(reference.Days[0].Bars) {
		t.Fatalf("reference-only comparison did not complete: %+v, err=%v", report, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	report, err = Compare(ctx, input, reference)
	if err == nil || !reflect.DeepEqual(report, Report{}) {
		t.Fatalf("canceled comparison leaked a report: %+v, err=%v", report, err)
	}
}
