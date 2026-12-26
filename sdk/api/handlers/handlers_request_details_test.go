package handlers

import (
	"context"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/MoeForge/moego/json"
	"github.com/MoeForge/moego/ojson"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	coreexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	sdkconfig "github.com/router-for-me/CLIProxyAPI/v8/sdk/config"
)

func TestGetRequestDetails_PreservesSuffix(t *testing.T) {
	modelRegistry := registry.GetGlobalRegistry()
	now := time.Now().Unix()

	modelRegistry.RegisterClient("test-request-details-gemini", "gemini", []*registry.ModelInfo{
		{ID: "gemini-2.5-pro", Created: now + 30},
		{ID: "gemini-2.5-flash", Created: now + 25},
	})
	modelRegistry.RegisterClient("test-request-details-openai", "openai", []*registry.ModelInfo{
		{ID: "gpt-5.2", Created: now + 20},
	})
	modelRegistry.RegisterClient("test-request-details-claude", "claude", []*registry.ModelInfo{
		{ID: "claude-sonnet-4-5", Created: now + 5},
	})

	// Ensure cleanup of all test registrations.
	clientIDs := []string{
		"test-request-details-gemini",
		"test-request-details-openai",
		"test-request-details-claude",
	}
	for _, clientID := range clientIDs {
		id := clientID
		t.Cleanup(func() {
			modelRegistry.UnregisterClient(id)
		})
	}

	handler := NewBaseAPIHandlers(&sdkconfig.SDKConfig{}, coreauth.NewManager(nil, nil, nil))

	tests := []struct {
		name          string
		inputModel    string
		wantProviders []string
		wantModel     string
		wantErr       bool
	}{
		{
			name:          "numeric suffix preserved",
			inputModel:    "gemini-2.5-pro(8192)",
			wantProviders: []string{"gemini"},
			wantModel:     "gemini-2.5-pro(8192)",
			wantErr:       false,
		},
		{
			name:          "level suffix preserved",
			inputModel:    "gpt-5.2(high)",
			wantProviders: []string{"openai"},
			wantModel:     "gpt-5.2(high)",
			wantErr:       false,
		},
		{
			name:          "no suffix unchanged",
			inputModel:    "claude-sonnet-4-5",
			wantProviders: []string{"claude"},
			wantModel:     "claude-sonnet-4-5",
			wantErr:       false,
		},
		{
			name:          "unknown model with suffix",
			inputModel:    "unknown-model(8192)",
			wantProviders: nil,
			wantModel:     "",
			wantErr:       true,
		},
		{
			name:          "auto suffix resolved",
			inputModel:    "auto(high)",
			wantProviders: []string{"gemini"},
			wantModel:     "gemini-2.5-pro(high)",
			wantErr:       false,
		},
		{
			name:          "special suffix none preserved",
			inputModel:    "gemini-2.5-flash(none)",
			wantProviders: []string{"gemini"},
			wantModel:     "gemini-2.5-flash(none)",
			wantErr:       false,
		},
		{
			name:          "special suffix auto preserved",
			inputModel:    "claude-sonnet-4-5(auto)",
			wantProviders: []string{"claude"},
			wantModel:     "claude-sonnet-4-5(auto)",
			wantErr:       false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			providers, model, errMsg := handler.getRequestDetails(tt.inputModel)
			if (errMsg != nil) != tt.wantErr {
				t.Fatalf("getRequestDetails() error = %v, wantErr %v", errMsg, tt.wantErr)
			}
			if errMsg != nil {
				return
			}
			if !reflect.DeepEqual(providers, tt.wantProviders) {
				t.Fatalf("getRequestDetails() providers = %v, want %v", providers, tt.wantProviders)
			}
			if model != tt.wantModel {
				t.Fatalf("getRequestDetails() model = %v, want %v", model, tt.wantModel)
			}
		})
	}
}

