package cliproxy

import (
	"context"
	"strings"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/pluginhost"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/config"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
)

func captureSupersededRegistrationLogs(t *testing.T) *logtest.Hook {
	t.Helper()
	_, hook := logtest.NewNullLogger()
	oldLevel := log.GetLevel()
	log.SetLevel(log.WarnLevel)
	savedHooks := make(log.LevelHooks)
	for level, hooks := range log.StandardLogger().Hooks {
		savedHooks[level] = append([]log.Hook(nil), hooks...)
	}
	log.AddHook(hook)
	t.Cleanup(func() {
		log.SetLevel(oldLevel)
		log.StandardLogger().ReplaceHooks(savedHooks)
	})
	return hook
}

type issue6718ModelProvider struct {
	provider string
	handle   func(call int, req pluginapi.AuthModelRequest) pluginapi.ModelResponse
	calls    int
}

func (p *issue6718ModelProvider) Identifier() string { return p.provider }

func (p *issue6718ModelProvider) ParseAuth(context.Context, pluginapi.AuthParseRequest) (pluginapi.AuthParseResponse, error) {
	return pluginapi.AuthParseResponse{}, nil
}

func (p *issue6718ModelProvider) StartLogin(context.Context, pluginapi.AuthLoginStartRequest) (pluginapi.AuthLoginStartResponse, error) {
	return pluginapi.AuthLoginStartResponse{}, nil
}

func (p *issue6718ModelProvider) PollLogin(context.Context, pluginapi.AuthLoginPollRequest) (pluginapi.AuthLoginPollResponse, error) {
	return pluginapi.AuthLoginPollResponse{}, nil
}

func (p *issue6718ModelProvider) RefreshAuth(context.Context, pluginapi.AuthRefreshRequest) (pluginapi.AuthRefreshResponse, error) {
	return pluginapi.AuthRefreshResponse{}, nil
}

func (p *issue6718ModelProvider) Execute(context.Context, pluginapi.ExecutorRequest) (pluginapi.ExecutorResponse, error) {
	return pluginapi.ExecutorResponse{}, nil
}

func (p *issue6718ModelProvider) ExecuteStream(context.Context, pluginapi.ExecutorRequest) (pluginapi.ExecutorStreamResponse, error) {
	return pluginapi.ExecutorStreamResponse{}, nil
}

func (p *issue6718ModelProvider) CountTokens(context.Context, pluginapi.ExecutorRequest) (pluginapi.ExecutorResponse, error) {
	return pluginapi.ExecutorResponse{}, nil
}

func (p *issue6718ModelProvider) HttpRequest(context.Context, pluginapi.ExecutorHTTPRequest) (pluginapi.ExecutorHTTPResponse, error) {
	return pluginapi.ExecutorHTTPResponse{}, nil
}

func (p *issue6718ModelProvider) StaticModels(context.Context, pluginapi.StaticModelRequest) (pluginapi.ModelResponse, error) {
	return pluginapi.ModelResponse{Provider: p.provider, Models: []pluginapi.ModelInfo{{ID: "static-model"}}}, nil
}

func (p *issue6718ModelProvider) ModelsForAuth(_ context.Context, req pluginapi.AuthModelRequest) (pluginapi.ModelResponse, error) {
	p.calls++
	if p.handle != nil {
		return p.handle(p.calls, req), nil
	}
	return pluginapi.ModelResponse{Provider: p.provider, Models: []pluginapi.ModelInfo{{ID: "plugin-model"}}}, nil
}

func newIssue6718PluginService(t *testing.T, provider string, handle func(call int, req pluginapi.AuthModelRequest) pluginapi.ModelResponse) (*Service, *coreauth.Manager, *issue6718ModelProvider, *coreauth.Auth) {
	t.Helper()
	plugin := &issue6718ModelProvider{provider: provider, handle: handle}
	host := pluginhost.New()
	host.RegisterPluginForTest(provider, pluginapi.Plugin{Capabilities: pluginapi.Capabilities{
		AuthProvider:       plugin,
		ModelProvider:      plugin,
		Executor:           plugin,
		ExecutorModelScope: pluginapi.ExecutorModelScopeOAuth,
	}})
	manager := coreauth.NewManager(nil, &coreauth.RoundRobinSelector{}, nil)
	service := &Service{cfg: &config.Config{}, coreManager: manager, pluginHost: host}
	id := t.Name()
	reg := GlobalModelRegistry()
	reg.UnregisterClient(id)
	t.Cleanup(func() { reg.UnregisterClient(id) })
	auth := &coreauth.Auth{ID: id, Provider: provider, Status: coreauth.StatusActive, Attributes: map[string]string{"auth_kind": "oauth"}}
	registered, errRegister := manager.Register(t.Context(), auth)
	if errRegister != nil {
		t.Fatal(errRegister)
	}
	return service, manager, plugin, registered
}

