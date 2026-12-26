package cost

import (
	"math"
	"testing"
	"time"
)

func almostEqual(a, b float64) bool {
	return math.Abs(a-b) < 0.001
}

func TestCalculateOpus(t *testing.T) {
	// 1M input * $5/M + 100K output * $25/M = $5.00 + $2.50 = $7.50
	got := Calculate("claude-opus-4-6", 1_000_000, 100_000, 0, 0)
	if !almostEqual(got, 7.50) {
		t.Errorf("Opus 4.6 1M input + 100K output: got $%.4f, want $7.50", got)
	}
}

func TestCalculateOpus47(t *testing.T) {
	// Same pricing as 4.6: 1M input * $5/M + 100K output * $25/M = $7.50
	got := Calculate("claude-opus-4-7", 1_000_000, 100_000, 0, 0)
	if !almostEqual(got, 7.50) {
		t.Errorf("Opus 4.7 1M input + 100K output: got $%.4f, want $7.50", got)
	}
}

func TestCalculateSonnet(t *testing.T) {
	// 1M input * $3/M + 100K output * $15/M = $3.00 + $1.50 = $4.50
	got := Calculate("claude-sonnet-4-6", 1_000_000, 100_000, 0, 0)
	if !almostEqual(got, 4.50) {
		t.Errorf("Sonnet 4.6 1M input + 100K output: got $%.4f, want $4.50", got)
	}
}

func TestCalculateSonnet45(t *testing.T) {
	got := Calculate("claude-sonnet-4-5", 1_000_000, 100_000, 0, 0)
	if !almostEqual(got, 4.50) {
		t.Errorf("Sonnet 4.5 1M input + 100K output: got $%.4f, want $4.50", got)
	}
}

func TestCalculateHaiku(t *testing.T) {
	// 1M input * $0.80/M + 100K output * $4/M = $0.80 + $0.40 = $1.20
	got := Calculate("claude-haiku-3-5", 1_000_000, 100_000, 0, 0)
	if !almostEqual(got, 1.20) {
		t.Errorf("Haiku 3.5 1M input + 100K output: got $%.4f, want $1.20", got)
	}
}

func TestCalculateHaiku45(t *testing.T) {
	// 1M input * $1/M + 100K output * $5/M = $1.00 + $0.50 = $1.50
	got := Calculate("claude-haiku-4-5", 1_000_000, 100_000, 0, 0)
	if !almostEqual(got, 1.50) {
		t.Errorf("Haiku 4.5 1M input + 100K output: got $%.4f, want $1.50", got)
	}
}

func TestCalculateZeroTokens(t *testing.T) {
	got := Calculate("claude-opus-4-6", 0, 0, 0, 0)
	if got != 0 {
		t.Errorf("Zero tokens: got $%.4f, want $0.00", got)
	}
}

func TestCalculateWithCache(t *testing.T) {
	// 500K input * $5/M + 50K output * $25/M + 200K cache_read * $0.50/M + 100K cache_write * $6.25/M
	// = $2.50 + $1.25 + $0.10 + $0.625 = $4.475
	got := Calculate("claude-opus-4-6", 500_000, 50_000, 200_000, 100_000)
	if !almostEqual(got, 4.475) {
		t.Errorf("Opus with cache: got $%.4f, want $4.475", got)
	}
}

func TestCalculateUnknownModel(t *testing.T) {
	got := Calculate("unknown-model", 1_000_000, 100_000, 0, 0)
	if got != 0 {
		t.Errorf("Unknown model: got $%.4f, want $0.00", got)
	}
}

func TestNormalizeModelSuffix(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"claude-opus-4-6[1m]", "claude-opus-4-6"},
		{"claude-sonnet-4-5@20250929", "claude-sonnet-4-5"},
		{"claude-haiku-3-5[1m]", "claude-haiku-3-5"},
		{"Claude-Opus-4-6", "claude-opus-4-6"},
	}
	for _, tt := range tests {
		got := normalizeModel(tt.input)
		if got != tt.want {
			t.Errorf("normalizeModel(%q) = %q, want %q", tt.input, got, tt.want)
		}
	}
}

