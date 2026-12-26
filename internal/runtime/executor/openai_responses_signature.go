package executor

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/runtime/executor/helps"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/signature"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/thinking"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/util"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
)

func openaiResponsesReasoningSummaryIsEmpty(summary ojson.Result) bool {
	if !summary.Exists() || summary.Type == ojson.Null {
		return true
	}
	return summary.IsArray() && len(summary.Array()) == 0
}

func promoteOpenAIResponsesReasoningTextToSummary(itemRaw string, content ojson.Result) (string, error) {
	var b strings.Builder
	b.WriteByte('[')
	n := 0
	for _, part := range content.Array() {
		if strings.TrimSpace(part.Get("type").String()) != "reasoning_text" {
			continue
		}
		text := part.Get("text").String()
		if text == "" {
			continue
		}
		partJSON, err := ojson.Set(`{"type":"summary_text"}`, "text", text)
		if err != nil {
			return itemRaw, err
		}
		if n > 0 {
			b.WriteByte(',')
		}
		b.WriteString(partJSON)
		n++
	}
	b.WriteByte(']')
	if n == 0 {
		return itemRaw, nil
	}
	return ojson.SetRaw(itemRaw, "summary", b.String())
}

func promoteOpenAIResponsesReasoningTextToSummaryDoc(itemDoc *ojson.Doc, content ojson.Result) error {
	var b strings.Builder
	b.WriteByte('[')
	n := 0
	for _, part := range content.Array() {
		if strings.TrimSpace(part.Get("type").String()) != "reasoning_text" {
			continue
		}
		text := part.Get("text").String()
		if text == "" {
			continue
		}
		partJSON, err := ojson.Set(`{"type":"summary_text"}`, "text", text)
		if err != nil {
			return err
		}
		if n > 0 {
			b.WriteByte(',')
		}
		b.WriteString(partJSON)
		n++
	}
	b.WriteByte(']')
	if n == 0 {
		return nil
	}
	return itemDoc.SetRawBytes("summary", []byte(b.String()))
}

func sanitizeOpenAIResponsesReasoningEncryptedContent(ctx context.Context, provider string, body []byte) []byte {
	return sanitizeOpenAIResponsesReasoningEncryptedContentWithOptions(ctx, provider, body, false, false, signature.SignatureProviderUnknown, false)
}

func sanitizeOpenAIResponsesReasoningEncryptedContentDoc(ctx context.Context, provider string, doc *ojson.Doc) bool {
	return sanitizeOpenAIResponsesReasoningEncryptedContentWithOptionsDoc(ctx, provider, doc, false, false, signature.SignatureProviderUnknown, false)
}

func sanitizeOpenAIResponsesReasoningEncryptedContentWithCompat(ctx context.Context, provider string, body []byte, isCompat bool) []byte {
	return sanitizeOpenAIResponsesReasoningEncryptedContentWithCompatModel(ctx, provider, body, isCompat, "")
}

func sanitizeOpenAIResponsesReasoningEncryptedContentWithCompatDoc(ctx context.Context, provider string, doc *ojson.Doc, isCompat bool) bool {
	return sanitizeOpenAIResponsesReasoningEncryptedContentWithCompatModelDoc(ctx, provider, doc, isCompat, "")
}

// resolveResponsesSignatureTargetModel returns the canonical model name to use
// for reasoning signature target checks, falling back to the client-requested model.
func resolveResponsesSignatureTargetModel(baseModel string, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) string {
	if signature.SignatureProviderFromModelName(baseModel) != signature.SignatureProviderUnknown {
		return baseModel
	}
	requested := thinking.ParseSuffix(helps.PayloadRequestedModel(opts, req.Model)).ModelName
	switch signature.SignatureProviderFromModelName(requested) {
	case signature.SignatureProviderGPT:
		return requested
	}
	return baseModel
}

func sanitizeOpenAIResponsesReasoningEncryptedContentWithCompatModel(ctx context.Context, provider string, body []byte, isCompat bool, targetModel string) []byte {
	return sanitizeOpenAIResponsesReasoningEncryptedContentWithCompatModelAndBaseURL(ctx, provider, body, isCompat, targetModel, "")
}

