package kabu

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func fixture(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client, err := newClient(Test)
	if err != nil {
		t.Fatal(err)
	}
	client.base = server.URL + "/kabusapi"
	t.Cleanup(client.Close)
	return client
}

type budgetTransport struct {
	mu           sync.Mutex
	times        []time.Time
	dispatchTime func() time.Time
}

func (b *budgetTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	b.mu.Lock()
	b.times = append(b.times, b.dispatchTime())
	b.mu.Unlock()
	body := `{}`
	if req.URL.Path == "/kabusapi/token" {
		body = `{"ResultCode":0,"Token":"test-only-token"}`
	}
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func budgetClient(t *testing.T) (*Client, *budgetTransport) {
	t.Helper()
	client, err := newClient(Test)
	if err != nil {
		t.Fatal(err)
	}
	transport := &budgetTransport{dispatchTime: time.Now}
	client.http.Transport = transport
	t.Cleanup(client.Close)
	return client, transport
}

func (b *budgetTransport) intervals(t *testing.T, requests int) []time.Duration {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.times) != requests {
		t.Fatalf("requests=%d, want %d", len(b.times), requests)
	}
	gaps := make([]time.Duration, requests-1)
	for i := range gaps {
		gaps[i] = b.times[i+1].Sub(b.times[i])
	}
	return gaps
}

func (b *budgetTransport) checkSpacing(t *testing.T, expected ...time.Duration) {
	t.Helper()
	for i, got := range b.intervals(t, len(expected)+1) {
		if want := expected[i]; got != want {
			t.Errorf("request pair %d: spacing = %v, want %v", i, got, want)
		}
	}
}

func TestConcurrentReadsShareOneSendBudget(t *testing.T) {
	client, transport := budgetClient(t)
	client.token = "test-only-token"
	// Compare the reservation made for each dispatch while the client lock is
	// held. Scheduler or network latency after the reservation cannot skew it.
	transport.dispatchTime = func() time.Time { return client.next }
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if _, err := client.Cash(t.Context()); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	for i, gap := range transport.intervals(t, 4) {
		if gap < 250*time.Millisecond {
			t.Errorf("request pair %d bypassed the shared budget: %v", i, gap)
		}
	}
}

func TestAuthenticationSharesReadBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client, transport := budgetClient(t)
		ctx := t.Context()
		if err := client.Authenticate(ctx, "test-only-password"); err != nil {
			t.Fatal(err)
		}
		if _, err := client.Cash(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := client.Margin(ctx); err != nil {
			t.Fatal(err)
		}
		transport.checkSpacing(t, 250*time.Millisecond, 250*time.Millisecond)
	})
}

func TestReadOnlyBoundary(t *testing.T) {
	for _, path := range []string{"/sendorder", "/sendorder/future", "/cancelorder", "/register", "/unregister/all", "/board/7203@1/../sendorder", "/positions?product=0", "/token?extra=1"} {
		for _, method := range []string{"GET", "POST", "PUT", "DELETE", "PATCH"} {
			if allowed(method, path) {
				t.Errorf("allowed unsafe request %s %s", method, path)
			}
		}
	}
	client := fixture(t, func(http.ResponseWriter, *http.Request) { t.Error("unsafe request reached network") })
	if _, err := client.request(context.Background(), "POST", "/sendorder", nil); err == nil {
		t.Fatal("expected denial")
	}
}

func TestAuthenticationAndReads(t *testing.T) {
	var calls []string
	client := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.RequestURI())
		if r.URL.Path == "/kabusapi/token" {
			if r.Method != "POST" || r.Header.Get("X-API-KEY") != "" {
				t.Error("bad authentication headers/method")
			}
			fmt.Fprint(w, `{"ResultCode":0,"Token":"test-only-token"}`)
			return
		}
		if r.Header.Get("X-API-KEY") != "test-only-token" {
			t.Error("missing token")
		}
		if strings.HasSuffix(r.URL.Path, "positions") {
			fmt.Fprint(w, `[]`)
		} else {
			fmt.Fprint(w, `{"CurrentPrice":null}`)
		}
	})
	ctx := context.Background()
	if _, err := client.Cash(ctx); err == nil {
		t.Fatal("unauthenticated read succeeded")
	}
	if err := client.Authenticate(ctx, "test-only-password"); err != nil {
		t.Fatal(err)
	}
	for _, call := range []func() error{
		func() error { _, err := client.Cash(ctx); return err },
		func() error { _, err := client.Margin(ctx); return err },
		func() error { _, err := client.Positions(ctx, false); return err },
		func() error { _, err := client.Positions(ctx, true); return err },
		func() error { _, err := client.Board(ctx, "130A@1"); return err },
	} {
		if err := call(); err != nil {
			t.Fatal(err)
		}
	}
	if len(calls) != 6 {
		t.Fatalf("got %d requests", len(calls))
	}
}

