package jquantsrate

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStartWaitsForShortExistingCooldownBeforeReplacingReservation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rate.json")
	ready := time.Now().UTC().Add(120 * time.Millisecond)
	previous, err := json.Marshal(state{NotBefore: ready})
	if err != nil || os.WriteFile(path, previous, 0600) != nil {
		t.Fatalf("could not save prior cooldown: %v", err)
	}
	lease, err := Start(t.Context(), path, time.Minute)
	if err != nil || lease == nil || time.Now().UTC().Before(ready) {
		t.Fatalf("new lease ignored prior cooldown: %v", err)
	}
	raw, err := os.ReadFile(path)
	var current state
	if err != nil || json.Unmarshal(raw, &current) != nil || current.NotBefore.Before(ready.Add(3*time.Minute)) {
		t.Fatalf("reservation was not extended from the next allowed time: %+v, %v", current, err)
	}
}

func TestStartKeepsUnreadableOrInvalidReservationWithoutClaiming(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "rate.json")
	for _, maximum := range []time.Duration{0, 10*time.Minute + time.Nanosecond} {
		if lease, err := Start(t.Context(), path, maximum); err == nil || lease != nil {
			t.Fatalf("invalid duration was reserved: %v, %v", maximum, err)
		}
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("invalid duration created a reservation: %v", err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if lease, err := Start(t.Context(), path, time.Minute); err == nil || lease != nil || !strings.Contains(err.Error(), "読み込めません") {
		t.Fatalf("directory accepted as a stored reservation: %v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	for _, content := range []string{`{}`, strings.Repeat(" ", 4097)} {
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		if lease, err := Start(t.Context(), path, time.Minute); err == nil || lease != nil {
			t.Fatalf("invalid prior reservation was accepted: %v", err)
		}
		if raw, err := os.ReadFile(path); err != nil || string(raw) != content {
			t.Fatalf("invalid prior reservation was replaced: %v", err)
		}
	}
}

func TestFinishReportsPublicationFailureAndCleansTemporaryReservation(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "rate.json")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	lease := &Lease{path: path}
	if err := lease.Finish(true); err == nil || !strings.Contains(err.Error(), "確定できません") {
		t.Fatalf("publication failure was hidden: %v", err)
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 1 || entries[0].Name() != "rate.json" || !entries[0].IsDir() {
		t.Fatalf("failed publication modified the destination or leaked temporary files: %v, %v", entries, err)
	}
}
