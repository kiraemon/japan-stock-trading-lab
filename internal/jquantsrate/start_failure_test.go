package jquantsrate

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestStartCannotClaimLeaseIfReservationTempFileCannotOpen(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "rate.json")
	const prior = `{"not_before":"2000-01-01T00:00:00Z"}`
	if err := os.WriteFile(path, []byte(prior), 0600); err != nil {
		t.Fatal(err)
	}
	lease, err := startWithTempFile(t.Context(), path, time.Second, func(parent, pattern string) (*os.File, error) {
		if parent != dir || pattern != ".rate-*.tmp" {
			t.Fatalf("unexpected reservation location: %q, %q", parent, pattern)
		}
		return nil, errors.New("synthetic temp file failure")
	})
	if lease != nil || err == nil || err.Error() != "J-Quantsの送信間隔を予約できません" {
		t.Fatalf("failed reservation returned a lease: %v, %v", lease, err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != prior {
		t.Fatalf("prior reservation changed: %q, %v", got, err)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 1 || files[0].Name() != "rate.json" {
		t.Fatalf("reservation failure left unexpected files: %v, %v", files, err)
	}
}

func TestFinishFailsWhenReservationParentIsOccupiedByFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "occupied")
	const original = "synthetic existing data"
	if err := os.WriteFile(dir, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	lease := &Lease{path: filepath.Join(dir, "rate.json")}
	if err := lease.Finish(false); err == nil || err.Error() != "J-Quantsの送信間隔記録を作成できません" {
		t.Fatalf("an occupied parent was reported as a saved reservation: %v", err)
	}
	if got, err := os.ReadFile(dir); err != nil || string(got) != original {
		t.Fatalf("failed persistence modified existing data: %q, %v", got, err)
	}
}
