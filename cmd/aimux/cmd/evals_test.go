package cmd

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/evals"
)

func someCorrection(session string, at time.Time) evals.Correction {
	turn := "3"
	ft := "invisible_output"
	return evals.Correction{Schema: evals.CorrectionSchema, CaseKey: evals.CaseKey(session, turn, 0), SessionID: session, TurnID: &turn,
		Harness: "claude-code", Project: "research", CapturedAt: at, Detector: evals.Detector{Model: "sonnet", PromptVersion: "detect/1"},
		Request: "show me", Said: evals.Said{Form: evals.FormWritten, Text: "I don't see the ten sessions as short phase timelines at all"},
		Kind: evals.KindError, FailureType: &ft}
}

// The table says when, which project, which type, and what the owner said; preferences say so, and the words are cut
// to fit a line. JSON is the controller's list as it is.
func TestWriteCorrections(t *testing.T) {
	at := time.Date(2026, 12, 19, 14, 10, 0, 0, time.Local)
	pref := someCorrection("s2", at.Add(-time.Hour))
	pref.Kind, pref.FailureType, pref.Said.Text = evals.KindPreference, nil, "use paper diagrams"
	list := controller.CorrectionList{Items: []evals.Correction{someCorrection("s1", at), pref}, Unreadable: 1}
	var out bytes.Buffer
	if err := writeCorrections(&out, list, false); err != nil {
		t.Fatal(err)
	}
	s := out.String()
	for _, want := range []string{"WHEN", "PROJECT", "TYPE", "WHAT YOU SAID", "Dec 19 14:10", "research", "invisible_output",
		"(preference)", "use paper diagrams", "1 line of the file could not be read"} {
		if !strings.Contains(s, want) {
			t.Errorf("output lacks %q:\n%s", want, s)
		}
	}
	var buf bytes.Buffer
	if err := writeCorrections(&buf, list, true); err != nil {
		t.Fatal(err)
	}
	var back controller.CorrectionList
	if err := json.Unmarshal(buf.Bytes(), &back); err != nil || len(back.Items) != 2 || back.Unreadable != 1 {
		t.Fatalf("json %s: %v", buf.String(), err)
	}
	var empty bytes.Buffer
	_ = writeCorrections(&empty, controller.CorrectionList{}, false)
	if !strings.Contains(empty.String(), "No corrections") {
		t.Errorf("empty: %q", empty.String())
	}
}

// The detector reaches the model through the installed proxy, and sorts by continuous learning's failure types when
// that file is there (none otherwise).
func TestEvalsSetup(t *testing.T) {
	home := t.TempDir()
	if got := detectProxyURL(home); got != "http://127.0.0.1:7385" {
		t.Errorf("no job file: %q, want the stable port", got)
	}
	if types := detectFailureTypes(home); len(types.Types) != 0 || types.Schema != evals.FailureTypesSchema {
		t.Errorf("no file: %+v", types)
	}
	p := filepath.Join(home, ".claude", "cl-failure-clusters.json")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(`{"version":3,"clusters":[{"name":"verify_before_concluding","description":"d"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if types := detectFailureTypes(home); len(types.Types) != 1 || types.Version != 3 {
		t.Errorf("with the file: %+v", types)
	}
}
