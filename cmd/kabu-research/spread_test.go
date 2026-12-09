package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kiraemon/japan-stock-trading-lab/internal/features/observespread"
	"github.com/kiraemon/japan-stock-trading-lab/internal/marketdata"
)

func spreadFixture(t *testing.T) spreadManifest {
	t.Helper()
	at := marketdata.Clock("2026-10-16", 9, 16)
	board := syntheticBoard(at, 100) // fabricated fixture, normalized as observed solely for testing
	raw := writeS01FixtureJSON(t, "snapshot.json", map[string]any{"schema_version": 1, "environment": "production", "complete": true, "records": []any{map[string]any{"endpoint": "/wallet/cash", "data": map[string]string{"fixture": "private-account-marker"}}, map[string]any{"endpoint": "/board/0000@1", "received_at": at, "data": json.RawMessage(board)}}})
	m := spreadManifest{Version: 1, Inspection: at.AddDate(0, 0, 1), Files: []studyArtifact{{"snapshot.json", hash(raw)}}}
	writeS01FixtureJSON(t, "manifest.json", m)
	return m
}

func TestSpreadCLIFailedBoardStaysTraceableWithoutQualifying(t *testing.T) {
	t.Chdir(t.TempDir())
	m := spreadFixture(t)
	at := marketdata.Clock("2026-10-16", 9, 16)
	malformed := json.RawMessage(`{"Symbol":"unrelated","fixture":"synthetic-body-marker"}`)
	raw := writeS01FixtureJSON(t, m.Files[0].Path, map[string]any{
		"schema_version": 1, "environment": "production", "complete": true,
		"records": []any{
			map[string]any{"endpoint": "/board/0000@1", "received_at": at, "data": malformed, "error": "synthetic-error-marker"},
			map[string]any{"endpoint": "/wallet/cash", "data": map[string]string{"fixture": "private-account-marker"}},
		},
	})
	m.Files[0].SHA = hash(raw)
	writeS01FixtureJSON(t, "manifest.json", m)
	err := run(t.Context(), []string{"quote-spread-check", "-input", "manifest.json"}, researchOutputFailure{prefix: "保存気配の観測:"})
	if !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("output error not propagated: %v", err)
	}
	reports, _ := filepath.Glob("data/research/quote-spread-observation-*.json")
	manifests, _ := filepath.Glob("data/research/research-run-*.json")
	if len(reports) != 1 || len(manifests) != 1 {
		t.Fatalf("output failure left %d reports and %d run records", len(reports), len(manifests))
	}
	body, err := os.ReadFile(reports[0])
	var report observespread.Report
	if err != nil || json.Unmarshal(body, &report) != nil || report.Samples != 1 ||
		report.StructurallyValid != 0 || report.Fresh2 != 0 || len(report.Observations) != 1 {
		t.Fatalf("invalid board changed the sample or freshness counts: %+v, %v", report, err)
	}
	o := report.Observations[0]
	if o.Symbol != "0000@1" || !o.Received.Equal(at) || o.SourceSHA != hash(malformed) ||
		o.SnapshotSHA != m.Files[0].SHA || !slices.Contains(o.Issues, "snapshot_or_board_record_issue") {
		t.Fatalf("failed board lost its identity or evidence: %+v", o)
	}
	record, err := os.ReadFile(manifests[0])
	var link struct {
		ReportSHA string `json:"report_sha256"`
	}
	if err != nil || json.Unmarshal(record, &link) != nil || link.ReportSHA != hash(body) {
		t.Fatalf("saved report hash did not match its run record: %v", err)
	}
	for _, marker := range []string{"synthetic-body-marker", "synthetic-error-marker", "private-account-marker"} {
		if bytes.Contains(body, []byte(marker)) || bytes.Contains(record, []byte(marker)) {
			t.Fatalf("copied raw evidence marker %q", marker)
		}
	}
}