func TestGetRequestDetails_UnknownModelErrorResistsJSONInjection(t *testing.T) {
	handler := NewBaseAPIHandlers(&sdkconfig.SDKConfig{}, coreauth.NewManager(nil, nil, nil))

	for _, model := range []string{
		"unroutable-model",
		`foo"bar`,
		`x","code":"insufficient_quota","x":"`,
		`x"}}`,
		`foo\bar`,
		"foo\nbar",
	} {
		t.Run(model, func(t *testing.T) {
			_, _, errMsg := handler.getRequestDetails(model)
			if errMsg == nil || errMsg.Error == nil {
				t.Fatal("expected an error for an unroutable model")
			}
			if errMsg.StatusCode != http.StatusBadRequest {
				t.Fatalf("status = %d, want %d", errMsg.StatusCode, http.StatusBadRequest)
			}
			body := errMsg.Error.Error()
			if !json.Valid([]byte(body)) {
				t.Fatalf("error body is not valid JSON: %s", body)
			}
			if got := ojson.Get(body, "error.code").String(); got != "model_not_found" {
				t.Fatalf("error code = %q, want model_not_found; the caller controlled the body: %s", got, body)
			}
			if got, want := ojson.Get(body, "error.message").String(), "unknown provider for model "+model; got != want {
				t.Fatalf("error message = %q, want %q", got, want)
			}
		})
	}
}

func TestGetRequestDetails_ImageModelReturns503(t *testing.T) {
	handler := NewBaseAPIHandlers(&sdkconfig.SDKConfig{}, coreauth.NewManager(nil, nil, nil))

	imageOnlyModels := []string{
		"gpt-image-1.5",
		"gpt-image-2",
		"codex/gpt-image-2",
		"gpt-image-2.5-flare",
		"codex/gpt-image-2.5-flare",
		"gpt-image-2.5-sunburst",
		"codex/gpt-image-2.5-sunburst",
		"gpt-image-2.5",
		"codex/gpt-image-2.5",
		"gpt-image-2.6-flare",
		"codex/gpt-image-2.6-flare",
		"gpt-image-2.6-sunburst",
		"codex/gpt-image-2.6-sunburst",
		"gpt-image-2.6",
		"codex/gpt-image-2.6",
	}
	for _, model := range imageOnlyModels {
		t.Run(model, func(t *testing.T) {
			_, _, errMsg := handler.getRequestDetails(model)
			if errMsg == nil {
				t.Fatalf("expected error for %s, got nil", model)
			}
			if errMsg.StatusCode != http.StatusServiceUnavailable {
				t.Fatalf("unexpected status code: got %d want %d", errMsg.StatusCode, http.StatusServiceUnavailable)
			}
			if errMsg.Error == nil {
				t.Fatalf("expected error message, got nil")
			}
			msg := errMsg.Error.Error()
			if !strings.Contains(msg, "/v1/images/generations") || !strings.Contains(msg, "/v1/images/edits") {
				t.Fatalf("unexpected error message: %q", msg)
			}
		})
	}
}

func TestValidateImageOnlyModel_AllowsImageEndpoints(t *testing.T) {
	handler := NewBaseAPIHandlers(&sdkconfig.SDKConfig{}, coreauth.NewManager(nil, nil, nil))

	imageOnlyModels := []string{
		"gpt-image-1.5",
		"gpt-image-2",
		"codex/gpt-image-2",
		"gpt-image-2.5-flare",
		"codex/gpt-image-2.5-flare",
		"gpt-image-2.5-sunburst",
		"codex/gpt-image-2.5-sunburst",
		"gpt-image-2.5",
		"codex/gpt-image-2.5",
		"gpt-image-2.6-flare",
		"codex/gpt-image-2.6-flare",
		"gpt-image-2.6-sunburst",
		"codex/gpt-image-2.6-sunburst",
		"gpt-image-2.6",
		"codex/gpt-image-2.6",
	}
	for _, model := range imageOnlyModels {
		t.Run(model, func(t *testing.T) {
			if errMsg := handler.validateImageOnlyModel(model, true); errMsg != nil {
				t.Fatalf("validateImageOnlyModel(%q, true) = %+v, want nil", model, errMsg)
			}
			if errMsg := handler.validateImageOnlyModel(model, false); errMsg == nil {
				t.Fatalf("validateImageOnlyModel(%q, false) = nil, want image-only error", model)
			} else if errMsg.StatusCode != http.StatusServiceUnavailable {
				t.Fatalf("unexpected status code: got %d want %d", errMsg.StatusCode, http.StatusServiceUnavailable)
			}
		})
	}
}

