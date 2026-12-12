package web

import (
	"bufio"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/agent"
	"github.com/zanetworker/aimux/internal/config"
	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/ledger"
)

func TestSSEStreamsAgentState(t *testing.T) {
	s := NewServer(0)
	s.SetDiscoverFunc(func() ([]agent.Agent, error) {
		return []agent.Agent{
			{PID: 123, Name: "test-repo", ProviderName: "claude", Status: agent.StatusActive, TokensIn: 5000},
		}, nil
	})

	go func() { _ = s.Start() }()
	defer s.Stop()
	time.Sleep(100 * time.Millisecond)

	resp, err := http.Get(s.URL() + "/api/events")
	if err != nil {
		t.Fatalf("SSE connect failed: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("expected text/event-stream, got %q", ct)
	}

	scanner := bufio.NewScanner(resp.Body)
	var gotEvent bool
	deadline := time.After(5 * time.Second)

	for {
		select {
		case <-deadline:
			t.Fatal("timeout waiting for SSE event")
		default:
		}
		if !scanner.Scan() {
			break
		}
		line := scanner.Text()
		if strings.HasPrefix(line, "data: ") {
			data := strings.TrimPrefix(line, "data: ")
			var payload struct {
				Agents []agent.Agent `json:"agents"`
			}
			if err := json.Unmarshal([]byte(data), &payload); err != nil {
				t.Fatalf("unmarshal SSE data: %v", err)
			}
			if len(payload.Agents) != 1 || payload.Agents[0].PID != 123 {
				t.Fatalf("unexpected agents: %+v", payload.Agents)
			}
			gotEvent = true
			break
		}
	}
	if !gotEvent {
		t.Fatal("never received agents event")
	}
}

func TestSSEIncludesBadges(t *testing.T) {
	// Create a temp dir with a badge-readable file
	workDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(workDir, "VERSION"), []byte("1.2.3\n"), 0o600)

	s := NewServer(0)
	s.SetDiscoverFunc(func() ([]agent.Agent, error) {
		return []agent.Agent{
			{PID: 456, Name: "badge-test", ProviderName: "claude", Status: agent.StatusActive,
				TokensIn: 5000, WorkingDir: workDir},
		}, nil
	})
	s.SetConfig(config.Config{
		Badges: []config.BadgeRule{
			{Path: "VERSION", Label: "ver"},
		},
	})

	go func() { _ = s.Start() }()
	defer s.Stop()
	time.Sleep(100 * time.Millisecond)

	resp, err := http.Get(s.URL() + "/api/events")
	if err != nil {
		t.Fatalf("SSE connect failed: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	scanner := bufio.NewScanner(resp.Body)
	deadline := time.After(5 * time.Second)

	for {
		select {
		case <-deadline:
			t.Fatal("timeout waiting for SSE event with badges")
		default:
		}
		if !scanner.Scan() {
			t.Fatal("scanner ended before receiving event")
		}
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		data := strings.TrimPrefix(line, "data: ")
		var payload struct {
			Agents []struct {
				PID    int               `json:"PID"`
				Badges []agent.BadgeValue `json:"Badges"`
			} `json:"agents"`
		}
		if err := json.Unmarshal([]byte(data), &payload); err != nil {
			t.Fatalf("unmarshal SSE data: %v", err)
		}
		if len(payload.Agents) != 1 {
			t.Fatalf("expected 1 agent, got %d", len(payload.Agents))
		}
		if len(payload.Agents[0].Badges) != 1 {
			t.Fatalf("expected 1 badge, got %d", len(payload.Agents[0].Badges))
		}
		if payload.Agents[0].Badges[0].Label != "ver" {
			t.Errorf("badge label = %q, want %q", payload.Agents[0].Badges[0].Label, "ver")
		}
		if payload.Agents[0].Badges[0].Value != "1.2.3" {
			t.Errorf("badge value = %q, want %q", payload.Agents[0].Badges[0].Value, "1.2.3")
		}
		break
	}
}

func TestSSENoBadgesWhenNoBadgeRules(t *testing.T) {
	workDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(workDir, "VERSION"), []byte("1.0.0\n"), 0o600)

	s := NewServer(0)
	s.SetDiscoverFunc(func() ([]agent.Agent, error) {
		return []agent.Agent{
			{PID: 789, Name: "no-badge", ProviderName: "claude", Status: agent.StatusActive,
				TokensIn: 5000, WorkingDir: workDir},
		}, nil
	})
	// No badge rules configured

	go func() { _ = s.Start() }()
	defer s.Stop()
	time.Sleep(100 * time.Millisecond)

	resp, err := http.Get(s.URL() + "/api/events")
	if err != nil {
		t.Fatalf("SSE connect failed: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	scanner := bufio.NewScanner(resp.Body)
	deadline := time.After(5 * time.Second)

	for {
		select {
		case <-deadline:
			t.Fatal("timeout waiting for SSE event")
		default:
		}
		if !scanner.Scan() {
			t.Fatal("scanner ended before receiving event")
		}
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		data := strings.TrimPrefix(line, "data: ")
		var payload struct {
			Agents []struct {
				Badges []agent.BadgeValue `json:"Badges"`
			} `json:"agents"`
		}
		if err := json.Unmarshal([]byte(data), &payload); err != nil {
			t.Fatalf("unmarshal SSE data: %v", err)
		}
		if len(payload.Agents) != 1 {
			t.Fatalf("expected 1 agent, got %d", len(payload.Agents))
		}
		if len(payload.Agents[0].Badges) != 0 {
			t.Errorf("expected 0 badges without rules, got %d", len(payload.Agents[0].Badges))
		}
		break
	}
}

// A sandbox listed twice (two gateways, or a duplicate row) is one sandbox's spend. The dashboard sums the costs it
// is sent, so both the agents stream and /api/agents carry the key the Go totals count each ledger cost once by
// (controller.TotalCost); the stream keeps both rows, as DedupBySession keeps every row without a session.
func TestAgentsCarryTheCostKey(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "ledger")
	w, err := ledger.OpenWriter(dir, "model-proxy")
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Add(-time.Hour)
	w.Write(ledger.Line{Kind: ledger.KindSession, Session: "q1", At: at, Harness: "claude-code", Place: ledger.PlaceSandbox, Sandbox: "box", Learned: ledger.LearnedSeen})
	w.Write(ledger.Line{Kind: ledger.KindModelCall, Session: "q1", At: at, Engine: "anthropic", RequestModel: "claude-opus-5-5",
		ResponseModel: "claude-opus-5-5", InputTokens: 1000, Outcome: ledger.OutcomeOK})
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	spend := &controller.SessionSpend{LedgerDir: dir}
	spend.Refresh()
	s := NewServer(0)
	s.SetSpend(spend)
	s.SetDiscoverFunc(func() ([]agent.Agent, error) {
		return []agent.Agent{
			{PID: 1, SandboxName: "box", Location: "remote", CostUnknown: true},
			{PID: 1, SandboxName: "box", Location: "remote", CostUnknown: true},
			{PID: 2, SessionID: "direct", EstCostUSD: 0.5},
		}, nil
	})

	rec := httptest.NewRecorder()
	s.handleAgents(rec, httptest.NewRequest(http.MethodGet, "/api/agents", nil))
	var listed struct {
		Agents []map[string]any `json:"agents"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listed); err != nil || len(listed.Agents) != 3 {
		t.Fatalf("/api/agents: %v %s", err, rec.Body.String())
	}
	for i, want := range []string{"sandbox:box", "sandbox:box", ""} {
		if got := listed.Agents[i]["costKey"]; got != want {
			t.Errorf("/api/agents agent %d costKey %v; want %q", i, got, want)
		}
	}

	go func() { _ = s.Start() }()
	defer s.Stop()
	time.Sleep(100 * time.Millisecond)
	resp, err := http.Get(s.URL() + "/api/events")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 1<<20), 1<<20)
	for scanner.Scan() {
		data, ok := strings.CutPrefix(scanner.Text(), "data: ")
		if !ok {
			continue
		}
		var streamed struct {
			Agents []struct{ CostKey string } `json:"agents"`
		}
		if err := json.Unmarshal([]byte(data), &streamed); err != nil {
			t.Fatal(err)
		}
		var keys []string
		for _, a := range streamed.Agents {
			keys = append(keys, a.CostKey)
		}
		if strings.Join(keys, ",") != "sandbox:box,sandbox:box," {
			t.Errorf("stream cost keys %q; want both sandbox rows keyed sandbox:box and the other none", keys)
		}
		return
	}
	t.Fatal("no agents event")
}