func TestSpreadCLIStopsBeforePublishingUnusableObservation(t *testing.T) {
	for _, tc := range []struct{ name, want string }{
		{"missing manifest", "input manifest"},
		{"manifest absent", "通常ファイル"},
		{"cancelled", "保存気配の読込を中断"},
		{"no board observations", "気配観測の件数/検査時刻"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			m := spreadFixture(t)
			args := []string{"-input", "manifest.json"}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			switch tc.name {
			case "missing manifest":
				args = nil
			case "manifest absent":
				args[1] = "missing.json"
			case "cancelled":
				cancel()
			case "no board observations":
				raw := writeS01FixtureJSON(t, m.Files[0].Path, map[string]any{
					"schema_version": 1, "environment": "production", "complete": true, "records": []any{},
				})
				m.Files[0].SHA = hash(raw)
				writeS01FixtureJSON(t, "manifest.json", m)
			}
			var out bytes.Buffer
			err := runSpread(ctx, args, &out)
			if err == nil || !strings.Contains(err.Error(), tc.want) || out.Len() != 0 {
				t.Fatalf("unexpected result: %q, %v", out.String(), err)
			}
			if _, err := os.Stat(filepath.Join("data", "research")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("failed analysis published output: %v", err)
			}
		})
	}
}

func TestSpreadCLIPreservesExistingDestinationWhenSaveFails(t *testing.T) {
	t.Chdir(t.TempDir())
	spreadFixture(t)
	if err := os.Mkdir("data", 0700); err != nil {
		t.Fatal(err)
	}
	const original = "synthetic existing output"
	destination := filepath.Join("data", "research")
	if err := os.WriteFile(destination, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err := run(t.Context(), []string{"quote-spread-check", "-input", "manifest.json"}, &out)
	if err == nil || out.Len() != 0 {
		t.Fatalf("failed save produced a completion summary: %q, %v", out.String(), err)
	}
	if contents, err := os.ReadFile(destination); err != nil || string(contents) != original {
		t.Fatalf("existing destination changed: %q, %v", contents, err)
	}
}

func TestSpreadCLIHelpAndUnknownOptionNeedNoInput(t *testing.T) {
	t.Chdir(t.TempDir())
	var out bytes.Buffer
	if err := runSpread(t.Context(), []string{"-h"}, &out); err != nil ||
		!strings.Contains(out.String(), "-input") {
		t.Fatalf("help failed without a manifest: %q, %v", out.String(), err)
	}
	if err := runSpread(t.Context(), []string{"-unknown"}, io.Discard); err == nil ||
		!strings.Contains(err.Error(), "flag provided but not defined") {
		t.Fatalf("unknown option was accepted: %v", err)
	}
	if _, err := os.Stat("data"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("argument handling wrote output: %v", err)
	}
}

func TestSpreadCLIReportsReceiptTimeWithoutAccountValuesAndRepeatsExactly(t *testing.T) {
	t.Chdir(t.TempDir())
	spreadFixture(t)
	for i := 0; i < 2; i++ {
		var out bytes.Buffer
		if err := run(context.Background(), []string{"quote-spread-check", "-input", "manifest.json"}, &out); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), "samples=1 / structurally_valid=1 / fresh_at_receipt_2s=1") || strings.Contains(out.String(), "private-account-marker") {
			t.Fatal("summary incorrect or leaked")
		}
	}
	paths, _ := filepath.Glob("data/research/quote-spread-observation-*.json")
	if len(paths) != 2 {
		t.Fatal("reports missing")
	}
	a, _ := os.ReadFile(paths[0])
	b, _ := os.ReadFile(paths[1])
	if !bytes.Equal(a, b) || bytes.Contains(a, []byte("private-account-marker")) {
		t.Fatal("repeat changed or account record copied")
	}
	var r observespread.Report
	if json.Unmarshal(a, &r) != nil || r.ForwardTest || r.ExecutionIncluded || r.Trading || r.Quality {
		t.Fatal("observation promoted")
	}
}

