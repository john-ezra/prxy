package auth

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/MoeForge/moego/json"
	internalconfig "github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/home"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/logging"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executionregistry"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	cliproxysession "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/session"
	coreusage "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/usage"
)

const (
	homeAuthCountMetadataKey  = "__cliproxy_home_auth_count"
	homeRetryRoundMetadataKey = "request_retry_round"
	// ExcludedAuthIDsMetadataKey stores credential IDs already attempted in the
	// current request retry round.
	ExcludedAuthIDsMetadataKey = cliproxyexecutor.ExcludedAuthIDsMetadataKey
	// CloseAllExecutionSessionsID asks an executor to release all active execution sessions.
	// Executors that do not support this marker may ignore it.
	CloseAllExecutionSessionsID = "__all_execution_sessions__"
)

// HomeDispatchBundle is the immutable client and registry pair for one Home lifetime.
type HomeDispatchBundle struct {
	client     homeAuthDispatcher
	registry   *executionregistry.Registry
	generation uint64
}

// PublishHomeDispatch publishes the selectable Home lifetime as one atomic bundle.
func (m *Manager) PublishHomeDispatch(client homeAuthDispatcher, registry *executionregistry.Registry, generation uint64) *HomeDispatchBundle {
	if m == nil || client == nil || registry == nil {
		return nil
	}
	bundle := &HomeDispatchBundle{client: client, registry: registry, generation: generation}
	m.homeDispatchBundle.Store(bundle)
	return bundle
}

// ClearHomeDispatchBundle removes bundle only when it still belongs to the active lifetime.
func (m *Manager) ClearHomeDispatchBundle(bundle *HomeDispatchBundle) bool {
	if m == nil || bundle == nil {
		return false
	}
	return m.homeDispatchBundle.CompareAndSwap(bundle, nil)
}

// HomeDispatchBundle returns the active Home lifetime bundle.
func (m *Manager) HomeDispatchBundle() *HomeDispatchBundle {
	if m == nil {
		return nil
	}
	return m.homeDispatchBundle.Load()
}

// AuthorizeHomeLocalExecutor uses the currently attached Home lifetime for the
// authorization and returns its validity check for the executor.
func (m *Manager) AuthorizeHomeLocalExecutor(ctx context.Context, model string, headers http.Header, query url.Values) (home.LocalExecutorDecision, func() bool, error) {
	bundle := m.HomeDispatchBundle()
	if bundle == nil || !bundle.client.HeartbeatOK() {
		return home.LocalExecutorDecision{}, nil, errors.New("home control center unavailable")
	}
	valid := func() bool { return m.HomeEnabled() && m.HomeDispatchBundle() == bundle && bundle.client.HeartbeatOK() }
	client, ok := bundle.client.(interface {
		AuthorizeLocalExecutor(context.Context, string, http.Header, url.Values) (home.LocalExecutorDecision, error)
	})
	if !ok {
		return home.LocalExecutorDecision{Kind: "credential"}, valid, nil
	}
	decision, errAuthorize := client.AuthorizeLocalExecutor(ctx, model, headers, query)
	if !valid() {
		return home.LocalExecutorDecision{}, nil, errors.New("home control center unavailable")
	}
	if errAuthorize == nil && decision.Kind == home.LocalExecutorDispatchKind && decision.Error == nil {
		setHomeUserAPIKeyOnGinContext(ctx, decision.Principal)
	}
	return decision, valid, errAuthorize
}

// SetHomeExecutionRegistry preserves the legacy registry API for callers that also install the current dispatcher.
func (m *Manager) SetHomeExecutionRegistry(registry *executionregistry.Registry) {
	if m == nil {
		return
	}
	m.PublishHomeDispatch(currentHomeDispatcher(), registry, 0)
}

// ClearHomeExecutionRegistry removes a matching legacy registry bundle.
func (m *Manager) ClearHomeExecutionRegistry(registry *executionregistry.Registry) bool {
	bundle := m.HomeDispatchBundle()
	if bundle == nil || bundle.registry != registry {
		return false
	}
	return m.ClearHomeDispatchBundle(bundle)
}

// HomeExecutionRegistry returns the registry from the active Home lifetime bundle.
func (m *Manager) HomeExecutionRegistry() *executionregistry.Registry {
	bundle := m.HomeDispatchBundle()
	if bundle == nil {
		return nil
	}
	return bundle.registry
}

// HomeEnabled reports whether the home control plane integration is enabled in the runtime config.
func (m *Manager) HomeEnabled() bool {
	if m == nil {
		return false
	}
	cfg, _ := m.runtimeConfig.Load().(*internalconfig.Config)
	return cfg != nil && cfg.Home.Enabled
}

func (m *Manager) localExecutionAllowed() bool {
	return m != nil && !m.HomeEnabled()
}

func (m *Manager) localFallbackAuth(authID string) *Auth {
	if !m.localExecutionAllowed() {
		return nil
	}
	m.mu.RLock()
	auth := m.auths[strings.TrimSpace(authID)]
	m.mu.RUnlock()
	if auth == nil {
		return nil
	}
	return auth.Clone()
}

type homeErrorEnvelope struct {
	Error *homeErrorDetail `json:"error"`
}

type homeErrorDetail struct {
	BlockingReasons CredentialBlockingSummary `json:"blocking_reasons,omitempty"`
	Type            string                    `json:"type"`
	Message         string                    `json:"message"`
	Code            string                    `json:"code,omitempty"`
	Retryable       bool                      `json:"retryable,omitempty"`
	RetryAfterMS    int64                     `json:"retry_after_ms,omitempty"`
	RequestRetry    *int                      `json:"request_retry,omitempty"`
}

type homeDispatchRetryAfterError struct {
	CredentialBlockingSummary
	cause           *Error
	retryAfter      time.Duration
	requestRetry    int
	hasRequestRetry bool
}

// homeRetryRoundExhaustedError marks a terminal error produced after the
// current Home credential round has been exhausted. The wrapped error retains
// its status and retry-after metadata for the outer request retry policy.
type homeRetryRoundExhaustedError struct {
	cause            error
	retryAfter       time.Duration
	hasRetryAfter    bool
	retryNow         bool
	modelCooldown    bool
	cooldownDeadline time.Time
}

func (e *homeRetryRoundExhaustedError) Error() string {
	if e == nil || e.cause == nil {
		return ""
	}
	if e.IsModelCooldown() && !e.cooldownDeadline.IsZero() {
		return rewritePoolCooldownResetBody(e.cause.Error(), e.cooldownDeadline, time.Now())
	}
	return e.cause.Error()
}

func (e *homeRetryRoundExhaustedError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.cause
}

func (e *homeRetryRoundExhaustedError) RetryAfter() *time.Duration {
	if e == nil || !e.hasRetryAfter {
		return nil
	}
	value := e.retryAfter
	return &value
}

func (e *homeRetryRoundExhaustedError) IsModelCooldown() bool {
	return e != nil && e.modelCooldown && statusCodeFromError(e.cause) == http.StatusTooManyRequests
}

func markHomeRetryRoundExhausted(err error, retryAfter *time.Duration, retryNow bool) error {
	return markHomeRetryRoundExhaustedWithCooldown(err, retryAfter, retryNow, false)
}

func markHomeRetryRoundExhaustedWithCooldown(err error, retryAfter *time.Duration, retryNow bool, modelCooldown bool) error {
	if err == nil {
		return nil
	}
	upstreamAttempt := hasUpstreamExecutionAttempt(err)
	upstreamProvider := upstreamAttemptProviderFromError(err)
	err = unwrapUpstreamExecutionAttempt(err)
	marked := &homeRetryRoundExhaustedError{cause: err, retryNow: retryNow, modelCooldown: modelCooldown}
	if retryAfter != nil {
		marked.retryAfter = *retryAfter
		marked.hasRetryAfter = true
		if modelCooldown && *retryAfter > 0 {
			marked.cooldownDeadline = time.Now().Add(*retryAfter)
		}
	}
	if upstreamAttempt {
		return markUpstreamExecutionAttemptWithProvider(marked, upstreamProvider)
	}
	return marked
}

func isHomeRetryRoundExhausted(err error) bool {
	if err == nil {
		return false
	}
	var marker *homeRetryRoundExhaustedError
	return errors.As(err, &marker) && marker != nil
}

type homeRetryRoundTiming struct {
	retryAfter time.Duration
	immediate  bool
	invalid    bool
}

func (t *homeRetryRoundTiming) Observe(err error) {
	if t == nil || err == nil || t.immediate || t.invalid {
		return
	}
	retryAfter := retryAfterFromError(err)
	if retryAfter == nil {
		return
	}
	if *retryAfter == 0 {
		t.retryAfter = 0
		t.immediate = true
		return
	}
	if *retryAfter < 0 {
		t.retryAfter = *retryAfter
		t.invalid = true
		return
	}
	if t.retryAfter <= 0 || *retryAfter < t.retryAfter {
		t.retryAfter = *retryAfter
	}
}

func (t *homeRetryRoundTiming) RetryAfter() *time.Duration {
	if t == nil || t.immediate || (!t.invalid && t.retryAfter <= 0) {
		return nil
	}
	value := t.retryAfter
	return &value
}

func (e *homeDispatchRetryAfterError) Error() string {
	if e == nil || e.cause == nil {
		return ""
	}
	return e.cause.Error()
}

func (e *homeDispatchRetryAfterError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.cause
}

func (e *homeDispatchRetryAfterError) StatusCode() int {
	if e == nil || e.cause == nil {
		return 0
	}
	return e.cause.HTTPStatus
}

