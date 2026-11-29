package cmd

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/ledger"
)

// The list read from a home: Codex's own list, the settings' names, and what the ledger says answered.
func TestReadModels(t *testing.T) {
	home := t.TempDir()
	write := func(rel, body string) {
		t.Helper()
		path := filepath.Join(home, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(".codex/models_cache.json", `{"models":[{"slug":"gpt-6.2-sol","context_window":500000,"effective_context_window_percent":95},{"slug":"gpt-6.2-astra","context_window":272000,"effective_context_window_percent":95}]}`)
	now := time.Now().UTC()
	w, err := ledger.OpenWriter(filepath.Join(home, ".aimux", "ledger"), "test")
	if err != nil {
		t.Fatal(err)
	}
	for i, served := range []string{"codex:gpt-6.2-sol", "codex:gpt-6.2-sol", "claude-opus-5-5"} {
		engine := "codex"
		if strings.HasPrefix(served, "claude") {
			engine = "anthropic"
		}
		w.Write(ledger.Line{Kind: ledger.KindModelCall, Session: "s1", Role: "main", Call: "c" + string(rune('a'+i)), At: now.Add(-time.Hour),
			RequestModel: served, ResponseModel: served, Engine: engine, Outcome: ledger.OutcomeOK})
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	// A status line reported a session on Opus, 150k of 200k used.
	if _, err := controller.RecordWindow(filepath.Join(home, ".aimux", "windows.json"), controller.WindowSeen{Session: "5f85f379-aaaa", Model: "claude-opus-5-5", Window: 200000, Used: 150000, At: now.Add(-time.Minute)}); err != nil {
		t.Fatal(err)
	}
	getenv := func(string) string { return "" }
	engines := func(context.Context, int) []string { return []string{"codex"} }
	report, err := readModels(context.Background(), home, getenv, engines, now)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]controller.ModelRow{}
	for _, r := range report.Rows {
		byName[r.Name] = r
	}
	if sol := byName["codex:gpt-6.2-sol"]; sol.Window != 475000 || sol.Calls != 2 || !sol.Default || !sol.Priced {
		t.Errorf("sol %+v", sol)
	}
	if astra := byName["codex:gpt-6.2-astra"]; astra.Window != 258400 || astra.Calls != 0 {
		t.Errorf("astra %+v", astra)
	}
	if opus := byName["claude-opus-5-5"]; opus.Calls != 1 || !opus.Priced || opus.Window != 200000 || opus.WindowFrom != controller.WindowFromSession || opus.EngineOn {
		t.Errorf("opus %+v", opus)
	}
	if len(report.Problems) != 0 {
		t.Errorf("problems %v", report.Problems)
	}

	var out bytes.Buffer
	if err := writeModels(&out, report); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	for _, want := range []string{"MODEL", "codex:gpt-6.2-sol (default)", "475.0k", "200.0k", "anthropic (off)", "SESSION", "5f85f379", "75%", "50.0k", "claude-opus-5-5: the anthropic engine is not on in the running proxy", "WINDOW is the tokens"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in:\n%s", want, text)
		}
	}

	// A settings file with a problem: said, and the rest of the list still comes.
	write(".aimux/config.yaml", "parts: [not, a, mapping]\n")
	if broken, err := readModels(context.Background(), home, getenv, engines, now); err != nil || len(broken.Rows) != len(report.Rows) ||
		len(broken.Problems) != 1 || !strings.Contains(broken.Problems[0], "aimux setup --check") {
		t.Errorf("%+v %v", broken.Problems, err)
	}

	// A home with nothing: an empty list that says why, and no error.
	empty, err := readModels(context.Background(), t.TempDir(), getenv, engines, now)
	if err != nil || len(empty.Rows) != 1 || len(empty.Problems) != 1 {
		t.Fatalf("%+v %v", empty, err)
	}
	out.Reset()
	if err := writeModels(&out, controller.ModelsReport{Rows: []controller.ModelRow{}}); err != nil || !strings.Contains(out.String(), "No models are known yet") {
		t.Errorf("%v %s", err, out.String())
	}
	if _, err := ModelsReader("")(context.Background()); err == nil {
		t.Error("no home gave a list")
	}
}
