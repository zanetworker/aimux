//go:build spike

// Command zdrcheck asks OpenRouter's Decisions API one dummy question per model with zero data retention required,
// and prints whether a provider accepted it. The state is a fixed sentence, never the owner's data. The key comes
// from the Keychain item aimux-openrouter (the router's own) and is never printed. Run:
//
//	go run -tags spike ./docs/superpowers/spikes/router-kind/zdrcheck google/gemini-decision-1 cloudflare/clef-flash
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/zanetworker/aimux/internal/decide"
	"github.com/zanetworker/aimux/internal/keyring"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	key, err := keyring.Chain(keyring.Keychain("aimux-openrouter"))(ctx)
	if err != nil || key == "" {
		fmt.Fprintln(os.Stderr, "no OpenRouter key in the Keychain item aimux-openrouter")
		os.Exit(2)
	}
	for _, model := range os.Args[1:] {
		fmt.Println(model + ": " + check(ctx, key, model))
	}
}

// check sends one dummy decision with provider.zdr true and says what came back. The reply body is shown only on
// failure and cut short; it holds OpenRouter's reason, and the request held nothing private.
func check(ctx context.Context, key, model string) string {
	body, _ := json.Marshal(map[string]any{
		"model":    model,
		"state":    `{"question":"What is two plus two?"}`,
		"provider": map[string]bool{"zdr": true},
		"questions": map[string]any{"kind": map[string]any{
			"type":         "choice",
			"instructions": "Pick the kind of work the question asks for.",
			"criteria":     map[string]string{"look_up": "answering a question of fact", "implement": "changing code"},
		}},
	})
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, decide.DecisionsURL, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	start := time.Now()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "request failed: " + strings.ReplaceAll(err.Error(), key, "<key>")
	}
	defer func() { _ = resp.Body.Close() }()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	ms := time.Since(start).Milliseconds()
	if resp.StatusCode != http.StatusOK {
		reason := strings.ReplaceAll(string(data), key, "<key>")
		if len(reason) > 300 {
			reason = reason[:300]
		}
		return fmt.Sprintf("refused, status %d after %d ms: %s", resp.StatusCode, ms, reason)
	}
	var out struct {
		Model   string `json:"model"`
		Answers map[string]struct {
			Choice     string  `json:"choice"`
			Confidence float64 `json:"confidence"`
		} `json:"answers"`
	}
	_ = json.Unmarshal(data, &out)
	a := out.Answers["kind"]
	return fmt.Sprintf("accepted with zero retention, %d ms, served %q, choice %q at %.2f", ms, out.Model, a.Choice, a.Confidence)
}
