package cliproxy

import (
	"context"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/pluginhost"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/runtime/executor"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/modelcatalog/publication"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/config"
	log "github.com/sirupsen/logrus"
)

func (s *Service) ownedExecutor(provider string) (coreauth.ProviderExecutor, bool) {
	if s == nil || s.coreManager == nil {
		return nil, false
	}
	provider = strings.ToLower(strings.TrimSpace(provider))
	if provider == "" {
		return nil, false
	}
	if s.ownedExecutors != nil {
		if exec, ok := s.ownedExecutors[provider]; ok && exec != nil {
			if revision, okRev := s.ownedRevisions[provider]; okRev {
				if s.coreManager.ExecutorRevision(provider) != revision {
					// Published changed since the service registered this
					// executor (external overwrite or removal). The cache is
					// stale; fall back to the currently published executor.
					delete(s.ownedExecutors, provider)
					delete(s.ownedRevisions, provider)
					return s.coreManager.Executor(provider)
				}
				return exec, true
			}
			// Legacy entry without revision (not written by registerExecutor):
			// fall back to the published executor.
			delete(s.ownedExecutors, provider)
			return s.coreManager.Executor(provider)
		}
	}
	return s.coreManager.Executor(provider)
}

func (s *Service) registerExecutor(exec coreauth.ProviderExecutor) {
	if s == nil || s.coreManager == nil || exec == nil {
		return
	}
	owned := exec
	if s.executorWrapper != nil {
		if wrapped := s.executorWrapper(strings.ToLower(strings.TrimSpace(exec.Identifier())), exec); wrapped != nil {
			exec = wrapped
		}
	}
	provider := strings.ToLower(strings.TrimSpace(exec.Identifier()))
	if provider != "" {
		if s.ownedExecutors == nil {
			s.ownedExecutors = make(map[string]coreauth.ProviderExecutor)
		}
		s.ownedExecutors[provider] = owned
		if s.ownedRevisions == nil {
			s.ownedRevisions = make(map[string]uint64)
		}
	}
	revision := s.coreManager.RegisterExecutorWithRevision(exec)
	if provider != "" && revision != 0 {
		s.ownedRevisions[provider] = revision
	}
}

func (s *Service) ensureExecutorsForAuth(a *coreauth.Auth) {
	s.ensureExecutorsForAuthWithContext(context.Background(), a, false)
}

func (s *Service) ensureExecutorsForAuthWithMode(a *coreauth.Auth, forceReplace bool) {
	s.ensureExecutorsForAuthWithContext(context.Background(), a, forceReplace)
}

func (s *Service) ensureExecutorsForAuthWithContext(ctx context.Context, a *coreauth.Auth, forceReplace bool) {
	if a == nil || (ctx != nil && ctx.Err() != nil) {
		return
	}
	s.registerAvailableExecutors(ctx, executorRegistrationOptions{
		auths:             []*coreauth.Auth{a},
		forceReplaceAuths: forceReplace,
	})
}

func (s *Service) registerAvailableExecutors(ctx context.Context, opts executorRegistrationOptions) {
	if s == nil || s.coreManager == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.executorRegistrationMu.Lock()
	defer s.executorRegistrationMu.Unlock()
	if ctx.Err() != nil {
		return
	}
	// Keep all Service-owned executor registration paths here so native, Home,
	// auth-derived, and plugin executors stay in the same binding order.
	if opts.includeBaseline {
		s.registerExecutorsForAuths(baselineExecutorAuths(), opts.forceReplaceAuths)
	}
	if len(opts.auths) > 0 {
		s.registerExecutorsForAuths(opts.auths, opts.forceReplaceAuths)
	}
	if opts.includePlugins && s.pluginHost != nil {
		registerPluginExecutors(s.pluginHost, s.coreManager)
	}
}

func baselineExecutorAuths() []*coreauth.Auth {
	providers := []string{
		"codex",
		"claude",
	}
	auths := make([]*coreauth.Auth, 0, len(providers))
	for _, provider := range providers {
		auth := &coreauth.Auth{
			ID:       provider,
			Provider: provider,
		}
		auths = append(auths, auth)
	}
	return auths
}

func (s *Service) registerExecutorsForAuths(auths []*coreauth.Auth, forceReplace bool) {
	reboundCodex := false
	for _, auth := range auths {
		if auth != nil && strings.EqualFold(strings.TrimSpace(auth.Provider), "codex") {
			if reboundCodex && forceReplace {
				continue
			}
			reboundCodex = true
		}
		s.registerExecutorForAuth(auth, forceReplace)
	}
}

