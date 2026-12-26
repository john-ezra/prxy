package helps

import (
	"context"

	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/thinking"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
)

// APIKeyModelIsCompat reports whether the selected API-key model enables
// compatibility handling for Claude thinking blocks.
func APIKeyModelIsCompat(req cliproxyexecutor.Request) bool {
	modelInfo, ok := cliproxyauth.ResolvedModelInfo(req)
	return ok && modelInfo != nil && modelInfo.IsCompat
}

// ApplyRequestThinking preserves the registry lookup path unless the auth
// manager bound authoritative model capabilities to this execution attempt.
func ApplyRequestThinking(body []byte, req cliproxyexecutor.Request, opts cliproxyexecutor.Options, fromFormat, toFormat, provider string, normalizedUpdatesChanged ...bool) ([]byte, error) {
	return ApplyRequestThinkingContext(context.Background(), body, req, opts, fromFormat, toFormat, provider, normalizedUpdatesChanged...)
}

// ApplyRequestThinkingContext preserves the registry lookup path while tagging
// thinking logs with the request ID from ctx.
func ApplyRequestThinkingContext(ctx context.Context, body []byte, req cliproxyexecutor.Request, opts cliproxyexecutor.Options, fromFormat, toFormat, provider string, normalizedUpdatesChanged ...bool) ([]byte, error) {
	return ApplyRequestThinkingWithModelInfoContext(ctx, body, req, opts, fromFormat, toFormat, provider, nil, normalizedUpdatesChanged...)
}

// ApplyRequestThinkingDoc applies request thinking onto doc in place, preserving
// the registry lookup path unless the auth manager bound authoritative model
// capabilities to this execution attempt.
func ApplyRequestThinkingDoc(doc *ojson.Doc, req cliproxyexecutor.Request, opts cliproxyexecutor.Options, fromFormat, toFormat, providerKey string, PreserveConfigurationUpdates ...bool) error {
	return ApplyRequestThinkingDocContext(context.Background(), doc, req, opts, fromFormat, toFormat, providerKey, PreserveConfigurationUpdates...)
}

// ApplyRequestThinkingDocContext applies request thinking onto doc in place while
// tagging thinking logs with the request ID from ctx.
func ApplyRequestThinkingDocContext(ctx context.Context, doc *ojson.Doc, req cliproxyexecutor.Request, opts cliproxyexecutor.Options, fromFormat, toFormat, providerKey string, PreserveConfigurationUpdates ...bool) error {
	return ApplyRequestThinkingWithModelInfoDocContext(ctx, doc, req, opts, fromFormat, toFormat, providerKey, nil, PreserveConfigurationUpdates...)
}

// ApplyRequestThinkingDocWithInputItems applies request thinking onto doc in place
// while reusing a caller-supplied input items slice.
func ApplyRequestThinkingDocWithInputItems(doc *ojson.Doc, inputItems []ojson.Result, req cliproxyexecutor.Request, opts cliproxyexecutor.Options, fromFormat, toFormat, providerKey string, PreserveConfigurationUpdates ...bool) ([]ojson.Result, error) {
	return ApplyRequestThinkingDocWithInputItemsContext(context.Background(), doc, inputItems, req, opts, fromFormat, toFormat, providerKey, PreserveConfigurationUpdates...)
}

// ApplyRequestThinkingDocWithInputItemsContext applies request thinking onto doc
// in place while reusing inputItems and tagging thinking logs with ctx.
func ApplyRequestThinkingDocWithInputItemsContext(ctx context.Context, doc *ojson.Doc, inputItems []ojson.Result, req cliproxyexecutor.Request, opts cliproxyexecutor.Options, fromFormat, toFormat, providerKey string, PreserveConfigurationUpdates ...bool) ([]ojson.Result, error) {
	return ApplyRequestThinkingWithModelInfoDocWithInputItemsContext(ctx, doc, inputItems, req, opts, fromFormat, toFormat, providerKey, nil, PreserveConfigurationUpdates...)
}

// ApplyRequestThinkingWithModelInfo applies request thinking and falls back to
// fallbackModelInfo when neither request metadata nor the global registry
// resolves a model definition.
func ApplyRequestThinkingWithModelInfo(body []byte, req cliproxyexecutor.Request, opts cliproxyexecutor.Options, fromFormat, toFormat, provider string, fallbackModelInfo *registry.ModelInfo, normalizedUpdatesChanged ...bool) ([]byte, error) {
	return ApplyRequestThinkingWithModelInfoContext(context.Background(), body, req, opts, fromFormat, toFormat, provider, fallbackModelInfo, normalizedUpdatesChanged...)
}