func TestNormalizeModelAliases(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"opus", "claude-opus-5-6"},
		{"sonnet", "claude-sonnet-5-6"},
		{"haiku", "claude-haiku-5-5"},
		{"Opus", "claude-opus-5-6"},
	}
	for _, tt := range tests {
		got := normalizeModel(tt.input)
		if got != tt.want {
			t.Errorf("normalizeModel(%q) = %q, want %q", tt.input, got, tt.want)
		}
	}
}

func TestCalculateWithAlias(t *testing.T) {
	// "opus" alias -> claude-opus-5-6 -> $4/$20
	got := Calculate("opus", 1_000_000, 100_000, 0, 0)
	if !almostEqual(got, 6.00) {
		t.Errorf("Opus alias 1M input + 100K output: got $%.4f, want $6.00", got)
	}
}

func TestCalculateWithSuffixedModel(t *testing.T) {
	got := Calculate("claude-opus-4-6[1m]", 1_000_000, 100_000, 0, 0)
	if !almostEqual(got, 7.50) {
		t.Errorf("Opus with [1m] suffix: got $%.4f, want $7.50", got)
	}
}

func TestPricingNotStale(t *testing.T) {
	verified, err := time.Parse("2006-01-02", pricingLastVerified)
	if err != nil {
		t.Fatalf("pricingLastVerified %q is not a valid date: %v", pricingLastVerified, err)
	}
	age := time.Since(verified)
	if age > 90*24*time.Hour {
		t.Errorf("pricing data is %d days old (last verified: %s); "+
			"check provider pricing pages and update pricingLastVerified in tracker.go",
			int(age.Hours()/24), pricingLastVerified)
	}
}

func TestAllModelsHavePricing(t *testing.T) {
	for model, p := range pricing {
		if p.Input <= 0 {
			t.Errorf("model %q has zero/negative Input price", model)
		}
		if p.Output <= 0 {
			t.Errorf("model %q has zero/negative Output price", model)
		}
	}
}

// The models in daily use must be priced, or a session shows $0 and some lists hide it.
func TestCurrentModelsArePriced(t *testing.T) {
	// Published prices, https://platform.claude.com/docs/en/about-claude/pricing (read 2026-12-26).
	for _, tc := range []struct {
		model                                string
		input, output, cacheRead, cacheWrite float64
	}{
		{"claude-opus-5-6", 4, 20, 0.20, 5},
		{"claude-sonnet-5-6", 2, 10, 0.10, 2.50},
		{"claude-opus-5-5", 4, 20, 0.20, 5},
		{"claude-sonnet-5-5", 2, 10, 0.10, 2.50},
		// Calculate prices at the standard rates; CalculateRequest applies Haiku's long-prompt rates.
		{"claude-haiku-5-5", 0.10, 0.50, 0.01, 0.125},
		{"claude-fable-5-2", 8, 40, 0.20, 10},
		{"claude-opus-5", 5, 25, 0.50, 6.25},
		{"claude-sonnet-5", 2, 10, 0.20, 2.50},
	} {
		if !Priced(tc.model) {
			t.Errorf("%s is not priced", tc.model)
			continue
		}
		got := Calculate(tc.model, 1_000_000, 0, 0, 0)
		if got != tc.input {
			t.Errorf("%s input = %.3f, want %.3f", tc.model, got, tc.input)
		}
		if got := Calculate(tc.model, 0, 1_000_000, 0, 0); got != tc.output {
			t.Errorf("%s output = %.3f, want %.3f", tc.model, got, tc.output)
		}
		if got := Calculate(tc.model, 0, 0, 1_000_000, 0); got != tc.cacheRead {
			t.Errorf("%s cache read = %.3f, want %.3f", tc.model, got, tc.cacheRead)
		}
		if got := Calculate(tc.model, 0, 0, 0, 1_000_000); got != tc.cacheWrite {
			t.Errorf("%s cache write = %.3f, want %.3f", tc.model, got, tc.cacheWrite)
		}
	}
}