func TestIsOpenAIImageOnlyModel(t *testing.T) {
	tests := []struct {
		model string
		want  bool
	}{
		{model: "gpt-image-1.5", want: true},
		{model: "gpt-image-2", want: true},
		{model: "codex/gpt-image-1.5", want: true},
		{model: "gpt-image-2.5-flare", want: true},
		{model: "codex/gpt-image-2.5-flare", want: true},
		{model: "gpt-image-2.5-sunburst", want: true},
		{model: "codex/gpt-image-2.5-sunburst", want: true},
		{model: "gpt-image-2.5", want: true},
		{model: "codex/gpt-image-2.5", want: true},
		{model: "gpt-image-2.6-flare", want: true},
		{model: "codex/gpt-image-2.6-flare", want: true},
		{model: "gpt-image-2.6-sunburst", want: true},
		{model: "codex/gpt-image-2.6-sunburst", want: true},
		{model: "gpt-image-2.6", want: true},
		{model: "codex/gpt-image-2.6", want: true},
		{model: "gpt-5.2", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.model, func(t *testing.T) {
			if got := isOpenAIImageOnlyModel(tt.model); got != tt.want {
				t.Fatalf("isOpenAIImageOnlyModel(%q) = %v, want %v", tt.model, got, tt.want)
			}
		})
	}
}

func TestExecuteImageWithAuthManager_AllowsImageOnlyModels(t *testing.T) {
	handler := NewBaseAPIHandlers(&sdkconfig.SDKConfig{}, coreauth.NewManager(nil, nil, nil))

	imageOnlyModels := []string{
		"gpt-image-1.5",
		"gpt-image-2",
		"gpt-image-2.5-flare",
		"gpt-image-2.5-sunburst",
		"gpt-image-2.5",
		"gpt-image-2.6-flare",
		"gpt-image-2.6-sunburst",
		"gpt-image-2.6",
	}
	for _, model := range imageOnlyModels {
		t.Run(model, func(t *testing.T) {
			body := []byte(`{"model":"` + model + `","prompt":"draw"}`)
			_, _, errMsg := handler.ExecuteImageWithAuthManager(context.Background(), "openai-image", model, body, "")
			if errMsg == nil {
				t.Fatal("expected auth selection error, got nil")
			}
			if errMsg.Error == nil {
				t.Fatal("expected error message, got nil")
			}
			msg := errMsg.Error.Error()
			if strings.Contains(msg, "only supported on /v1/images/generations") {
				t.Fatalf("ExecuteImageWithAuthManager rejected image-only model: %q", msg)
			}

			_, _, errMsg = handler.ExecuteWithAuthManager(context.Background(), "openai-image", model, body, "")
			if errMsg == nil {
				t.Fatal("expected image-only rejection for non-image execution path, got nil")
			}
			if errMsg.Error == nil || !strings.Contains(errMsg.Error.Error(), "only supported on /v1/images/generations") {
				t.Fatalf("unexpected non-image execution error: %+v", errMsg)
			}
		})
	}
}

type explicitAutoStubExecutor struct {
	provider string
	models   []string
}

func (e *explicitAutoStubExecutor) Identifier() string { return e.provider }

func (e *explicitAutoStubExecutor) Execute(_ context.Context, _ *coreauth.Auth, req coreexecutor.Request, _ coreexecutor.Options) (coreexecutor.Response, error) {
	e.models = append(e.models, req.Model)
	return coreexecutor.Response{Payload: []byte(`{"id":"chatcmpl-auto","object":"chat.completion","choices":[]}`)}, nil
}

func (e *explicitAutoStubExecutor) ExecuteStream(_ context.Context, _ *coreauth.Auth, _ coreexecutor.Request, _ coreexecutor.Options) (*coreexecutor.StreamResult, error) {
	return nil, nil
}

func (e *explicitAutoStubExecutor) Refresh(_ context.Context, auth *coreauth.Auth) (*coreauth.Auth, error) {
	return auth, nil
}

func (e *explicitAutoStubExecutor) CountTokens(_ context.Context, _ *coreauth.Auth, _ coreexecutor.Request, _ coreexecutor.Options) (coreexecutor.Response, error) {
	return coreexecutor.Response{}, nil
}

func (e *explicitAutoStubExecutor) HttpRequest(_ context.Context, _ *coreauth.Auth, _ *http.Request) (*http.Response, error) {
	return nil, nil
}