func (e *homeDispatchRetryAfterError) RetryAfter() *time.Duration {
	if e == nil || e.retryAfter <= 0 {
		return nil
	}
	value := e.retryAfter
	return &value
}

func (e *homeDispatchRetryAfterError) RequestRetryLimit() (int, bool) {
	if e == nil || !e.hasRequestRetry {
		return 0, false
	}
	return e.requestRetry, true
}

const (
	homeUpstreamModelAttributeKey     = "home_upstream_model"
	homeForceMappingAttributeKey      = "home_force_mapping"
	homeOriginalAliasAttributeKey     = "home_original_alias"
	homeRequestRetryExceededErrorCode = "request_retry_exceeded"
)

func isHomeRequestRetryExceededError(err error) bool {
	var authErr *Error
	if !errors.As(err, &authErr) || authErr == nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(authErr.Code), homeRequestRetryExceededErrorCode)
}

func isSessionAffinityRetryError(err error) bool {
	if err == nil {
		return false
	}
	var authErr *Error
	return errors.As(err, &authErr) && authErr != nil && authErr.Code == "session_auth_retry"
}

func shouldReturnLastErrorOnPickFailure(homeMode bool, lastErr error, errPick error) bool {
	if lastErr == nil || errors.Is(errPick, context.Canceled) || errors.Is(errPick, context.DeadlineExceeded) || isRequestStopError(errPick) || isSessionAffinityRetryError(errPick) {
		return false
	}
	if !homeMode {
		return true
	}
	if isSchedulerRejectError(errPick) || isHomeRequestRetryExceededError(errPick) {
		return true
	}
	var authErr *Error
	if !errors.As(errPick, &authErr) || authErr == nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(authErr.Code)) {
	case "auth_not_found", "auth_unavailable":
		return true
	default:
		return false
	}
}

func isHomeNextRoundImmediatelyAvailable(err error) bool {
	var authErr *Error
	if !errors.As(err, &authErr) || authErr == nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(authErr.Code), "auth_unavailable")
}

func pendingHomeRetryRoundDelay(err error, maxWait time.Duration, retryLimit *int, acceptRemoteRetryLimit bool) (time.Duration, bool) {
	if err == nil || isHomeRetryRoundExhausted(err) {
		return 0, false
	}
	var homeCooldown *homeDispatchRetryAfterError
	if !errors.As(err, &homeCooldown) || homeCooldown == nil {
		return 0, false
	}
	observeHomeCooldownRetryLimit(homeCooldown, retryLimit, acceptRemoteRetryLimit)
	retryAfter := homeCooldown.RetryAfter()
	if retryAfter == nil || *retryAfter <= 0 || maxWait <= 0 || *retryAfter > maxWait {
		return 0, false
	}
	return *retryAfter, true
}

func homeAuthAlreadyTried(tried map[string]struct{}, authID string) bool {
	authID = strings.TrimSpace(authID)
	if authID == "" || len(tried) == 0 {
		return false
	}
	_, ok := tried[authID]
	return ok
}

func repeatedHomeAuthError() *Error {
	return &Error{
		Code:       homeRequestRetryExceededErrorCode,
		Message:    "home returned a previously tried auth",
		HTTPStatus: http.StatusServiceUnavailable,
	}
}

type homeAuthDispatchResponse struct {
	SelectionID    string                 `json:"selection_id,omitempty"`
	Model          string                 `json:"model"`
	Provider       string                 `json:"provider"`
	ExecutorPlugin string                 `json:"executor_plugin,omitempty"`
	AuthIndex      string                 `json:"auth_index"`
	UserAPIKey     string                 `json:"user_api_key"`
	RequestRetry   *int                   `json:"request_retry,omitempty"`
	ForceMapping   bool                   `json:"force_mapping"`
	OriginalAlias  string                 `json:"original_alias"`
	ModelInfo      *homeDispatchModelInfo `json:"model_info,omitempty"`
	Auth           Auth                   `json:"auth"`
}

// HomePluginExecutorResolver exposes the live plugin executors that accept Home credentials.
type HomePluginExecutorResolver interface {
	HomeExecutorPlugins() map[string][]string
	ResolveHomePluginExecutor(pluginID, authProvider string) (ProviderExecutor, error)
}

// SetHomePluginExecutorResolver installs the plugin host for Home dispatch.
func (m *Manager) SetHomePluginExecutorResolver(resolver HomePluginExecutorResolver) {
	m.mu.Lock()
	m.homePluginExecutors = resolver
	m.mu.Unlock()
}

type homeDispatchModelInfo struct {
	ID                         string                       `json:"id"`
	Type                       string                       `json:"type,omitempty"`
	InputTokenLimit            int                          `json:"inputTokenLimit,omitempty"`
	OutputTokenLimit           int                          `json:"outputTokenLimit,omitempty"`
	ContextLength              int                          `json:"context_length,omitempty"`
	MaxCompletionTokens        int                          `json:"max_completion_tokens,omitempty"`
	Thinking                   *registry.ThinkingSupport    `json:"thinking,omitempty"`
	NativeCapabilities         *registry.NativeCapabilities `json:"native_capabilities,omitempty"`
	SupportConfigurationUpdate *bool                        `json:"support_configuration_update,omitempty"`
	UserDefined                bool                         `json:"user_defined"`
}

func (m *homeDispatchModelInfo) registryModelInfo() *registry.ModelInfo {
	if m == nil || strings.TrimSpace(m.ID) == "" {
		return nil
	}
	return &registry.ModelInfo{
		ID:                         strings.TrimSpace(m.ID),
		Type:                       strings.TrimSpace(m.Type),
		InputTokenLimit:            m.InputTokenLimit,
		OutputTokenLimit:           m.OutputTokenLimit,
		ContextLength:              m.ContextLength,
		MaxCompletionTokens:        m.MaxCompletionTokens,
		Thinking:                   m.Thinking,
		NativeCapabilities:         m.NativeCapabilities,
		SupportConfigurationUpdate: m.SupportConfigurationUpdate != nil && *m.SupportConfigurationUpdate,
		UserDefined:                m.UserDefined,
	}
}

type homeDispatchSessionHierarchyDispatcher interface {
	RPopAuthWithSessionHierarchy(ctx context.Context, requestedModel string, sessionID string, parentSessionID string, headers http.Header, count int, credentialPolicy string, retryRound *int, excludedAuthIDs []string, pinnedAuthID string) ([]byte, error)
}

type homeAuthDispatcher interface {
	HeartbeatOK() bool
	RPopAuth(ctx context.Context, requestedModel string, sessionID string, headers http.Header, count int) ([]byte, error)
	AbortAmbiguousDispatch()
}

type homeDispatchConstraintsDispatcher interface {
	RPopAuthWithConstraints(ctx context.Context, requestedModel string, sessionID string, headers http.Header, count int, excludedAuthIDs []string, pinnedAuthID string) ([]byte, error)
}

type homeDispatchRetryRoundConstraintsDispatcher interface {
	RPopAuthWithRetryRoundConstraints(ctx context.Context, requestedModel string, sessionID string, headers http.Header, count int, retryRound int, excludedAuthIDs []string, pinnedAuthID string) ([]byte, error)
}

type homeCredentialPolicyDispatcher interface {
	RPopAuthWithPolicy(ctx context.Context, requestedModel string, sessionID string, headers http.Header, count int, credentialPolicy string) ([]byte, error)
}

type homeCredentialPolicyConstraintsDispatcher interface {
	RPopAuthWithPolicyAndConstraints(ctx context.Context, requestedModel string, sessionID string, headers http.Header, count int, credentialPolicy string, excludedAuthIDs []string, pinnedAuthID string) ([]byte, error)
}

type homeCredentialPolicyRetryRoundConstraintsDispatcher interface {
	RPopAuthWithPolicyAndRetryRoundConstraints(ctx context.Context, requestedModel string, sessionID string, headers http.Header, count int, credentialPolicy string, retryRound int, excludedAuthIDs []string, pinnedAuthID string) ([]byte, error)
}

var currentHomeDispatcher = func() homeAuthDispatcher {
	return home.Current()
}

func setHomeUserAPIKeyOnGinContext(ctx context.Context, apiKey string) {
	apiKey = strings.TrimSpace(apiKey)
	if apiKey == "" || ctx == nil {
		return
	}
	coreusage.SetCapturedAPIKey(ctx, apiKey)
	ginCtx, ok := ctx.Value("gin").(interface{ Set(string, any) })
	if !ok || ginCtx == nil {
		return
	}
	ginCtx.Set("userApiKey", apiKey)
}

func homeDispatchHeaders(ctx context.Context, headers http.Header) http.Header {
	var out http.Header
	ensureCloned := func() {
		if out != nil {
			return
		}
		out = headers.Clone()
		if out == nil {
			out = http.Header{}
		}
	}
	if IsCodexClientRequest(ctx, headers) && !IsCodexClientUserAgent(headerValueFromHTTPHeader(headers, "User-Agent")) {
		ensureCloned()
		out.Set("User-Agent", "codex_cli_rs")
	}
	if apiKey, ok := homeQueryCredentialFromContext(ctx); ok {
		ensureCloned()
		if out.Get("Authorization") == "" && out.Get("X-Goog-Api-Key") == "" && out.Get("X-Api-Key") == "" {
			out.Set("X-Goog-Api-Key", apiKey)
		}
	}
	if out != nil {
		return out
	}
	return headers
}