func TestSpreadCLIRejectsTamperDuplicateSourcesAndTestArchive(t *testing.T) {
	for _, fault := range []string{"hash", "duplicate", "copied_file", "test", "future", "unknown"} {
		t.Run(fault, func(t *testing.T) {
			t.Chdir(t.TempDir())
			m := spreadFixture(t)
			switch fault {
			case "hash":
				m.Files[0].SHA = strings.Repeat("0", 64)
			case "duplicate":
				m.Files = append(m.Files, m.Files[0])
			case "copied_file":
				raw, err := os.ReadFile("snapshot.json")
				if err != nil || os.WriteFile("copy.json", raw, 0600) != nil {
					t.Fatal("fixture copy")
				}
				m.Files = append(m.Files, studyArtifact{"copy.json", m.Files[0].SHA})
			case "test":
				raw, _ := os.ReadFile("snapshot.json")
				raw = bytes.ReplaceAll(raw, []byte(`"production"`), []byte(`"test"`))
				if os.WriteFile("snapshot.json", raw, 0600) != nil {
					t.Fatal("write")
				}
				m.Files[0].SHA = hash(raw)
			case "future":
				m.Inspection = m.Inspection.AddDate(100, 0, 0)
			case "unknown":
				m.Version = 2
			}
			writeS01FixtureJSON(t, "manifest.json", m)
			err := run(context.Background(), []string{"quote-spread-check", "-input", "manifest.json"}, &bytes.Buffer{})
			if err == nil || strings.Contains(err.Error(), "private-account-marker") {
				t.Fatal("unsafe input admitted or leaked")
			}
		})
	}
}

func TestSpreadCLIRejectsObservationBeyondLimitBeforePublishing(t *testing.T) {
	t.Chdir(t.TempDir())
	m := spreadFixture(t)
	args := []string{"-input", "manifest.json"}
	var calls []string
	saveProbe := func(prefix string, _ any) (string, []byte, error) {
		calls = append(calls, prefix)
		return prefix + ".json", []byte("{}"), nil
	}
	if err := runSpreadCheck(t.Context(), args, io.Discard, 1, saveProbe); err != nil ||
		!slices.Equal(calls, []string{"quote-spread-observation", "research-run"}) {
		t.Fatalf("exactly one observation did not pass a one-row limit: %v, %v", calls, err)
	}
	at := marketdata.Clock("2026-10-16", 9, 16)
	board := map[string]any{"endpoint": "/board/0000@1", "received_at": at, "data": syntheticBoard(at, 100)}
	raw := writeS01FixtureJSON(t, "snapshot.json", map[string]any{
		"schema_version": 1, "environment": "production", "complete": true, "records": []any{board, board},
	})
	m.Files[0].SHA = hash(raw)
	writeS01FixtureJSON(t, "manifest.json", m)
	calls = nil
	var out bytes.Buffer
	err := runSpreadCheck(t.Context(), args, &out, 1, saveProbe)
	if err == nil || !strings.Contains(err.Error(), "気配観測の件数上限") || len(calls) != 0 || out.Len() != 0 {
		t.Fatalf("observation limit exceeded without stopping: %v, %q, %v", calls, out.String(), err)
	}
}

func TestSpreadCLIManifestSaveFailureRetainsReportWithoutCompletion(t *testing.T) {
	t.Chdir(t.TempDir())
	m := spreadFixture(t)
	fault := errors.New("synthetic spread manifest failure")
	var out bytes.Buffer
	err := runSpreadCheck(t.Context(), []string{"-input", "manifest.json"}, &out, 100000,
		func(prefix string, v any) (string, []byte, error) {
			if prefix == "research-run" {
				return "", nil, fault
			}
			return save(prefix, v)
		})
	if !errors.Is(err, fault) || out.Len() != 0 {
		t.Fatalf("failed manifest was presented as complete: %q, %v", out.String(), err)
	}
	var report observespread.Report
	raw := readPaperProof(t, "quote-spread-observation")
	if err := json.Unmarshal(raw, &report); err != nil || report.Samples != 1 || len(report.Observations) != 1 ||
		report.Observations[0].SnapshotSHA != m.Files[0].SHA || report.ExecutionIncluded {
		t.Fatalf("report lost its identity after manifest failure: %+v, %v", report, err)
	}
	if files, err := filepath.Glob(filepath.Join("data", "research", "research-run-*.json")); err != nil || len(files) != 0 {
		t.Fatalf("failed manifest left a run record: %v, %v", files, err)
	}
}
