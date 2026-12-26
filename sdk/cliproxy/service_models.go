package cliproxy

import (
	"context"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/modelconfig"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/thinking"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

// registerModelsForAuth (re)binds provider models in the global registry using the core auth ID as client identifier.
// registerModelsForAuth reports only whether the publication
// fence rejected this computation: false means a newer auth state
// superseded it mid-computation and a completion pass must reconcile the
// latest auth. True also covers paths that attempt no publication
// (cancellation, plugin errors, invalid input), so it never by itself
// proves that models were published.
func (s *Service) registerModelsForAuth(ctx context.Context, a *coreauth.Auth) bool {
	return s.registerModelsForAuthWithConfig(ctx, s.currentConfig(), a)
}

func (s *Service) registerModelsForAuthWithConfig(ctx context.Context, cfg *config.Config, a *coreauth.Auth) bool {
	if a == nil || a.ID == "" {
		return true
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return true
	}
	// Capture the publication fence before any runtime read or model
	// resolution: a registration superseded while it is being computed must
	// not overwrite or remove the newer registration when it finishes last.
	fence := newModelRegistrationFence(a, cfg)
	if a.Disabled {
		if s != nil && s.coreManager != nil {
			if current, ok := s.coreManager.GetByID(a.ID); ok && current != nil && !current.Disabled {
				return false
			}
		}
		return s.unregisterModelsForAuthFenced(a, fence)
	}
	if s != nil && s.coreManager != nil {
		if current, ok := s.coreManager.GetByID(a.ID); !ok || current == nil || current.Disabled {
			return true
		}
	}
	authKind := a.AuthKind()
	// Unregister legacy client ID (if present) to avoid double counting
	if a.Runtime != nil {
		if idGetter, ok := a.Runtime.(interface{ GetClientID() string }); ok {
			if rid := idGetter.GetClientID(); rid != "" && rid != a.ID {
				GlobalModelRegistry().UnregisterClient(rid)
			}
		}
	}
	provider := strings.ToLower(strings.TrimSpace(a.Provider))
	excluded := oauthExcludedModelsForConfig(cfg, provider, authKind)
	// The "excluded_models" attribute holds only the credential's own exclusions.
	// When present it takes priority over the global oauth-excluded-models config;
	// otherwise the current global config applies, so global changes take effect without rewriting credentials.
	if a.Attributes != nil {
		if val, ok := a.Attributes["excluded_models"]; ok && strings.TrimSpace(val) != "" {
			excluded = strings.Split(val, ",")
		}
	}
	if handled, published := s.tryRegisterPluginModelsForAuthWithConfigFenced(ctx, cfg, a, fence, provider, authKind, excluded); handled {
		return published
	}
	if ctx.Err() != nil {
		return true
	}
	published := true
	var models []*ModelInfo
	switch provider {
	case "claude":
		models = registry.GetClaudeModels()
		if entry := resolveConfigClaudeKeyForConfig(cfg, a); entry != nil {
			if len(entry.Models) > 0 {
				models = buildClaudeConfigModels(entry)
			}
			if authKind == "apikey" {
				excluded = entry.ExcludedModels
			}
		}
	case "codex":
		if authKind == "apikey" {
			if !isNonConfigCatalogAuth(a) {
				if entry := resolveConfigCodexKeyForConfig(cfg, a); entry != nil {
					models = buildCodexConfigModels(entry)
					excluded = entry.ExcludedModels
				}
			} else {
				models = buildCodexConfigModels(&config.CodexKey{})
			}
			break
		}

		models = coreauth.CodexModelsForPlan(a.Attributes["plan_type"],
			registry.GetCodexProModels, registry.GetCodexPlusModels, registry.GetCodexTeamModels, registry.GetCodexFreeModels)
	}
	if ctx.Err() != nil {
		return true
	}
	key := provider
	if key == "" {
		key = strings.ToLower(strings.TrimSpace(a.Provider))
	}
	staticModels := s.pluginModelsForProvider(key)
	models = applyExcludedModels(models, excluded)
	models = applyOAuthModelAliasForAuth(cfg, provider, authKind, a.Attributes, models)
	if ctx.Err() != nil {
		return true
	}
	models = appendDistinctModels(models, applyExcludedModels(staticModels, excluded))
	if len(models) > 0 {
		models = applyOAuthSettingsForAuth(cfg, provider, authKind, models)
		published = s.registerResolvedModelsForAuthFenced(a, fence, key, applyModelPrefixes(models, a.Prefix, cfg != nil && cfg.ForceModelPrefix))
		return published
	}

	published = s.unregisterModelsForAuthFenced(a, fence)
	return published
}

// refreshModelRegistrationForAuth re-applies the latest model registration for
// one auth and reconciles any concurrent auth changes that race with the
// refresh. Callers are expected to pre-filter provider membership.
func (s *Service) refreshModelRegistrationForAuth(current *coreauth.Auth) bool {
	return s.refreshModelRegistrationForAuthWithContext(context.Background(), current)
}

func (s *Service) refreshModelRegistrationForAuthWithContext(ctx context.Context, current *coreauth.Auth) bool {
	if s == nil || s.coreManager == nil || current == nil || current.ID == "" {
		return false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return false
	}
	if !current.Disabled {
		s.ensureExecutorsForAuthWithContext(ctx, current, false)
	}
	s.registerModelsForAuth(ctx, current)
	s.reconcileRegisteredModelStates(ctx, current)
	if ctx.Err() != nil {
		return false
	}

	latest, ok := s.latestAuthForModelRegistration(current.ID)
	if !ok || latest.Disabled {
		if ok && latest != nil {
			// Conditional cleanup: only remove the registration that
			// still belongs to the disabled snapshot just observed. A
			// concurrent re-enable/re-register advances identity or
			// epoch and must not lose its newer publication.
			s.unregisterModelsForAuthFenced(latest, newModelRegistrationFence(latest, s.currentConfig()))
		}
		// If the auth is absent, applyCoreAuthRemoval owns unregistration;
		// a stale refresh must not delete a later re-registration.
		s.coreManager.RefreshSchedulerEntry(current.ID)
		return false
	}

	// Re-apply the latest auth snapshot so concurrent auth updates cannot leave
	// stale model registrations behind. This may duplicate registration work when
	// no auth fields changed, but keeps the refresh path simple and correct.
	s.ensureExecutorsForAuthWithContext(ctx, latest, false)
	s.registerModelsForAuth(ctx, latest)
	if ctx.Err() != nil {
		return false
	}
	s.reconcileRegisteredModelStates(ctx, latest)
	s.coreManager.RefreshSchedulerEntry(current.ID)
	return true
}

// latestAuthForModelRegistration returns the latest auth snapshot regardless of
// provider membership. Callers use this after a registration attempt to restore
// whichever state currently owns the client ID in the global registry.
func (s *Service) latestAuthForModelRegistration(authID string) (*coreauth.Auth, bool) {
	if s == nil || s.coreManager == nil || authID == "" {
		return nil, false
	}
	auth, ok := s.coreManager.GetByID(authID)
	if !ok || auth == nil || auth.ID == "" {
		return nil, false
	}
	return auth, true
}

func (s *Service) resolveConfigClaudeKey(auth *coreauth.Auth) *config.ClaudeKey {
	return resolveConfigClaudeKeyForConfig(s.currentConfig(), auth)
}

func isNonConfigCatalogAuth(auth *coreauth.Auth) bool {
	return auth == nil || (auth.AuthSourceKind() != "" && auth.AuthSourceKind() != coreauth.AuthSourceConfig)
}

func resolveConfigClaudeKeyForConfig(cfg *config.Config, auth *coreauth.Auth) *config.ClaudeKey {
	if cfg == nil || isNonConfigCatalogAuth(auth) {
		return nil
	}
	return coreauth.ResolveCatalogAPIKeyConfig(cfg.ClaudeKey, auth)
}

func (s *Service) resolveConfigCodexKey(auth *coreauth.Auth) *config.CodexKey {
	return resolveConfigCodexKeyForConfig(s.currentConfig(), auth)
}

func resolveConfigCodexKeyForConfig(cfg *config.Config, auth *coreauth.Auth) *config.CodexKey {
	if cfg == nil || isNonConfigCatalogAuth(auth) {
		return nil
	}
	return coreauth.ResolveCatalogAPIKeyConfig(cfg.CodexKey, auth)
}

func (s *Service) oauthExcludedModels(provider, authKind string) []string {
	return oauthExcludedModelsForConfig(s.currentConfig(), provider, authKind)
}

func oauthExcludedModelsForConfig(cfg *config.Config, provider, authKind string) []string {
	if cfg == nil {
		return nil
	}
	authKindKey := strings.ToLower(strings.TrimSpace(authKind))
	providerKey := strings.ToLower(strings.TrimSpace(provider))
	if authKindKey == "apikey" {
		return nil
	}
	return cfg.OAuthExcludedModels[providerKey]
}

func applyExcludedModels(models []*ModelInfo, excluded []string) []*ModelInfo {
	if len(models) == 0 || len(excluded) == 0 {
		return models
	}

	patterns := make([]string, 0, len(excluded))
	for _, item := range excluded {
		if trimmed := strings.TrimSpace(item); trimmed != "" {
			patterns = append(patterns, strings.ToLower(trimmed))
		}
	}
	if len(patterns) == 0 {
		return models
	}

	filtered := make([]*ModelInfo, 0, len(models))
	for _, model := range models {
		if model == nil {
			continue
		}
		modelID := strings.ToLower(strings.TrimSpace(model.ID))
		sourceID := strings.ToLower(strings.TrimSpace(model.SourceModelID))
		blocked := false
		for _, pattern := range patterns {
			if modelconfig.MatchExcludedModelPattern(pattern, modelID) || (sourceID != "" && sourceID != modelID && modelconfig.MatchExcludedModelPattern(pattern, sourceID)) {
				blocked = true
				break
			}
		}
		if !blocked {
			filtered = append(filtered, model)
		}
	}
	return filtered
}

func cloneModelInfoForCatalogRoute(model *ModelInfo) ModelInfo {
	clone := *model
	if model.NativeCapabilities != nil {
		capabilities := *model.NativeCapabilities
		if model.NativeCapabilities.WebSearch != nil {
			webSearch := *model.NativeCapabilities.WebSearch
			capabilities.WebSearch = &webSearch
		}
		clone.NativeCapabilities = &capabilities
	}
	return clone
}

func applyModelPrefixes(models []*ModelInfo, prefix string, forceModelPrefix bool) []*ModelInfo {
	trimmedPrefix := strings.TrimSpace(prefix)
	if trimmedPrefix == "" || len(models) == 0 {
		return models
	}

	// A published name can already contain the credential prefix. Preserve
	// that route when an optional prefixed copy would have the same name.
	explicitNames := make(map[string]struct{})
	if !forceModelPrefix {
		for _, model := range models {
			if model != nil && model.SourceModelID != "" {
				explicitNames[strings.TrimSpace(model.ID)] = struct{}{}
			}
		}
	}

	out := make([]*ModelInfo, 0, len(models)*2)
	seen := make(map[string]struct{}, len(models)*2)

	addModel := func(model *ModelInfo) {
		if model == nil {
			return
		}
		id := strings.TrimSpace(model.ID)
		if id == "" {
			return
		}
		if _, exists := seen[id]; exists {
			return
		}
		seen[id] = struct{}{}
		out = append(out, model)
	}

	for _, model := range models {
		if model == nil {
			continue
		}
		baseID := strings.TrimSpace(model.ID)
		if baseID == "" {
			continue
		}
		if !forceModelPrefix || trimmedPrefix == baseID {
			addModel(model)
		}
		prefixedID := trimmedPrefix + "/" + baseID
		if _, exists := explicitNames[prefixedID]; exists {
			continue
		}
		clone := cloneModelInfoForCatalogRoute(model)
		clone.ID = prefixedID
		if clone.MetadataModelID == "" {
			clone.MetadataModelID = baseID
		}
		if clone.Name != "" {
			clone.Name = rewriteModelInfoName(clone.Name, baseID, clone.ID)
		}
		addModel(&clone)
	}
	return out
}

type modelEntry interface {
	GetName() string
	GetAlias() string
	GetDisplayName() string
	GetThinking() *registry.ThinkingSupport
}

type modelMaxContextLengthEntry interface {
	GetMaxContextLength() int
}

type modelCompatEntry interface {
	GetIsCompat() bool
}

func buildConfiguredModelInfo(model modelEntry, ownedBy, modelType string, created int64, fallbackDisplayName string, userDefined bool) *ModelInfo {
	name := strings.TrimSpace(model.GetName())
	alias := strings.TrimSpace(model.GetAlias())
	if alias == "" {
		alias = name
	}
	if alias == "" {
		return nil
	}
	displayName := strings.TrimSpace(model.GetDisplayName())
	if displayName == "" {
		displayName = fallbackDisplayName
	}
	if displayName == "" {
		displayName = alias
	}
	metadataModelID := name
	if metadataModelID == "" {
		metadataModelID = alias
	}
	info := &ModelInfo{
		ID:              alias,
		MetadataModelID: metadataModelID,
		Object:          "model",
		Created:         created,
		OwnedBy:         ownedBy,
		Type:            modelType,
		DisplayName:     displayName,
		UserDefined:     userDefined,
	}
	if maxContextModel, okMaxContext := any(model).(modelMaxContextLengthEntry); okMaxContext {
		if maxContextLength := maxContextModel.GetMaxContextLength(); maxContextLength > 0 {
			info.ContextLength = maxContextLength
			info.MaxContextLength = maxContextLength
		}
	}
	if compatModel, okCompat := any(model).(modelCompatEntry); okCompat {
		info.IsCompat = compatModel.GetIsCompat()
	}
	return info
}

func buildConfigModels[T modelEntry](models []T, ownedBy, modelType, metadataChannel string) []*ModelInfo {
	if len(models) == 0 {
		return nil
	}
	now := time.Now().Unix()
	out := make([]*ModelInfo, 0, len(models))
	seen := make(map[string]struct{}, len(models))
	for i := range models {
		model := models[i]
		name := strings.TrimSpace(model.GetName())
		info := buildConfiguredModelInfo(model, ownedBy, modelType, now, name, true)
		if info == nil {
			continue
		}
		alias := info.ID
		key := strings.ToLower(alias)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		if model.GetThinking() != nil {
			info.ExplicitThinking = true
		}
		if resolved := modelconfig.ResolveModelInfo(name, modelType, model.GetThinking()); resolved.Thinking != nil {
			info.Thinking = resolved.Thinking
		}
		lookupName := strings.TrimSpace(thinking.ParseSuffix(name).ModelName)
		if lookupName == "" {
			lookupName = name
		}
		if staticInfo := registry.LookupStaticModelInfoByChannel(lookupName, metadataChannel); staticInfo != nil {
			info.SupportsDecisions = staticInfo.SupportsDecisions
			info.NativeCapabilities = cloneModelInfoForCatalogRoute(staticInfo).NativeCapabilities
			if len(info.SupportedInputModalities) == 0 && len(staticInfo.SupportedInputModalities) > 0 {
				info.SupportedInputModalities = append([]string(nil), staticInfo.SupportedInputModalities...)
			}
			if len(info.SupportedOutputModalities) == 0 && len(staticInfo.SupportedOutputModalities) > 0 {
				info.SupportedOutputModalities = append([]string(nil), staticInfo.SupportedOutputModalities...)
			}
			if len(info.SupportedGenerationMethods) == 0 && len(staticInfo.SupportedGenerationMethods) > 0 {
				info.SupportedGenerationMethods = append([]string(nil), staticInfo.SupportedGenerationMethods...)
			}
		}
		out = append(out, info)
	}
	return out
}

func buildClaudeConfigModels(entry *config.ClaudeKey) []*ModelInfo {
	if entry == nil {
		return nil
	}
	return buildConfigModels(entry.Models, "anthropic", "claude", "claude")
}

func buildCodexConfigModels(entry *config.CodexKey) []*ModelInfo {
	if entry == nil {
		return nil
	}
	if len(entry.Models) == 0 {
		models := registry.GetCodexProModels()
		for _, model := range models {
			if model != nil {
				model.SupportConfigurationUpdate = false
			}
		}
		return models
	}

	models := buildConfigModels(entry.Models, "openai", "openai", "codex")
	configuredDisplayNames := make(map[string]string, len(entry.Models))
	configuredConfigurationUpdates := make(map[string]bool, len(entry.Models))
	seenConfiguredModels := make(map[string]struct{}, len(entry.Models))
	for i := range entry.Models {
		model := entry.Models[i]
		alias := strings.TrimSpace(model.Alias)
		if alias == "" {
			alias = strings.TrimSpace(model.Name)
		}
		if alias == "" {
			continue
		}
		key := strings.ToLower(alias)
		if _, exists := seenConfiguredModels[key]; exists {
			continue
		}
		seenConfiguredModels[key] = struct{}{}
		configuredConfigurationUpdates[key] = model.SupportConfigurationUpdate

		displayName := strings.TrimSpace(model.DisplayName)
		if displayName != "" {
			configuredDisplayNames[key] = displayName
		}
	}
	for _, model := range models {
		if model == nil {
			continue
		}
		key := strings.ToLower(model.ID)
		if displayName, ok := configuredDisplayNames[key]; ok {
			model.DisplayName = displayName
		}
		model.SupportConfigurationUpdate = configuredConfigurationUpdates[key]
	}
	return models
}

func rewriteModelInfoName(name, oldID, newID string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return name
	}
	oldID = strings.TrimSpace(oldID)
	newID = strings.TrimSpace(newID)
	if oldID == "" || newID == "" {
		return name
	}
	if oldID == newID {
		return name
	}
	if strings.EqualFold(trimmed, oldID) {
		return newID
	}
	if strings.HasSuffix(trimmed, "/"+oldID) {
		prefix := strings.TrimSuffix(trimmed, oldID)
		return prefix + newID
	}
	if trimmed == "models/"+oldID {
		return "models/" + newID
	}
	return name
}

