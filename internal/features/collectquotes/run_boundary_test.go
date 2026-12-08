package collectquotes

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
	"time"

	"github.com/kiraemon/japan-stock-trading-lab/internal/kabu"
)

func collectionOptions(t *testing.T) Options {
	t.Helper()
	return Options{Environment: kabu.Test, Symbols: []string{"0000@1"}, Count: 2, Interval: time.Hour, Directory: t.TempDir()}
}

func TestRunRejectsInvalidCollectionScopeBeforeAnyRead(t *testing.T) {
	for _, tc := range []struct {
		name   string
		edit   func(*Options)
		reason string
	}{
		{"invalid environment", func(o *Options) { o.Environment = "unsupported" }, "接続環境"},
		{"empty scope", func(o *Options) { o.Symbols = nil }, "銘柄数"},
		{"invalid symbol", func(o *Options) { o.Symbols = []string{"0000@1", "0000@9"} }, "銘柄"},
		{"invalid interval", func(o *Options) { o.Interval = time.Second - time.Nanosecond }, "interval"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			options := collectionOptions(t)
			tc.edit(&options)
			reader := &fakeReader{}
			var output bytes.Buffer
			err := Run(t.Context(), reader, options, &output)
			files, readErr := os.ReadDir(options.Directory)
			if err == nil || !strings.Contains(err.Error(), tc.reason) || reader.calls != 0 ||
				output.Len() != 0 || readErr != nil || len(files) != 0 {
				t.Fatalf("invalid configuration started collection: calls=%d, output=%q, files=%d, %v, %v",
					reader.calls, output.String(), len(files), err, readErr)
			}
		})
	}
	reader := &fakeReader{}
	if result, err := Collect(t.Context(), reader, kabu.Test, []string{"0000@1", "0000@9"}); err == nil ||
		reader.calls != 0 || len(result.Records) != 0 || result.Complete {
		t.Fatalf("direct collection began reading before validating symbols: %+v, %v", result, err)
	}
}

type closedCollectionOutput struct{}

func (closedCollectionOutput) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestRunStopsAfterFailedNotificationOrDisplayWithoutLosingSavedSnapshot(t *testing.T) {
	for _, stage := range []string{"saved", "waiting", "output"} {
		t.Run(stage, func(t *testing.T) {
			options := collectionOptions(t)
			var phases []string
			fault := errors.New("synthetic observer rejected publication")
			options.Observe = func(p Progress) error {
				phases = append(phases, p.Phase)
				if p.Phase == stage {
					return fault
				}
				return nil
			}
			reader := &fakeReader{}
			var out io.Writer = io.Discard
			if stage == "output" {
				out = closedCollectionOutput{}
			}
			err := Run(t.Context(), reader, options, out)
			want := []string{"collecting", "saved"}
			if stage == "waiting" {
				want = append(want, "waiting")
			}
			if stage == "output" {
				if err == nil || !strings.Contains(err.Error(), "保存結果を出力できません") {
					t.Fatalf("failed output returned %v", err)
				}
			} else if !errors.Is(err, fault) {
				t.Fatalf("observer failure was lost: %v", err)
			}
			if !slices.Equal(phases, want) || reader.calls != 5 {
				t.Fatalf("another iteration started or a phase was lost: %v, calls=%d", phases, reader.calls)
			}
			files, err := filepath.Glob(filepath.Join(options.Directory, "snapshot-*.json"))
			if err != nil || len(files) != 1 {
				t.Fatalf("expected exactly one saved snapshot: %v, %v", files, err)
			}
			raw, err := os.ReadFile(files[0])
			var result Snapshot
			if err != nil || json.Unmarshal(raw, &result) != nil || !result.Complete || len(result.Records) != 5 {
				t.Fatalf("notification or display failure changed the written snapshot: %+v, %v", result, err)
			}
		})
	}
}

func TestRunDoesNotReportSuccessfulScheduledStopWhenOutputFails(t *testing.T) {
	options := collectionOptions(t)
	options.Until = time.Now().Add(-time.Second)
	reader := &fakeReader{}
	err := Run(t.Context(), reader, options, closedCollectionOutput{})
	if err == nil || errors.Is(err, ErrScheduledEnd) || !strings.Contains(err.Error(), "終了結果を出力できません") || reader.calls != 0 {
		t.Fatalf("closed output concealed failure or started a read: calls=%d, %v", reader.calls, err)
	}
}

func TestRunChecksCancellationAgainAfterBeforeCollect(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	options := collectionOptions(t)
	options.BeforeCollect = func(context.Context) error { cancel(); return nil }
	reader := &fakeReader{}
	if err := Run(ctx, reader, options, io.Discard); !errors.Is(err, context.Canceled) || reader.calls != 0 {
		t.Fatalf("cancellation in the preparation hook did not prevent reads: calls=%d, %v", reader.calls, err)
	}
}

func TestSaveClearsTemporaryFileOnInvalidRecord(t *testing.T) {
	directory := t.TempDir()
	snapshot := Snapshot{Records: []Record{{Endpoint: "/board/0000@1", Data: json.RawMessage(`{`)}}}
	if path, err := Save(directory, snapshot); path != "" || err == nil || !strings.Contains(err.Error(), "保存データを生成できません") {
		t.Fatalf("invalid JSON was published: %q, %v", path, err)
	}
	if files, err := os.ReadDir(directory); err != nil || len(files) != 0 {
		t.Fatalf("invalid snapshot left partial evidence: %v, %v", files, err)
	}
}