// TestPluginModelRegistrationWritebackRecomputesLatestOnce_Issue6718 drives
// the real plugin ModelsForAuth path: the first discovery commits a newer
// auth snapshot while it is still running (the host.auth.save writeback),
// which fences out its AuthUpdate and models. The completion pass must
// recompute exactly once from the latest auth and publish the models.
func TestPluginModelRegistrationWritebackRecomputesLatestOnce_Issue6718(t *testing.T) {
	const provider = "issue6718-plugin"
	var service *Service
	var manager *coreauth.Manager
	handle := func(call int, req pluginapi.AuthModelRequest) pluginapi.ModelResponse {
		if call == 1 {
			current, ok := manager.GetByID(req.AuthID)
			if !ok || current == nil {
				t.Fatal("registered auth missing")
			}
			current = current.Clone()
			if current.Attributes == nil {
				current.Attributes = make(map[string]string)
			}
			current.Attributes["note"] = "models snapshot written"
			if _, errUpdate := manager.Update(t.Context(), current); errUpdate != nil {
				t.Fatal(errUpdate)
			}
		}
		return pluginapi.ModelResponse{
			Provider:   provider,
			Models:     []pluginapi.ModelInfo{{ID: "plugin-model"}},
			AuthUpdate: pluginapi.AuthData{Provider: provider, Metadata: map[string]any{"model_cache": map[string]any{"realm": "cn"}}},
		}
	}
	var plugin *issue6718ModelProvider
	var registered *coreauth.Auth
	service, manager, plugin, registered = newIssue6718PluginService(t, provider, handle)

	service.completeModelRegistrationForAuth(t.Context(), registered)

	if plugin.calls != 2 {
		t.Fatalf("ModelsForAuth calls = %d, want exactly 2 (initial + one reconciliation)", plugin.calls)
	}
	if !GlobalModelRegistry().ClientSupportsModel(registered.ID, "plugin-model") {
		t.Fatal("plugin models vanished after the writeback fenced out the first discovery (issue #6718)")
	}
}

// TestPluginModelRegistrationInvalidAuthUpdateDoesNotRetry_Issue6718 verifies
// that a real commit error (invalid credential weight) is not mistaken for a
// fencing race: the plugin must not be re-invoked and the true error must be
// logged.
func TestPluginModelRegistrationInvalidAuthUpdateDoesNotRetry_Issue6718(t *testing.T) {
	const provider = "issue6718-invalid"
	hook := captureSupersededRegistrationLogs(t)
	handle := func(_ int, _ pluginapi.AuthModelRequest) pluginapi.ModelResponse {
		return pluginapi.ModelResponse{
			Provider:   provider,
			Models:     []pluginapi.ModelInfo{{ID: "plugin-model"}},
			AuthUpdate: pluginapi.AuthData{Provider: provider, Metadata: map[string]any{"weight": "nonnumeric"}},
		}
	}
	service, _, plugin, registered := newIssue6718PluginService(t, provider, handle)

	service.completeModelRegistrationForAuth(t.Context(), registered)

	if plugin.calls != 1 {
		t.Fatalf("ModelsForAuth calls = %d, want 1 (real commit errors must not trigger reconciliation)", plugin.calls)
	}
	for _, entry := range hook.AllEntries() {
		if entry.Level == log.WarnLevel && strings.Contains(entry.Message, "failed to commit") && strings.Contains(entry.Message, "weight") {
			return
		}
	}
	t.Fatalf("real commit error was not logged with its cause; entries=%#v", hook.AllEntries())
}

// TestPluginModelRegistrationCanceledContextDoesNotRetry_Issue6718 verifies
// that canceling the context during discovery stops the completion pass
// instead of triggering a reconciliation call.
func TestPluginModelRegistrationCanceledContextDoesNotRetry_Issue6718(t *testing.T) {
	const provider = "issue6718-cancel"
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	var manager *coreauth.Manager
	handle := func(call int, req pluginapi.AuthModelRequest) pluginapi.ModelResponse {
		if call == 1 {
			current, ok := manager.GetByID(req.AuthID)
			if !ok || current == nil {
				t.Fatal("registered auth missing")
			}
			current = current.Clone()
			if current.Attributes == nil {
				current.Attributes = make(map[string]string)
			}
			current.Attributes["note"] = "models snapshot written"
			if _, errUpdate := manager.Update(t.Context(), current); errUpdate != nil {
				t.Fatal(errUpdate)
			}
			cancel()
		}
		return pluginapi.ModelResponse{
			Provider:   provider,
			Models:     []pluginapi.ModelInfo{{ID: "plugin-model"}},
			AuthUpdate: pluginapi.AuthData{Provider: provider, Metadata: map[string]any{"model_cache": map[string]any{"realm": "cn"}}},
		}
	}
	var service *Service
	var plugin *issue6718ModelProvider
	var registered *coreauth.Auth
	service, manager, plugin, registered = newIssue6718PluginService(t, provider, handle)

	service.completeModelRegistrationForAuth(ctx, registered)

	if plugin.calls != 1 {
		t.Fatalf("ModelsForAuth calls = %d, want 1 (canceled context must not trigger reconciliation)", plugin.calls)
	}
}