// A bare alias means the current generation, not the one current when the table was written.
func TestAliasesPointAtTheCurrentGeneration(t *testing.T) {
	for alias, want := range map[string]string{
		"opus": "claude-opus-5-6", "sonnet": "claude-sonnet-5-6", "haiku": "claude-haiku-5-5",
	} {
		if got := normalizeModel(alias); got != want {
			t.Errorf("%s resolves to %s, want %s", alias, got, want)
		}
	}
}

// Claude Haiku 5.5 charges five times its standard rates for one request whose prompt passes 100,000
// tokens, counting cache reads and writes. A session's totals are not one prompt, so they stay standard.
func TestHaikuLongPromptPricing(t *testing.T) {
	const short, long = 100_000, 100_001
	if got, want := CalculateRequest("claude-haiku-5-5", short, 0, 0, 0), 0.01; !almostEqual(got, want) {
		t.Errorf("a prompt exactly at the threshold = %.5f, want the standard rate %.5f", got, want)
	}
	if got, want := CalculateRequest("claude-haiku-5-5", long, 0, 0, 0), 0.0500005; !almostEqual(got, want) {
		t.Errorf("a prompt one token over = %.5f, want the long rate %.5f", got, want)
	}
	// Cache tokens count toward the threshold.
	if got, want := CalculateRequest("claude-haiku-5-5", 60_000, 0, 50_000, 0), 0.0325; !almostEqual(got, want) {
		t.Errorf("input plus cache reads over the threshold = %.5f, want the long rate %.5f", got, want)
	}
	// The comment's worked example: 200,000 input and 1,000 output.
	if got, want := CalculateRequest("claude-haiku-5-5", 200_000, 1_000, 0, 0), 0.1025; !almostEqual(got, want) {
		t.Errorf("200k input and 1k output = %.5f, want %.5f", got, want)
	}
	// A session that adds up to more than the threshold is still many short prompts.
	if got, want := Calculate("claude-haiku-5-5", 500_000, 10_000, 0, 0), 0.055; !almostEqual(got, want) {
		t.Errorf("session totals = %.5f, want the standard rate %.5f", got, want)
	}
}

// OpenAI's models as Codex names them, at OpenAI's published API rates (USD per million tokens). A session names
// them with the engine in front; that prefix is not part of the model.
func TestCodexModels(t *testing.T) {
	for model, want := range map[string]ModelPricing{
		"gpt-6.3-astra": {Input: 8, CacheRead: 0.40, Output: 40},
		"gpt-6.2-astra": {Input: 8, CacheRead: 0.40, Output: 40},
		"gpt-6.2-sol":   {Input: 2, CacheRead: 0.10, Output: 10},
		"gpt-6.1-sol":   {Input: 2, CacheRead: 0.10, Output: 10},
		"gpt-6.1-terra": {Input: 1, CacheRead: 0.05, Output: 5},
		"gpt-6-astra":   {Input: 10, CacheRead: 1, Output: 50},
		"gpt-6-sol":     {Input: 2, CacheRead: 0.20, Output: 10},
		"gpt-6-luna":    {Input: 0.10, CacheRead: 0.01, Output: 0.50},
		"gpt-5.6-sol":   {Input: 4, CacheRead: 0.40, Output: 20},
		"gpt-5.6-terra": {Input: 2, CacheRead: 0.20, Output: 12},
		"gpt-5.6-luna":  {Input: 0.20, CacheRead: 0.02, Output: 1.20},
	} {
		// A million of each: uncached input, output, cached input.
		got := Calculate("codex:"+model, 1_000_000, 1_000_000, 1_000_000, 0)
		if sum := want.Input + want.Output + want.CacheRead; math.Abs(got-sum) > 1e-9 {
			t.Errorf("%s: %v, want %v", model, got, sum)
		}
		if !Priced(model) || !Priced("codex:"+model) {
			t.Errorf("%s is not priced", model)
		}
	}
	// A request whose input passes 272,000 tokens, cached input included, is billed whole at the long rates:
	// twice for input and cached input, one and a half times for output.
	if got, want := CalculateRequest("codex:gpt-6.2-sol", 100_000, 10_000, 200_000, 0), 0.1*4+0.01*15+0.2*0.20; math.Abs(got-want) > 1e-9 {
		t.Errorf("long request: %v, want %v", got, want)
	}
	if got, want := CalculateRequest("codex:gpt-6.2-sol", 100_000, 10_000, 172_000, 0), 0.1*2+0.01*10+0.172*0.10; math.Abs(got-want) > 1e-9 {
		t.Errorf("at the threshold: %v, want %v", got, want)
	}
	// Only an engine's prefix is dropped: another prefix names another model, which has no price.
	if Priced("enmaas:gpt-6.2-sol") || Priced("codex:no-such-model") || Calculate("codex:", 1, 1, 0, 0) != 0 {
		t.Error("a model with no price here was priced")
	}
}

