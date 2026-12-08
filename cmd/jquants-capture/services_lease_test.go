package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kiraemon/japan-stock-trading-lab/internal/jquantsrate"
)

func TestCaptureLeaseReservesBeforeWorkAndKeepsRateLimitedCooldown(t *testing.T) {
	root := t.TempDir()
	for _, tc := range []struct {
		name        string
		rateLimited bool
		delay       time.Duration
	}{
		{"normal", false, jquantsrate.Interval},
		{"rate-limited", true, 2 * time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				path := filepath.Join(root, tc.name, "rate.json")
				const maximumRun = 3 * time.Minute
				at := time.Now()
				finish, err := reserveCaptureInterval(t.Context(), path, maximumRun)
				if err != nil || finish == nil {
					t.Fatalf("no reservation: %v", err)
				}
				checkReservation := func(want time.Time) []byte {
					t.Helper()
					raw, err := os.ReadFile(path)
					var stored struct {
						NotBefore time.Time `json:"not_before"`
					}
					if err != nil || json.Unmarshal(raw, &stored) != nil || !want.Equal(stored.NotBefore) {
						t.Fatalf("reservation did not persist: %v, want %v, err=%v", stored.NotBefore, want, err)
					}
					return raw
				}
				initial := checkReservation(at.Add(maximumRun + 2*time.Minute))
				if next, err := reserveCaptureInterval(t.Context(), path, maximumRun); next != nil || err == nil || !strings.Contains(err.Error(), "待機中") {
					t.Fatalf("a second lease passed the pending reservation: %v", err)
				}
				if after := checkReservation(at.Add(maximumRun + 2*time.Minute)); !bytes.Equal(after, initial) {
					t.Fatal("rejected start replaced the stored reservation")
				}
				time.Sleep(time.Minute)
				ended := time.Now()
				if err := finish(tc.rateLimited); err != nil {
					t.Fatal(err)
				}
				checkReservation(ended.Add(tc.delay))
			})
		})
	}
}