func applyOAuthModelAlias(cfg *config.Config, provider, authKind string, models []*ModelInfo) []*ModelInfo {
	return applyOAuthModelAliasForAuth(cfg, provider, authKind, nil, models)
}

func applyOAuthModelAliasForAuth(cfg *config.Config, provider, authKind string, attributes map[string]string, models []*ModelInfo) []*ModelInfo {
	if len(models) == 0 {
		return models
	}
	channel := coreauth.OAuthModelAliasChannel(provider, authKind)
	if channel == "" {
		return models
	}
	aliases := oauthModelAliasesForAuth(cfg, channel, attributes)
	if len(aliases) == 0 {
		return models
	}
	return applyOAuthModelAliasEntries(aliases, models)
}

func oauthModelAliasesForAuth(cfg *config.Config, channel string, attributes map[string]string) []config.OAuthModelAlias {
	var global []config.OAuthModelAlias
	if cfg != nil {
		global = cfg.OAuthModelAlias[channel]
	}
	return coreauth.OAuthModelAliasesForAuth(attributes, global)
}

func applyOAuthModelAliasEntries(aliases []config.OAuthModelAlias, models []*ModelInfo) []*ModelInfo {
	return coreauth.PublishOAuthAliases(aliases, models, func(m *ModelInfo) string { return m.ID }, func(model *ModelInfo, id string, entry config.OAuthModelAlias) *ModelInfo {
		mappedID := entry.Alias
		clone := cloneModelInfoForCatalogRoute(model)
		clone.ID = mappedID
		clone.OAuthAlias = mappedID
		clone.OAuthAliasSource = id
		if clone.MetadataModelID == "" {
			clone.MetadataModelID = id
		}
		if entry.DisplayName != "" {
			clone.DisplayName = entry.DisplayName
		}
		if clone.Name != "" {
			clone.Name = rewriteModelInfoName(clone.Name, id, mappedID)
		}
		return &clone
	})
}

