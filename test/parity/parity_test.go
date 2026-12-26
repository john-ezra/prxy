//go:build parity

package parity

import (
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MoeForge/moego/ojson"
	"github.com/gorilla/websocket"
)

const (
	proxy   = "127.0.0.1:18317"
	session = "33333333-4444-4555-8666-777777777777"
	claude  = "claude-sonnet-5-5"
	codex   = "gpt-5.6-sol"
)

const config = `config-version: 8
server:
  host: 127.0.0.1
  port: 18317
  server-id: 12345678-1234-4234-8234-123456789012
access:
  api-keys: [local-fixture]
management:
  disable-control-panel: true
routing:
  session-affinity: true
oauth:
  auth-dir: %s/auths
`
const keys = `api-keys:
  claude:
    - name: claude
      keys:
        - {api-key: sk-ant-api03-fixture-primary, priority: 10}
        - {api-key: sk-ant-api03-fixture-backup, priority: 1}
  codex:
    - name: codex
      base-url: https://chatgpt.com/backend-api/codex
      keys:
        - {api-key: sk-local-primary, priority: 10, websockets: true}
        - {api-key: sk-local-backup, priority: 1, websockets: true}
`

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func start(t *testing.T, binary string, oauth bool) func() {
	t.Helper()
	dir := t.TempDir()
	must(t, os.Mkdir(dir+"/auths", 0700))
	cfg := fmt.Sprintf(config, dir)
	if oauth {
		for i, name := range []string{"primary", "backup"} {
			for provider, fields := range map[string]string{
				"claude": fmt.Sprintf(`"access_token":"sk-ant-oat-fixture-%s","account_uuid":"aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa%d","claude_device_ids":["%064d"],"subscription_type":"max"`, name, i, i),
				"codex":  fmt.Sprintf(`"access_token":"local-%s","account_id":"account-%d","plan_type":"pro","websockets":true`, name, i),
			} {
				id := provider + "-" + name
				record := fmt.Sprintf(`{"type":%q,"email":"%s@example.invalid","priority":%d,"expired":"2099-01-01T00:00:00Z",%s}`, provider, id, 10-i, fields)
				must(t, os.WriteFile(dir+"/auths/"+id+".json", []byte(record), 0600))
			}
		}
	} else {
		cfg += keys
	}
	must(t, os.WriteFile(dir+"/config.yaml", []byte(cfg), 0600))
	cmd := exec.CommandContext(t.Context(), binary, "-local-model", "-config", dir+"/config.yaml")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "HOME="+dir)
	must(t, cmd.Start())
	return func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }
}

func models(t *testing.T, binary string) map[string]string {
	t.Helper()
	req, err := http.NewRequest("GET", "http://"+proxy+"/v1/models", nil)
	must(t, err)
	req.Header.Set("Authorization", "Bearer local-fixture")
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	deadline := time.After(10 * time.Second)
	for {
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			data, err := io.ReadAll(resp.Body)
			resp.Body.Close()
			must(t, err)
			result := map[string]string{}
			for _, model := range ojson.GetBytes(data, "data").Array() {
				id := model.Get("id").String()
				result[id] = model.Raw
			}
			if resp.StatusCode == 200 && result[claude] != "" && result[codex] != "" {
				return result
			}
		}
		select {
		case <-ticker.C:
		case <-deadline:
			t.Fatalf("%s did not expose %s and %s", binary, claude, codex)
		}
	}
}

type probe struct {
	name, route, model, body string
}

func probes(ids []string) []probe {
	var cases []probe
	for _, m := range ids {
		switch {
		case strings.HasPrefix(m, "claude-"):
			cases = append(cases, probe{m, "/v1/messages", m, `"max_tokens":2048,"messages":[{"role":"user","content":"hello"}]`})
		case strings.HasPrefix(m, "gpt-image-"):
			cases = append(cases, probe{m, "/v1/images/generations", m, `"prompt":"test image","size":"1024x1024"`})
		default:
			cases = append(cases, probe{m, "/v1/responses", m, `"input":"hello","reasoning":{"effort":"high"},"prompt_cache_key":"` + session + `"`})
		}
	}
	const messages = `"messages":[{"role":"user","content":"hello"}]`
	const history = `"input":[{"role":"user","content":"list"},{"type":"function_call","call_id":"call_1","name":"list","arguments":"{}"},{"type":"function_call_output","call_id":"call_1","output":"ok"}],"tools":[{"type":"function","name":"list","parameters":{"type":"object"}}],"reasoning":{"effort":"high","summary":"auto"},"prompt_cache_key":"` + session + `"`
	for _, m := range []string{claude, codex} {
		cases = append(cases, probe{"chat " + m, "/v1/chat/completions", m, messages + `,"reasoning_effort":"high","tools":[{"type":"function","function":{"name":"list","parameters":{"type":"object"}}}]`})
	}
	return append(cases,
		probe{"count", "/v1/messages/count_tokens", claude, messages},
		probe{"Claude stream", "/v1/messages", claude, messages + `,"stream":true,"max_tokens":4096,"system":[{"type":"text","text":"x-anthropic-billing-header: cc_version=2.1.316.179; cc_entrypoint=t3-code; cc_prompt_id=` + session + `;"}],"tools":[{"name":"Bash","input_schema":{"type":"object"}}],"thinking":{"type":"adaptive"},"output_config":{"effort":"high"}`},
		probe{"Codex stream", "/v1/responses", codex, history + `,"stream":true`},
		probe{"compact", "/backend-api/codex/responses/compact", codex, history},
		probe{"websocket", "/v1/responses", codex, history + `,"type":"response.create"`},
	)
}

