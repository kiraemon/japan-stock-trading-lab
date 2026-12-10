package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kiraemon/japan-stock-trading-lab/internal/features/papertrade"
	"github.com/kiraemon/japan-stock-trading-lab/internal/marketdata"
	"github.com/kiraemon/japan-stock-trading-lab/internal/strategy/r001"
)

func TestQuoteDemoStopsBeforePublicationOnInvalidScenarioInput(t *testing.T) {
	for _, name := range []string{"invalid direction", "rejected event", "malformed board"} {
		t.Run(name, func(t *testing.T) {
			actions := demoQuoteActions()
			direction := r001.Long
			switch name {
			case "invalid direction":
				direction = "unknown"
			case "rejected event":
				actions[0].Event.Quantity = -1
			case "malformed board":
				actions[2].Board = json.RawMessage(`{`)
			}
			var out bytes.Buffer
			err := runQuoteDemo(t.Context(), &out, direction, actions, func(string, any) (string, []byte, error) {
				t.Fatal("invalid fixture reached publication")
				return "", nil, nil
			})
			if err == nil || out.Len() != 0 {
				t.Fatalf("invalid scenario was presented as a result: %q, %v", out.String(), err)
			}
		})
	}
}

func TestQuoteDemoPersistsUnfinishedSyntheticOrderAsFailure(t *testing.T) {
	t.Chdir(t.TempDir())
	var out bytes.Buffer
	err := runQuoteDemo(t.Context(), &out, r001.Long, demoQuoteActions()[:2], save)
	if err == nil || !strings.Contains(err.Error(), "期待結果と一致しません") || !strings.Contains(out.String(), "clean_finish=false") {
		t.Fatalf("unfinished quote fixture was treated as complete: %q, %v", out.String(), err)
	}
	var report struct {
		Final papertrade.Snapshot `json:"final"`
	}
	if err := json.Unmarshal(readPaperProof(t, "quote-simulation"), &report); err != nil ||
		report.Final.CleanFinish || report.Final.ActiveOrders != 1 {
		t.Fatalf("stored simulation lost the incomplete order: %+v, %v", report, err)
	}
}

func TestQuoteCommandsStopAtFirstPublicationFailure(t *testing.T) {
	for _, tc := range []struct {
		name     string
		prefixes []string
		run      func(*testing.T, io.Writer, researchSaveFunc) error
	}{
		{"demo", []string{"synthetic-quote-events", "quote-simulation", "research-run"},
			func(t *testing.T, out io.Writer, writer researchSaveFunc) error {
				return runQuoteDemo(t.Context(), out, r001.Long, demoQuoteActions(), writer)
			}},
		{"audit", []string{"quote-audit", "research-run"},
			func(t *testing.T, out io.Writer, writer researchSaveFunc) error {
				at := marketdata.Clock("2026-06-30", 9, 0)
				writeAuditSnapshot(t, at, at, 100)
				return quoteCheckWithSaver(t.Context(), out, "snapshot.json", "0000@1", "test", writer)
			}},
	} {
		for i, stage := range tc.prefixes {
			t.Run(tc.name+"/"+stage, func(t *testing.T) {
				t.Chdir(t.TempDir())
				fault := errors.New("synthetic quote publication failure")
				var calls []string
				var out bytes.Buffer
				err := tc.run(t, &out, func(prefix string, value any) (string, []byte, error) {
					calls = append(calls, prefix)
					if prefix == stage {
						return "", nil, fault
					}
					return save(prefix, value)
				})
				if !errors.Is(err, fault) || out.Len() != 0 || !slices.Equal(calls, tc.prefixes[:i+1]) {
					t.Fatalf("publication proceeded after failure: %v, %q, %v", calls, out.String(), err)
				}
				for j, prefix := range tc.prefixes {
					paths, err := filepath.Glob(filepath.Join("data", "research", prefix+"-*.json"))
					if err != nil || (j < i && len(paths) != 1) || (j >= i && len(paths) != 0) {
						t.Fatalf("unexpected saved evidence for %s: %v, %v", prefix, paths, err)
					}
					if j < i {
						if raw, err := os.ReadFile(paths[0]); err != nil || !json.Valid(raw) {
							t.Fatalf("earlier evidence is unreadable: %v", err)
						}
					}
				}
			})
		}
	}
}