func applyOAuthSettings(cfg *config.Config, provider, authKind string, models []*ModelInfo) []*ModelInfo {
	return applyOAuthSettingsForAuth(cfg, provider, authKind, models)
}

func applyOAuthSettingsForAuth(cfg *config.Config, provider, authKind string, models []*ModelInfo) []*ModelInfo {
	if len(models) == 0 {
		return models
	}
	channel := coreauth.OAuthModelAliasChannel(provider, authKind)
	if channel == "" {
		return models
	}
	settings := oauthSettingsForAuth(cfg, channel)
	if len(settings) == 0 {
		return models
	}
	return applyOAuthSettingEntries(settings, models)
}

func oauthSettingsForAuth(cfg *config.Config, channel string) []config.OAuthModelSetting {
	if cfg == nil || len(cfg.OAuthSettings) == 0 {
		return nil
	}
	return cfg.OAuthSettings[channel]
}

func applyOAuthSettingEntries(settings []config.OAuthModelSetting, models []*ModelInfo) []*ModelInfo {
	if len(settings) == 0 || len(models) == 0 {
		return models
	}
	out := make([]*ModelInfo, 0, len(models))
	for _, model := range models {
		if model == nil {
			continue
		}
		setting := config.ResolveOAuthModelSetting(settings, model.ID, model.MetadataModelID, model.Name, model.SourceModelID)
		if setting != nil && setting.MaxContextLength > 0 {
			clone := *model
			clone.ContextLength = setting.MaxContextLength
			clone.MaxContextLength = setting.MaxContextLength
			out = append(out, &clone)
		} else {
			out = append(out, model)
		}
	}
	return out
}

func (s *Service) reconcileRegisteredModelStates(ctx context.Context, auth *coreauth.Auth) {
	if auth == nil || s.coreManager == nil {
		return
	}

	s.coreManager.ReconcileRegistryModelStates(ctx, auth.ID)
}
