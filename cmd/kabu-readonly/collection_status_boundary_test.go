package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/kiraemon/japan-stock-trading-lab/internal/features/capturehistory"
	"github.com/kiraemon/japan-stock-trading-lab/internal/kabu"
)

type rejectedCollectionStatus struct {
	ctx                 context.Context
	failPhase, terminal string
	phases              []string
	fault, failure      error
	saves               int
}

func (s *rejectedCollectionStatus) Context() context.Context { return s.ctx }
func (s *rejectedCollectionStatus) Err() error               { return s.failure }
func (s *rejectedCollectionStatus) Phase(phase string) error {
	s.phases = append(s.phases, phase)
	if phase == s.failPhase {
		s.failure = s.fault
	}
	return s.failure
}
func (s *rejectedCollectionStatus) Saved(bool) error {
	s.saves++
	return nil
}
func (s *rejectedCollectionStatus) Finish(state string) error {
	s.terminal = state
	return nil
}

func TestCollectorStopsBeforeEnteringPhaseWithUnsavedStatus(t *testing.T) {
	for _, tc := range []struct {
		phase       string
		phases      []string
		clientCalls []string
	}{
		{"credentials", []string{"credentials"}, nil},
		{"authenticating", []string{"credentials", "authenticating"}, nil},
		{"collecting", []string{"credentials", "authenticating", "collecting"}, []string{"auth"}},
	} {
		t.Run(tc.phase, func(t *testing.T) {
			t.Chdir(t.TempDir())
			fault := errors.New("synthetic status write failure")
			status := &rejectedCollectionStatus{ctx: t.Context(), failPhase: tc.phase, fault: fault}
			client := &periodicHistoryClient{}
			var input io.Reader = strings.NewReader("synthetic-only\n")
			if tc.phase == "credentials" {
				input = unreadableInput{t}
			}
			var out bytes.Buffer
			err := runWithCollectionStatus(t.Context(), []string{"-symbols", "7203@1", "-history-symbols", "7203@1", "-password-stdin"},
				input, &out, func(kabu.Environment) (session, error) { return client, nil },
				capturehistory.WallClock{}, func(_ context.Context, root, env string, planned int) (collectionStatus, error) {
					if root != "data" || env != "test" || planned != 1 {
						t.Fatalf("unexpected status request: %q, %q, %d", root, env, planned)
					}
					return status, nil
				})
			if !errors.Is(err, fault) || out.Len() != 0 || !client.closed || status.terminal != "failed" ||
				status.saves != 0 || !slices.Equal(status.phases, tc.phases) || !slices.Equal(client.events, tc.clientCalls) {
				t.Fatalf("startup advanced after its state failed: phases=%v calls=%v closed=%t terminal=%s output=%q err=%v",
					status.phases, client.events, client.closed, status.terminal, out.String(), err)
			}
		})
	}
}

type stopAfterReadPassword struct {
	context.Context
	cancel context.CancelFunc
	checks int
}

func (c *stopAfterReadPassword) Err() error {
	c.checks++
	// The first check admits the read. The second is the CLI check just
	// after a valid line is returned, before it can authenticate.
	if c.checks == 2 {
		c.cancel()
	}
	return c.Context.Err()
}

func TestCollectorDoesNotAuthenticateOnCancellationAfterPasswordRead(t *testing.T) {
	t.Chdir(t.TempDir())
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	status := &rejectedCollectionStatus{ctx: &stopAfterReadPassword{Context: ctx, cancel: cancel}}
	client := &recorderStartupClient{}
	err := runWithCollectionStatus(ctx, []string{"-symbols", "7203@1", "-password-stdin"},
		strings.NewReader("synthetic-only\n"), io.Discard,
		func(kabu.Environment) (session, error) { return client, nil }, capturehistory.WallClock{},
		func(context.Context, string, string, int) (collectionStatus, error) { return status, nil })
	if !errors.Is(err, context.Canceled) || client.auths != 0 || client.reads != 0 || !client.closed ||
		status.terminal != "interrupted" || !slices.Equal(status.phases, []string{"credentials"}) {
		t.Fatalf("canceled credentials crossed authentication: client=%+v phases=%v terminal=%s err=%v",
			client, status.phases, status.terminal, err)
	}
}

func TestAlignedAuditRejectsUnsupportedEnvironmentBeforeOpeningSession(t *testing.T) {
	clock, args := cliAlignedFixture()
	args = append(args, "-history-minute-audit", "-environment", "unknown")
	err := runWithSessionClock(t.Context(), args, unreadableInput{t}, io.Discard,
		func(kabu.Environment) (session, error) {
			t.Fatal("session opened for unsupported audit environment")
			return nil, nil
		}, clock)
	if err == nil || !strings.Contains(err.Error(), "履歴分足検査の日付・銘柄・環境") {
		t.Fatalf("invalid audit environment was not rejected: %v", err)
	}
}
