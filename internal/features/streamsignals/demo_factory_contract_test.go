package streamsignals

import (
	"errors"
	"testing"

	"github.com/kiraemon/japan-stock-trading-lab/internal/features/backtest"
	"github.com/kiraemon/japan-stock-trading-lab/internal/strategy/r001"
)

func TestStreamDemoStopsWithoutPublishingInputsOnFeedSetupFailure(t *testing.T) {
	fault := errors.New("synthetic feed setup failed")
	constructors := 0
	inputs, report, err := demoWithFeedFactory(t.Context(), backtest.Synthetic(r001.Long), r001.Long, r001.A,
		func(config Config, rule string, evaluator EntryEvaluator) (*Feed, error) {
			constructors++
			if constructors == 2 {
				return nil, fault
			}
			return New(config, rule, evaluator)
		})
	if !errors.Is(err, fault) || constructors != 2 || inputs != nil || len(report.Cases) != 1 ||
		report.Cases[0].Name != "ordered_delivery" || !report.Cases[0].Passed {
		t.Fatalf("feed setup failure was not isolated: constructors=%d, inputs=%d, cases=%+v, err=%v",
			constructors, len(inputs), report.Cases, err)
	}
}