func sanitizeOpenAIResponsesReasoningEncryptedContentWithCompatModelDoc(ctx context.Context, provider string, doc *ojson.Doc, isCompat bool, targetModel string) bool {
	return sanitizeOpenAIResponsesReasoningEncryptedContentWithCompatModelAndBaseURLDoc(ctx, provider, doc, isCompat, targetModel, "")
}

func sanitizeOpenAIResponsesReasoningEncryptedContentWithCompatModelAndBaseURL(ctx context.Context, provider string, body []byte, isCompat bool, targetModel string, baseURL string) []byte {
	doc := ojson.NewDoc(body)
	if !sanitizeOpenAIResponsesReasoningEncryptedContentWithCompatModelAndBaseURLDoc(ctx, provider, doc, isCompat, targetModel, baseURL) {
		return body
	}
	return doc.Bytes()
}

func sanitizeOpenAIResponsesReasoningEncryptedContentWithCompatModelAndBaseURLDoc(ctx context.Context, provider string, doc *ojson.Doc, isCompat bool, targetModel string, baseURL string) bool {
	_, changed := sanitizeOpenAIResponsesReasoningEncryptedContentWithCompatModelAndBaseURLItemsDoc(ctx, provider, doc, isCompat, targetModel, baseURL)
	return changed
}

func sanitizeOpenAIResponsesReasoningEncryptedContentWithCompatModelAndBaseURLItemsDoc(ctx context.Context, provider string, doc *ojson.Doc, isCompat bool, targetModel string, baseURL string) ([]ojson.Result, bool) {
	return sanitizeOpenAIResponsesReasoningEncryptedContentWithCompatModelAndBaseURLItemsDocWithItems(ctx, provider, doc, nil, isCompat, targetModel, baseURL)
}

func sanitizeOpenAIResponsesReasoningEncryptedContentWithCompatModelAndBaseURLItemsDocWithItems(ctx context.Context, provider string, doc *ojson.Doc, inputItems []ojson.Result, isCompat bool, targetModel string, baseURL string) ([]ojson.Result, bool) {
	targetProvider := signature.SignatureProviderFromModelName(targetModel)
	return sanitizeOpenAIResponsesReasoningEncryptedContentWithOptionsItemsDocWithItems(ctx, provider, doc, inputItems, isCompat, isCompat, targetProvider, isOpenRouterUpstreamURL(baseURL))
}

func sanitizeOpenAIResponsesReasoningEncryptedContentKeepForeign(ctx context.Context, provider string, body []byte) []byte {
	return sanitizeOpenAIResponsesReasoningEncryptedContentWithOptions(ctx, provider, body, false, true, signature.SignatureProviderUnknown, false)
}

func sanitizeOpenAIResponsesReasoningEncryptedContentKeepForeignDoc(ctx context.Context, provider string, doc *ojson.Doc) bool {
	return sanitizeOpenAIResponsesReasoningEncryptedContentWithOptionsDoc(ctx, provider, doc, false, true, signature.SignatureProviderUnknown, false)
}

func isOpenRouterUpstreamURL(rawURL string) bool {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return false
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSpace(parsed.Hostname()))
	return host == "openrouter.ai" || strings.HasSuffix(host, ".openrouter.ai")
}

func stripRouterSuffix(rawSignature, suffix string) string {
	if suffix == "" || len(rawSignature) <= len(suffix)+1 {
		return rawSignature
	}
	return rawSignature[:len(rawSignature)-len(suffix)-1]
}

func sanitizeOpenAIResponsesReasoningEncryptedContentWithOptions(ctx context.Context, provider string, body []byte, isCompat bool, keepForeign bool, targetProvider signature.SignatureProvider, allowRouterSuffix bool) []byte {
	doc := ojson.NewDoc(body)
	if !sanitizeOpenAIResponsesReasoningEncryptedContentWithOptionsDoc(ctx, provider, doc, isCompat, keepForeign, targetProvider, allowRouterSuffix) {
		return body
	}
	return doc.Bytes()
}