// homeDispatchHeadersForSession extends homeDispatchHeaders by aligning a
// superseded generic X-Session-ID header when CPA resolved a higher-priority
// harness body session (such as Claude Code metadata.user_id), so Home does not route by the stale
// generic X-Session-ID header.
func homeDispatchHeadersForSession(ctx context.Context, headers http.Header, sessionID string) http.Header {
	out := homeDispatchHeaders(ctx, headers)
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" || out == nil {
		return out
	}
	if headerValueFromHTTPHeader(out, "X-Session-ID") == "" {
		return out
	}
	shouldOverride := (strings.HasPrefix(sessionID, "agy:") && headerValueFromHTTPHeader(out, "X-Http-Session-Id") == "") ||
		(strings.HasPrefix(sessionID, "claude:") && headerValueFromHTTPHeader(out, "X-Claude-Code-Session-Id") == "")
	if !shouldOverride {
		return out
	}
	cloned := out.Clone()
	for k := range cloned {
		if strings.EqualFold(k, "X-Session-ID") {
			delete(cloned, k)
		}
	}
	cloned.Set("X-Session-ID", sessionID)
	return cloned
}

func setHomeCallerScope(ctx context.Context, opts *cliproxyexecutor.Options) {
	const key = cliproxyexecutor.CallerScopeMetadataKey
	current := stringMetadataValue(opts.Metadata, key)
	caller := current
	if opts.WebsocketCallerScope != nil {
		caller = *opts.WebsocketCallerScope
	}
	if caller == "" {
		caller = homeContinuationCallerScope(ctx, opts.Headers)
	}
	if caller == current {
		return
	}
	opts.Metadata = maps.Clone(opts.Metadata)
	if caller == "" {
		delete(opts.Metadata, key)
		return
	}
	opts.EnsureMetadata()[key] = caller
}

// homeContinuationCallerScope binds a turn to the credentials actually sent to
// Home. Ordinary HTTP requests have no authenticated principal before RPOP.
func homeContinuationCallerScope(ctx context.Context, headers http.Header) string {
	forwarded := homeDispatchHeaders(ctx, headers)
	authorization := strings.TrimSpace(forwarded.Get("Authorization"))
	if scheme, value, found := strings.Cut(authorization, " "); found && strings.EqualFold(scheme, "Bearer") {
		authorization = strings.TrimSpace(value)
	}
	var scope strings.Builder
	for _, key := range []string{authorization, strings.TrimSpace(forwarded.Get("X-Goog-Api-Key")), strings.TrimSpace(forwarded.Get("X-Api-Key"))} {
		if key != "" {
			fmt.Fprintf(&scope, "%d:%s", len(key), key)
		}
	}
	return cliproxysession.CallerScope(scope.String())
}

func homeQueryCredentialFromContext(ctx context.Context) (string, bool) {
	if ctx == nil {
		return "", false
	}
	if queryCtx, ok := ctx.Value("gin").(interface{ Query(string) string }); ok && queryCtx != nil {
		if apiKey := strings.TrimSpace(queryCtx.Query("key")); apiKey != "" {
			return apiKey, true
		}
		if apiKey := strings.TrimSpace(queryCtx.Query("auth_token")); apiKey != "" {
			return apiKey, true
		}
	}
	ginCtx, ok := ctx.Value("gin").(interface{ Get(string) (any, bool) })
	if !ok || ginCtx == nil {
		return "", false
	}
	rawMetadata, ok := ginCtx.Get("accessMetadata")
	if !ok {
		return "", false
	}
	source := accessMetadataSource(rawMetadata)
	if source != "query-key" && source != "query-auth-token" {
		return "", false
	}
	rawAPIKey, ok := ginCtx.Get("userApiKey")
	if !ok {
		return "", false
	}
	apiKey := contextStringValue(rawAPIKey)
	if apiKey == "" {
		return "", false
	}
	return apiKey, true
}

func accessMetadataSource(raw any) string {
	switch v := raw.(type) {
	case map[string]string:
		return strings.TrimSpace(v["source"])
	case map[string]any:
		return contextStringValue(v["source"])
	default:
		return ""
	}
}

func contextStringValue(raw any) string {
	switch v := raw.(type) {
	case string:
		return strings.TrimSpace(v)
	case []byte:
		return strings.TrimSpace(string(v))
	default:
		return ""
	}
}

func homeExecutionSessionIDFromMetadata(meta map[string]any) string {
	if len(meta) == 0 {
		return ""
	}
	raw, ok := meta[cliproxyexecutor.ExecutionSessionMetadataKey]
	if !ok || raw == nil {
		return ""
	}
	switch value := raw.(type) {
	case string:
		return strings.TrimSpace(value)
	case []byte:
		return strings.TrimSpace(string(value))
	default:
		return ""
	}
}

type homeSessionSelectionKey struct {
	credentialID string
	routeModel   string
}

func (m *Manager) lockHomeWebsocketSession(ctx context.Context, opts cliproxyexecutor.Options) func() {
	if m == nil || !cliproxyexecutor.DownstreamWebsocket(ctx) {
		return nil
	}
	sessionID := homeExecutionSessionIDFromMetadata(opts.Metadata)
	if sessionID == "" {
		return nil
	}
	lock, _ := m.homeSessionLocks.LoadOrStore(sessionID, &sync.Mutex{})
	mutex, ok := lock.(*sync.Mutex)
	if !ok || mutex == nil {
		return nil
	}
	mutex.Lock()
	return mutex.Unlock
}

func (m *Manager) retainedHomeSessionSelection(ctx context.Context, opts cliproxyexecutor.Options, model string, excludedAuthIDs map[string]struct{}) (*HomeDispatchSelection, bool, error) {
	if m == nil || !cliproxyexecutor.DownstreamWebsocket(ctx) {
		return nil, false, nil
	}
	sessionID := homeExecutionSessionIDFromMetadata(opts.Metadata)
	credentialID := pinnedAuthIDFromMetadata(opts.Metadata)
	if sessionID == "" {
		return nil, false, nil
	}

	routeModel, validRouteModel := validCanonicalHomeConcurrencyModelKey(model)
	var retained *HomeDispatchSelection
	var ended []*HomeDispatchSelection
	fallbackAttempt := homeAuthCountFromMetadata(opts.Metadata) > 1 || homeRetryRoundFromMetadata(opts.Metadata) > 0
	m.mu.Lock()
	selections := m.homeSessionSelections[sessionID]
	for key, selection := range selections {
		if selection == nil {
			delete(selections, key)
			continue
		}
		matchesCredential := credentialID == "" || key.credentialID == credentialID
		matchesRoute := validRouteModel && key.routeModel == routeModel
		_, excluded := excludedAuthIDs[strings.TrimSpace(key.credentialID)]
		if !fallbackAttempt && !excluded && matchesCredential && selection.Active() && matchesRoute && retained == nil {
			retained = selection
			continue
		}
		delete(selections, key)
		ended = append(ended, selection)
	}
	if len(selections) == 0 {
		delete(m.homeSessionSelections, sessionID)
	}
	m.mu.Unlock()

	for _, selection := range ended {
		if errWait := m.endHomeSelectionBeforeRedispatch(ctx, selection, "target_changed"); errWait != nil {
			return nil, false, errWait
		}
	}
	return retained, retained != nil, nil
}

func (m *Manager) predictedHomeConcurrencyModel(auth *Auth, routeModel string) (string, bool) {
	requestedModel := RewriteModelForAuth(routeModel, auth)
	aliasResult := m.resolveExecutionAliasResultForRequested(auth, requestedModel)
	upstreamModel := executionAliasPoolModel(auth, requestedModel, aliasResult)
	upstreamModel = m.applyAPIKeyModelAlias(auth, upstreamModel)
	return validCanonicalHomeConcurrencyModelKey(upstreamModel)
}

func (m *Manager) endMismatchedHomeSessionSelections(ctx context.Context, sessionID, credentialID, model string, waitForAck bool) error {
	if m == nil || sessionID == "" {
		return nil
	}
	routeModel, validRouteModel := validCanonicalHomeConcurrencyModelKey(model)
	var ended []*HomeDispatchSelection
	m.mu.Lock()
	selections := m.homeSessionSelections[sessionID]
	for key, selection := range selections {
		if selection == nil {
			delete(selections, key)
			continue
		}
		matchesRoute := validRouteModel && key.routeModel == routeModel
		if key.credentialID == credentialID && matchesRoute {
			continue
		}
		delete(selections, key)
		ended = append(ended, selection)
	}
	if len(selections) == 0 {
		delete(m.homeSessionSelections, sessionID)
	}
	m.mu.Unlock()
	for _, selection := range ended {
		if !waitForAck {
			selection.End("target_changed")
			continue
		}
		if errWait := m.endHomeSelectionBeforeRedispatch(ctx, selection, "target_changed"); errWait != nil {
			return errWait
		}
	}
	return nil
}

func (m *Manager) endHomeSelectionBeforeRedispatch(ctx context.Context, selection *HomeDispatchSelection, reason string) error {
	if selection == nil {
		return nil
	}
	ticket := selection.EndWithRelease(reason)
	if ticket == nil {
		return nil
	}

	bound := internalconfig.CredentialConcurrencyConfig{}.WithDefaults().CPACancelBound
	if m != nil {
		if cfg, ok := m.runtimeConfig.Load().(*internalconfig.Config); ok && cfg != nil {
			bound = cfg.CredentialConcurrency.WithDefaults().CPACancelBound
		}
	}
	waitCtx := ctx
	if waitCtx == nil {
		waitCtx = context.Background()
	}
	waitCtx, cancelWait := context.WithTimeout(waitCtx, bound)
	defer cancelWait()
	if errWait := ticket.Wait(waitCtx); errWait != nil {
		return &Error{Code: "home_unavailable", Message: "Home did not acknowledge credential release: " + errWait.Error(), Retryable: true, HTTPStatus: http.StatusServiceUnavailable}
	}
	return nil
}