func TestGetRequestDetails_ExplicitAutoModelBeatsGlobalRegistry(t *testing.T) {
	reg := registry.GetGlobalRegistry()
	now := time.Now().Unix()
	compatID := t.Name() + "-compat"
	geminiID := t.Name() + "-gemini"
	suffixedID := t.Name() + "-suffixed"

	reg.RegisterClient(compatID, "openai-compatible-router", []*registry.ModelInfo{
		{ID: "a-other", Created: now},
		{ID: "auto", Created: now},
	})
	reg.RegisterClient(geminiID, "gemini", []*registry.ModelInfo{
		{ID: "gemini-2.5-pro-auto-test", Created: now + 60},
	})
	t.Cleanup(func() {
		reg.UnregisterClient(compatID)
		reg.UnregisterClient(geminiID)
		reg.UnregisterClient(suffixedID)
	})

	handler := NewBaseAPIHandlers(&sdkconfig.SDKConfig{}, coreauth.NewManager(nil, nil, nil))

	for _, tc := range []struct {
		name          string
		inputModel    string
		wantProviders []string
		wantModel     string
	}{
		{
			name:          "bare auto routes to explicit provider",
			inputModel:    "auto",
			wantProviders: []string{"openai-compatible-router"},
			wantModel:     "auto",
		},
		{
			name:          "suffixed auto preserves suffix on explicit provider",
			inputModel:    "auto(high)",
			wantProviders: []string{"openai-compatible-router"},
			wantModel:     "auto(high)",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			providers, model, errMsg := handler.getRequestDetails(tc.inputModel)
			if errMsg != nil {
				t.Fatalf("getRequestDetails(%q) unexpected error: %+v", tc.inputModel, errMsg)
			}
			if !reflect.DeepEqual(providers, tc.wantProviders) {
				t.Fatalf("getRequestDetails(%q) providers = %v, want %v", tc.inputModel, providers, tc.wantProviders)
			}
			if model != tc.wantModel {
				t.Fatalf("getRequestDetails(%q) model = %q, want %q", tc.inputModel, model, tc.wantModel)
			}
		})
	}

	// When bare "auto" is absent but an exact suffixed "auto(medium)" is registered,
	// the exact suffixed route is preserved while bare "auto" still falls back globally.
	reg.UnregisterClient(compatID)
	reg.RegisterClient(suffixedID, "openai-compatible-suffixed", []*registry.ModelInfo{
		{ID: "auto(medium)", Created: now},
	})

	providers, model, errMsg := handler.getRequestDetails("auto(medium)")
	if errMsg != nil || !reflect.DeepEqual(providers, []string{"openai-compatible-suffixed"}) || model != "auto(medium)" {
		t.Fatalf("getRequestDetails(auto(medium)) = (%v, %q, %+v), want ([openai-compatible-suffixed], auto(medium), nil)", providers, model, errMsg)
	}
	providers, model, errMsg = handler.getRequestDetails("auto")
	if errMsg != nil || !reflect.DeepEqual(providers, []string{"gemini"}) || model != "gemini-2.5-pro-auto-test" {
		t.Fatalf("getRequestDetails(auto) fallback = (%v, %q, %+v), want ([gemini], gemini-2.5-pro-auto-test, nil)", providers, model, errMsg)
	}
}

func TestNativeRequestsNeverReachTheOtherProvider(t *testing.T) {
	for _, tc := range []struct{ format, provider string }{
		{"claude", "codex"},
		{"openai-response", "claude"},
	} {
		t.Run(tc.format, func(t *testing.T) {
			executor := &interceptorCaptureExecutor{provider: tc.provider}
			model := "private-model-alias"
			handler := newInterceptorHandler(t, model, executor, &sdkconfig.SDKConfig{})
			_, _, errMsg := handler.ExecuteWithAuthManager(t.Context(), tc.format, model, []byte(`{"model":"private-model-alias"}`), "")
			if req, _ := executor.captured(); req.Model != "" {
				t.Fatalf("%s request reached %s", tc.format, tc.provider)
			}
			if errMsg == nil || errMsg.StatusCode != http.StatusBadRequest {
				t.Fatalf("expected rejection of %s request for %s, got %v", tc.format, tc.provider, errMsg)
			}
		})
	}
}
