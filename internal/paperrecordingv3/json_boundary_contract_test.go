package paperrecordingv3

import (
	"encoding/json"
	"errors"
	"os"
	"testing"
)

func TestRecordDecoderSeparatesInvalidJSONFromUnexpectedFields(t *testing.T) {
	for _, tc := range []struct{ name, raw, code string }{
		{"empty input", "", "invalid_json"},
		{"unmatched object closer", "}", "invalid_json"},
		{"unmatched array closer", "]", "invalid_json"},
		{"trailing closer", `{"Session":"fixture"}}`, "invalid_json"},
		{"mismatched object delimiter", `{"Session":"fixture"]`, "invalid_json"},
		{"mismatched array delimiter", `{"Session":["fixture"}`, "invalid_json"},
		{"case-insensitive duplicate", `{"Session":"fixture","session":"other"}`, "invalid_json"},
		{"unexpected field", `{"Session":"fixture","Unexpected":true}`, "invalid_schema"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var header Header
			err := strict([]byte(tc.raw), HeaderLimit, &header)
			var failure *Failure
			if !errors.As(err, &failure) || failure.Code != tc.code || failure.Operation != "decode" {
				t.Fatalf("unexpected decode result: %v", err)
			}
		})
	}
	raw := []byte(`{"Session":"fixture"}`)
	var h Header
	if err := strict(raw, int64(len(raw)), &h); err != nil || h.Session != "fixture" {
		t.Fatalf("exact byte limit rejected: %+v, %v", h, err)
	}
	var untouched Header
	var failure *Failure
	if err := strict(raw, int64(len(raw)-1), &untouched); !errors.As(err, &failure) ||
		failure.Code != "invalid_json" || untouched.Session != "" {
		t.Fatalf("over-limit record reached schema decoding: %+v, %v", untouched, err)
	}
}

func TestControlEncodingRejectsInvalidJSONBeforeHashing(t *testing.T) {
	if raw, err := controlBytes(json.RawMessage(`{"incomplete":`), EmergencyBytes); raw != nil || err == nil {
		t.Fatalf("unserializable control returned an envelope: %q, %v", raw, err)
	}
}

func TestOverLimitControlWriteDoesNotClaimFilename(t *testing.T) {
	dir := t.TempDir()
	w := Writer{dir: dir, options: Options{Open: func(string, int) (File, error) {
		t.Fatal("oversized control attempted to open a destination")
		return nil, nil
	}}}
	var failure *Failure
	if err := w.writeExclusive("terminal.json", []byte(`{}`), 1); !errors.As(err, &failure) ||
		failure.Code != "control_limit" || failure.Operation != "terminal.json" || failure.Uncertain {
		t.Fatalf("oversized control returned an unexpected error: %v", err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("oversized control left destination artifacts: %v, %v", entries, err)
	}
}
