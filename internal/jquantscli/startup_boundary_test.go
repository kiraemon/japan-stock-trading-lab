package jquantscli

import (
	"errors"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

func TestCaptureStopsBeforeStartingCLIWhenHomeOrListenerIsUnavailable(t *testing.T) {
	jobs := []Job{{Code: "0000", From: "2026-06-01", To: "2026-06-02"}}
	for _, tc := range []struct{ name, reason string }{
		{"unavailable home", "認証保存先"},
		{"unavailable listener", "取得窓口"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			listenCalls := 0
			result, stats, err := capture(t.Context(), filepath.Join(root, "must-not-execute"), "synthetic-token", jobs,
				func() (string, error) {
					if tc.name == "unavailable home" {
						return "", errors.New("synthetic home lookup detail")
					}
					return root, nil
				}, func(network, address string) (net.Listener, error) {
					listenCalls++
					if network != "tcp4" || address != "127.0.0.1:0" {
						t.Fatalf("unexpected bridge address: %s %s", network, address)
					}
					return nil, errors.New("synthetic listener detail")
				})
			wantListen := 0
			if tc.name == "unavailable listener" {
				wantListen = 1
			}
			if err == nil || !strings.Contains(err.Error(), tc.reason) || strings.Contains(err.Error(), "synthetic") ||
				len(result) != 0 || stats != (Stats{}) || listenCalls != wantListen {
				t.Fatalf("failed startup proceeded to capture: %v, %+v, %v, listen=%d", result, stats, err, listenCalls)
			}
		})
	}
}

func TestBridgeStopsAtRedirectAndKeepsProviderBodyPrivate(t *testing.T) {
	b, _ := testBridge(t, http.StatusOK)
	calls := 0
	b.client = newBridgeClient(transportFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.URL.Host != "api.jquants.com" || req.Header.Get("x-api-key") != b.key {
			t.Fatal("redirect target or incorrect request reached the mock transport")
		}
		return &http.Response{
			StatusCode: http.StatusTemporaryRedirect,
			Header:     http.Header{"Location": []string{"https://redirect.example.invalid/"}},
			Body:       io.NopCloser(strings.NewReader("synthetic-private-response")),
		}, nil
	}))
	first := request(b, http.MethodGet, allowedMinuteRequest, b.nonce)
	second := request(b, http.MethodGet, allowedMinuteRequest, b.nonce)
	if first.Code != http.StatusBadGateway || strings.Contains(first.Body.String(), "synthetic") ||
		second.Code != http.StatusTooManyRequests || calls != 1 || b.stats.LastStatus != http.StatusBadGateway {
		t.Fatalf("unexpected redirect result: %d, %d, calls=%d, status=%d", first.Code, second.Code, calls, b.stats.LastStatus)
	}
}
