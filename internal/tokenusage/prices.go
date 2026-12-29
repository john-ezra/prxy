package tokenusage

import (
	"strings"
	"time"
)

// price is a model's list price in US dollars per million tokens.
type price struct {
	input, cacheRead, output float64
	// writeLong is the price of a write to the longer-lived cache, as a multiple of input.
	writeLong float64
	// A request whose prompt is longer than longOver tokens pays longInput
	// times the price for everything it sends and longOutput times for
	// everything it gets back. Zero means the price never rises.
	longOver              int64
	longInput, longOutput float64
	// ultrafast is what the Ultrafast tier multiplies every price by, and
	// ultrafastPromo what it multiplies them by until promoEnds. Zero means
	// the provider publishes no Ultrafast price for the model.
	ultrafast, ultrafastPromo float64
}

const (
	// A write to the short-lived cache costs this multiple of input at both providers.
	cacheWrite = 1.25
	// Fast mode costs this multiple of every price at both providers.
	fast = 2
)

// promoEnds is when OpenAI's introductory Ultrafast prices stop: the end of
// 2027-02-28 in Pacific time.
var promoEnds = time.Date(2027, time.March, 1, 8, 0, 0, 0, time.UTC).Unix()

func claude(input, cacheRead, output float64) price {
	return price{input: input, cacheRead: cacheRead, output: output, writeLong: 2}
}

func openai(input, cacheRead, output float64) price {
	return price{input: input, cacheRead: cacheRead, output: output, writeLong: 2.5, longOver: 272_000, longInput: 2, longOutput: 1.5}
}

func (p price) withUltrafast(multiple, promo float64) price {
	p.ultrafast, p.ultrafastPromo = multiple, promo
	return p
}

// prices are the standard rates the providers published on 2026-12-26, at
// https://platform.claude.com/docs/en/about-claude/pricing and
// https://developers.openai.com/api/docs/pricing. A model missing from the
// table has its tokens counted and no cost estimated, so add a new model here
// when its price is published. Never guess one from its family.
var prices = map[string]price{
	"claude-fable-5-2":  claude(8, 0.20, 40),
	"claude-mythos-5-2": claude(8, 0.20, 40),
	"claude-fable-5-1":  claude(10, 0.25, 50),
	"claude-mythos-5-1": claude(10, 0.25, 50),
	"claude-fable-5":    claude(10, 1, 50),
	"claude-mythos-5":   claude(10, 1, 50),
	"claude-opus-5-6":   claude(4, 0.20, 20),
	"claude-opus-5-5":   claude(4, 0.20, 20),
	"claude-opus-5":     claude(5, 0.50, 25),
	"claude-opus-4-8":   claude(5, 0.50, 25),
	"claude-opus-4-7":   claude(5, 0.50, 25),
	"claude-opus-4-6":   claude(5, 0.50, 25),
	"claude-opus-4-5":   claude(5, 0.50, 25),
	"claude-opus-4-1":   claude(15, 1.50, 75),
	"claude-opus-4":     claude(15, 1.50, 75),
	"claude-sonnet-5-6": claude(2, 0.10, 10),
	"claude-sonnet-5-5": claude(2, 0.10, 10),
	"claude-sonnet-5":   claude(2, 0.20, 10),
	"claude-sonnet-4-6": claude(3, 0.30, 15),
	"claude-sonnet-4-5": claude(3, 0.30, 15),
	"claude-sonnet-4":   claude(3, 0.30, 15),
	"claude-haiku-5-5":  {input: 0.10, cacheRead: 0.01, output: 0.50, writeLong: 2, longOver: 100_000, longInput: 5, longOutput: 5},
	"claude-haiku-4-5":  claude(1, 0.10, 5),

	"gpt-6.3-astra": openai(8, 0.40, 40),
	"gpt-6.2-astra": openai(8, 0.40, 40).withUltrafast(6, 3),
	"gpt-6.2-sol":   openai(2, 0.10, 10).withUltrafast(6, 3),
	"gpt-6.1-sol":   openai(2, 0.10, 10).withUltrafast(6, 6),
	"gpt-6.1-terra": openai(1, 0.05, 5),
	"gpt-6-astra":   openai(10, 1, 50).withUltrafast(6, 6),
	"gpt-6-sol":     openai(2, 0.20, 10),
	"gpt-6-luna":    openai(0.10, 0.01, 0.50),
	"gpt-5.6-sol":   openai(5, 0.50, 30),
	"gpt-5.6-terra": openai(2, 0.20, 12),
	"gpt-5.6-luna":  openai(0.20, 0.02, 1.20),
}

// priceOf finds a model's price by its exact name, with or without the date a
// provider appends to name a snapshot. A newer model that only shares a prefix
// with a known one has no price.
func priceOf(model string) (price, bool) {
	model = strings.ToLower(strings.TrimSpace(model))
	found, ok := prices[model]
	for _, layout := range []string{"-20060102", "-2006-01-02"} {
		if cut := len(model) - len(layout); !ok && cut > 0 && dated(model[cut:], layout) {
			found, ok = prices[model[:cut]]
		}
	}
	return found, ok
}

// dated reports whether suffix has the shape of layout: digits where layout
// has digits, and the same character everywhere else.
func dated(suffix, layout string) bool {
	for i := range layout {
		digit := layout[i] >= '0' && layout[i] <= '9'
		if digit != (suffix[i] >= '0' && suffix[i] <= '9') || !digit && suffix[i] != layout[i] {
			return false
		}
	}
	return true
}

// cost prices each kind of token counted under key, in US dollars. It has no
// answer for a model without a price, or for a tier the model has no price in.
func cost(key Key, tokens Tokens) (Costs, bool) {
	p, ok := priceOf(key.Model)
	tier := 1.0
	switch key.Tier {
	case "fast":
		tier = fast
	case "ultrafast":
		tier = p.ultrafast
		if key.At < promoEnds {
			tier = p.ultrafastPromo
		}
	}
	if !ok || tier == 0 {
		return Costs{}, false
	}
	sent, got := tier/1e6, tier/1e6
	if key.Long {
		sent, got = sent*p.longInput, got*p.longOutput
	}
	return Costs{
		Input:          sent * float64(tokens.Input) * p.input,
		CacheRead:      sent * float64(tokens.CacheRead) * p.cacheRead,
		CacheWrite:     sent * float64(tokens.CacheWrite) * p.input * cacheWrite,
		CacheWriteLong: sent * float64(tokens.CacheWriteLong) * p.input * p.writeLong,
		Output:         got * float64(tokens.Output) * p.output,
	}, true
}
