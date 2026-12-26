package cost

import "strings"

// pricingLastVerified records when the pricing data was last checked against
// provider pricing pages. Update this date whenever you verify pricing.
// Claude: https://platform.claude.com/docs/en/about-claude/pricing
// OpenAI: https://openai.com/api/pricing/
const pricingLastVerified = "2026-11-23"

// ModelPricing holds per-million-token pricing in USD.
type ModelPricing struct {
	Input      float64
	Output     float64
	CacheRead  float64
	CacheWrite float64 // a five-minute cache write
	// CacheWrite1h is a one-hour cache write: twice the input rate for Anthropic's models (init sets it), none for
	// a model that has no cache writes.
	CacheWrite1h float64
}

// pricing stores per-million-token costs keyed by canonical model name.
var pricing = map[string]ModelPricing{
	// Anthropic Claude models (verified 2026-12-26)
	"claude-fable-5-2": {
		Input:      8.00,
		Output:     40.00,
		CacheRead:  0.20,
		CacheWrite: 10.00,
	},
	"claude-opus-5-6": {
		Input:      4.00,
		Output:     20.00,
		CacheRead:  0.20,
		CacheWrite: 5.00,
	},
	"claude-opus-5-5": {
		Input:      4.00,
		Output:     20.00,
		CacheRead:  0.20,
		CacheWrite: 5.00,
	},
	"claude-opus-5": {
		Input:      5.00,
		Output:     25.00,
		CacheRead:  0.50,
		CacheWrite: 6.25,
	},
	"claude-sonnet-5-6": {
		Input:      2.00,
		Output:     10.00,
		CacheRead:  0.10,
		CacheWrite: 2.50,
	},
	"claude-sonnet-5-5": {
		Input:      2.00,
		Output:     10.00,
		CacheRead:  0.10,
		CacheWrite: 2.50,
	},
	"claude-sonnet-5": {
		Input:      2.00,
		Output:     10.00,
		CacheRead:  0.20,
		CacheWrite: 2.50,
	},
	// Claude Haiku 5.5 is priced by prompt length; these are the rates for a prompt up to 100,000 tokens.
	// CalculateRequest applies the higher rates in longPromptPricing to a single request above that.
	"claude-haiku-5-5": {
		Input:      0.10,
		Output:     0.50,
		CacheRead:  0.01,
		CacheWrite: 0.125,
	},
	"claude-opus-4-7": {
		Input:      5.00,
		Output:     25.00,
		CacheRead:  0.50,
		CacheWrite: 6.25,
	},
	"claude-opus-4-6": {
		Input:      5.00,
		Output:     25.00,
		CacheRead:  0.50,
		CacheWrite: 6.25,
	},
	"claude-sonnet-4-6": {
		Input:      3.00,
		Output:     15.00,
		CacheRead:  0.30,
		CacheWrite: 3.75,
	},
	"claude-sonnet-4-5": {
		Input:      3.00,
		Output:     15.00,
		CacheRead:  0.30,
		CacheWrite: 3.75,
	},
	"claude-haiku-4-5": {
		Input:      1.00,
		Output:     5.00,
		CacheRead:  0.10,
		CacheWrite: 1.25,
	},
	"claude-haiku-3-5": {
		Input:      0.80,
		Output:     4.00,
		CacheRead:  0.08,
		CacheWrite: 1.00,
	},
	// OpenAI models (used by Codex CLI)
	"o3": {
		Input:  2.00,
		Output: 8.00,
	},
	"o4-mini": {
		Input:  1.10,
		Output: 4.40,
	},
	"gpt-5.3-codex": {
		Input:  2.00,
		Output: 8.00,
	},
	// OpenAI's models as Codex names them, at the Standard API rates for a prompt of 272,000 tokens or fewer
	// (developers.openai.com/api/docs/pricing, read 2026-11-29). Input is uncached input; CacheRead is cached
	// input. OpenAI's separate cache-write rates are not here: Codex reports no cache-write tokens. A Codex
	// session on a ChatGPT login is not billed by the token, so for it these are what the same tokens would cost
	// on the API. gpt-5.6-sol's rate is the promotional one, listed until 2026-11-30.
	"gpt-6.3-astra": {Input: 8.00, CacheRead: 0.40, Output: 40.00}, // same rates as 6.2-astra (released 2026-12-11)
	"gpt-6.2-astra": {Input: 8.00, CacheRead: 0.40, Output: 40.00},
	"gpt-6.2-sol":   {Input: 2.00, CacheRead: 0.10, Output: 10.00},
	"gpt-6.1-sol":   {Input: 2.00, CacheRead: 0.10, Output: 10.00},
	"gpt-6.1-terra": {Input: 1.00, CacheRead: 0.05, Output: 5.00},
	"gpt-6-astra":   {Input: 10.00, CacheRead: 1.00, Output: 50.00},
	"gpt-6-sol":     {Input: 2.00, CacheRead: 0.20, Output: 10.00},
	"gpt-6-luna":    {Input: 0.10, CacheRead: 0.01, Output: 0.50},
	"gpt-5.6-sol":   {Input: 4.00, CacheRead: 0.40, Output: 20.00},
	"gpt-5.6-terra": {Input: 2.00, CacheRead: 0.20, Output: 12.00},
	"gpt-5.6-luna":  {Input: 0.20, CacheRead: 0.02, Output: 1.20},
}