func (s *Service) registerExecutorForAuth(a *coreauth.Auth, forceReplace bool) {
	if s == nil || s.coreManager == nil || a == nil {
		return
	}
	s.cfgMu.RLock()
	cfg := s.cfg
	s.cfgMu.RUnlock()
	if strings.EqualFold(strings.TrimSpace(a.Provider), "codex") {
		if !forceReplace {
			existingExecutor, hasExecutor := s.ownedExecutor("codex")
			if hasExecutor {
				existingCodexAutoExecutor, isCodexAutoExecutor := existingExecutor.(*executor.CodexAutoExecutor)
				if isCodexAutoExecutor && existingCodexAutoExecutor.UsesConfig(cfg) {
					return
				}
			}
		}
		s.registerExecutor(executor.NewCodexAutoExecutor(cfg))
		return
	}
	// Skip disabled auth entries when (re)binding executors.
	if a.Disabled {
		return
	}
	switch strings.ToLower(a.Provider) {
	case "claude":
		if existing, found := s.ownedExecutor("claude"); found {
			if previous, ok := existing.(*executor.ClaudeExecutor); ok {
				s.registerExecutor(previous.WithConfig(cfg))
				return
			}
		}
		s.registerExecutor(executor.NewClaudeExecutor(cfg))
	}
}

func normalizeModelsForRegistration(models []*ModelInfo) []*ModelInfo {
	if len(models) == 0 {
		return nil
	}
	normalized := make([]*ModelInfo, 0, len(models))
	for _, model := range models {
		if model == nil {
			continue
		}
		modelID := strings.TrimSpace(model.ID)
		if modelID == "" {
			continue
		}
		clone := *model
		clone.ID = modelID
		normalized = append(normalized, &clone)
	}
	return normalized
}

// registerResolvedModelsForAuthFenced publishes models only if fence still
// matches inherited global exclusions and the current auth snapshot, and the
// registry epoch has not advanced. A superseded registration must not
// overwrite or remove a newer one. The returned value is false only when
// the fence rejected the publication; true also covers no-op inputs, so
// it never by itself proves models were published. Callers that drive a
// completion pass use false to reconcile the latest auth instead of
// losing the registration.
func (s *Service) registerResolvedModelsForAuthFenced(a *coreauth.Auth, fence modelRegistrationFence, providerKey string, models []*ModelInfo) bool {
	return s.registerResolvedModelsWithCandidatesForAuthFenced(a, fence, providerKey, models, nil)
}

func (s *Service) registerResolvedModelsWithCandidatesForAuthFenced(a *coreauth.Auth, fence modelRegistrationFence, providerKey string, models, candidates []*ModelInfo) bool {
	if a == nil || a.ID == "" {
		return true
	}
	providerKey = strings.ToLower(strings.TrimSpace(providerKey))
	if providerKey == "" {
		return s.unregisterModelsForAuthFenced(a, fence)
	}
	normalizedModels := normalizeModelsForRegistration(models)
	normalizedCandidates := normalizeModelsForRegistration(candidates)
	if len(normalizedModels) == 0 && len(normalizedCandidates) == 0 {
		return s.unregisterModelsForAuthFenced(a, fence)
	}
	if !fence.publishModelsWithCandidates(s, a.ID, providerKey, normalizedModels, normalizedCandidates) {
		log.WithFields(log.Fields{"auth_id": a.ID, "provider": providerKey, "models": len(normalizedModels)}).Warnf("model registration for auth %s was superseded during computation; discarded the stale publication instead of overwriting the latest auth state", a.ID)
		return false
	}
	return true
}

// unregisterModelsForAuthFenced removes a client's models only if fence
// still matches inherited global exclusions and the current auth snapshot, and
// the registry epoch has not advanced since the registration began. The
// returned value is false only when the fence rejected the removal.
func (s *Service) unregisterModelsForAuthFenced(a *coreauth.Auth, fence modelRegistrationFence) bool {
	if a == nil || a.ID == "" {
		return true
	}
	if !fence.publishUnregister(s, a.ID) {
		log.WithFields(log.Fields{"auth_id": a.ID}).Warnf("model unregistration for auth %s was superseded during computation; discarded the stale removal instead of deleting the latest auth state", a.ID)
		return false
	}
	return true
}

func (s *Service) pluginModelsForProvider(providerKey string) []*ModelInfo {
	if s == nil || s.pluginHost == nil {
		return nil
	}
	return s.pluginHost.StaticAppendModelsForProvider(providerKey)
}

