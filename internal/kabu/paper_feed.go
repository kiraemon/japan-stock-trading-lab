package kabu

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

var ErrPaperFeed = errors.New("ペーパー用PUSHの接続状態または銘柄登録を確認してください")

// PaperFeed exposes only authentication, one additive subscription and one
// receive-only PUSH stream under the same owner as the existing REST client.
type PaperFeed struct {
	mu sync.Mutex
	c  *Client

	authAttempted, registerAttempted, registered, pushAttempted, closed bool
	stream                                                              *PaperStream
}

func OpenPaperFeed(environment Environment) (*PaperFeed, error) {
	c, err := Open(environment)
	if err != nil {
		return nil, err
	}
	return &PaperFeed{c: c}, nil
}

func (p *PaperFeed) Authenticate(ctx context.Context, password string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || p.authAttempted {
		return ErrPaperFeed
	}
	p.authAttempted = true
	return p.c.Authenticate(ctx, password)
}

type subscription struct {
	Symbol   string
	Exchange int
}

func (p *PaperFeed) Register(ctx context.Context, symbols []string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || p.registerAttempted {
		return ErrPaperFeed
	}
	p.registerAttempted = true
	c := p.c
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token == "" || ctx.Err() != nil || len(symbols) == 0 || len(symbols) > 50 {
		return ErrPaperFeed
	}
	wanted := make(map[subscription]bool, len(symbols))
	list := make([]subscription, 0, len(symbols))
	for _, symbol := range symbols {
		if ValidateSymbol(symbol) != nil || !strings.HasSuffix(symbol, "@1") {
			return ErrPaperFeed
		}
		s := subscription{symbol[:4], 1}
		if wanted[s] {
			return ErrPaperFeed
		}
		wanted[s] = true
		list = append(list, s)
	}
	body, _ := json.Marshal(struct{ Symbols []subscription }{list})
	raw, err := c.dispatch(ctx, http.MethodPut, "/register", body)
	if err != nil || ctx.Err() != nil || !registeredAll(raw, wanted) {
		return ErrPaperFeed
	}
	p.registered = true
	return nil
}

func registeredAll(raw []byte, wanted map[subscription]bool) bool {
	var payload map[string]json.RawMessage
	if len(raw) > 64<<10 || json.Unmarshal(raw, &payload) != nil {
		return false
	}
	for key, data := range payload {
		if key == "RegistList" {
			continue
		}
		var code *int
		if key != "Code" || json.Unmarshal(data, &code) != nil || code == nil || *code != 0 {
			return false
		}
	}
	var list []subscription
	if json.Unmarshal(payload["RegistList"], &list) != nil || len(list) < len(wanted) || len(list) > 50 {
		return false
	}
	seen := make(map[subscription]bool, len(list))
	for _, item := range list {
		if item.Symbol == "" || item.Exchange < 1 || seen[item] {
			return false
		}
		seen[item] = true
	}
	for item := range wanted {
		if !seen[item] {
			return false
		}
	}
	return true
}

// OpenPush starts a TLS-free loopback WebSocket with no credentials in its
// handshake. Only the protocol's close and pong frames are sent.
func (p *PaperFeed) OpenPush(ctx context.Context) (*PaperStream, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || !p.registered || p.pushAttempted || ctx.Err() != nil {
		return nil, ErrPaperFeed
	}
	p.pushAttempted = true
	u, err := url.Parse(p.c.base)
	if err != nil || u.Scheme != "http" || u.Path != "/kabusapi" || u.RawQuery != "" || u.User != nil || u.Fragment != "" {
		return nil, ErrPaperFeed
	}
	if host := u.Hostname(); host != "localhost" && !net.ParseIP(host).IsLoopback() {
		return nil, ErrPaperFeed
	}
	u.Scheme = "ws"
	u.Path += "/websocket"
	client := *p.c.http
	client.Timeout = 0
	dial, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	conn, response, err := websocket.Dial(dial, u.String(), &websocket.DialOptions{HTTPClient: &client})
	if err != nil {
		if response != nil && response.Body != nil {
			_ = response.Body.Close()
		}
		return nil, ErrPaperFeed
	}
	conn.SetReadLimit(1 << 20)
	p.stream = &PaperStream{conn: conn}
	return p.stream, nil
}

func (p *PaperFeed) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	p.closed = true
	if p.stream != nil {
		p.stream.Close()
	}
	p.c.Close()
}

type PaperStream struct {
	conn *websocket.Conn
	once sync.Once
}

func (s *PaperStream) Receive(ctx context.Context) ([]byte, error) {
	kind, raw, err := s.conn.Read(ctx)
	if err != nil || kind != websocket.MessageText || len(raw) == 0 {
		return nil, ErrPaperFeed
	}
	return raw, nil
}

func (s *PaperStream) Close() { s.once.Do(func() { _ = s.conn.CloseNow() }) }
