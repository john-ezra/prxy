package publication_test

import (
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/modelcatalog/metadata"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/modelcatalog/publication"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/config"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func TestRouteCopiesAndSourceSettings(t *testing.T) {
	raw := pluginapi.ModelInfo{ID: "native", Name: "models/native", SupportsDecisions: true, Thinking: &pluginapi.ThinkingSupport{Levels: []string{"high"}}}
	model := metadata.FromPluginModel(raw)
	model.SourceModelID = "provider/source"
	enabled := true
	model.NativeCapabilities = &metadata.NativeCapabilities{WebSearch: &enabled}
	model.Thinking.Modes = []string{"auto"}
	routes := publication.ApplyOAuthAliases([]config.OAuthModelAlias{{Name: "native", Alias: "alias"}}, []*metadata.ModelInfo{model})
	if len(routes) != 1 || routes[0].OAuthAliasSource != "native" || routes[0].Name != "models/alias" {
		t.Fatalf("alias: %+v", routes)
	}
	prefixed := publication.ApplyModelPrefixes(routes, "team", true)
	if len(prefixed) != 1 || prefixed[0].Name != "models/team/alias" {
		t.Fatal("missing prefixed route")
	}
	*prefixed[0].NativeCapabilities.WebSearch = false
	prefixed[0].Thinking.Modes[0] = "off"
	routes[0].Thinking.Levels[0] = "low"
	if !*routes[0].NativeCapabilities.WebSearch || routes[0].Thinking.Modes[0] != "auto" || model.Thinking.Levels[0] != "high" || raw.Thinking.Levels[0] != "high" {
		t.Fatal("mutable capabilities shared between routes")
	}
	if len(publication.ApplyExcludedModels(prefixed, []string{" PROVIDER/* "})) != 0 {
		t.Fatal("source exclusion ignored")
	}
	settings := []config.OAuthModelSetting{{Name: "provider/source", MaxContextLength: 8192}}
	adjusted := publication.ApplyOAuthSettings(settings, prefixed)
	if adjusted[0].MaxContextLength != 8192 || adjusted[0].ContextLength != 8192 || prefixed[0].ContextLength != 0 {
		t.Fatal("source setting did not produce an independent override")
	}
	if !metadata.ToPluginModel(adjusted[0]).SupportsDecisions {
		t.Fatal("plugin decisions declaration lost")
	}
}
