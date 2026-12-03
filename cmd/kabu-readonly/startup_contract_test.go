package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kiraemon/japan-stock-trading-lab/internal/kabu"
	"github.com/kiraemon/japan-stock-trading-lab/internal/telemetry"
)

func TestCollectorRejectsOversubscribedUnionBeforeOpeningOrReadingInput(t *testing.T) {
	symbols := make([]string, 51)
	for i := range symbols {
		symbols[i] = fmt.Sprintf("%04d@1", i)
	}
	for _, tc := range []struct {
		name, ordinary, history, want string
	}{
		{"ordinary_limit", strings.Join(symbols, ","), "", "銘柄数は最大50"},
		{"combined_limit", strings.Join(symbols[:49], ","), strings.Join(symbols[49:], ","), "合計は最大50"},
		{"history_limit", symbols[0], strings.Join(symbols[:11], ","), "履歴は最大10"},
		{"invalid_history_identity", symbols[0], "0000@9", "銘柄"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := strings.NewReader("synthetic-only\n")
			length := input.Len()
			args := []string{"-symbols", tc.ordinary, "-history-symbols", tc.history, "-password-stdin"}
			err := runWithSession(t.Context(), args, input, io.Discard, func(kabu.Environment) (session, error) {
				t.Fatal("invalid watchlist reached session startup")
				return nil, nil
			})
			if err == nil || !strings.Contains(err.Error(), tc.want) || input.Len() != length {
				t.Fatalf("preflight returned %v, remaining input %d", err, input.Len())
			}
		})
	}
}

type recorderStartupClient struct {
	observedSession
	auths, reads int
}

func (s *recorderStartupClient) Authenticate(ctx context.Context, password string) error {
	s.auths++
	return s.observedSession.Authenticate(ctx, password)
}

func (s *recorderStartupClient) Cash(ctx context.Context) (json.RawMessage, error) {
	s.reads++
	return s.observedSession.Cash(ctx)
}

type readerClosedUnexpectedly struct{}

func (readerClosedUnexpectedly) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

type unavailableCollectorOutput struct{}

func (unavailableCollectorOutput) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestCollectorReleasesOwnerOnEveryRejectedStartupStage(t *testing.T) {
	for _, tc := range []struct {
		name, message, state string
		args                 []string
		input                io.Reader
		auths                int
	}{
		{"history_adapter_unavailable", "履歴取得に対応していない", "unrecorded", []string{"-password-stdin", "-history-symbols", "0000@1"}, strings.NewReader("synthetic-only\n"), 0},
		{"status_storage_obstructed", "保存先を作成できません", "", []string{"-password-stdin"}, strings.NewReader("synthetic-only\n"), 0},
		{"input_read_failure", "読み取れません", "failed", []string{"-password-stdin"}, readerClosedUnexpectedly{}, 0},
		{"empty_line", "長さが不正", "failed", []string{"-password-stdin"}, strings.NewReader("\r\n"), 0},
		{"overlong_password", "長さが不正", "failed", []string{"-password-stdin"}, strings.NewReader(strings.Repeat("p", 1025) + "\n"), 0},
		{"output_failed_after_authentication", "開始結果を出力できません", "failed", []string{"-password-stdin"}, strings.NewReader("synthetic-only\n"), 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			args := append([]string{"-symbols", "0000@1"}, tc.args...)
			var out io.Writer = io.Discard
			wantState := tc.state
			if tc.name == "status_storage_obstructed" {
				if err := os.WriteFile("data", []byte("synthetic path obstruction"), 0600); err != nil {
					t.Fatal(err)
				}
				wantState = telemetry.Observe("data", "test", time.Now()).State
			}
			if tc.name == "output_failed_after_authentication" {
				args = append(args, "-until", time.Now().Add(time.Hour).Format(time.RFC3339))
				out = unavailableCollectorOutput{}
			}
			client := &recorderStartupClient{}
			err := runWithSession(t.Context(), args, tc.input, out, func(kabu.Environment) (session, error) { return client, nil })
			if err == nil || !strings.Contains(err.Error(), tc.message) || !client.closed || client.auths != tc.auths || client.reads != 0 {
				t.Fatalf("startup failure returned %v; closed=%t auths=%d reads=%d", err, client.closed, client.auths, client.reads)
			}
			observed := telemetry.Observe("data", "test", time.Now())
			if observed.State != wantState || observed.Saved != 0 {
				t.Fatalf("failed startup reported %+v", observed)
			}
			files, err := filepath.Glob(filepath.Join("data", "test", "snapshot-*.json"))
			if err != nil || len(files) != 0 {
				t.Fatalf("failed startup published a snapshot: %v, %v", files, err)
			}
		})
	}
}

func TestAlignedCollectorCannotReadAfterStartOutputFails(t *testing.T) {
	t.Chdir(t.TempDir())
	clock, args := cliAlignedFixture()
	client := &cliAlignedSession{clock: clock}
	err := runWithSessionClock(t.Context(), args, bytes.NewBufferString("synthetic-only\n"), unavailableCollectorOutput{},
		func(kabu.Environment) (session, error) { return client, nil }, clock)
	if err == nil || !strings.Contains(err.Error(), "毎分履歴の開始結果を出力できません") ||
		client.auths != 1 || client.histories != 0 || client.snapshots != 0 || !client.closed {
		t.Fatalf("aligned startup crossed the output failure: auths=%d history=%d snapshots=%d closed=%t err=%v",
			client.auths, client.histories, client.snapshots, client.closed, err)
	}
	if record := telemetry.Observe("data", "test", time.Now()); record.State != "failed" || record.Saved != 0 {
		t.Fatalf("failed aligned startup reported %+v", record)
	}
}
