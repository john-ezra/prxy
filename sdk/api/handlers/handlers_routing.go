package handlers

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/MoeForge/moego/ojson"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/interfaces"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/thinking"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/util"
	coreexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
	"golang.org/x/net/context"
)

// PluginModelRouterHost routes matching requests to a plugin executor, the router's own executor,
// or a built-in provider before model-to-provider resolution and auth selection.
type PluginModelRouterHost interface {
	RouteModel(context.Context, pluginapi.ModelRouteRequest) (pluginapi.ModelRouteResponse, bool)
}

type pluginModelRouterSkipHost interface {
	RouteModelExcept(context.Context, pluginapi.ModelRouteRequest, string) (pluginapi.ModelRouteResponse, bool)
}

type modelRouterDetector interface {
	HasModelRouters() bool
}

type modelRouterSkipDetector interface {
	HasModelRoutersExcept(string) bool
}

func filterExecutionProvidersForOpenAIImage(entryProtocol, normalizedModel, originalRequestedModel string, providers []string, explicitProvider bool) ([]string, *interfaces.ErrorMessage) {
	if !strings.EqualFold(strings.TrimSpace(entryProtocol), registry.OpenAIImageModelType) || explicitProvider || len(providers) == 0 {
		return providers, nil
	}
	filtered := make([]string, 0, len(providers))
	for _, provider := range providers {
		if isProviderEligibleForOpenAIImage(provider, normalizedModel, originalRequestedModel) {
			filtered = append(filtered, provider)
		}
	}
	if len(filtered) == 0 {
		displayModel := strings.TrimSpace(originalRequestedModel)
		if displayModel == "" {
			displayModel = strings.TrimSpace(normalizedModel)
		}
		return nil, &interfaces.ErrorMessage{
			StatusCode: http.StatusBadRequest,
			Error:      fmt.Errorf("model %s does not have an image-capable provider", displayModel),
		}
	}
	return filtered, nil
}

func isProviderEligibleForOpenAIImage(provider, normalizedModel, originalRequestedModel string) bool {
	lowerProvider := strings.ToLower(strings.TrimSpace(provider))
	if lowerProvider == "" {
		return false
	}
	if lowerProvider == "home" {
		return true
	}
	if providerHasOpenAIImageModelInfo(lowerProvider, normalizedModel, originalRequestedModel) {
		return true
	}
	switch lowerProvider {
	case "codex":
		return isCodexNativeOpenAIImageModel(normalizedModel, originalRequestedModel)
	case "claude":
		return false
	}
	// Custom/test providers that do not declare Type=openai-image remain eligible
	// only for native OpenAI image model IDs.
	return isCodexNativeOpenAIImageModel(normalizedModel, originalRequestedModel)
}

func openAIImageBaseModel(model string) string {
	trimmed := strings.TrimSpace(model)
	if trimmed == "" {
		return ""
	}
	if idx := strings.LastIndex(trimmed, "/"); idx >= 0 && idx < len(trimmed)-1 {
		trimmed = strings.TrimSpace(trimmed[idx+1:])
	}
	base := strings.TrimSpace(thinking.ParseSuffix(trimmed).ModelName)
	if base != "" {
		trimmed = base
	}
	return strings.ToLower(trimmed)
}

func isCodexNativeOpenAIImageModel(models ...string) bool {
	for _, m := range models {
		switch openAIImageBaseModel(m) {
		case "gpt-image-1.5", "gpt-image-2", "gpt-image-2.5-flare", "gpt-image-2.5-sunburst",
			"gpt-image-2.5", "gpt-image-2.6-flare", "gpt-image-2.6-sunburst", "gpt-image-2.6":
			return true
		}
	}
	return false
}

func providerHasOpenAIImageModelInfo(provider, normalizedModel, originalRequestedModel string) bool {
	modelRegistry := registry.GetGlobalRegistry()
	rawCandidates := []string{
		strings.TrimSpace(normalizedModel),
		strings.TrimSpace(thinking.ParseSuffix(normalizedModel).ModelName),
		strings.TrimSpace(originalRequestedModel),
		strings.TrimSpace(thinking.ParseSuffix(originalRequestedModel).ModelName),
	}
	for _, cand := range rawCandidates {
		if cand == "" {
			continue
		}
		if info := modelRegistry.GetModelInfo(cand, provider); info != nil && info.Type == registry.OpenAIImageModelType {
			return true
		}
	}
	return false
}

func (h *BaseAPIHandler) getRequestDetails(modelName string) (providers []string, normalizedModel string, err *interfaces.ErrorMessage) {
	return h.getRequestDetailsWithOptions(modelName, false)
}

// Check explicit provider constraints before dispatching a routed plugin executor.
func validateForcedProviderRoute(entryProtocol string, execOptions modelExecutionOptions, routeDecision modelRouteDecision) *interfaces.ErrorMessage {
	forcedProvider := strings.ToLower(strings.TrimSpace(execOptions.ForcedProvider))
	routeProvider := strings.ToLower(strings.TrimSpace(routeDecision.Provider))
	if forcedProvider == "" || (routeDecision.ExecutorPluginID == "" && (routeProvider == "" || routeProvider == forcedProvider)) {
		return nil
	}
	return &interfaces.ErrorMessage{StatusCode: http.StatusBadRequest, Error: fmt.Errorf("this request requires direct %s execution", forcedProvider)}
}