// A provider's dated model id (claude-haiku-4-5-20251001) is priced as its model; a name that only ends in
// digits is not cut.
func TestPriced_DatedModelID(t *testing.T) {
	if !Priced("claude-haiku-4-5-20251001") {
		t.Fatal("a dated id of a priced model has no price")
	}
	if got, want := Calculate("claude-haiku-4-5-20251001", 1_000_000, 0, 0, 0), Calculate("claude-haiku-4-5", 1_000_000, 0, 0, 0); got != want || got == 0 {
		t.Fatalf("dated id priced %v; want %v", got, want)
	}
	if !Priced("claude-haiku-4-5-20250919") {
		t.Fatal("a date holding a 9 was not cut")
	}
	if Priced("claude-haiku-4-5-2025") {
		t.Fatal("a suffix that is not a whole date was cut")
	}
	if Priced("claude-haiku-4-5x20251001") {
		t.Fatal("eight digits not after a hyphen were cut")
	}
}

// Cache writes are priced by lifetime: five-minute at CacheWrite (1.25x input), one-hour at twice input.
func TestCalculateRequestSplit_OneHourWrites(t *testing.T) {
	got := CalculateRequestSplit("claude-opus-5-5", 0, 0, 0, 1_000_000, 1_000_000)
	if want := 5.00 + 8.00; math.Abs(got-want) > 1e-9 {
		t.Fatalf("a million writes of each lifetime on Opus 5.5 = %v; want %v", got, want)
	}
	// All five-minute is what CalculateRequest charged before.
	if a, b := CalculateRequestSplit("claude-sonnet-5-5", 10, 20, 30, 40, 0), CalculateRequest("claude-sonnet-5-5", 10, 20, 30, 40); math.Abs(a-b) > 1e-12 {
		t.Fatalf("five-minute only: %v, want %v", a, b)
	}
	// Haiku's long-prompt rate counts one-hour writes toward the threshold and prices them at its own 2x.
	if got, want := CalculateRequestSplit("claude-haiku-5-5", 0, 0, 0, 0, 200_000), 200_000*1.00/1e6; math.Abs(got-want) > 1e-12 {
		t.Fatalf("long Haiku prompt of one-hour writes = %v; want %v", got, want)
	}
	// A model with no cache writes (OpenAI) charges nothing for them, below its long-prompt threshold and past it.
	for _, n := range []int64{100_000, 1_000_000} {
		if got := CalculateRequestSplit("gpt-6.2-sol", 0, 0, 0, 0, n); got != 0 {
			t.Fatalf("gpt %d one-hour writes = %v; want 0", n, got)
		}
	}
	// The long-prompt threshold counts every input part: 30k each of input, reads, five-minute and one-hour writes
	// pass Haiku's 100k together, though no three of them do.
	got = CalculateRequestSplit("claude-haiku-5-5", 30_000, 0, 30_000, 30_000, 30_000)
	if want := (30_000*0.50 + 30_000*0.05 + 30_000*0.625 + 30_000*1.00) / 1e6; math.Abs(got-want) > 1e-12 {
		t.Fatalf("Haiku prompt passing the threshold in parts = %v; want %v (the long-prompt rates)", got, want)
	}
}