// appendPluginModels appends the provider's plugin static models that are not excluded.
// Callers filter native models before applying OAuth aliases, so plugin models are filtered
// here by their original IDs instead of re-filtering the merged list by alias names.
func (s *Service) appendPluginModels(providerKey string, models []*ModelInfo, excluded []string) []*ModelInfo {
	return appendDistinctModels(models, publication.ApplyExcludedModels(s.pluginModelsForProvider(providerKey), excluded))
}

func appendDistinctModels(models, additional []*ModelInfo) []*ModelInfo {
	if len(additional) == 0 {
		return models
	}
	out := make([]*ModelInfo, 0, len(models)+len(additional))
	seen := make(map[string]struct{}, len(models)+len(additional))
	for _, model := range models {
		if model == nil {
			continue
		}
		modelID := strings.TrimSpace(model.ID)
		if modelID != "" {
			seen[modelID] = struct{}{}
		}
		out = append(out, model)
	}
	for _, model := range additional {
		if model == nil {
			continue
		}
		modelID := strings.TrimSpace(model.ID)
		if modelID == "" {
			continue
		}
		if _, exists := seen[modelID]; exists {
			continue
		}
		seen[modelID] = struct{}{}
		out = append(out, model)
	}
	return out
}

func (s *Service) tryRegisterPluginModelsForAuth(ctx context.Context, a *coreauth.Auth, provider, authKind string, excluded []string) bool {
	handled, _ := s.tryRegisterPluginModelsForAuthWithConfig(ctx, s.currentConfig(), a, provider, authKind, excluded)
	return handled
}

func (s *Service) tryRegisterPluginModelsForAuthWithConfig(ctx context.Context, cfg *config.Config, a *coreauth.Auth, provider, authKind string, excluded []string) (bool, bool) {
	return s.tryRegisterPluginModelsForAuthWithConfigFenced(ctx, cfg, a, newModelRegistrationFence(a, cfg), provider, authKind, excluded)
}

type authModelRegistrationOptions struct {
	allowPluginModelsForID string
	forbidPluginModels     bool
}

// tryRegisterPluginModelsForAuthWithConfigFenced returns whether a plugin
// handled model registration for the auth and, when handled, whether the
// publication fence rejected the result (reported as published=false).
// published=true also covers plugin errors and real commit failures, so it
// never by itself proves models were published. A handled-but-rejected
// result means the computation was superseded and the latest auth must be
// reconciled by the completion pass (issue #6718).
func (s *Service) tryRegisterPluginModelsForAuthWithConfigFenced(ctx context.Context, cfg *config.Config, a *coreauth.Auth, fence modelRegistrationFence, provider, authKind string, excluded []string) (bool, bool) {
	handled, published, _ := s.tryRegisterPluginModelsForAuthWithConfigFencedOutcome(ctx, cfg, a, fence, provider, authKind, excluded, authModelRegistrationOptions{})
	return handled, published
}