// providersForExecution resolves the providers and normalized model for a request. When a model
// router selected a built-in provider, it skips model->provider resolution and uses the router's
// provider (with an optional target model); otherwise it falls back to the registry-based path.
func (h *BaseAPIHandler) providersForExecution(modelName, originalRequestedModel string, allowImageModel bool, routeDecision modelRouteDecision, execOptions modelExecutionOptions, requestContexts ...context.Context) ([]string, string, *interfaces.ErrorMessage) {
	forcedProvider := strings.ToLower(strings.TrimSpace(execOptions.ForcedProvider))
	if forcedProvider != "" {
		normalizedModel := strings.TrimSpace(modelName)
		if normalizedModel == "" {
			normalizedModel = strings.TrimSpace(originalRequestedModel)
		}
		if errMsg := h.validateImageOnlyModel(normalizedModel, allowImageModel); errMsg != nil {
			return nil, "", errMsg
		}
		return []string{forcedProvider}, normalizedModel, nil
	}
	if routeDecision.Provider != "" {
		normalizedModel := originalRequestedModel
		if routeDecision.Model != "" {
			normalizedModel = routeDecision.Model
		}
		if errMsg := h.validateImageOnlyModel(normalizedModel, allowImageModel); errMsg != nil {
			return nil, "", errMsg
		}
		return []string{routeDecision.Provider}, normalizedModel, nil
	}
	providers, model, errMsg := h.getRequestDetailsWithOptions(modelName, allowImageModel)
	return providers, model, errMsg
}

// ResolveRequestedModelName resolves the special "auto" model name while respecting
// Home-managed routing and any explicitly registered "auto" (or suffixed "auto(...)") route.
func (h *BaseAPIHandler) ResolveRequestedModelName(modelName string) string {
	if h != nil && h.AuthManager != nil && h.AuthManager.HomeEnabled() {
		return modelName
	}
	initialSuffix := thinking.ParseSuffix(modelName)
	if initialSuffix.ModelName != "auto" {
		return modelName
	}
	if len(RegisteredModelProviders(modelName, initialSuffix.ModelName)) > 0 {
		return modelName
	}
	resolvedBase := util.ResolveAutoModel(initialSuffix.ModelName)
	if initialSuffix.HasSuffix {
		return fmt.Sprintf("%s(%s)", resolvedBase, initialSuffix.RawSuffix)
	}
	return resolvedBase
}

func (h *BaseAPIHandler) getRequestDetailsWithOptions(modelName string, allowImageModel bool) (providers []string, normalizedModel string, err *interfaces.ErrorMessage) {
	resolvedModelName := h.ResolveRequestedModelName(modelName)

	parsed := thinking.ParseSuffix(resolvedModelName)
	baseModel := strings.TrimSpace(parsed.ModelName)

	if errMsg := h.validateImageOnlyModel(baseModel, allowImageModel); errMsg != nil {
		return nil, "", errMsg
	}

	if h != nil && h.AuthManager != nil && h.AuthManager.HomeEnabled() {
		return []string{"home"}, resolvedModelName, nil
	}

	providers = RegisteredModelProviders(resolvedModelName, baseModel)

	if len(providers) == 0 {
		// The client asked for a model this proxy cannot route. Report it as a request
		// error so streaming clients receive an actionable message instead of a
		// gateway failure they would keep retrying. 400 is used rather than 404 to keep
		// it distinguishable from an unregistered HTTP route.
		// The model name is client supplied, so it is inserted through sjson rather
		// than formatted into the JSON literal: an unescaped quote would otherwise
		// corrupt the body or let the caller overwrite the error code.
		body := `{"error":{"message":"","type":"invalid_request_error","code":"model_not_found","param":"model"}}`
		body, errSet := ojson.Set(body, "error.message", "unknown provider for model "+modelName)
		if errSet != nil {
			body = `{"error":{"message":"unknown provider for model","type":"invalid_request_error","code":"model_not_found","param":"model"}}`
		}
		return nil, "", &interfaces.ErrorMessage{
			StatusCode: http.StatusBadRequest,
			Error:      errors.New(body),
		}
	}

	// The thinking suffix is preserved in the model name itself, so no
	// metadata-based configuration passing is needed.
	return providers, resolvedModelName, nil
}

// RegisteredModelProviders resolves a model and its suffix-free base against
// the registry.
func RegisteredModelProviders(modelName, baseModel string) []string {
	providers := util.GetProviderName(baseModel)
	if baseModel != modelName {
		exactProviders := util.GetProviderName(modelName)
		if len(providers) == 0 {
			return exactProviders
		}
	}
	return providers
}

