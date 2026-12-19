package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/evals"
)

// GET /api/evals/corrections serves the corrections the System tab's Evals page shows, read by controller.Corrections
// over the store, within ?since= (7d when left out, all for every one).
func TestHandleCorrections(t *testing.T) {
	get := func(s *Server, path string) (int, map[string]any, string) {
		t.Helper()
		rec := httptest.NewRecorder()
		s.handleCorrections(rec, httptest.NewRequest(http.MethodGet, path, nil))
		var doc map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &doc)
		return rec.Code, doc, rec.Body.String()
	}
	if code, _, body := get(NewServer(0), "/api/evals/corrections"); code != http.StatusServiceUnavailable {
		t.Fatalf("no reader: %d %s", code, body)
	}
	store := evals.Store{Dir: filepath.Join(t.TempDir(), "evaluations")}
	turn := "2"
	mk := func(session string, at time.Time) evals.Correction {
		return evals.Correction{Schema: evals.CorrectionSchema, CaseKey: evals.CaseKey(session, turn, 0), SessionID: session, TurnID: &turn,
			Harness: "claude-code", Project: "aimux", CapturedAt: at, Detector: evals.Detector{Model: "sonnet", PromptVersion: "detect/1"},
			Request: "r", Said: evals.Said{Form: evals.FormWritten, Text: "no"}, Kind: evals.KindError}
	}
	if _, err := store.AppendCorrections([]evals.Correction{mk("recent", time.Now().Add(-time.Hour)), mk("old", time.Now().Add(-30*24*time.Hour))}); err != nil {
		t.Fatal(err)
	}
	var asked []time.Duration
	s := NewServer(0)
	s.SetMachineReaders(MachineReaders{Corrections: func(_ context.Context, window time.Duration) (controller.CorrectionList, error) {
		asked = append(asked, window)
		return controller.Corrections(store, window, time.Now())
	}})
	code, doc, body := get(s, "/api/evals/corrections")
	if items, _ := doc["items"].([]any); code != http.StatusOK || len(items) != 1 {
		t.Fatalf("default window: %d %s", code, body)
	}
	if code, doc, body := get(s, "/api/evals/corrections?since=all"); code != http.StatusOK || len(doc["items"].([]any)) != 2 {
		t.Fatalf("all: %d %s", code, body)
	}
	if code, _, body := get(s, "/api/evals/corrections?since=soon"); code != http.StatusBadRequest {
		t.Fatalf("a window that is not one: %d %s", code, body)
	}
	if len(asked) != 2 || asked[1] != 0 || asked[0] < 6*24*time.Hour {
		t.Errorf("windows asked %v; want about 7 days, then 0 for all", asked)
	}
}
