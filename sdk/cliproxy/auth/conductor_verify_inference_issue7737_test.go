package auth

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MoeForge/moego/ojson"
	"github.com/google/uuid"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/auth/codex"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
)

type issue7737RoundTripper struct {
	name string
}

func (rt *issue7737RoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("unexpected live http call in unit test")
}

type issue7737RoundTripperProvider struct {
	mu    sync.Mutex
	calls int
	rt    http.RoundTripper
}

func (p *issue7737RoundTripperProvider) RoundTripperFor(*Auth) http.RoundTripper {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	return p.rt
}

func (p *issue7737RoundTripperProvider) callCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

type issue7737ResultHook struct {
	mu      sync.Mutex
	results []Result
}

func (*issue7737ResultHook) OnAuthRegistered(context.Context, *Auth) {}
func (*issue7737ResultHook) OnAuthUpdated(context.Context, *Auth)    {}
func (h *issue7737ResultHook) OnResult(_ context.Context, res Result) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.results = append(h.results, res)
}

func (h *issue7737ResultHook) snapshot() []Result {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]Result, len(h.results))
	copy(out, h.results)
	return out
}

type issue7737VerifyExecutor struct {
	id string

	mu sync.Mutex

	shouldPrepare func(*Auth) bool
	onPrepare     func(context.Context, *Auth) (*Auth, error)
	onStream      func(context.Context, *Auth, cliproxyexecutor.Request, cliproxyexecutor.Options) (*cliproxyexecutor.StreamResult, error)
	onExecute     func(context.Context, *Auth, cliproxyexecutor.Request, cliproxyexecutor.Options) (cliproxyexecutor.Response, error)
	onRefresh     func(context.Context, *Auth) (*Auth, error)

	prepareCalls atomic.Int32
	streamCalls  atomic.Int32
	executeCalls atomic.Int32
	refreshCalls atomic.Int32

	lastModel      string
	lastPayload    []byte
	lastStreamAuth *Auth
}

func (e *issue7737VerifyExecutor) Identifier() string { return e.id }

func (e *issue7737VerifyExecutor) ShouldPrepareRequestAuth(auth *Auth) bool {
	if e.shouldPrepare != nil {
		return e.shouldPrepare(auth)
	}
	return false
}

func (e *issue7737VerifyExecutor) PrepareRequestAuth(ctx context.Context, auth *Auth) (*Auth, error) {
	e.prepareCalls.Add(1)
	if e.onPrepare != nil {
		return e.onPrepare(ctx, auth)
	}
	return auth, nil
}

func (e *issue7737VerifyExecutor) Execute(ctx context.Context, auth *Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	e.executeCalls.Add(1)
	e.mu.Lock()
	e.lastModel = req.Model
	e.lastPayload = append([]byte(nil), req.Payload...)
	e.mu.Unlock()
	if e.onExecute != nil {
		return e.onExecute(ctx, auth, req, opts)
	}
	return cliproxyexecutor.Response{Payload: []byte(`{"id":"resp_ok","status":"completed"}`)}, nil
}

func issue7737CompletedStream() <-chan cliproxyexecutor.StreamChunk {
	ch := make(chan cliproxyexecutor.StreamChunk, 1)
	ch <- cliproxyexecutor.StreamChunk{Payload: []byte(`data: {"type":"response.completed","response":{"status":"completed"}}` + "\n\n")}
	close(ch)
	return ch
}

