package helps

import (
	"fmt"
	"strings"
	"testing"

	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
)

func TestBuildSensitiveWordMatcherPreservesZeroWidthSpaceDefault(t *testing.T) {
	matcher := BuildSensitiveWordMatcher([]string{"proxy", "Claude Code"})
	if matcher == nil {
		t.Fatal("expected non-nil matcher")
	}

	got := matcher.ObfuscateText("Use proxy with Claude Code.")
	want := "Use p\u200Broxy with C\u200Blaude Code."
	if got != want {
		t.Fatalf("ObfuscateText() = %q, want %q", got, want)
	}
}

func TestObfuscateSensitiveWordsDocReplacementsOnlyAndBillingHeaderSkip(t *testing.T) {
	matcher := BuildSensitiveWordMatcherWithReplacements(nil, map[string]string{
		"anthropic": "provider",
		"secret":    "",
	})
	if matcher == nil {
		t.Fatal("expected non-nil matcher when only replacements are configured")
	}

	doc := ojson.NewDocString(`{
		"system": [
			{"type": "text", "text": "x-anthropic-billing-header: cc_version=2.1.351; cc_entrypoint=cli;"},
			{"type": "text", "text": "Keep anthropic rules and drop secret"}
		],
		"messages": [
			{"role": "user", "content": "Ask anthropic about secret"}
		]
	}`)
	if !ObfuscateSensitiveWordsDoc(doc, matcher) {
		t.Fatal("expected ObfuscateSensitiveWordsDoc to modify document")
	}
	if gotBilling := doc.Get("system.0.text").String(); gotBilling != "x-anthropic-billing-header: cc_version=2.1.351; cc_entrypoint=cli;" {
		t.Fatalf("billing header = %q, want untouched", gotBilling)
	}
	if gotSys := doc.Get("system.1.text").String(); gotSys != "Keep provider rules and drop " {
		t.Fatalf("system.1.text = %q, want %q", gotSys, "Keep provider rules and drop ")
	}
	if gotMsg := doc.Get("messages.0.content").String(); gotMsg != "Ask provider about " {
		t.Fatalf("messages.0.content = %q, want %q", gotMsg, "Ask provider about ")
	}
}

func TestSensitiveWordConfigCacheKeyCollisionFree(t *testing.T) {
	k1 := SensitiveWordConfigCacheKey([]string{"a", "b"}, map[string]string{"x": "1=2"})
	k2 := SensitiveWordConfigCacheKey([]string{"a;1:b"}, map[string]string{"x": "1=2"})
	k3 := SensitiveWordConfigCacheKey([]string{"a", "b"}, map[string]string{"x=2:1": "2"})
	if k1 == k2 || k1 == k3 || k2 == k3 {
		t.Fatalf("expected distinct cache keys, got %q, %q, %q", k1, k2, k3)
	}
	p1 := SensitiveWordConfigCacheKeyWithPatterns([]string{"a"}, map[string]string{"x": "1"}, []config.SensitivePatternRule{
		{Pattern: "foo", Replacement: "bar"},
	})
	p2 := SensitiveWordConfigCacheKeyWithPatterns([]string{"a"}, map[string]string{"x": "1"}, []config.SensitivePatternRule{
		{Pattern: "foo", Replacement: "baz"},
	})
	p3 := SensitiveWordConfigCacheKeyWithPatterns([]string{"a"}, map[string]string{"x": "1"}, []config.SensitivePatternRule{
		{Pattern: "foo=bar;1:x", Replacement: "baz"},
	})
	if p1 == p2 || p1 == p3 || p2 == p3 {
		t.Fatalf("expected distinct pattern cache keys, got %q, %q, %q", p1, p2, p3)
	}
}

