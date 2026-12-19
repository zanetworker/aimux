package modelproxy

import (
	"context"
	"encoding/json"
)

type TurnRequest struct {
	Model, Effort, System string
	Tools                 []dynamicTool
	History               []any
	Input                 []textPart
	// ToolNames maps each tool name sent to Codex back to the Claude Code name it stands for.
	ToolNames map[string]string
	session   *sessionInput
}

type ToolCall struct {
	ID, Name string
	Input    json.RawMessage
}

type Usage struct {
	// InputTokens counts uncached input. Add CacheReadInputTokens for the full prompt.
	InputTokens          int `json:"input_tokens"`
	OutputTokens         int `json:"output_tokens"`
	CacheReadInputTokens int `json:"cache_read_input_tokens"`
	// CacheCreationInputTokens is input written to the prompt cache. Anthropic reports it; Codex does not, so a
	// Codex answer leaves it out.
	CacheCreationInputTokens int `json:"cache_creation_input_tokens,omitempty"`
	estimated                bool
	// cacheWriteSplit says the answer split its cache writes by lifetime (Anthropic and Vertex do); cacheWrite1h
	// is then the one-hour part of CacheCreationInputTokens, the rest five-minute. Without a split the mix is not
	// known, which a zero would hide.
	cacheWriteSplit bool
	cacheWrite1h    int
	// partial: some usage arrived and the final figures never did (a stream cut before its message_delta).
	partial bool
	// advisor is what the answer's advisor calls used (Claude Code's advisor tool): reported apart from the
	// executor's figures above, in usage.iterations, and priced at the advisor model's rates.
	advisor advisorUsage
}

// advisorUsage sums the advisor calls of one answer. Model is the advisor model, empty when the calls named more
// than one (they cannot be priced as one) or none.
type advisorUsage struct {
	Model                    string
	Calls                    int
	InputTokens              int
	CacheReadInputTokens     int
	CacheCreationInputTokens int
	OutputTokens             int
}

type Event struct {
	Text string
	Tool *ToolCall
}

// Backend emits text and tool events in order, then returns the turn's usage.
type Backend interface {
	Run(context.Context, TurnRequest, func(Event) error) (Usage, error)
}