// openAILongPrompt is the input size past which OpenAI bills a whole request at its long-context rates: twice
// for input and cached input, one and a half times for output.
const openAILongPrompt = 272_000

func init() {
	for model, p := range pricing {
		if p.CacheWrite > 0 && p.CacheWrite1h == 0 {
			p.CacheWrite1h = 2 * p.Input
			pricing[model] = p
		}
	}
	for model, p := range pricing {
		if strings.HasPrefix(model, "gpt-6") || strings.HasPrefix(model, "gpt-5.6") {
			longPromptPricing[model] = longPrompt{Threshold: openAILongPrompt,
				Pricing: ModelPricing{Input: p.Input * 2, CacheRead: p.CacheRead * 2, Output: p.Output * 1.5}}
		}
	}
	// After the OpenAI rates above, which have no cache writes and so get no one-hour rate.
	for model, long := range longPromptPricing {
		if long.Pricing.CacheWrite > 0 && long.Pricing.CacheWrite1h == 0 {
			long.Pricing.CacheWrite1h = 2 * long.Pricing.Input
			longPromptPricing[model] = long
		}
	}
}

// longPromptPricing holds the rates a model charges for one request whose prompt passes its threshold.
// Claude Haiku 5.5: a prompt over 100,000 tokens, counting input, cache reads and cache writes together, is
// billed at five times the standard rates. OpenAI's models are added from their standard rates (init, above).
type longPrompt struct {
	Threshold int64
	Pricing   ModelPricing
}

var longPromptPricing = map[string]longPrompt{
	"claude-haiku-5-5": {Threshold: 100_000, Pricing: ModelPricing{
		Input:      0.50,
		Output:     2.50,
		CacheRead:  0.05,
		CacheWrite: 0.625,
	}},
}

// aliases maps short names to canonical model names.
var aliases = map[string]string{
	"opus":   "claude-opus-5-6",
	"sonnet": "claude-sonnet-5-6",
	"haiku":  "claude-haiku-5-5",
}

// normalizeModel strips version/context suffixes (e.g. [1m], @20250929) and the codex: engine prefix,
// and resolves short aliases to canonical model names.
func normalizeModel(m string) string {
	// Strip [suffix] like [1m]
	if idx := strings.Index(m, "["); idx != -1 {
		m = m[:idx]
	}
	// Strip @suffix like @20250929
	if idx := strings.Index(m, "@"); idx != -1 {
		m = m[:idx]
	}
	m = strings.TrimSpace(m)
	m = strings.ToLower(m)
	// A provider's dated id (claude-haiku-4-5-20251001) is its model: cut a trailing -YYYYMMDD.
	if i := len(m) - 9; i > 0 && m[i] == '-' && isDigits(m[i+1:]) {
		m = m[:i]
	}
	// A session names a Codex model with its engine in front (codex:gpt-6.2-sol); the price is the model's.
	m = strings.TrimPrefix(m, "codex:")

	if canonical, ok := aliases[m]; ok {
		return canonical
	}
	return m
}

// Calculate returns the estimated cost in USD for the given token usage.
// Returns 0 if the model is unknown.
// CalculateRequest prices one request, applying any rate a model charges for a long prompt. Use it where the
// token counts belong to a single request; Calculate prices token counts that may be a session's total, where
// a prompt-length threshold would not apply.
func CalculateRequest(model string, inputTokens, outputTokens, cacheReadTokens, cacheWriteTokens int64) float64 {
	return CalculateRequestSplit(model, inputTokens, outputTokens, cacheReadTokens, cacheWriteTokens, 0)
}

// CalculateRequestSplit prices one request whose cache writes are split by lifetime: write5m five-minute writes,
// write1h one-hour writes, each at its own rate. The long-prompt threshold counts every input token, writes of
// both lifetimes included.
func CalculateRequestSplit(model string, inputTokens, outputTokens, cacheReadTokens, write5m, write1h int64) float64 {
	canonical := normalizeModel(model)
	p, ok := pricing[canonical]
	if long, isLong := longPromptPricing[canonical]; isLong && inputTokens+cacheReadTokens+write5m+write1h > long.Threshold {
		p, ok = long.Pricing, true
	}
	if !ok {
		return 0
	}
	return price(p, inputTokens, outputTokens, cacheReadTokens, write5m) + float64(write1h)/1_000_000*p.CacheWrite1h
}

// Calculate prices token counts at a model's standard rates. The counts may be one request's or a whole
// session's, so it never applies a long-prompt rate: a session of short requests must not be billed as one
// long one. For a single request, use CalculateRequest.
func Calculate(model string, inputTokens, outputTokens, cacheReadTokens, cacheWriteTokens int64) float64 {
	canonical := normalizeModel(model)
	p, ok := pricing[canonical]
	if !ok {
		return 0
	}
	return price(p, inputTokens, outputTokens, cacheReadTokens, cacheWriteTokens)
}

func price(p ModelPricing, inputTokens, outputTokens, cacheReadTokens, cacheWriteTokens int64) float64 {
	const perMillion = 1_000_000.0
	cost := float64(inputTokens) / perMillion * p.Input
	cost += float64(outputTokens) / perMillion * p.Output
	cost += float64(cacheReadTokens) / perMillion * p.CacheRead
	cost += float64(cacheWriteTokens) / perMillion * p.CacheWrite
	return cost
}

func isDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}