func (h *BaseAPIHandler) validateImageOnlyModel(modelName string, allowImageModel bool) *interfaces.ErrorMessage {
	baseModel := strings.TrimSpace(thinking.ParseSuffix(modelName).ModelName)
	if baseModel == "" {
		baseModel = strings.TrimSpace(modelName)
	}
	if isOpenAIImageOnlyModel(baseModel) && !allowImageModel {
		return &interfaces.ErrorMessage{
			StatusCode: http.StatusServiceUnavailable,
			Error:      fmt.Errorf("model %s is only supported on /v1/images/generations and /v1/images/edits", routeModelBaseName(baseModel)),
		}
	}
	return nil
}

func isOpenAIImageOnlyModel(model string) bool {
	switch strings.ToLower(strings.TrimSpace(routeModelBaseName(model))) {
	case "gpt-image-1.5", "gpt-image-2", "gpt-image-2.5-flare", "gpt-image-2.5-sunburst", "gpt-image-2.5", "gpt-image-2.6-flare", "gpt-image-2.6-sunburst", "gpt-image-2.6":
		return true
	default:
		return false
	}
}

func routeModelBaseName(model string) string {
	model = strings.TrimSpace(model)
	if idx := strings.LastIndex(model, "/"); idx >= 0 && idx < len(model)-1 {
		return strings.TrimSpace(model[idx+1:])
	}
	return model
}

func cloneBytes(src []byte) []byte {
	if len(src) == 0 {
		return nil
	}
	dst := make([]byte, len(src))
	copy(dst, src)
	return dst
}

func (h *BaseAPIHandler) modelRouterHost() PluginModelRouterHost {
	if h == nil {
		return nil
	}
	h.runtimeMu.RLock()
	routerHost := h.ModelRouterHost
	pluginHost := h.PluginHost
	h.runtimeMu.RUnlock()
	if !isNilPluginModelRouterHost(routerHost) {
		return routerHost
	}
	if isNilPluginInterceptorHost(pluginHost) {
		return nil
	}
	router, ok := pluginHost.(PluginModelRouterHost)
	if !ok {
		return nil
	}
	return router
}

type modelRouteDecision struct {
	ExecutorPluginID string
	Provider         string
	Model            string
}

func routeModel(ctx context.Context, host PluginModelRouterHost, req pluginapi.ModelRouteRequest, skipPluginID string) (pluginapi.ModelRouteResponse, bool) {
	if host == nil {
		return pluginapi.ModelRouteResponse{}, false
	}
	skipPluginID = strings.TrimSpace(skipPluginID)
	if skipPluginID != "" {
		if skipper, ok := host.(pluginModelRouterSkipHost); ok {
			return skipper.RouteModelExcept(ctx, req, skipPluginID)
		}
		return pluginapi.ModelRouteResponse{}, false
	}
	return host.RouteModel(ctx, req)
}

func modelRoutersEnabled(host PluginModelRouterHost, skipPluginID string) bool {
	if host == nil {
		return false
	}
	skipPluginID = strings.TrimSpace(skipPluginID)
	if skipPluginID != "" {
		if _, ok := host.(pluginModelRouterSkipHost); !ok {
			return false
		}
		if detector, ok := host.(modelRouterSkipDetector); ok {
			return detector.HasModelRoutersExcept(skipPluginID)
		}
	}
	if detector, ok := host.(modelRouterDetector); ok {
		return detector.HasModelRouters()
	}
	// No detector: treat routing as disabled (same conservative default as before any
	// ModelRouter existed). Hosts that route must implement HasModelRouters (pluginhost.Host does).
	return false
}

func (h *BaseAPIHandler) applyModelRouter(ctx context.Context, handlerType, modelName string, rawJSON []byte, stream bool, alt string, execOptions modelExecutionOptions) modelRouteDecision {
	var decision modelRouteDecision
	host := h.modelRouterHost()
	if host == nil || !modelRoutersEnabled(host, execOptions.SkipRouterPluginID) {
		return decision
	}
	meta := requestExecutionMetadata(ctx)
	addCallerScopeMetadata(meta, execOptions.CallerScope)
	meta[coreexecutor.RequestedModelMetadataKey] = modelName
	addModelExecutionSourceMetadata(meta, execOptions.InternalSource)
	resp, ok := routeModel(ctx, host, pluginapi.ModelRouteRequest{
		SourceFormat:   handlerType,
		RequestedModel: modelName,
		Stream:         stream,
		Alt:            alt,
		Headers:        modelExecutionHeaders(ctx, execOptions.Headers),
		Query:          modelExecutionQuery(ctx, execOptions.Query),
		Body:           cloneBytes(rawJSON),
		Metadata:       meta,
	}, execOptions.SkipRouterPluginID)
	if !ok || !resp.Handled {
		return decision
	}
	switch resp.TargetKind {
	case pluginapi.ModelRouteTargetSelf, pluginapi.ModelRouteTargetExecutor:
		decision.ExecutorPluginID = strings.TrimSpace(resp.Target)
		if h.AuthManager != nil && h.AuthManager.HomeEnabled() {
			return modelRouteDecision{}
		}
	case pluginapi.ModelRouteTargetProvider:
		decision.Provider = strings.ToLower(strings.TrimSpace(resp.Target))
		decision.Model = strings.TrimSpace(resp.TargetModel)
	}
	return decision
}