func (e *issue7737VerifyExecutor) ExecuteStream(ctx context.Context, auth *Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (*cliproxyexecutor.StreamResult, error) {
	e.streamCalls.Add(1)
	e.mu.Lock()
	e.lastModel = req.Model
	e.lastPayload = append([]byte(nil), req.Payload...)
	if auth != nil {
		e.lastStreamAuth = auth.Clone()
	}
	e.mu.Unlock()
	if e.onStream != nil {
		return e.onStream(ctx, auth, req, opts)
	}
	return &cliproxyexecutor.StreamResult{Chunks: issue7737CompletedStream()}, nil
}

func (e *issue7737VerifyExecutor) Refresh(ctx context.Context, auth *Auth) (*Auth, error) {
	e.refreshCalls.Add(1)
	if e.onRefresh != nil {
		return e.onRefresh(ctx, auth)
	}
	return auth, nil
}

func (*issue7737VerifyExecutor) CountTokens(context.Context, *Auth, cliproxyexecutor.Request, cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	return cliproxyexecutor.Response{}, nil
}

func (*issue7737VerifyExecutor) HttpRequest(context.Context, *Auth, *http.Request) (*http.Response, error) {
	return nil, errors.New("not implemented")
}

func TestVerifyInference_ModelSelectionAndThinkingBudget_Issue7737(t *testing.T) {
	ctx := WithSkipPersist(context.Background())

	t.Run("codex retains max_output_tokens=16 floor", func(t *testing.T) {
		exec := &issue7737VerifyExecutor{id: "codex"}
		m := NewManager(nil, nil, nil)
		m.RegisterExecutor(exec)

		authID := "codex-verify-budget-" + uuid.NewString()
		auth := &Auth{
			ID:       authID,
			Provider: "codex",
			Status:   StatusActive,
			Metadata: map[string]any{"type": "codex", "access_token": "at"},
		}
		if _, errReg := m.Register(ctx, auth); errReg != nil {
			t.Fatalf("Register error: %v", errReg)
		}
		registry.GetGlobalRegistry().RegisterClient(authID, "codex", []*registry.ModelInfo{{ID: "gpt-5.6-sol"}})
		t.Cleanup(func() { registry.GetGlobalRegistry().UnregisterClient(authID) })

		if _, errVerify := m.VerifyInference(ctx, authID, "gpt-5.6-sol"); errVerify != nil {
			t.Fatalf("VerifyInference error = %v", errVerify)
		}
		if got := ojson.GetBytes(exec.lastPayload, "max_output_tokens").Int(); got != 16 {
			t.Fatalf("codex verify max_output_tokens = %d, want 16; payload=%s", got, string(exec.lastPayload))
		}
	})
}

type issue7737RetryAfterError struct {
	status     int
	msg        string
	retryAfter *time.Duration
}

func (e issue7737RetryAfterError) Error() string              { return e.msg }
func (e issue7737RetryAfterError) StatusCode() int            { return e.status }
func (e issue7737RetryAfterError) RetryAfter() *time.Duration { return e.retryAfter }

type issue7737CredentialScopedError struct {
	status int
	msg    string
}

func (e issue7737CredentialScopedError) Error() string            { return e.msg }
func (e issue7737CredentialScopedError) StatusCode() int          { return e.status }
func (e issue7737CredentialScopedError) IsCredentialScoped() bool { return true }

func TestVerifyInference_UnauthorizedAfterReplacementReturnsSupersededWithoutRetry_Issue7737(t *testing.T) {
	ctx := WithSkipPersist(context.Background())

	t.Run("Codex partial CodexRefreshPatch merge after in-place SIWC Update returns 409 credential_superseded without retry", func(t *testing.T) {
		refreshStarted := make(chan struct{})
		releaseRefresh := make(chan struct{})
		exec := &issue7737VerifyExecutor{
			id: "codex",
			onStream: func(_ context.Context, a *Auth, _ cliproxyexecutor.Request, _ cliproxyexecutor.Options) (*cliproxyexecutor.StreamResult, error) {
				if tok, _ := a.Metadata["access_token"].(string); tok == "outer-old-at" {
					return nil, &Error{Code: "unauthorized", Message: "outer token revoked", HTTPStatus: http.StatusUnauthorized}
				}
				return &cliproxyexecutor.StreamResult{Chunks: issue7737CompletedStream()}, nil
			},
			onRefresh: func(_ context.Context, a *Auth) (*Auth, error) {
				close(refreshStarted)
				<-releaseRefresh
				cloned := a.Clone()
				cloned.Metadata["access_token"] = "outer-rotated-at"
				cloned.Metadata["refresh_token"] = "outer-rotated-rt"
				cloned.CodexRefreshPatch = codex.NewCredentialRefreshPatch(a.Metadata, cloned.Metadata, true, false)
				return cloned, nil
			},
		}

		m := NewManager(nil, nil, nil)
		m.RegisterExecutor(exec)

		authID := "codex-verify-partial-patch-superseded-" + uuid.NewString()
		initial := &Auth{
			ID:       authID,
			Provider: "codex",
			Status:   StatusActive,
			Metadata: map[string]any{
				"type":          "codex",
				"access_token":  "outer-old-at",
				"refresh_token": "outer-old-rt",
				"siwc": map[string]any{
					"access_token":  "siwc-old-at",
					"refresh_token": "siwc-old-rt",
				},
			},
		}
		if _, errReg := m.Register(ctx, initial); errReg != nil {
			t.Fatalf("Register error: %v", errReg)
		}

		type verifyRes struct {
			auth *Auth
			err  error
		}
		resCh := make(chan verifyRes, 1)
		go func() {
			got, errV := m.VerifyInference(ctx, authID, "gpt-5.6-sol")
			resCh <- verifyRes{auth: got, err: errV}
		}()

		<-refreshStarted
		replacedSIWC := initial.Clone()
		replacedSIWC.Metadata["siwc"] = map[string]any{
			"access_token":  "siwc-admin-new-at",
			"refresh_token": "siwc-admin-new-rt",
		}
		if _, errUpd := m.Update(ctx, replacedSIWC); errUpd != nil {
			t.Fatalf("Update SIWC replacement error: %v", errUpd)
		}
		close(releaseRefresh)

		res := <-resCh
		var authErr *Error
		if !errors.As(res.err, &authErr) || authErr.HTTPStatus != http.StatusConflict || authErr.Code != "credential_superseded" {
			t.Fatalf("VerifyInference error = %v, want 409 credential_superseded", res.err)
		}
		if exec.streamCalls.Load() != 1 {
			t.Fatalf("ExecuteStream calls = %d, want 1 (must not retry after partial patch on superseded credential)", exec.streamCalls.Load())
		}
		current, ok := m.GetByID(authID)
		if !ok || current == nil {
			t.Fatal("replacement auth missing")
		}
		if current.InferenceVerified {
			t.Fatal("externally updated Codex credential must not be marked InferenceVerified")
		}
		// Outer rotated token should still be safely preserved by CodexRefreshPatch merge.
		if gotOuter, _ := current.Metadata["refresh_token"].(string); gotOuter != "outer-rotated-rt" {
			t.Fatalf("outer rotated refresh_token = %q, want outer-rotated-rt preserved", gotOuter)
		}
	})

}

type issue7737UpdateHook struct {
	onUpdated func(*Auth)
}

func (*issue7737UpdateHook) OnAuthRegistered(context.Context, *Auth) {}
func (h *issue7737UpdateHook) OnAuthUpdated(_ context.Context, auth *Auth) {
	if h.onUpdated != nil {
		h.onUpdated(auth)
	}
}
func (*issue7737UpdateHook) OnResult(context.Context, Result) {}
