//go:build parity

package parity

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/MoeForge/moego/base64"
	"github.com/MoeForge/moego/ojson"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"
)

type capture struct {
	Method, Host, URI, Protocol, SNI, ALPN string
	Version, Cipher                        uint16
	Length                                 int64
	Header                                 http.Header
	Body                                   string
}

func (c capture) account() string {
	auth := c.Header.Get("Authorization") + c.Header.Get("X-Api-Key")
	for _, name := range []string{"primary", "backup"} {
		if strings.HasSuffix(auth, name) {
			return name
		}
	}
	return ""
}

// Compare values without including credentials, prompts or tool arguments in test logs.
func compare(t *testing.T, label string, a, b capture) {
	t.Helper()
	for name, vals := range a.Header {
		if !slices.Equal(vals, b.Header[name]) {
			t.Errorf("%s: changed header %s", label, name)
		}
	}
	for name := range b.Header {
		if _, ok := a.Header[name]; !ok {
			t.Errorf("%s: extra header %s", label, name)
		}
	}
	if a.Body != b.Body {
		t.Errorf("%s: outbound body differs", label)
	}
	a.Body, b.Body = "", ""
	a.Header, b.Header = nil, nil
	if !reflect.DeepEqual(a, b) {
		t.Errorf("%s: transport or destination differs", label)
	}
}

func receiver(t *testing.T) <-chan capture {
	t.Helper()
	events := make(chan capture, 32)
	ln, err := net.Listen("tcp", "127.0.0.1:443")
	must(t, err)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c := capture{r.Method, r.Host, r.RequestURI, r.Proto, r.TLS.ServerName, r.TLS.NegotiatedProtocol, r.TLS.Version, r.TLS.CipherSuite, r.ContentLength, r.Header.Clone(), ""}
		// First-party Claude requests synthesize a fresh ID when the caller omits it.
		if id := c.Header.Get("X-Client-Request-Id"); id != "" && c.Host == "api.anthropic.com" {
			u, err := uuid.Parse(id)
			if err != nil || u.Version() != 4 {
				t.Error("invalid generated Claude request ID")
			}
			c.Header.Set("X-Client-Request-Id", "<uuid-v4>")
		}
		if websocket.IsWebSocketUpgrade(r) {
			var up websocket.Upgrader
			conn, err := up.Upgrade(w, r, nil)
			if err != nil {
				t.Error("receiver websocket upgrade failed")
				return
			}
			defer conn.Close()
			key, err := base64.StdEncoding.DecodeString(c.Header.Get("Sec-WebSocket-Key"))
			if err != nil || len(key) != 16 {
				t.Error("invalid websocket nonce")
			}
			c.Header.Set("Sec-WebSocket-Key", "<nonce>")
			kind, data, err := conn.ReadMessage()
			if err != nil || kind != websocket.TextMessage {
				t.Error("missing websocket request")
				return
			}
			c.Body = string(data)
			events <- c
			for _, event := range []string{created, completed} {
				if err := conn.WriteMessage(websocket.TextMessage, []byte(event)); err != nil {
					t.Error("writing websocket reply")
					return
				}
			}
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error("reading outbound body")
			return
		}
		c.Body = string(body)
		events <- c
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Request-Id", "req_fixture")
		switch {
		case strings.Contains(c.Body, "failover-probe") && c.account() == "primary":
			w.Header().Set("Retry-After", "60")
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprint(w, `{"type":"error","error":{"type":"rate_limit_error","message":"test quota"}}`)
		case strings.HasSuffix(r.URL.Path, "/count_tokens"):
			fmt.Fprint(w, `{"input_tokens":7}`)
		case strings.HasSuffix(r.URL.Path, "/messages"):
			if ojson.GetBytes(body, "stream").Bool() {
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, claudeStream)
			} else {
				fmt.Fprintf(w, `{"type":"message","model":%q,"id":"msg_test","role":"assistant","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":7,"output_tokens":1}}`, ojson.GetBytes(body, "model").String())
			}
		case strings.HasSuffix(r.URL.Path, "/compact"):
			fmt.Fprint(w, `{"id":"cmp_test","object":"response.compaction","output":[]}`)
		case strings.Contains(r.URL.Path, "/images/"):
			fmt.Fprint(w, `{"created":1760000000,"data":[{"b64_json":"Zml4dHVyZQ=="}]}`)
		default:
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "event: response.created\ndata: %s\n\nevent: response.completed\ndata: %s\n\n", created, completed)
		}
	})}
	t.Cleanup(func() { _ = srv.Close() })
	go func() {
		if err := srv.ServeTLS(ln, "/fixture/receiver.crt", "/fixture/receiver.key"); err != http.ErrServerClosed {
			t.Error(err)
		}
	}()
	return events
}

const created = `{"type":"response.created","response":{"id":"resp_test","model":"` + codex + `","status":"in_progress","output":[]}}`
const completed = `{"type":"response.completed","response":{"id":"resp_test","model":"` + codex + `","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":7,"output_tokens":1,"total_tokens":8}}}`
const claudeStream = `event: message_start
data: {"type":"message_start","message":{"id":"msg_test","model":"` + claude + `","type":"message","role":"assistant","content":[],"usage":{"input_tokens":7,"output_tokens":0}}}

event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}

event: content_block_stop
data: {"type":"content_block_stop","index":0}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}

event: message_stop
data: {"type":"message_stop"}

`
