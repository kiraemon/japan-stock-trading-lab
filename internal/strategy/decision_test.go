package strategy

import "testing"

func TestDecisionCloneOwnsItsVolumeAndQuantity(t *testing.T) {
	quantity := int64(400)
	original := Decision{Accepted: true, Volume: &VolumeDecision{Passed: true, SignalVolume: &quantity, PreviousSum: "800"}}
	copy := original.Clone()
	if copy.Volume == original.Volume || copy.Volume.SignalVolume == original.Volume.SignalVolume ||
		*copy.Volume.SignalVolume != 400 || copy.Volume.PreviousSum != "800" || !copy.Accepted {
		t.Fatalf("decision was not copied independently: %+v", copy)
	}
	original.Volume.PreviousSum = "1200"
	quantity = 500
	if copy.Volume.PreviousSum != "800" || *copy.Volume.SignalVolume != 400 {
		t.Fatalf("upstream mutation changed a published decision: %+v", copy)
	}
	if empty := (Decision{}).Clone(); empty.Volume != nil {
		t.Fatalf("missing filter became a known value: %+v", empty)
	}
	unknown := (Decision{Volume: &VolumeDecision{Reason: "unknown"}}).Clone()
	if unknown.Volume == nil || unknown.Volume.SignalVolume != nil || unknown.Volume.Reason != "unknown" {
		t.Fatalf("missing signal volume did not remain unknown: %+v", unknown)
	}
}