func TestErrorsNeverEchoResponse(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
	}{
		{401, `{"Token":"do-not-log-this","Message":"do-not-log-this"}`},
		{429, `do-not-log-this`},
		{200, `do-not-log-this`},
		{200, `{"Code":4001001,"Message":"do-not-log-this"}`},
		{200, `null`},
		{200, `[]`},
	} {
		t.Run(fmt.Sprint(tc.status, tc.body), func(t *testing.T) {
			count := 0
			client := fixture(t, func(w http.ResponseWriter, r *http.Request) {
				count++
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			})
			client.token = "test-only-token"
			_, err := client.Cash(context.Background())
			if err == nil || strings.Contains(err.Error(), "do-not-log-this") {
				t.Fatalf("unsafe error: %v", err)
			}
			if count != 1 {
				t.Fatal("unexpected retry")
			}
			if tc.status == 401 && client.token != "" {
				t.Fatal("expired token retained")
			}
		})
	}
}

func TestRejectRedirect(t *testing.T) {
	destination := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("redirect leaked credentials") }))
	defer destination.Close()
	client := fixture(t, func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, destination.URL, 307) })
	if err := client.Authenticate(context.Background(), "test-only-password"); err == nil {
		t.Fatal("redirect accepted")
	}
}

func TestCancellationAndEnvironment(t *testing.T) {
	if _, err := newClient("https://example.com"); err == nil {
		t.Fatal("external address accepted")
	}
	client := fixture(t, func(http.ResponseWriter, *http.Request) { t.Error("canceled request reached server") })
	client.token = "test-only-token"
	client.next = time.Now().Add(time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.Cash(ctx); err == nil {
		t.Fatal("cancellation ignored")
	}
	for _, symbol := range []string{"7203@9", "7203@27", "../token", "7203@1?x=y", ""} {
		if ValidateSymbol(symbol) == nil {
			t.Errorf("bad symbol accepted: %s", symbol)
		}
	}
}

func TestCallerDeadlinePreservedWithoutTransportDetails(t *testing.T) {
	for _, phase := range []string{"rate wait", "headers", "body", "client timeout"} {
		t.Run(phase, func(t *testing.T) {
			client := fixture(t, func(w http.ResponseWriter, r *http.Request) {
				if phase == "body" {
					fmt.Fprint(w, `{"incomplete":`)
					w.(http.Flusher).Flush()
				}
				<-r.Context().Done()
			})
			client.token = "synthetic-only"
			ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
			defer cancel()
			if phase == "rate wait" {
				client.next = time.Now().Add(time.Hour)
			}
			if phase == "client timeout" {
				ctx = context.Background()
				client.http.Timeout = 20 * time.Millisecond
			}
			_, err := client.Cash(ctx)
			if err == nil || errors.Is(err, context.DeadlineExceeded) == (phase == "client timeout") || strings.Contains(err.Error(), "http://") || strings.Contains(err.Error(), "synthetic-only") {
				t.Fatalf("incorrect deadline or unsafe error: %v", err)
			}
		})
	}
}

func TestHistoryHasDedicatedBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client, transport := budgetClient(t)
		client.token = "synthetic-only"
		ctx := t.Context()
		for range 2 {
			if _, err := client.TimeAndSales(ctx, "0000@1"); err != nil {
				t.Fatal(err)
			}
			if _, err := client.Cash(ctx); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := client.TimeAndSales(ctx, "0000@1"); err != nil {
			t.Fatal(err)
		}
		transport.checkSpacing(t, 250*time.Millisecond, 750*time.Millisecond, 250*time.Millisecond, 750*time.Millisecond)
	})
}

func TestHistoryHasExactAllowlist(t *testing.T) {
	for _, path := range []string{"/timeandsales/7203@1?after=1", "/timeandsales/7203@1/../sendorder", "/timeandsales/7203@9", "/timeandsales/"} {
		if allowed("GET", path) {
			t.Fatal("unsafe history path allowed")
		}
	}
	if allowed("POST", "/timeandsales/7203@1") {
		t.Fatal("history write allowed")
	}
}

func TestLargeHistoryDoesNotIncreaseOrdinaryResponseLimit(t *testing.T) {
	body := `{"padding":"` + strings.Repeat("x", 9<<20) + `"}`
	client := fixture(t, func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, body) })
	client.token = "synthetic-only"
	if _, err := client.TimeAndSales(context.Background(), "7203@1"); err != nil {
		t.Fatal("available history truncated by board limit")
	}
	if _, err := client.Board(context.Background(), "7203@1"); err == nil {
		t.Fatal("ordinary API response limit increased")
	}
}