func (s *Service) tryRegisterPluginModelsForAuthWithConfigFencedOutcome(ctx context.Context, cfg *config.Config, a *coreauth.Auth, fence modelRegistrationFence, provider, authKind string, excluded []string, opts authModelRegistrationOptions) (bool, bool, error) {
	if s == nil || s.pluginHost == nil || a == nil || opts.forbidPluginModels {
		return false, true, nil
	}
	if ctx != nil && ctx.Err() != nil {
		return true, true, ctx.Err()
	}
	var result pluginhost.AuthModelResult
	if opts.allowPluginModelsForID != "" {
		result = s.pluginHost.ModelsForAuthForPlugin(ctx, opts.allowPluginModelsForID, a)
	} else {
		result = s.pluginHost.ModelsForAuth(ctx, a)
	}
	if ctx != nil && ctx.Err() != nil {
		return true, true, ctx.Err()
	}
	if !result.Handled {
		return false, true, nil
	}
	if result.Err != nil {
		return true, true, result.Err
	}
	activeAuth := a
	providerKey := strings.ToLower(strings.TrimSpace(result.Provider))
	if providerKey == "" {
		providerKey = strings.ToLower(strings.TrimSpace(provider))
	}
	pluginAuthCommitted := false
	if result.Auth != nil && s.coreManager != nil {
		result.Auth.ID = a.ID
		if result.Auth.Provider == "" {
			result.Auth.Provider = a.Provider
		}
		if result.Auth.FileName == "" {
			result.Auth.FileName = a.FileName
		}
		if result.Auth.Attributes == nil {
			result.Auth.Attributes = make(map[string]string)
		}
		for key, value := range a.Attributes {
			if _, exists := result.Auth.Attributes[key]; !exists {
				result.Auth.Attributes[key] = value
			}
		}
		updated, committed, errUpdate := s.coreManager.UpdateIfRegistrationCurrent(ctx, a, result.Auth)
		if errUpdate != nil {
			// A real update failure (validation, persistence) is not a
			// fencing race: report it as handled without asking the
			// completion pass to re-invoke the plugin against the same
			// failing input.
			log.WithFields(log.Fields{"auth_id": a.ID, "provider": providerKey}).Warnf("plugin model registration for auth %s failed to commit its auth update: %v", a.ID, errUpdate)
			return true, true, errUpdate
		}
		if committed && updated != nil {
			activeAuth = updated.Clone()
			pluginAuthCommitted = true
		} else {
			// The plugin computation's starting identity was superseded
			// before its auth update could commit. Its models belong to
			// that old identity and must not be laundered into the new one.
			log.WithFields(log.Fields{"auth_id": a.ID, "provider": providerKey}).Warnf("plugin model registration for auth %s was superseded before its auth update could commit; discarded the stale plugin result", a.ID)
			return true, false, nil
		}
	}
	if result.Auth != nil && s.coreManager == nil && (result.Auth.Disabled || result.Auth.Status == coreauth.StatusDisabled) {
		activeAuth = a.Clone()
		activeAuth.Disabled = true
		activeAuth.Status = coreauth.StatusDisabled
	}
	if activeAuth == nil {
		activeAuth = a
	}
	if activeProvider := strings.ToLower(strings.TrimSpace(activeAuth.Provider)); activeProvider != "" {
		providerKey = activeProvider
	}
	if providerKey == "" {
		providerKey = strings.ToLower(strings.TrimSpace(provider))
	}
	activeAuthKind := activeAuth.AuthKind()
	activeExcluded := oauthExcludedModelsForConfig(cfg, providerKey, activeAuthKind)
	fallbackExclusionProvider := ""
	if a == activeAuth && len(activeExcluded) == 0 {
		activeExcluded = excluded
		fallbackExclusionProvider = strings.ToLower(strings.TrimSpace(provider))
	}
	// Credential-level exclusions take priority over the global oauth-excluded-models config.
	if activeAuth.Attributes != nil {
		if val, ok := activeAuth.Attributes["excluded_models"]; ok && strings.TrimSpace(val) != "" {
			activeExcluded = strings.Split(val, ",")
		}
	}
	if ctx != nil && ctx.Err() != nil {
		return true, true, ctx.Err()
	}
	models := result.Models
	var candidates []*ModelInfo
	if !strings.EqualFold(strings.TrimSpace(activeAuthKind), coreauth.AuthKindAPIKey) {
		candidates = normalizeModelsForRegistration(models)
	}
	models = publication.ApplyExcludedModels(models, activeExcluded)
	models = applyOAuthModelAliasForAuth(cfg, providerKey, activeAuthKind, activeAuth.Attributes, models)
	publicationFence := fence
	if pluginAuthCommitted {
		// A plugin-returned auth update is a deliberate identity transition,
		// committed conditionally against the starting identity above.
		// Refresh only the auth inputs after that commit; retain the
		// starting exclusion summaries and registry epoch so newer global
		// rules or publications cannot be adopted by this older computation.
		publicationFence = fence.withAuth(activeAuth)
	}
	publicationFence.exclusionProvider = providerKey
	publicationFence.fallbackExclusionProvider = fallbackExclusionProvider
	if activeAuth.Disabled || activeAuth.Status == coreauth.StatusDisabled {
		return true, s.unregisterModelsForAuthFenced(activeAuth, publicationFence), nil
	}
	if len(models) > 0 {
		models = applyOAuthSettingsForAuth(cfg, providerKey, activeAuthKind, models)
		return true, s.registerResolvedModelsWithCandidatesForAuthFenced(activeAuth, publicationFence, providerKey, publication.ApplyModelPrefixes(models, activeAuth.Prefix, cfg != nil && cfg.ForceModelPrefix), candidates), nil
	}
	if len(candidates) > 0 {
		return true, s.registerResolvedModelsWithCandidatesForAuthFenced(activeAuth, publicationFence, providerKey, nil, candidates), nil
	}
	return true, s.unregisterModelsForAuthFenced(activeAuth, publicationFence), nil
}