func (m *Manager) retainHomeWebsocketSelection(ctx context.Context, opts cliproxyexecutor.Options, model string, selection *HomeDispatchSelection) bool {
	if m == nil || selection == nil || !selection.Retained() || !cliproxyexecutor.DownstreamWebsocket(ctx) {
		return false
	}
	selectionAuth := selection.CloneAuth()
	if selectionAuth == nil {
		return false
	}
	sessionID := homeExecutionSessionIDFromMetadata(opts.Metadata)
	credentialID := strings.TrimSpace(selectionAuth.ID)
	routeModel, validRouteModel := validCanonicalHomeConcurrencyModelKey(model)
	if selection.accountedModel == "" {
		selection.accountedModel, _ = m.predictedHomeConcurrencyModel(selectionAuth, model)
	}
	if sessionID == "" || credentialID == "" || !validRouteModel || selection.accountedModel == "" {
		return false
	}
	_ = m.endMismatchedHomeSessionSelections(ctx, sessionID, credentialID, routeModel, false)
	m.rememberHomeRuntimeAuth(sessionID, selectionAuth)
	if !selection.Active() {
		return false
	}
	key := homeSessionSelectionKey{credentialID: credentialID, routeModel: routeModel}
	m.mu.Lock()
	if m.homeSessionSelections == nil {
		m.homeSessionSelections = make(map[string]map[homeSessionSelectionKey]*HomeDispatchSelection)
	}
	selections := m.homeSessionSelections[sessionID]
	if selections == nil {
		selections = make(map[homeSessionSelectionKey]*HomeDispatchSelection)
		m.homeSessionSelections[sessionID] = selections
	}
	previous := selections[key]
	selections[key] = selection
	m.mu.Unlock()
	if previous != nil && previous != selection {
		previous.End("target_replaced")
	}
	return true
}

func (m *Manager) clearHomeSessionLocks() {
	if m == nil {
		return
	}
	m.homeSessionLocks.Range(func(key, _ any) bool {
		m.homeSessionLocks.Delete(key)
		return true
	})
}

func (m *Manager) takeHomeSessionSelectionsLocked(sessionID string) []*HomeDispatchSelection {
	if m == nil {
		return nil
	}
	selections := m.homeSessionSelections[sessionID]
	delete(m.homeSessionSelections, sessionID)
	result := make([]*HomeDispatchSelection, 0, len(selections))
	for _, selection := range selections {
		result = append(result, selection)
	}
	return result
}

func (m *Manager) takeAllHomeSessionSelectionsLocked() []*HomeDispatchSelection {
	if m == nil {
		return nil
	}
	result := make([]*HomeDispatchSelection, 0)
	for sessionID, selections := range m.homeSessionSelections {
		delete(m.homeSessionSelections, sessionID)
		for _, selection := range selections {
			result = append(result, selection)
		}
	}
	return result
}

func (m *Manager) clearHomeRuntimeAuths() {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.clearHomeRuntimeAuthsLocked()
	selections := m.takeAllHomeSessionSelectionsLocked()
	m.mu.Unlock()
	m.homeSessionAliases.clear()
	for _, selection := range selections {
		selection.End("home_disabled")
	}
}

func (m *Manager) clearHomeRuntimeAuthsLocked() {
	if m == nil {
		return
	}
	m.homeRuntimeAuths = make(map[string]map[string]*Auth)
	m.homeRuntimeAuthOwners = make(map[string]map[string]*HomeDispatchSelection)
}

func (m *Manager) clearHomeRuntimeAuthsForSessionLocked(sessionID string) {
	sessionID = strings.TrimSpace(sessionID)
	if m == nil || sessionID == "" {
		return
	}
	delete(m.homeRuntimeAuths, sessionID)
	delete(m.homeRuntimeAuthOwners, sessionID)
}

func (m *Manager) bindHomeSelectionRuntimeAuth(ctx context.Context, opts cliproxyexecutor.Options, selection *HomeDispatchSelection) error {
	if m == nil || selection == nil || !cliproxyexecutor.DownstreamWebsocket(ctx) {
		return nil
	}
	selectionAuth := selection.CloneAuth()
	if selectionAuth == nil || !AuthWebsocketsEnabled(selectionAuth) {
		return nil
	}
	sessionID := homeExecutionSessionIDFromMetadata(opts.Metadata)
	authID := strings.TrimSpace(selectionAuth.ID)
	if sessionID == "" || authID == "" || !selection.runtimeAuthBound.CompareAndSwap(false, true) {
		return nil
	}
	m.rememberHomeSelectionRuntimeAuth(sessionID, selection)
	if errBind := selection.Bind(func() error {
		if !selection.retained.Load() {
			m.forgetHomeRuntimeAuth(sessionID, authID, selection)
		}
		return nil
	}); errBind != nil {
		selection.runtimeAuthBound.Store(false)
		m.forgetHomeRuntimeAuth(sessionID, authID, selection)
		return errBind
	}
	return nil
}

func (m *Manager) rememberHomeSelectionRuntimeAuth(sessionID string, selection *HomeDispatchSelection) {
	if m == nil || selection == nil {
		return
	}
	selectionAuth := selection.CloneAuth()
	if selectionAuth == nil {
		return
	}
	sessionID = strings.TrimSpace(sessionID)
	authID := strings.TrimSpace(selectionAuth.ID)
	if sessionID == "" || authID == "" {
		return
	}
	m.mu.Lock()
	if m.homeRuntimeAuths == nil {
		m.homeRuntimeAuths = make(map[string]map[string]*Auth)
	}
	if m.homeRuntimeAuthOwners == nil {
		m.homeRuntimeAuthOwners = make(map[string]map[string]*HomeDispatchSelection)
	}
	if m.homeRuntimeAuths[sessionID] == nil {
		m.homeRuntimeAuths[sessionID] = make(map[string]*Auth)
	}
	if m.homeRuntimeAuthOwners[sessionID] == nil {
		m.homeRuntimeAuthOwners[sessionID] = make(map[string]*HomeDispatchSelection)
	}
	m.homeRuntimeAuths[sessionID][authID] = selectionAuth
	m.homeRuntimeAuthOwners[sessionID][authID] = selection
	m.mu.Unlock()
}

func (m *Manager) replaceHomeSelectionAuth(selection *HomeDispatchSelection, auth *Auth) {
	if m == nil || selection == nil || auth == nil {
		return
	}
	m.mu.Lock()
	selection.ReplaceAuth(auth)
	updated := selection.CloneAuth()
	if updated == nil {
		m.mu.Unlock()
		return
	}
	for sessionID, owners := range m.homeRuntimeAuthOwners {
		sessionAuths := m.homeRuntimeAuths[sessionID]
		if sessionAuths == nil {
			continue
		}
		for authID, owner := range owners {
			if owner != selection {
				continue
			}
			if existing, exists := sessionAuths[authID]; !exists || existing == nil {
				continue
			}
			sessionAuths[authID] = updated.Clone()
		}
	}
	m.mu.Unlock()
}

func (m *Manager) forgetHomeRuntimeAuth(sessionID string, authID string, owner *HomeDispatchSelection) {
	sessionID = strings.TrimSpace(sessionID)
	authID = strings.TrimSpace(authID)
	if m == nil || sessionID == "" || authID == "" {
		return
	}
	m.mu.Lock()
	owners := m.homeRuntimeAuthOwners[sessionID]
	if owner != nil && owners[authID] != owner {
		m.mu.Unlock()
		return
	}
	sessionAuths := m.homeRuntimeAuths[sessionID]
	delete(sessionAuths, authID)
	delete(owners, authID)
	if len(sessionAuths) == 0 {
		delete(m.homeRuntimeAuths, sessionID)
	}
	if len(owners) == 0 {
		delete(m.homeRuntimeAuthOwners, sessionID)
	}
	m.mu.Unlock()
}

func (m *Manager) rememberHomeRuntimeAuth(sessionID string, auth *Auth) {
	sessionID = strings.TrimSpace(sessionID)
	authID := ""
	if auth != nil {
		authID = strings.TrimSpace(auth.ID)
	}
	if m == nil || auth == nil || sessionID == "" || authID == "" || !AuthWebsocketsEnabled(auth) {
		return
	}
	m.mu.Lock()
	if m.homeRuntimeAuths == nil {
		m.homeRuntimeAuths = make(map[string]map[string]*Auth)
	}
	sessionAuths := m.homeRuntimeAuths[sessionID]
	if sessionAuths == nil {
		sessionAuths = make(map[string]*Auth)
		m.homeRuntimeAuths[sessionID] = sessionAuths
	}
	sessionAuths[authID] = auth.Clone()
	m.mu.Unlock()
}

func (m *Manager) homeRuntimeAuthByID(sessionID string, authID string) (*Auth, ProviderExecutor, string, bool) {
	sessionID = strings.TrimSpace(sessionID)
	authID = strings.TrimSpace(authID)
	if m == nil || sessionID == "" || authID == "" {
		return nil, nil, "", false
	}
	m.mu.RLock()
	sessionAuths := m.homeRuntimeAuths[sessionID]
	auth := sessionAuths[authID]
	m.mu.RUnlock()
	if auth == nil || !AuthWebsocketsEnabled(auth) {
		return nil, nil, "", false
	}
	logicalProvider := strings.ToLower(strings.TrimSpace(auth.Provider))
	executorKey := executorKeyFromAuth(auth)
	if logicalProvider == "" || executorKey == "" {
		return nil, nil, "", false
	}
	executor, ok := m.Executor(executorKey)
	if !ok {
		return nil, nil, "", false
	}
	return auth.Clone(), executor, logicalProvider, true
}

