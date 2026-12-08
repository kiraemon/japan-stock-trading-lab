package kabu

import (
	"context"
	"crypto/rand"
	"io"
	"net/http"
	"strings"
	"testing"
)

type mockReadTransport func(*http.Request) (*http.Response, error)

func (f mockReadTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestReadOnlyClientRejectsInvalidInputBeforeTransport(t *testing.T) {
	bad, err := open(Environment("invalid"), `Local\JSA.Test.InvalidEnvironment.`+rand.Text())
	if bad != nil {
		bad.Close()
	}
	if bad != nil || err == nil || !strings.Contains(err.Error(), "接続環境") {
		t.Fatalf("invalid environment created a client: %v", err)
	}
	c, err := newClient(Test)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	c.http.Transport = mockReadTransport(func(*http.Request) (*http.Response, error) {
		t.Fatal("invalid input reached the HTTP transport")
		return nil, nil
	})
	c.token = "synthetic-previous-token"
	if err := c.Authenticate(t.Context(), ""); err == nil || !strings.Contains(err.Error(), "パスワードが空") {
		t.Fatalf("empty password returned %v", err)
	}
	for _, read := range []func(context.Context, string) ([]byte, error){
		func(ctx context.Context, s string) ([]byte, error) { return c.Board(ctx, s) },
		func(ctx context.Context, s string) ([]byte, error) { return c.TimeAndSales(ctx, s) },
	} {
		if raw, err := read(t.Context(), "invalid"); raw != nil || err == nil || !strings.Contains(err.Error(), "銘柄") {
			t.Fatalf("invalid symbol returned %q, %v", raw, err)
		}
	}
	c.base = "http://[::1"
	if raw, err := c.Cash(t.Context()); raw != nil || err == nil || !strings.Contains(err.Error(), "リクエストを作成できません") {
		t.Fatalf("bad request construction returned %q, %v", raw, err)
	}
}

func TestRejectedReauthenticationRevokesPriorTokenAndExposesNoResponse(t *testing.T) {
	for _, tc := range []struct{ name, response string }{
		{"wrong schema", `["synthetic-body-marker"]`},
		{"missing result", `{"Token":"synthetic-body-marker"}`},
		{"nonzero result", `{"ResultCode":1,"Token":"synthetic-body-marker"}`},
		{"empty token", `{"ResultCode":0,"Token":"","Message":"synthetic-body-marker"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := newClient(Test)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(c.Close)
			c.token = "synthetic-previous-token"
			calls := 0
			c.http.Transport = mockReadTransport(func(req *http.Request) (*http.Response, error) {
				calls++
				if req.Method != http.MethodPost || req.URL.Path != "/kabusapi/token" || req.Header.Get("X-API-KEY") != "" {
					t.Fatal("unexpected authentication request")
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(tc.response))}, nil
			})
			if err := c.Authenticate(t.Context(), "synthetic-password-marker"); err == nil || err.Error() != "認証応答が不正です" {
				t.Fatalf("invalid authentication returned %v", err)
			}
			if raw, err := c.Cash(t.Context()); raw != nil || err == nil || err.Error() != "API認証が必要です" || calls != 1 {
				t.Fatalf("failed authentication left a usable token or retried: %q, %v, calls=%d", raw, err, calls)
			}
		})
	}
}