func sanitizeOpenAIResponsesReasoningEncryptedContentWithOptionsDoc(ctx context.Context, provider string, doc *ojson.Doc, isCompat bool, keepForeign bool, targetProvider signature.SignatureProvider, allowRouterSuffix bool) bool {
	_, changed := sanitizeOpenAIResponsesReasoningEncryptedContentWithOptionsItemsDoc(ctx, provider, doc, isCompat, keepForeign, targetProvider, allowRouterSuffix)
	return changed
}

func sanitizeOpenAIResponsesReasoningEncryptedContentWithOptionsItemsDoc(ctx context.Context, provider string, doc *ojson.Doc, isCompat bool, keepForeign bool, targetProvider signature.SignatureProvider, allowRouterSuffix bool) ([]ojson.Result, bool) {
	return sanitizeOpenAIResponsesReasoningEncryptedContentWithOptionsItemsDocWithItems(ctx, provider, doc, nil, isCompat, keepForeign, targetProvider, allowRouterSuffix)
}

func sanitizeOpenAIResponsesReasoningEncryptedContentWithOptionsItemsDocWithItems(ctx context.Context, provider string, doc *ojson.Doc, items []ojson.Result, isCompat bool, keepForeign bool, targetProvider signature.SignatureProvider, allowRouterSuffix bool) ([]ojson.Result, bool) {
	if doc == nil || doc.Len() == 0 {
		return nil, false
	}
	if items == nil {
		inputResult := doc.Get("input")
		if !inputResult.Exists() || !inputResult.IsArray() {
			return nil, false
		}
		items = inputResult.Array()
	}
	provider = strings.TrimSpace(provider)
	if provider == "" {
		provider = "openai responses upstream"
	}

	// Codex backend rejects store=true and does not persist items when store=false.
	// A reasoning item that still carries an id without usable encrypted_content is
	// treated as a store lookup and returns:
	//   Item with id '...' not found. Items are not persisted when `store` is set to false.
	// Strip those orphan ids unless the request explicitly opts into store=true.
	stripOrphanReasoningIDs := !doc.Get("store").Bool()

	docChanged := false
	commitItem := func(index int, itemDoc *ojson.Doc) {
		updatedItem := itemDoc.Bytes()
		if errSet := doc.SetRawBytes("input."+strconv.Itoa(index), updatedItem); errSet != nil {
			helps.LogWithRequestID(ctx).Debugf("%s: failed to update reasoning item at input[%d]: %v", provider, index, errSet)
			return
		}
		items[index] = util.ParseGJSONBytesNoCopy(updatedItem)
		docChanged = true
	}

	for index, item := range items {
		if strings.TrimSpace(item.Get("type").String()) != "reasoning" {
			continue
		}

		encryptedContent := item.Get("encrypted_content")
		itemID := strings.TrimSpace(item.Get("id").String())
		if itemID == "" {
			itemID = fmt.Sprintf("input[%d]", index)
		}

		var itemDoc *ojson.Doc
		ensureItemDoc := func() *ojson.Doc {
			if itemDoc == nil {
				itemDoc = ojson.NewDocString(item.Raw)
			}
			return itemDoc
		}
		changed := false

		// Official Codex schema sets maxItems: 0 on reasoning.content. Third-party
		// channels replay cleartext thinking there; promote it into summary when
		// summary is empty, then force content to [].
		// When isCompat is true, third-party Responses models (such as DeepSeek)
		// require original reasoning_text inside reasoning.content to be replayed.
		content := item.Get("content")
		if !isCompat && content.IsArray() && len(content.Array()) > 0 {
			if openaiResponsesReasoningSummaryIsEmpty(item.Get("summary")) {
				if errPromote := promoteOpenAIResponsesReasoningTextToSummaryDoc(ensureItemDoc(), content); errPromote != nil {
					helps.LogWithRequestID(ctx).Debugf("%s: failed to promote reasoning_text into summary at input[%d]: %v", provider, index, errPromote)
				} else {
					changed = true
				}
			}
			if errClear := ensureItemDoc().SetRawBytes("content", []byte("[]")); errClear != nil {
				helps.LogWithRequestID(ctx).Debugf("%s: failed to clear reasoning content at input[%d]: %v", provider, index, errClear)
			} else {
				changed = true
				helps.LogWithRequestID(ctx).Debugf("%s: cleared reasoning content at input[%d] item_id=%q", provider, index, itemID)
			}
		}

		if !encryptedContent.Exists() {
			if !isCompat && stripOrphanReasoningIDs && item.Get("id").Exists() {
				if errDel := ensureItemDoc().Delete("id"); errDel != nil {
					helps.LogWithRequestID(ctx).Debugf("%s: failed to drop orphan reasoning id at input[%d]: %v", provider, index, errDel)
				} else {
					changed = true
					helps.LogWithRequestID(ctx).Debugf("%s: dropped orphan reasoning id at input[%d] item_id=%q reason=missing encrypted_content with store disabled", provider, index, itemID)
				}
			}
			if !changed || itemDoc == nil {
				continue
			}
			commitItem(index, itemDoc)
			continue
		}

		reason := ""
		rewrittenSignature := ""
		switch encryptedContent.Type {
		case ojson.String:
			rawSignature := encryptedContent.String()
			if rawSignature != strings.TrimSpace(rawSignature) {
				reason = "encrypted_content has leading or trailing whitespace"
			} else if targetProvider == signature.SignatureProviderUnknown || targetProvider == signature.SignatureProviderGPT {
				candidate := rawSignature
				hasGPTPrefix := false
				if prefixedProvider, unprefixed, ok := signature.SplitSignatureProviderPrefix(rawSignature); ok && prefixedProvider == signature.SignatureProviderGPT {
					candidate = unprefixed
					hasGPTPrefix = true
				}
				if gptInfo, err := signature.InspectGPTReasoningSignature(candidate); err == nil {
					if gptInfo.RouterSuffix != "" && !allowRouterSuffix {
						rewrittenSignature = stripRouterSuffix(candidate, gptInfo.RouterSuffix)
					} else if hasGPTPrefix {
						rewrittenSignature = candidate
					}
				} else if !(keepForeign && rawSignature != "" && signature.DetectSignatureProvider(rawSignature) == signature.SignatureProviderUnknown) {
					reason = err.Error()
				}
			} else {
				keepSig := false
				if rawSignature != "" {
					if !keepSig && keepForeign {
						keepSig = signature.DetectSignatureProvider(rawSignature) == signature.SignatureProviderUnknown
					}
				}
				if !keepSig {
					reason = fmt.Sprintf("reasoning encrypted_content is not compatible with target provider %s", targetProvider)
				}
			}
		case ojson.Null:
			reason = "encrypted_content is null"
		default:
			reason = fmt.Sprintf("encrypted_content must be a string, got %s", encryptedContent.Type.String())
		}
		if reason == "" {
			if rewrittenSignature != "" {
				if errSet := ensureItemDoc().Set("encrypted_content", rewrittenSignature); errSet == nil {
					changed = true
					helps.LogWithRequestID(ctx).Debugf("%s: stripped router suffix from reasoning encrypted_content at input[%d] item_id=%q", provider, index, itemID)
				}
			}
			if !changed || itemDoc == nil {
				continue
			}
			commitItem(index, itemDoc)
			continue
		}

		if errDel := ensureItemDoc().Delete("encrypted_content"); errDel != nil {
			helps.LogWithRequestID(ctx).Debugf("%s: failed to drop invalid reasoning encrypted_content at input[%d]: %v", provider, index, errDel)
			if !changed || itemDoc == nil {
				continue
			}
			commitItem(index, itemDoc)
			continue
		}
		changed = true
		if !isCompat && stripOrphanReasoningIDs && item.Get("id").Exists() {
			if errID := ensureItemDoc().Delete("id"); errID != nil {
				helps.LogWithRequestID(ctx).Debugf("%s: failed to drop reasoning id after invalid encrypted_content at input[%d]: %v", provider, index, errID)
			}
		}

		commitItem(index, itemDoc)

		helps.LogWithRequestID(ctx).Debugf("%s: dropped invalid reasoning encrypted_content at input[%d] item_id=%q reason=%s", provider, index, itemID, reason)
	}

	return items, docChanged
}
