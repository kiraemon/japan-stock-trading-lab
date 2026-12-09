package main

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiraemon/japan-stock-trading-lab/internal/features/inspectquality"
)

func TestDashboardSavedLoaderStopsOnReadOrQualityFailure(t *testing.T) {
	t.Run("invalid snapshot path", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "bad\x00root")
		v, err := loadSavedDashboard(t.Context(), root, "test", time.Now(), nil)
		if err == nil || !strings.Contains(err.Error(), "保存データを読み込めません") || v.Quality.Available {
			t.Fatalf("unreadable root was treated as loaded: %+v, %v", v, err)
		}
	})
	t.Run("quality inspection failed", func(t *testing.T) {
		root := t.TempDir()
		dir := filepath.Join(root, "test")
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		const body = `{"schema_version":1,"environment":"test","started_at":"2026-06-22T00:00:00Z","finished_at":"2026-06-22T00:01:00Z","complete":true,"records":[{"endpoint":"/board/0000@1","received_at":"2026-06-22T00:00:30Z","data":{"CurrentPrice":100}}]}`
		if err := os.WriteFile(filepath.Join(dir, "snapshot-synthetic.json"), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		inspections := 0
		v, err := loadSavedDashboard(t.Context(), root, "test", time.Now(),
			func(_ context.Context, directory, environment string) (inspectquality.Report, error) {
				inspections++
				if directory != dir || environment != "test" {
					t.Fatalf("wrong inspection input: %q, %q", directory, environment)
				}
				return inspectquality.Report{}, errors.New("synthetic path to omit")
			})
		if err == nil || err.Error() != "品質情報を読み込めません" || inspections != 1 ||
			v.Files != 1 || len(v.Quotes) != 1 || v.Quality.Available {
			t.Fatalf("failed quality check was treated as complete: %+v, %v", v, err)
		}
	})
}

type failedDashboardListener struct {
	closed bool
}

func (l *failedDashboardListener) Accept() (net.Conn, error) {
	return nil, errors.New("synthetic listener failure")
}
func (l *failedDashboardListener) Close() error { l.closed = true; return nil }
func (l *failedDashboardListener) Addr() net.Addr {
	return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 18700}
}

func TestDashboardServeFailureReleasesListener(t *testing.T) {
	listener := &failedDashboardListener{}
	var out bytes.Buffer
	err := runWithListener(t.Context(), []string{"-demo"}, &out, func(network, address string) (net.Listener, error) {
		if network != "tcp4" || address != "127.0.0.1:18700" {
			t.Fatalf("dashboard tried to listen outside the configured loopback endpoint: %s %s", network, address)
		}
		return listener, nil
	})
	if err == nil || err.Error() != "画面サーバーを停止しました" || !listener.closed ||
		!strings.Contains(out.String(), "http://127.0.0.1:18700/") {
		t.Fatalf("unexpected serve failure result: %q, %v, listener closed=%t", out.String(), err, listener.closed)
	}
}

type dashboardShutdownProbe struct {
	t     *testing.T
	calls []string
	fail  bool
}

func (p *dashboardShutdownProbe) Shutdown(ctx context.Context) error {
	p.calls = append(p.calls, "shutdown")
	if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 5*time.Second || ctx.Err() != nil {
		p.t.Fatalf("missing shutdown deadline: %v, %v", deadline, ctx.Err())
	}
	if p.fail {
		return context.DeadlineExceeded
	}
	return nil
}

func (p *dashboardShutdownProbe) Close() error {
	p.calls = append(p.calls, "close")
	return nil
}

func TestDashboardClosesServerIfGracefulShutdownFails(t *testing.T) {
	for _, tc := range []struct {
		fail bool
		want []string
	}{
		{false, []string{"shutdown"}},
		{true, []string{"shutdown", "close"}},
	} {
		probe := &dashboardShutdownProbe{t: t, fail: tc.fail}
		shutdownDashboard(probe)
		if !slices.Equal(probe.calls, tc.want) {
			t.Fatalf("wrong shutdown sequence: %v, want %v", probe.calls, tc.want)
		}
	}
}