// ApplyRequestThinkingWithModelInfoContext applies request thinking with
// fallbackModelInfo while tagging thinking logs with the request ID from ctx.
func ApplyRequestThinkingWithModelInfoContext(ctx context.Context, body []byte, req cliproxyexecutor.Request, opts cliproxyexecutor.Options, fromFormat, toFormat, provider string, fallbackModelInfo *registry.ModelInfo, normalizedUpdatesChanged ...bool) ([]byte, error) {
	originalSource := opts.OriginalRequest
	if len(originalSource) == 0 {
		originalSource = req.Payload
	}
	source := req.Payload
	if len(source) == 0 {
		source = opts.OriginalRequest
	}
	summaryConfig := translatedRequestSummaryConfig(body, req.Payload, originalSource, req.Model, fromFormat, toFormat)
	var out []byte
	var err error
	if modelInfo, ok := cliproxyauth.ResolvedModelInfo(req); ok {
		out, err = thinking.ApplyThinkingWithModelInfoAndSummaryContext(ctx, body, source, req.Model, fromFormat, toFormat, provider, modelInfo, summaryConfig, normalizedUpdatesChanged...)
	} else {
		out, err = thinking.ApplyThinkingWithFallbackModelInfoAndSummaryContext(ctx, body, source, req.Model, fromFormat, toFormat, provider, fallbackModelInfo, summaryConfig, normalizedUpdatesChanged...)
	}
	if err != nil {
		return out, err
	}
	return out, nil
}

// ApplyRequestThinkingWithModelInfoDoc applies request thinking onto doc in place
// and falls back to fallbackModelInfo when neither request metadata nor the global
// registry resolves a model definition.
func ApplyRequestThinkingWithModelInfoDoc(doc *ojson.Doc, req cliproxyexecutor.Request, opts cliproxyexecutor.Options, fromFormat, toFormat, provider string, fallbackModelInfo *registry.ModelInfo, normalizedUpdatesChanged ...bool) error {
	return ApplyRequestThinkingWithModelInfoDocContext(context.Background(), doc, req, opts, fromFormat, toFormat, provider, fallbackModelInfo, normalizedUpdatesChanged...)
}

// ApplyRequestThinkingWithModelInfoDocContext applies request thinking onto doc
// in place while tagging thinking logs with the request ID from ctx.
func ApplyRequestThinkingWithModelInfoDocContext(ctx context.Context, doc *ojson.Doc, req cliproxyexecutor.Request, opts cliproxyexecutor.Options, fromFormat, toFormat, provider string, fallbackModelInfo *registry.ModelInfo, normalizedUpdatesChanged ...bool) error {
	_, err := ApplyRequestThinkingWithModelInfoDocWithInputItemsContext(ctx, doc, nil, req, opts, fromFormat, toFormat, provider, fallbackModelInfo, normalizedUpdatesChanged...)
	return err
}

// ApplyRequestThinkingWithModelInfoDocWithInputItems applies request thinking onto
// doc in place while reusing inputItems to avoid re-materializing doc's input array.
func ApplyRequestThinkingWithModelInfoDocWithInputItems(doc *ojson.Doc, inputItems []ojson.Result, req cliproxyexecutor.Request, opts cliproxyexecutor.Options, fromFormat, toFormat, provider string, fallbackModelInfo *registry.ModelInfo, normalizedUpdatesChanged ...bool) ([]ojson.Result, error) {
	return ApplyRequestThinkingWithModelInfoDocWithInputItemsContext(context.Background(), doc, inputItems, req, opts, fromFormat, toFormat, provider, fallbackModelInfo, normalizedUpdatesChanged...)
}

// ApplyRequestThinkingWithModelInfoDocWithInputItemsContext applies request
// thinking onto doc in place while reusing inputItems and tagging logs with ctx.
func ApplyRequestThinkingWithModelInfoDocWithInputItemsContext(ctx context.Context, doc *ojson.Doc, inputItems []ojson.Result, req cliproxyexecutor.Request, opts cliproxyexecutor.Options, fromFormat, toFormat, provider string, fallbackModelInfo *registry.ModelInfo, normalizedUpdatesChanged ...bool) ([]ojson.Result, error) {
	if doc == nil {
		return inputItems, nil
	}
	originalSource := opts.OriginalRequest
	if len(originalSource) == 0 {
		originalSource = req.Payload
	}
	source := req.Payload
	if len(source) == 0 {
		source = opts.OriginalRequest
	}
	summaryConfig := translatedRequestSummaryConfigDoc(sdktranslator.Default(), doc, req.Payload, originalSource, req.Model, fromFormat, toFormat)
	var err error
	if modelInfo, ok := cliproxyauth.ResolvedModelInfo(req); ok {
		inputItems, err = thinking.ApplyThinkingWithModelInfoAndSummaryDocWithInputItemsContext(ctx, doc, inputItems, source, req.Model, fromFormat, toFormat, provider, modelInfo, summaryConfig, normalizedUpdatesChanged...)
	} else {
		inputItems, err = thinking.ApplyThinkingWithFallbackModelInfoAndSummaryDocWithInputItemsContext(ctx, doc, inputItems, source, req.Model, fromFormat, toFormat, provider, fallbackModelInfo, summaryConfig, normalizedUpdatesChanged...)
	}
	if err != nil {
		return inputItems, err
	}
	return inputItems, nil
}