func (p probe) send(t *testing.T, wantStatus int) {
	t.Helper()
	body := fmt.Sprintf(`{"model":%q,%s}`, p.model, p.body)
	h := http.Header{}
	h.Set("Authorization", "Bearer local-fixture")
	h.Set("User-Agent", "T3 Code/0.170.0 (Mac OS 27.2.1; arm64) unknown (T3 Code; 0.1.12)")
	if strings.HasPrefix(p.route, "/v1/messages") {
		h.Set("User-Agent", "claude-cli/2.1.357 (external, t3-code, agent-sdk/0.3.276)")
		h.Set("X-App", "cli")
		h.Set("Anthropic-Beta", "claude-code-20250219,interleaved-thinking-2025-05-14")
		h.Set("Anthropic-Version", "2023-06-01")
		h.Set("X-Claude-Code-Session-Id", session)
	} else if strings.Contains(p.route, "/responses") {
		h.Set("Originator", "T3 Code")
		h.Set("Session_id", session)
		h.Set("Conversation_id", session)
		h.Set("X-Codex-Window-Id", session+":0")
	}
	if p.name == "websocket" {
		c, _, err := websocket.DefaultDialer.Dial("ws://"+proxy+p.route, h)
		must(t, err)
		defer c.Close()
		must(t, c.WriteMessage(websocket.TextMessage, []byte(body)))
		for {
			_, data, err := c.ReadMessage()
			must(t, err)
			switch ojson.GetBytes(data, "type").String() {
			case "response.completed":
				return
			case "error", "response.failed":
				t.Fatal("websocket provider call failed")
			}
		}
	}
	req, err := http.NewRequest("POST", "http://"+proxy+p.route, strings.NewReader(body))
	must(t, err)
	req.Header = h
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	must(t, err)
	defer resp.Body.Close()
	_, err = io.Copy(io.Discard, resp.Body)
	must(t, err)
	if resp.StatusCode != wantStatus {
		t.Fatalf("%s: client status %d, expected %d", p.name, resp.StatusCode, wantStatus)
	}
}

func run(t *testing.T, events <-chan capture, binary string, oauth bool) (map[string]string, map[string]capture) {
	t.Helper()
	stop := start(t, binary, oauth)
	defer stop()
	catalog := models(t, binary)
	out := map[string]capture{}
	if binary == "/prxy" {
		// Only the fork rejects attempts to translate between native providers.
		for _, p := range []probe{
			{"Messages to Codex", "/v1/messages", codex, `"max_tokens":2048,"messages":[{"role":"user","content":"hello"}]`},
			{"Responses to Claude", "/v1/responses", claude, `"input":"hello"`},
		} {
			p.send(t, http.StatusBadRequest)
			if len(events) != 0 {
				t.Fatalf("%s reached a provider", p.name)
			}
		}
	}
	check := func(p probe, expected ...string) {
		t.Helper()
		p.send(t, http.StatusOK)
		if len(events) != len(expected) {
			t.Fatalf("%s %s: %d provider requests, expected %d", binary, p.name, len(events), len(expected))
		}
		for _, account := range expected {
			event := <-events
			if event.account() != account || ojson.Get(event.Body, "model").String() != p.model || (p.name == "websocket") != (event.Method == "GET") {
				t.Fatalf("%s %s: unexpected model, transport or account (wanted %s)", binary, p.name, account)
			}
			out[p.name+" "+account] = event
		}
	}
	for _, p := range probes(slices.Sorted(maps.Keys(catalog))) {
		check(p, "primary")
	}
	check(probe{"Claude 429", "/v1/messages", claude, `"max_tokens":2048,"messages":[{"role":"user","content":"failover-probe"}]`}, "primary", "backup")
	check(probe{"Claude follow-up", "/v1/messages", claude, `"max_tokens":2048,"messages":[{"role":"user","content":"continue"}]`}, "backup")
	check(probe{"Codex 429", "/v1/responses", codex, `"input":"failover-probe"`}, "primary", "backup")
	check(probe{"Codex follow-up", "/v1/responses", codex, `"input":"continue"`}, "backup")
	return catalog, out
}

func TestProviderParity(t *testing.T) {
	if os.Getenv("SSL_CERT_FILE") != "/fixture/receiver.crt" {
		t.Fatal("run via bash test/parity/run.sh UPSTREAM_BINARY PRXY_BINARY")
	}
	for _, mode := range []string{"API_keys", "OAuth"} {
		t.Run(mode, func(t *testing.T) {
			events := receiver(t)
			a, upstream := run(t, events, "/upstream", mode == "OAuth")
			b, candidate := run(t, events, "/prxy", mode == "OAuth")
			if !reflect.DeepEqual(a, b) {
				t.Error("advertised model catalogs differ")
			}
			for label, ref := range upstream {
				compare(t, label, ref, candidate[label])
			}
			t.Logf("%d models, %d outbound requests per binary", len(a), len(upstream))
		})
	}
}
