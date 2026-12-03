package jquantscli

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const allowedMinuteRequest = "/v2/equities/bars/minute?code=0000&from=2026-06-01&to=2026-06-02"

type failedResponseReader struct{}

func (failedResponseReader) Read([]byte) (int, error) {
	return 0, errors.New("synthetic response detail")
}

type zeroResponseReader struct{}

func (zeroResponseReader) Read(p []byte) (int, error) { clear(p); return len(p), nil }

func TestBridgeStopsAfterTransportOrResponseFailure(t *testing.T) {
	for _, tc := range []struct {
		name string
		body io.Reader
	}{
		{"transport", nil},
		{"response_read", failedResponseReader{}},
		{"response_limit", io.LimitReader(zeroResponseReader{}, maxOutput+1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, _ := testBridge(t, http.StatusOK)
			calls := 0
			b.client.Transport = transportFunc(func(*http.Request) (*http.Response, error) {
				calls++
				if tc.body == nil {
					return nil, errors.New("synthetic transport detail")
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(tc.body)}, nil
			})
			first := request(b, http.MethodGet, allowedMinuteRequest, b.nonce)
			if first.Code != http.StatusBadGateway || strings.Contains(first.Body.String(), "synthetic") || first.Body.Len() > 100 {
				t.Fatalf("provider failure returned status=%d body bytes=%d", first.Code, first.Body.Len())
			}
			second := request(b, http.MethodGet, allowedMinuteRequest, b.nonce)
			if second.Code != http.StatusTooManyRequests || calls != 1 || b.stats.Requests != 1 || b.stats.LastStatus != http.StatusBadGateway {
				t.Fatalf("provider failure did not stop requests: stats=%+v calls=%d status=%d", b.stats, calls, second.Code)
			}
		})
	}
}

func TestBridgeRejectsInvalidQueryAndSkipsCanceledCooldown(t *testing.T) {
	b, calls := testBridge(t, http.StatusOK)
	invalid := httptest.NewRequest(http.MethodGet, allowedMinuteRequest, nil)
	invalid.Header.Set("x-api-key", b.nonce)
	invalid.URL.RawQuery += "&pagination_key=%"
	w := httptest.NewRecorder()
	b.ServeHTTP(w, invalid)
	if w.Code != http.StatusBadRequest || *calls != 0 {
		t.Fatalf("malformed query reached upstream: status=%d calls=%d", w.Code, *calls)
	}
	b.interval, b.last = time.Hour, time.Now()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	canceled := httptest.NewRequestWithContext(ctx, http.MethodGet, allowedMinuteRequest, nil)
	canceled.Header.Set("x-api-key", b.nonce)
	w = httptest.NewRecorder()
	b.ServeHTTP(w, canceled)
	if *calls != 0 || b.stats.Requests != 0 || b.stats.LastStatus != 0 || w.Body.Len() != 0 {
		t.Fatalf("canceled wait consumed a request: stats=%+v calls=%d", b.stats, *calls)
	}
}

func TestCaptureRejectsInvalidJobsBeforeStartingProcess(t *testing.T) {
	results, stats, err := Capture(t.Context(), "unused", "synthetic-token", []Job{{Code: "0000", From: "2026-06-02", To: "2026-06-01"}})
	if err == nil || len(results) != 0 || stats != (Stats{}) {
		t.Fatalf("invalid capture returned results=%v stats=%+v err=%v", results, stats, err)
	}
}