func TestSensitivePatternRulesPreserveOriginalAnchorsAndNonCascadingDeletion(t *testing.T) {
	// Original-text anchor preservation: earlier matches must not synthesize ^ or $
	// anchors for subsequent pattern rules.
	prefixAnchorMatcher := BuildSensitiveWordMatcherWithPatterns(nil, nil, []config.SensitivePatternRule{
		{Pattern: `prefix`, Replacement: "safe"},
		{Pattern: `(?m)^KEEP`, Replacement: ""},
	})
	if got := prefixAnchorMatcher.ObfuscateText("prefixKEEP"); got != "safeKEEP" {
		t.Fatalf("ObfuscateText(prefixKEEP) = %q, want %q", got, "safeKEEP")
	}
	suffixAnchorMatcher := BuildSensitiveWordMatcherWithPatterns(nil, nil, []config.SensitivePatternRule{
		{Pattern: `suffix`, Replacement: "safe"},
		{Pattern: `(?m)KEEP$`, Replacement: ""},
	})
	if got := suffixAnchorMatcher.ObfuscateText("KEEPsuffix"); got != "KEEPsafe" {
		t.Fatalf("ObfuscateText(KEEPsuffix) = %q, want %q", got, "KEEPsafe")
	}

	// Non-cascading across empty deletion: deleting "DELETE" from "fooDELETEbar"
	// must not let subsequent regex/literal/sensitive-word rules match "foobar".
	nonCascade := BuildSensitiveWordMatcherWithPatterns(
		[]string{"foobar"},
		map[string]string{"foobar": "LITERAL_CHANGED"},
		[]config.SensitivePatternRule{
			{Pattern: `DELETE`, Replacement: ""},
			{Pattern: `foobar`, Replacement: "REGEX_CHANGED"},
		},
	)
	if got := nonCascade.ObfuscateText("fooDELETEbar"); got != "foobar" {
		t.Fatalf("ObfuscateText(fooDELETEbar) = %q, want %q", got, "foobar")
	}
}

func TestSensitivePatternRulesHighDensityLinearScaling(t *testing.T) {
	matcher := BuildSensitiveWordMatcherWithPatterns(
		[]string{"omp"},
		nil,
		[]config.SensitivePatternRule{
			{Pattern: `secret-\d+`, Replacement: "[redacted]"},
			{Pattern: `token-[a-z]+`, Replacement: ""},
		},
	)
	if matcher == nil {
		t.Fatal("expected non-nil matcher")
	}

	const repeats = 25000
	var inBuilder strings.Builder
	var wantBuilder strings.Builder
	inBuilder.Grow(repeats * 24)
	wantBuilder.Grow(repeats * 24)
	for i := 0; i < repeats; i++ {
		inBuilder.WriteString("secret-1 token-abc omp ")
		wantBuilder.WriteString("[redacted]  o\u200Bmp ")
	}
	got := matcher.ObfuscateText(inBuilder.String())
	if got != wantBuilder.String() {
		t.Fatalf("high-density ObfuscateText mismatch (got len=%d, want len=%d)", len(got), wantBuilder.Len())
	}
}

func BenchmarkObfuscateTextPatternsScaling(b *testing.B) {
	matcher := BuildSensitiveWordMatcherWithPatterns(
		[]string{"omp"},
		nil,
		[]config.SensitivePatternRule{
			{Pattern: `(?m)^RFC 2119[^\n]*\n?`, Replacement: ""},
			{Pattern: `secret-\d+`, Replacement: "[redacted]"},
			{Pattern: `(?s)<system-conventions>.*?</system-conventions>\n?`, Replacement: ""},
		},
	)
	for _, count := range []int{100, 1000, 10000} {
		var sb strings.Builder
		for i := 0; i < count; i++ {
			sb.WriteString("<system-conventions>\nRFC 2119 applies.\n</system-conventions>\nsecret-42 omp ")
		}
		input := sb.String()
		b.Run(fmt.Sprintf("n=%d", count), func(b *testing.B) {
			b.SetBytes(int64(len(input)))
			for i := 0; i < b.N; i++ {
				_ = matcher.ObfuscateText(input)
			}
		})
	}
}
