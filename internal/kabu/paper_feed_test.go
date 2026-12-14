package kabu

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func testPaperFeed(t *testing.T) *PaperFeed {
	t.Helper()
	c, err := newClient(Test)
	if err != nil {
		t.Fatal(err)
	}
	p := &PaperFeed{c: c}
	t.Cleanup(p.Close)
	return p
}

func TestPaperFeedSharesTokenAndRegistersOnlyReviewedSymbols(t *testing.T) {
	var requests atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		step := requests.Add(1)
		switch {
		case step == 1 && r.Method == http.MethodPost && r.URL.Path == "/kabusapi/token":
			_, _ = fmt.Fprint(w, `{"ResultCode":0,"Token":"synthetic-token"}`)
		case step == 2 && r.Method == http.MethodPut && r.URL.Path == "/kabusapi/register":
			var req struct{ Symbols []subscription }
			if r.Header.Get("X-API-KEY") != "synthetic-token" || json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Symbols) != 1 || req.Symbols[0] != (subscription{"TEST", 1}) {
				t.Error("unexpected registration input")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_, _ = fmt.Fprint(w, `{"RegistList":[{"Symbol":"KEEP","Exchange":1},{"Symbol":"TEST","Exchange":1}],"Code":0}`)
		case step == 3 && r.Method == http.MethodGet && r.URL.Path == "/kabusapi/websocket":
			if r.Header.Get("X-API-KEY") != "" {
				t.Error("credential on the websocket handshake")
			}
			conn, err := websocket.Accept(w, r, nil)
			if err != nil {
				t.Error(err)
				return
			}
			defer conn.CloseNow()
			ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
			defer cancel()
			if err := conn.Write(ctx, websocket.MessageText, []byte(`{"Symbol":"TEST"}`)); err == nil {
				_ = conn.Write(ctx, websocket.MessageBinary, []byte{1})
			}
		default:
			t.Error("unexpected API request")
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	t.Cleanup(srv.Close)
	p := testPaperFeed(t)
	p.c.base = srv.URL + "/kabusapi"
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := p.Authenticate(ctx, "synthetic-password"); err != nil {
		t.Fatal(err)
	}
	if err := p.Authenticate(ctx, "repeat"); err == nil {
		t.Fatal("repeated authentication")
	}
	if err := p.Register(ctx, []string{"TEST@1"}); err != nil {
		t.Fatal(err)
	}
	if p.Register(ctx, []string{"KEEP@1"}) == nil {
		t.Fatal("repeated registration")
	}
	stream, err := p.OpenPush(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if raw, err := stream.Receive(ctx); err != nil || string(raw) != `{"Symbol":"TEST"}` {
		t.Fatalf("unexpected push: %s %v", raw, err)
	}
	if _, err := stream.Receive(ctx); err == nil {
		t.Fatal("accepted a binary frame")
	}
	if _, err := p.OpenPush(ctx); err == nil || requests.Load() != 3 {
		t.Fatal("duplicate connection or unexpected network request")
	}
	p.Close()
	p.Close()
}

func TestPaperFeedRejectsInvalidRegistrationBeforeNetwork(t *testing.T) {
	for _, symbols := range [][]string{nil, {"BAD"}, {"TEST@3"}, {"TEST@1", "TEST@1"}, make([]string, 51)} {
		p := testPaperFeed(t)
		p.c.token = "synthetic-token"
		if err := p.Register(t.Context(), symbols); err != ErrPaperFeed {
			t.Fatalf("invalid registration %v: %v", symbols, err)
		}
		if _, err := p.OpenPush(t.Context()); err != ErrPaperFeed {
			t.Fatalf("unregistered push: %v", err)
		}
	}
}

func TestInvalidRegistrationResponses(t *testing.T) {
	wanted := map[subscription]bool{{"TEST", 1}: true}
	for _, raw := range []string{`{`, strings.Repeat(" ", 64<<10+1), `{"Other":0}`, `{"Code":null}`, `{"Code":10}`,
		`{"RegistList":null}`, `{"RegistList":[{"Symbol":"KEEP","Exchange":1}]}`, `{"RegistList":[{"Symbol":"TEST","Exchange":1},{"Symbol":"TEST","Exchange":1}]}`} {
		if registeredAll([]byte(raw), wanted) {
			t.Fatalf("accepted response: %.100s", raw)
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusUnauthorized) }))
	t.Cleanup(srv.Close)
	p := testPaperFeed(t)
	p.c.base, p.c.token = srv.URL+"/kabusapi", "synthetic-token"
	if p.Register(t.Context(), []string{"TEST@1"}) != ErrPaperFeed || p.Register(t.Context(), []string{"TEST@1"}) != ErrPaperFeed {
		t.Fatal("accepted failed request or retried")
	}
}

func TestPaperPushRejectsWrongEndpointAndFailedHandshake(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(server.Close)
	for _, base := range []string{"::bad", "https://localhost/kabusapi", "http://invalid.example/kabusapi", server.URL + "/kabusapi"} {
		p := testPaperFeed(t)
		p.c.base, p.registered = base, true
		if _, err := p.OpenPush(t.Context()); err != ErrPaperFeed {
			t.Fatalf("unexpected connection state: %v", err)
		}
	}
}

func TestPaperFeedUsesSharedOwner(t *testing.T) {
	if _, err := OpenPaperFeed("invalid"); err == nil {
		t.Fatal("accepted invalid environment")
	}
	p, err := OpenPaperFeed(Test)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	if other, err := Open(Production); err == nil {
		other.Close()
		t.Fatal("opened a second owner")
	}
}
