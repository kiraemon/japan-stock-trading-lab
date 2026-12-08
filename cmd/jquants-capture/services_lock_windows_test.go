package main

import (
	"crypto/rand"
	"errors"
	"testing"

	"github.com/kiraemon/japan-stock-trading-lab/internal/instanceguard"
)

func TestCaptureLockKeepsOwnershipUntilRelease(t *testing.T) {
	// This fixture has its own name and does not participate in the CLI's shared gate.
	name := "Local\\JSA.Test.Capture." + rand.Text()
	release, err := acquireCaptureLock(name)
	if err != nil || release == nil {
		t.Fatalf("cannot acquire fixture lock: %v", err)
	}
	t.Cleanup(release)
	if again, err := acquireCaptureLock(name); again != nil || !errors.Is(err, instanceguard.ErrHeld) {
		t.Fatalf("second claimant crossed the existing ownership: %v", err)
	}
	release()
	again, err := acquireCaptureLock(name)
	if err != nil || again == nil {
		t.Fatalf("fixture lock was not released: %v", err)
	}
	t.Cleanup(again)
}