func (m *Manager) hasAlternativeHomeTargetForModel(ctx context.Context, model string, opts cliproxyexecutor.Options, excludedAuthID string) bool {
	if m == nil || !m.HomeEnabled() {
		return false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	probeOpts := opts
	probeOpts.Metadata = cloneRequestMetadata(opts.Metadata)
	delete(probeOpts.Metadata, cliproxyexecutor.PinnedAuthMetadataKey)
	delete(probeOpts.Metadata, cliproxyexecutor.ExecutionSessionMetadataKey)
	delete(probeOpts.Metadata, cliproxyexecutor.SelectedAuthCallbackMetadataKey)
	delete(probeOpts.Metadata, cliproxyexecutor.FinalizedResponseFormatCallbackMetadataKey)
	probeOpts = withHomeRetryRound(probeOpts, 0)
	probeOpts = withHomeAuthCount(probeOpts, 2)
	if excludedAuthID != "" {
		probeOpts = withHomeExcludedAuthIDs(probeOpts, map[string]struct{}{excludedAuthID: {}})
	}
	selection, errSelection := m.pickHomeDispatchSelection(ctx, model, probeOpts)
	if errSelection != nil || selection == nil {
		return false
	}
	selectionAuth := selection.CloneAuth()
	_ = m.endHomeSelectionBeforeRedispatch(ctx, selection, "replay_target_probe")
	if selectionAuth == nil {
		return false
	}
	candidateID := strings.TrimSpace(selectionAuth.ID)
	return candidateID != "" && candidateID != excludedAuthID
}

func (m *Manager) pickNextViaHome(ctx context.Context, model string, opts cliproxyexecutor.Options, tried map[string]struct{}) (*Auth, ProviderExecutor, string, error) {
	if m == nil {
		return nil, nil, "", &Error{Code: "auth_not_found", Message: "no auth available"}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	selection, errSelection := m.pickHomeDispatchSelection(ctx, model, withHomeExcludedAuthIDs(opts, tried))
	if errSelection != nil {
		return nil, nil, "", errSelection
	}
	selectionAuth := selection.CloneAuth()
	if selectionAuth == nil || homeAuthAlreadyTried(tried, selectionAuth.ID) {
		selection.End("repeated_auth")
		return nil, nil, "", repeatedHomeAuthError()
	}
	auth := selection.CloneAuthForRoute(model)
	executor := selection.Executor
	provider := selection.Provider
	selection.End("legacy_selection_unbound")
	return auth, executor, provider, nil
}

func (m *Manager) pickHomeDispatchSelection(ctx context.Context, model string, opts cliproxyexecutor.Options) (*HomeDispatchSelection, error) {
	if m == nil {
		return nil, &Error{Code: "auth_not_found", Message: "no auth available"}
	}
	if ctx == nil {
		ctx = context.Background()
	}

	requestedModel := strings.TrimSpace(model)
	if requestedModel == "" {
		requestedModel = requestedModelFromMetadata(opts.Metadata, model)
	}
	pinnedAuthID := pinnedAuthIDFromMetadata(opts.Metadata)
	retryRound := homeRetryRoundFromMetadata(opts.Metadata)
	excludedAuthIDList := homeExcludedAuthIDsFromMetadata(opts.Metadata)
	excludedAuthIDs := make(map[string]struct{}, len(excludedAuthIDList))
	for _, authID := range excludedAuthIDList {
		excludedAuthIDs[authID] = struct{}{}
	}
	setHomeCallerScope(ctx, &opts)
	var sessionRes homeDispatchSessionResult
	retained, retainedOK, errRetained := m.retainedHomeSessionSelection(ctx, opts, requestedModel, excludedAuthIDs)
	if errRetained != nil {
		return nil, errRetained
	}
	if retainedOK {
		if opts.Metadata != nil {
			if retained.CanonicalSessionID != "" {
				opts.Metadata[homeDispatchedCanonicalSessionIDMetadataKey] = retained.CanonicalSessionID
			} else {
				delete(opts.Metadata, homeDispatchedCanonicalSessionIDMetadataKey)
			}
		}
		return retained, nil
	}
	if errLoss := cliproxyexecutor.WebsocketInputLossError(ctx); errLoss != nil {
		return nil, errLoss
	}
	if sessionID := homeExecutionSessionIDFromMetadata(opts.Metadata); sessionID != "" {
		if cliproxyexecutor.RequiredUpstreamWebsocket(ctx) && pinnedAuthID != "" {
			if _, excluded := excludedAuthIDs[pinnedAuthID]; !excluded {
				if _, ok := m.GetExecutionSessionAuthByID(sessionID, pinnedAuthID); ok {
					return nil, &cliproxyexecutor.UpstreamWebsocketTurnError{FullContextRequired: true}
				}
			}
		}
		if pinnedAuthID != "" {
			if errEnd := m.endMismatchedHomeSessionSelections(ctx, sessionID, pinnedAuthID, requestedModel, true); errEnd != nil {
				return nil, errEnd
			}
		}
	}

	bundle := m.HomeDispatchBundle()
	if bundle == nil || bundle.client == nil || bundle.registry == nil {
		return nil, &Error{Code: "home_unavailable", Message: "home dispatch bundle unavailable", HTTPStatus: http.StatusServiceUnavailable}
	}
	client := bundle.client
	registry := bundle.registry
	if !client.HeartbeatOK() {
		return nil, &Error{Code: "home_unavailable", Message: "home control center unavailable", HTTPStatus: http.StatusServiceUnavailable}
	}
	if pinnedAuthID != "" {
		if _, excluded := excludedAuthIDs[pinnedAuthID]; excluded {
			return nil, &Error{Code: "auth_not_found", Message: "pinned auth is unavailable in the current retry round", HTTPStatus: http.StatusServiceUnavailable}
		}
	}
	pending, errBegin := registry.BeginDispatch()
	if errBegin != nil {
		return nil, &Error{Code: "home_unavailable", Message: "home execution registry unavailable", Retryable: true, HTTPStatus: http.StatusServiceUnavailable}
	}

	if opts.Metadata != nil {
		if opts.Metadata[cliproxyexecutor.SessionAffinityModelMetadataKey] == nil && requestedModel != "" {
			opts.Metadata[cliproxyexecutor.SessionAffinityModelMetadataKey] = requestedModel
		}
	}
	sessionRes = m.resolveHomeDispatchSession(opts)
	lcpID := sessionMetadataString(opts.Metadata, cliproxyexecutor.LCPAffinitySessionIDMetadataKey)
	expectedAffinityProvider := homeAffinityProvider(opts)
	defaultLCP := lcpID != "" && expectedAffinityProvider == ""
	var routeKey string
	var expectedRouteVersion uint64
	if defaultLCP {
		routeKey = homeLCPRouteKey(opts.Metadata, lcpID)
		if routeKey == "" {
			pending.End()
			return nil, &Error{Code: "session_auth_unavailable", Message: "Home session has no verified caller scope", HTTPStatus: http.StatusServiceUnavailable}
		}
		boundKey := routeKey
		if sessionRes.lcpBoundSessionID != "" {
			boundKey = homeLCPRouteKey(opts.Metadata, sessionRes.lcpBoundSessionID)
		}
		if route, found := m.homeSessionAliases.peekEntry(time.Now(), boundKey); found {
			if isRealHomeBoundAuthID(sessionRes.matchedLCPAuthID) && route.authID != sessionRes.matchedLCPAuthID {
				pending.End()
				return nil, &Error{Code: "session_auth_unavailable", Message: "Home session route does not match its bound credential", HTTPStatus: http.StatusServiceUnavailable}
			}
			expectedAffinityProvider, sessionRes.matchedLCPAuthID = route.provider, route.authID
			expectedRouteVersion = route.lcpRouteVersion
		} else if isRealHomeBoundAuthID(sessionRes.matchedLCPAuthID) {
			pending.End()
			return nil, &Error{Code: "session_auth_unavailable", Message: "Home session route could not be verified", HTTPStatus: http.StatusServiceUnavailable}
		}
	}
	var affinitySelector *SessionAffinitySelector
	m.selectorMu.Lock()
	currentSelector := m.selector
	m.selectorMu.Unlock()
	affinitySelector, _ = currentSelector.(*SessionAffinitySelector)
	selectionModel := sessionMetadataString(opts.Metadata, cliproxyexecutor.SessionAffinityModelMetadataKey)
	if selectionModel == "" {
		selectionModel = authSelectionModelFromOptions(opts, model)
	}
	if selectionModel == "" {
		selectionModel = requestedModel
	}
	isDerivedLCPChild := lcpID != "" && sessionRes.lcpBoundSessionID != "" && sessionRes.lcpBoundSessionID != lcpID
	implicitLCPPin := false
	implicitLCPBoundSessionID := ""
	implicitLCPBoundKey := ""
	if lcpID != "" && isRealHomeBoundAuthID(sessionRes.matchedLCPAuthID) {
		if pinnedAuthID != "" && pinnedAuthID != sessionRes.matchedLCPAuthID {
			pending.End()
			return nil, &Error{Code: "session_auth_unavailable", Message: "pinned credential does not match the bound Home session", HTTPStatus: http.StatusServiceUnavailable}
		}
		if pinnedAuthID == "" {
			if _, excluded := excludedAuthIDs[sessionRes.matchedLCPAuthID]; excluded {
				allowDerivedBypass := isDerivedLCPChild &&
					(affinitySelector == nil || !affinitySelector.rebindNeverForModel(selectionModel))
				if allowDerivedBypass && defaultLCP && routeKey != "" {
					if childRoute, hasChildRoute := m.homeSessionAliases.peekEntry(time.Now(), routeKey); hasChildRoute && childRoute.authID == sessionRes.matchedLCPAuthID {
						allowDerivedBypass = false
					}
				}
				if allowDerivedBypass {
					sessionRes.previousLCPAuthID = sessionRes.matchedLCPAuthID
					sessionRes.matchedLCPAuthID = ""
					if defaultLCP {
						expectedAffinityProvider = ""
						expectedRouteVersion = 0
					}
				} else {
					pending.End()
					return nil, &Error{Code: "session_auth_unavailable", Message: "bound Home session credential is unavailable", HTTPStatus: http.StatusServiceUnavailable}
				}
			} else {
				implicitLCPPin = true
				implicitLCPBoundSessionID = lcpID
				if sessionRes.lcpBoundSessionID != "" {
					implicitLCPBoundSessionID = sessionRes.lcpBoundSessionID
				}
				implicitLCPBoundKey = routeKey
				if defaultLCP && sessionRes.lcpBoundSessionID != "" {
					implicitLCPBoundKey = homeLCPRouteKey(opts.Metadata, sessionRes.lcpBoundSessionID)
				}
				pinnedAuthID = sessionRes.matchedLCPAuthID
			}
		} else {
			pinnedAuthID = sessionRes.matchedLCPAuthID
			if _, excluded := excludedAuthIDs[pinnedAuthID]; excluded {
				pending.End()
				return nil, &Error{Code: "session_auth_unavailable", Message: "bound Home session credential is unavailable", HTTPStatus: http.StatusServiceUnavailable}
			}
		}
	}
	sessionID, parentSessionID := sessionRes.sessionID, sessionRes.parentSessionID
	if opts.Metadata != nil {
		if sessionID != "" {
			opts.Metadata[cliproxyexecutor.CanonicalSessionIDMetadataKey] = sessionID
			opts.Metadata[homeDispatchedCanonicalSessionIDMetadataKey] = sessionID
			if parentSessionID != "" {
				opts.Metadata[cliproxyexecutor.ParentSessionIDMetadataKey] = parentSessionID
			} else {
				delete(opts.Metadata, cliproxyexecutor.ParentSessionIDMetadataKey)
			}
		} else {
			delete(opts.Metadata, homeDispatchedCanonicalSessionIDMetadataKey)
		}
	}
	dispatchHeaders := homeDispatchHeadersForSession(ctx, opts.Headers, sessionID)
	if opts.Metadata != nil {
		nodeKind, _ := opts.Metadata[cliproxyexecutor.NodeKindMetadataKey].(string)
		if isFork, _ := opts.Metadata[cliproxyexecutor.IsForkMetadataKey].(bool); isFork {
			nodeKind = "fork"
		}
		if nodeKind = strings.TrimSpace(nodeKind); nodeKind != "" {
			// Keep the caller headers unchanged when adding Home-only lineage metadata.
			dispatchHeaders = dispatchHeaders.Clone()
			if dispatchHeaders == nil {
				dispatchHeaders = make(http.Header)
			}
			dispatchHeaders.Set("X-Node-Kind", nodeKind)
		}
	}
	requestID := stringMetadataValue(opts.Metadata, cliproxyexecutor.RequestIDMetadataKey)
	if requestID == "" {
		requestID = logging.GetRequestID(ctx)
	}
	traceID := stringMetadataValue(opts.Metadata, cliproxyexecutor.TraceIDMetadataKey)
	if traceID == "" {
		traceID = coreusage.TraceIDFromContext(ctx)
	}
	ctx = home.WithSchedulerContext(ctx, home.SchedulerContext{
		EntryProtocol: opts.SourceFormat.String(), Stream: opts.Stream, RequestID: requestID, TraceID: traceID,
		ExecutionSessionID: homeExecutionSessionIDFromMetadata(opts.Metadata),
		RequestedModel:     stringMetadataValue(opts.Metadata, cliproxyexecutor.RequestedModelMetadataKey),
	})
	m.mu.RLock()
	pluginExecutors := m.homePluginExecutors
	m.mu.RUnlock()
	var readyPlugins map[string][]string
	if pluginExecutors != nil {
		readyPlugins = pluginExecutors.HomeExecutorPlugins()
	}
	if readyPlugins == nil {
		readyPlugins = make(map[string][]string)
	}
	ctx = home.WithExecutorPlugins(ctx, readyPlugins)
	if len(sessionRes.sessionAliases) > 0 || len(home.SessionAliasesFromContext(ctx)) > 0 {
		ctx = home.WithSessionAliases(ctx, sessionRes.sessionAliases)
	}
	credentialPolicy := credentialPolicyFromContext(ctx)
	var raw []byte
	var envelope homeDispatchConcurrencyEnvelope
	var baseScope executionregistry.ScopeSpec
	var scope *executionregistry.Scope
	endScope := func() {
		if scope != nil {
			scope.End("local_validation_failed")
			return
		}
		pending.End()
	}
	var initialPinnedErr error
	var locallyExcludedAuthID string
	transientFailoverWithoutRebind := false
	preferInitialCooldownErr := func(fallback error) error {
		if isSchedulerRejectError(fallback) {
			return fallback
		}
		if initialPinnedErr != nil && isHomeDispatchCooldownError(initialPinnedErr) && !isHomeDispatchCooldownError(fallback) {
			return initialPinnedErr
		}
		return fallback
	}
	releaseImplicitLCPPin := func(dispatchErr error) bool {
		if !implicitLCPPin || pinnedAuthID == "" {
			return false
		}
		if !isHomeImplicitLCPPinUnavailableError(dispatchErr) {
			return false
		}
		if affinitySelector != nil && affinitySelector.rebindNeverForModel(selectionModel) {
			return false
		}
		failedAuthID := pinnedAuthID
		isFork, _ := opts.Metadata[cliproxyexecutor.IsForkMetadataKey].(bool)
		persistentRebind := true
		if affinitySelector != nil && affinitySelector.rebindOnQuotaOnly && !isHomeImplicitLCPPinRebindError(dispatchErr) {
			persistentRebind = false
		}
		if !isFork && !isDerivedLCPChild && persistentRebind {
			if affinitySelector != nil && affinitySelector.matcher != nil && implicitLCPBoundSessionID != "" {
				lcpProvider := sessionMetadataString(opts.Metadata, cliproxyexecutor.SessionAffinityProviderMetadataKey)
				if lcpProvider == "" {
					lcpProvider = homeDefaultLCPProvider
				}
				nsModel := canonicalModelKey(sessionMetadataString(opts.Metadata, cliproxyexecutor.SessionAffinityModelMetadataKey))
				if nsModel == "" {
					nsModel = canonicalModelKey(requestedModel)
				}
				if namespace := affinitySelector.lcpNamespaceForProvider(lcpProvider, nsModel, opts.Metadata); namespace != "" {
					accessGen, _ := opts.Metadata[cliproxyexecutor.LCPAccessGenerationMetadataKey].(uint64)
					affinitySelector.matcher.UnbindSessionBefore(namespace, implicitLCPBoundSessionID, failedAuthID, accessGen)
					if latest, okLatest := affinitySelector.matcher.PeekLatestSessionBindingInNamespace(namespace, implicitLCPBoundSessionID); okLatest && latest.AuthID == failedAuthID {
						return false
					}
					if defaultLCP && implicitLCPBoundKey != "" {
						if _, conflicted := m.homeSessionAliases.releaseLCPRoute(implicitLCPBoundKey, failedAuthID, expectedRouteVersion, time.Now()); conflicted {
							return false
						}
					}
				}
			} else if defaultLCP && implicitLCPBoundKey != "" {
				if _, conflicted := m.homeSessionAliases.releaseLCPRoute(implicitLCPBoundKey, failedAuthID, expectedRouteVersion, time.Now()); conflicted {
					return false
				}
			}
		} else if !persistentRebind {
			transientFailoverWithoutRebind = true
		}
		if _, alreadyExcluded := excludedAuthIDs[failedAuthID]; !alreadyExcluded {
			excludedAuthIDs[failedAuthID] = struct{}{}
			excludedAuthIDList = append(excludedAuthIDList, failedAuthID)
		}
		locallyExcludedAuthID = failedAuthID
		initialPinnedErr = dispatchErr
		pinnedAuthID = ""
		implicitLCPPin = false
		sessionRes.previousLCPAuthID = failedAuthID
		sessionRes.matchedLCPAuthID = ""
		if defaultLCP {
			expectedAffinityProvider = ""
			expectedRouteVersion = 0
		}
		return true
	}

	for {
		var errRPop error
		if hierarchyClient, okHierarchy := client.(homeDispatchSessionHierarchyDispatcher); okHierarchy {
			var retryRoundPtr *int
			if retryRound >= 0 {
				retryRoundPtr = &retryRound
			}
			raw, errRPop = hierarchyClient.RPopAuthWithSessionHierarchy(ctx, requestedModel, sessionID, parentSessionID, dispatchHeaders, homeAuthCountFromMetadata(opts.Metadata), credentialPolicy, retryRoundPtr, excludedAuthIDList, pinnedAuthID)
		} else if credentialPolicy == "" {
			if retryRoundClient, okRetryRound := client.(homeDispatchRetryRoundConstraintsDispatcher); okRetryRound {
				raw, errRPop = retryRoundClient.RPopAuthWithRetryRoundConstraints(ctx, requestedModel, sessionID, dispatchHeaders, homeAuthCountFromMetadata(opts.Metadata), retryRound, excludedAuthIDList, pinnedAuthID)
			} else if constrainedClient, okConstraints := client.(homeDispatchConstraintsDispatcher); okConstraints {
				raw, errRPop = constrainedClient.RPopAuthWithConstraints(ctx, requestedModel, sessionID, dispatchHeaders, homeAuthCountFromMetadata(opts.Metadata), excludedAuthIDList, pinnedAuthID)
			} else {
				raw, errRPop = client.RPopAuth(ctx, requestedModel, sessionID, dispatchHeaders, homeAuthCountFromMetadata(opts.Metadata))
			}
		} else if retryRoundPolicyClient, okRetryRound := client.(homeCredentialPolicyRetryRoundConstraintsDispatcher); okRetryRound {
			raw, errRPop = retryRoundPolicyClient.RPopAuthWithPolicyAndRetryRoundConstraints(ctx, requestedModel, sessionID, dispatchHeaders, homeAuthCountFromMetadata(opts.Metadata), credentialPolicy, retryRound, excludedAuthIDList, pinnedAuthID)
		} else if policyClient, okPolicy := client.(homeCredentialPolicyDispatcher); okPolicy {
			if constrainedClient, okConstraints := client.(homeCredentialPolicyConstraintsDispatcher); okConstraints {
				raw, errRPop = constrainedClient.RPopAuthWithPolicyAndConstraints(ctx, requestedModel, sessionID, dispatchHeaders, homeAuthCountFromMetadata(opts.Metadata), credentialPolicy, excludedAuthIDList, pinnedAuthID)
			} else {
				raw, errRPop = policyClient.RPopAuthWithPolicy(ctx, requestedModel, sessionID, dispatchHeaders, homeAuthCountFromMetadata(opts.Metadata), credentialPolicy)
			}
		} else {
			pending.End()
			return nil, &Error{Code: "home_unavailable", Message: "home dispatcher does not support credential policies", HTTPStatus: http.StatusServiceUnavailable}
		}
		if errRPop != nil {
			if home.IsAmbiguousDispatchError(errRPop) {
				client.AbortAmbiguousDispatch()
			}
			if errors.Is(errRPop, home.ErrAuthNotFound) {
				errNotFound := &Error{Code: "auth_not_found", Message: errRPop.Error(), HTTPStatus: http.StatusServiceUnavailable}
				if releaseImplicitLCPPin(errNotFound) {
					continue
				}
				pending.End()
				return nil, preferInitialCooldownErr(errNotFound)
			}
			pending.End()
			return nil, preferInitialCooldownErr(&Error{Code: "home_unavailable", Message: errRPop.Error(), Retryable: true, HTTPStatus: http.StatusServiceUnavailable})
		}

		var errEnvelope error
		envelope, errEnvelope = decodeHomeDispatchConcurrencyEnvelope(raw)
		if errEnvelope != nil {
			if envelope.Present {
				client.AbortAmbiguousDispatch()
			}
			pending.End()
			if envelope.Present {
				return nil, invalidHomeConcurrencyResponse("Home returned malformed concurrency tuple")
			}
			return nil, &Error{Code: "invalid_auth", Message: "home returned invalid auth payload", HTTPStatus: http.StatusBadGateway}
		}

		kind := "http"
		if cliproxyexecutor.DownstreamWebsocket(ctx) {
			kind = "websocket"
		} else if opts.Stream {
			kind = "stream"
		}
		baseScope = executionregistry.ScopeSpec{
			RequestID: logging.GetRequestID(ctx),
			Model:     requestedModel,
			Kind:      kind,
			StartedAt: time.Now(),
		}
		if envelope.Present {
			var errInstall error
			scope, errInstall = installHomeConcurrencyScope(registry, pending, envelope.Tuple, baseScope)
			if errInstall != nil {
				client.AbortAmbiguousDispatch()
				pending.End()
				return nil, homeConcurrencyInstallError(errInstall)
			}
		}
		if errHome := decodeHomeDispatchError(raw); errHome != nil {
			if envelope.Present {
				client.AbortAmbiguousDispatch()
				endScope()
				return nil, invalidHomeConcurrencyResponse("Home returned both accounted concurrency and an error")
			}
			if releaseImplicitLCPPin(errHome) {
				continue
			}
			pending.End()
			return nil, preferInitialCooldownErr(errHome)
		}
		break
	}

	var dispatch homeAuthDispatchResponse
	if errUnmarshal := json.Unmarshal(raw, &dispatch); errUnmarshal != nil {
		endScope()
		return nil, &Error{Code: "invalid_auth", Message: "home returned invalid auth payload", HTTPStatus: http.StatusBadGateway}
	}
	auth := dispatch.Auth
	if strings.TrimSpace(auth.ID) == "" {
		// Backward compatibility: older Home instances returned the auth directly.
		if errUnmarshal := json.Unmarshal(raw, &auth); errUnmarshal != nil {
			endScope()
			return nil, &Error{Code: "invalid_auth", Message: "home returned invalid auth payload", HTTPStatus: http.StatusBadGateway}
		}
	}
	observedModel := canonicalHomeDispatchModel(dispatch.Model, requestedModel)
	if envelope.Present {
		observedConcurrencyModel, validModel := validCanonicalHomeConcurrencyModelKey(observedModel)
		if !validModel || envelope.Tuple.Model != observedConcurrencyModel {
			client.AbortAmbiguousDispatch()
			endScope()
			return nil, invalidHomeConcurrencyResponse("Home concurrency model does not match dispatched model")
		}
	}
	if !envelope.Present {
		baseScope.Model = observedModel
	}

	setHomeUserAPIKeyOnGinContext(ctx, dispatch.UserAPIKey)
	if upstreamModel := strings.TrimSpace(dispatch.Model); upstreamModel != "" {
		if auth.Attributes == nil {
			auth.Attributes = make(map[string]string, 3)
		}
		auth.Attributes[homeUpstreamModelAttributeKey] = upstreamModel
	}
	if originalAlias := strings.TrimSpace(dispatch.OriginalAlias); dispatch.ForceMapping && originalAlias != "" {
		if auth.Attributes == nil {
			auth.Attributes = make(map[string]string, 2)
		}
		auth.Attributes[homeForceMappingAttributeKey] = "true"
		auth.Attributes[homeOriginalAliasAttributeKey] = originalAlias
	}
	if strings.TrimSpace(auth.ID) == "" {
		endScope()
		return nil, &Error{Code: "invalid_auth", Message: "home returned auth without id", HTTPStatus: http.StatusBadGateway}
	}
	if locallyExcludedAuthID != "" && strings.TrimSpace(auth.ID) == locallyExcludedAuthID {
		endScope()
		if initialPinnedErr != nil {
			return nil, initialPinnedErr
		}
		return nil, &Error{Code: "auth_unavailable", Message: "home returned an unavailable bound credential", HTTPStatus: http.StatusServiceUnavailable}
	}
	if pinnedAuthID != "" && strings.TrimSpace(auth.ID) != pinnedAuthID {
		endScope()
		return nil, &Error{Code: "auth_not_found", Message: "home returned an auth that does not match the pinned credential", HTTPStatus: http.StatusServiceUnavailable}
	}
	if errIdentity := verifyAccountedHomeConcurrencyIdentity(envelope.Tuple, &auth, dispatch.AuthIndex); errIdentity != nil {
		endScope()
		return nil, errIdentity
	}
	logicalProvider := strings.ToLower(strings.TrimSpace(auth.Provider))
	if lcpID != "" && expectedAffinityProvider != "" && canonicalLCPProvider(logicalProvider) != expectedAffinityProvider {
		endScope()
		return nil, &Error{Code: "session_auth_unavailable", Message: "Home returned a provider outside the session affinity namespace", HTTPStatus: http.StatusServiceUnavailable}
	}
	executorKey := executorKeyFromAuth(&auth)
	if logicalProvider == "" || executorKey == "" {
		endScope()
		return nil, &Error{Code: "invalid_auth", Message: "home returned auth without provider", HTTPStatus: http.StatusBadGateway}
	}

	homeAuthIndex := strings.TrimSpace(dispatch.AuthIndex)
	if homeAuthIndex != "" {
		auth.Index = homeAuthIndex
		auth.indexAssigned = true
	} else {
		auth.EnsureIndex()
	}

	authExecutor, okExecutor := m.Executor(executorKey)
	executor := authExecutor
	executorPlugin := strings.TrimSpace(dispatch.ExecutorPlugin)
	if executorPlugin != "" {
		if isAuthDisabled(&auth) || strings.TrimSpace(dispatch.Model) == "" {
			endScope()
			return nil, &Error{Code: "invalid_auth", Message: "home plugin dispatch requires an enabled auth and an upstream model", HTTPStatus: http.StatusBadGateway}
		}
		var errPlugin error
		if pluginExecutors == nil {
			errPlugin = fmt.Errorf("plugin executor %q is unavailable: plugin host is not configured", executorPlugin)
		} else {
			executor, errPlugin = pluginExecutors.ResolveHomePluginExecutor(executorPlugin, logicalProvider)
			if errPlugin == nil && executor == nil {
				errPlugin = fmt.Errorf("plugin executor %q is unavailable", executorPlugin)
			}
		}
		if errPlugin != nil {
			endScope()
			return nil, &Error{Code: ErrorCodeHomeExecutorPluginUnavailable, Message: errPlugin.Error(), HTTPStatus: http.StatusServiceUnavailable}
		}
	} else if !okExecutor {
		endScope()
		return nil, &Error{Code: "executor_not_found", Message: "executor not registered", HTTPStatus: http.StatusBadGateway}
	}
	if scope == nil {
		var errInstall error
		scope, errInstall = installHomeConcurrencyScope(registry, pending, homeConcurrencyTuple{}, executionregistry.ScopeSpec{
			RequestID:    baseScope.RequestID,
			CredentialID: strings.TrimSpace(auth.ID),
			Model:        baseScope.Model,
			Kind:         baseScope.Kind,
			StartedAt:    baseScope.StartedAt,
		})
		if errInstall != nil {
			client.AbortAmbiguousDispatch()
			pending.End()
			return nil, homeConcurrencyInstallError(errInstall)
		}
	}

	selection, errSelection := newHomeDispatchSelection(auth.Clone(), executor, logicalProvider, scope)
	if errSelection != nil {
		endScope()
		return nil, &Error{Code: "home_unavailable", Message: "home execution registry unavailable", Retryable: true, HTTPStatus: http.StatusServiceUnavailable}
	}
	selection.ExecutorPlugin = executorPlugin
	selection.authExecutor = authExecutor
	selection.modelInfo = dispatch.ModelInfo.registryModelInfo()
	if dispatch.ModelInfo != nil {
		selection.configurationUpdateSupport = dispatch.ModelInfo.SupportConfigurationUpdate
	}
	if pinnedAuthID == "" && dispatch.RequestRetry != nil && *dispatch.RequestRetry >= 0 {
		selection.requestRetry = *dispatch.RequestRetry
		selection.hasRequestRetry = true
	}
	if envelope.Present {
		selection.accountedModel = envelope.Tuple.Model
	}
	if executionSessionID := homeExecutionSessionIDFromMetadata(opts.Metadata); executionSessionID != "" && cliproxyexecutor.DownstreamWebsocket(ctx) {
		if errEnd := m.endMismatchedHomeSessionSelections(ctx, executionSessionID, strings.TrimSpace(auth.ID), requestedModel, true); errEnd != nil {
			selection.End("target_change_release_failed")
			return nil, errEnd
		}
	}
	var claimedRouteVersion uint64
	if defaultLCP && !transientFailoverWithoutRebind {
		cfg, _ := m.runtimeConfig.Load().(*internalconfig.Config)
		version, claimed := m.homeSessionAliases.claimLCPRoute(routeKey, canonicalLCPProvider(logicalProvider), strings.TrimSpace(auth.ID), homeSessionAliasTTL(cfg), time.Now())
		if !claimed {
			selection.End("home_lcp_route_conflict")
			return nil, &Error{Code: "session_auth_unavailable", Message: "Home session route changed during dispatch", HTTPStatus: http.StatusServiceUnavailable}
		}
		claimedRouteVersion = version
	}
	selection.SelectionID = strings.TrimSpace(dispatch.SelectionID)
	selection.CanonicalSessionID = sessionID
	selection.ParentSessionID = parentSessionID
	if lcpSessionID := sessionMetadataString(opts.Metadata, cliproxyexecutor.LCPAffinitySessionIDMetadataKey); lcpSessionID != "" {
		selection.lcpAffinitySessionID = lcpSessionID
		selection.sessionAffinityProvider = sessionMetadataString(opts.Metadata, cliproxyexecutor.SessionAffinityProviderMetadataKey)
		selection.sessionAffinityCallerScope = sessionMetadataString(opts.Metadata, cliproxyexecutor.CallerScopeMetadataKey)
		selection.sessionAffinityModel = sessionMetadataString(opts.Metadata, cliproxyexecutor.SessionAffinityModelMetadataKey)
		selection.lcpAccessGeneration, _ = opts.Metadata[cliproxyexecutor.LCPAccessGenerationMetadataKey].(uint64)
		selection.lcpRouteVersion = claimedRouteVersion
		selection.lcpSkipOnResultTouch = transientFailoverWithoutRebind
		selection.isLCPFork, _ = opts.Metadata[cliproxyexecutor.IsForkMetadataKey].(bool)
		selection.isLCPCompaction, _ = opts.Metadata[cliproxyexecutor.IsCompactionMetadataKey].(bool)
		selection.lcpNodeKind = sessionMetadataString(opts.Metadata, cliproxyexecutor.NodeKindMetadataKey)
	}
	crossAccount := sessionRes.crossAccount || isCrossAccountFailoverMetadata(opts.Metadata)
	priorLCPAuthID := sessionRes.matchedLCPAuthID
	if priorLCPAuthID == "" {
		priorLCPAuthID = sessionRes.previousLCPAuthID
	}
	if !crossAccount && priorLCPAuthID != "" && priorLCPAuthID != "home-pending" && strings.TrimSpace(auth.ID) != priorLCPAuthID {
		crossAccount = true
	}
	if crossAccount {
		selection.crossAccount = true
		if opts.Metadata != nil {
			opts.Metadata[cliproxyexecutor.CrossAccountFailoverMetadataKey] = true
		}
	}
	return selection, nil
}

func isHomeImplicitLCPPinUnavailableError(err error) bool {
	if err == nil || isSchedulerRejectError(err) {
		return false
	}
	var authErr *Error
	if errors.As(err, &authErr) && authErr != nil {
		switch strings.ToLower(strings.TrimSpace(authErr.Code)) {
		case "model_cooldown", "auth_not_found", "auth_unavailable":
			return true
		}
	}
	return false
}

func isHomeImplicitLCPPinRebindError(err error) bool {
	if err == nil || isSchedulerRejectError(err) {
		return false
	}
	var authErr *Error
	if errors.As(err, &authErr) && authErr != nil {
		switch strings.ToLower(strings.TrimSpace(authErr.Code)) {
		case "model_cooldown", "auth_not_found":
			return true
		}
	}
	return shouldRebindSessionAffinityOnError(resultErrorFromError(err))
}

func isHomeDispatchCooldownError(err error) bool {
	if err == nil {
		return false
	}
	var cooldown *homeDispatchRetryAfterError
	if errors.As(err, &cooldown) && cooldown != nil {
		return true
	}
	var authErr *Error
	return errors.As(err, &authErr) && authErr != nil && strings.EqualFold(strings.TrimSpace(authErr.Code), "model_cooldown")
}

func homeRetryRoundFromMetadata(metadata map[string]any) int {
	if metadata == nil {
		return 0
	}
	switch value := metadata[homeRetryRoundMetadataKey].(type) {
	case int:
		if value > 0 {
			return value
		}
	case int64:
		if value > 0 {
			return int(value)
		}
	case float64:
		if value > 0 && value == float64(int(value)) {
			return int(value)
		}
	}
	return 0
}

func requestedModelFromMetadata(metadata map[string]any, fallback string) string {
	if metadata != nil {
		if v, ok := metadata[cliproxyexecutor.RequestedModelMetadataKey]; ok {
			switch typed := v.(type) {
			case string:
				if trimmed := strings.TrimSpace(typed); trimmed != "" {
					return trimmed
				}
			case []byte:
				if trimmed := strings.TrimSpace(string(typed)); trimmed != "" {
					return trimmed
				}
			}
		}
	}
	fallback = strings.TrimSpace(fallback)
	if fallback == "" {
		return "unknown"
	}
	return fallback
}

// isTypedTOSViolationError reports whether err carries a trusted typed
// tos_violation stop marker regardless of provider.
func isTypedTOSViolationError(err error) bool {
	if err == nil {
		return false
	}
	if statusCodeFromError(err) != http.StatusForbidden {
		return false
	}
	type tosViolationMarker interface {
		IsTerminalTOSViolation() bool
	}
	var marker tosViolationMarker
	if errors.As(err, &marker) && marker != nil && marker.IsTerminalTOSViolation() {
		return true
	}
	return isTOSViolationResultError(resultErrorFromError(err))
}

// IsTOSViolationError reports whether err represents a terminal TOS_VIOLATION.
func IsTOSViolationError(err error) bool {
	return isTOSViolationError(err)
}

// TOSAppealMetadata extracts operator-facing TOS appeal metadata from typed
// executor errors, core auth errors.
func TOSAppealMetadata(err error) (string, string) {
	if err == nil {
		return "", ""
	}
	appealURL := ""
	appealURLText := ""
	type tosMetadataProvider interface {
		TOSAppealMetadata() map[string]string
	}
	var tmp tosMetadataProvider
	if errors.As(err, &tmp) && tmp != nil {
		if meta := tmp.TOSAppealMetadata(); len(meta) > 0 {
			appealURL = strings.TrimSpace(meta[antigravityTOSAppealURLMetaKey])
			appealURLText = strings.TrimSpace(meta[antigravityTOSAppealTextMetaKey])
		}
	}
	var authErr *Error
	if errors.As(err, &authErr) && authErr != nil && len(authErr.Metadata) > 0 {
		if appealURL == "" {
			appealURL = strings.TrimSpace(authErr.Metadata[antigravityTOSAppealURLMetaKey])
		}
		if appealURLText == "" {
			appealURLText = strings.TrimSpace(authErr.Metadata[antigravityTOSAppealTextMetaKey])
		}
	}
	return appealURL, appealURLText
}

func isTOSViolationError(err error) bool {
	return isTOSViolationErrorForProvider("", err)
}

func isTOSViolationErrorForProvider(provider string, err error) bool {
	if err == nil {
		return false
	}
	if isTypedTOSViolationError(err) {
		return true
	}
	return false
}
