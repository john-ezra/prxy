package registry

import (
	"maps"
	"testing"
	"time"
)

func TestModelRegistryHeaderOverridesAreIsolated(t *testing.T) {
	for _, initial := range []struct {
		name    string
		headers map[string]string
	}{
		{name: "nil"},
		{name: "empty", headers: map[string]string{}},
		{name: "populated", headers: map[string]string{"user-agent": "original"}},
	} {
		for _, source := range []struct {
			name string
			get  func(*ModelRegistry, *ModelInfo) *ModelInfo
		}{
			{"registration input", func(_ *ModelRegistry, input *ModelInfo) *ModelInfo { return input }},
			{"global lookup", func(r *ModelRegistry, _ *ModelInfo) *ModelInfo { return r.GetModelInfo("m1", "") }},
			{"provider lookup", func(r *ModelRegistry, _ *ModelInfo) *ModelInfo { return r.GetModelInfo("m1", "openai") }},
			{"available models", func(r *ModelRegistry, _ *ModelInfo) *ModelInfo { return r.GetAvailableModelInfos()[0] }},
			{"provider models", func(r *ModelRegistry, _ *ModelInfo) *ModelInfo { return r.GetAvailableModelsByProvider("openai")[0] }},
			{"client models", func(r *ModelRegistry, _ *ModelInfo) *ModelInfo { return r.GetModelsForClient("client-1")[0] }},
		} {
			t.Run(initial.name+"/"+source.name, func(t *testing.T) {
				r := newTestModelRegistry()
				input := &ModelInfo{ID: "m1", Config: &ModelConfig{OverrideHeader: maps.Clone(initial.headers)}}
				r.RegisterClient("client-1", "openai", []*ModelInfo{input})

				snapshot := source.get(r, input)
				if snapshot == nil || snapshot.Config == nil {
					t.Fatal("expected model with config")
				}
				if (snapshot.Config.OverrideHeader == nil) != (initial.headers == nil) {
					t.Fatal("snapshot changed nil versus allocated header map")
				}
				if snapshot.Config.OverrideHeader == nil {
					snapshot.Config.OverrideHeader = make(map[string]string)
				}
				snapshot.Config.OverrideHeader["user-agent"] = "local override"

				for _, info := range []*ModelInfo{
					r.GetModelInfo("m1", ""),
					r.GetModelInfo("m1", "openai"),
					r.GetModelsForClient("client-1")[0],
				} {
					if info == nil || info.Config == nil {
						t.Fatal("expected registered model with config")
					}
					if !maps.Equal(info.Config.OverrideHeader, initial.headers) {
						t.Fatalf("registered headers = %#v, want %#v after local mutation", info.Config.OverrideHeader, initial.headers)
					}
				}
			})
		}
	}
}

func TestCleanupExpiredQuotasInvalidatesAvailableModelsCache(t *testing.T) {
	r := newTestModelRegistry()
	r.RegisterClient("client-1", "openai", []*ModelInfo{{ID: "m1", Created: 1}})
	r.SetModelQuotaExceeded("client-1", "m1")
	if models := r.GetAvailableModels("openai"); len(models) != 1 {
		t.Fatalf("expected cooldown model to remain listed before cleanup, got %d", len(models))
	}

	r.mutex.Lock()
	quotaTime := time.Now().Add(-6 * time.Minute)
	r.models["m1"].QuotaExceededClients["client-1"] = &quotaTime
	r.mutex.Unlock()

	r.CleanupExpiredQuotas()

	if count := r.GetModelCount("m1"); count != 1 {
		t.Fatalf("expected model count 1 after cleanup, got %d", count)
	}
	models := r.GetAvailableModels("openai")
	if len(models) != 1 {
		t.Fatalf("expected model to stay available after cleanup, got %d", len(models))
	}
	if got := models[0]["id"]; got != "m1" {
		t.Fatalf("expected model id m1, got %v", got)
	}
}

func TestGetAvailableModelsReturnsClonedSupportedParameters(t *testing.T) {
	r := newTestModelRegistry()
	r.RegisterClient("client-1", "openai", []*ModelInfo{{
		ID:                  "m1",
		DisplayName:         "Model One",
		SupportedParameters: []string{"temperature", "top_p"},
	}})

	first := r.GetAvailableModels("openai")
	if len(first) != 1 {
		t.Fatalf("expected one model, got %d", len(first))
	}
	params, ok := first[0]["supported_parameters"].([]string)
	if !ok || len(params) != 2 {
		t.Fatalf("expected supported_parameters slice, got %#v", first[0]["supported_parameters"])
	}
	params[0] = "mutated"

	second := r.GetAvailableModels("openai")
	params, ok = second[0]["supported_parameters"].([]string)
	if !ok || len(params) != 2 || params[0] != "temperature" {
		t.Fatalf("expected cloned supported_parameters, got %#v", second[0]["supported_parameters"])
	}
}

func TestLookupModelInfoReturnsCloneForStaticDefinitions(t *testing.T) {
	first := LookupModelInfo("claude-sonnet-4-6")
	if first == nil || first.Thinking == nil || len(first.Thinking.Levels) == 0 {
		t.Fatalf("expected static model with thinking levels, got %+v", first)
	}
	first.Thinking.Levels[0] = "mutated"

	second := LookupModelInfo("claude-sonnet-4-6")
	if second == nil || second.Thinking == nil || len(second.Thinking.Levels) == 0 || second.Thinking.Levels[0] == "mutated" {
		t.Fatalf("expected static lookup clone, got %+v", second)
	}
}

func TestLookupModelInfoIncludesClaudeSonnet5(t *testing.T) {
	model := LookupModelInfo("claude-sonnet-5")
	if model == nil {
		t.Fatal("expected Claude Sonnet 5 static model")
	}
	if model.Type != "claude" {
		t.Fatalf("Claude Sonnet 5 type = %q, want claude", model.Type)
	}
	if model.ContextLength != 1000000 {
		t.Fatalf("Claude Sonnet 5 context length = %d, want 1000000", model.ContextLength)
	}
	if model.MaxCompletionTokens != 128000 {
		t.Fatalf("Claude Sonnet 5 max completion tokens = %d, want 128000", model.MaxCompletionTokens)
	}
	if model.Thinking == nil || !model.Thinking.ZeroAllowed || !model.Thinking.DynamicAllowed || model.Thinking.Min != 0 || model.Thinking.Max != 0 {
		t.Fatalf("expected Claude Sonnet 5 dynamic level-only thinking with zero allowed, got %+v", model.Thinking)
	}
	expectedLevels := []string{"low", "medium", "high", "xhigh", "max"}
	if len(model.Thinking.Levels) != len(expectedLevels) {
		t.Fatalf("Claude Sonnet 5 thinking levels = %+v, want %+v", model.Thinking.Levels, expectedLevels)
	}
	for i, level := range expectedLevels {
		if model.Thinking.Levels[i] != level {
			t.Fatalf("Claude Sonnet 5 thinking levels = %+v, want %+v", model.Thinking.Levels, expectedLevels)
		}
	}
}
