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

// GET /api/evals/patterns is the Evals tab's front page (controller.Patterns); ?type= on /api/evals/corrections is one
// pattern's corrections with the standing reviews. Both read only.
func TestHandleEvalsPatterns(t *testing.T) {
	get := func(h http.HandlerFunc, path string) (int, map[string]any) {
		t.Helper()
		rec := httptest.NewRecorder()
		h(rec, httptest.NewRequest(http.MethodGet, path, nil))
		var doc map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &doc)
		return rec.Code, doc
	}
	if code, _ := get(NewServer(0).handleEvalsPatterns, "/api/evals/patterns"); code != http.StatusServiceUnavailable {
		t.Fatalf("no reader: %d", code)
	}
	store := evals.Store{Dir: filepath.Join(t.TempDir(), "evaluations")}
	turn := "2"
	ft := "verify_before_concluding"
	c := evals.Correction{Schema: evals.CorrectionSchema, CaseKey: evals.CaseKey("s1", turn, 0), SessionID: "s1", TurnID: &turn,
		Harness: "claude-code", Project: "aimux", CapturedAt: time.Now().Add(-time.Hour), FailureType: &ft,
		Detector: evals.Detector{Model: "sonnet", PromptVersion: "detect/1"}, Request: "r", Said: evals.Said{Form: evals.FormWritten, Text: "no"}, Kind: evals.KindError}
	if _, err := store.AppendCorrections([]evals.Correction{c}); err != nil {
		t.Fatal(err)
	}
	if err := controller.Review(store, c.CaseKey, evals.VerdictKeep, nil, nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	s := NewServer(0)
	s.SetMachineReaders(MachineReaders{
		Patterns: func(_ context.Context, w time.Duration) (controller.PatternReport, error) {
			return controller.Patterns(store, w, time.Now())
		},
		PatternCorrections: func(_ context.Context, id string, w time.Duration) (controller.CorrectionList, map[string]evals.Review, error) {
			return controller.PatternCorrections(store, id, w, time.Now())
		},
		Corrections: func(_ context.Context, w time.Duration) (controller.CorrectionList, error) {
			return controller.Corrections(store, w, time.Now())
		},
	})
	code, doc := get(s.handleEvalsPatterns, "/api/evals/patterns?since=all")
	pats, _ := doc["patterns"].([]any)
	if code != http.StatusOK || len(pats) != 1 || pats[0].(map[string]any)["id"] != ft {
		t.Fatalf("patterns: %d %v", code, doc)
	}
	if code, _ := get(s.handleEvalsPatterns, "/api/evals/patterns?since=soon"); code != http.StatusBadRequest {
		t.Errorf("a bad window: %d", code)
	}
	code, doc = get(s.handleCorrections, "/api/evals/corrections?type="+ft+"&since=all")
	items, _ := doc["items"].([]any)
	reviews, _ := doc["reviews"].(map[string]any)
	if code != http.StatusOK || len(items) != 1 || reviews[c.CaseKey] == nil {
		t.Errorf("one pattern: %d %v", code, doc)
	}
}

// GET /api/evals/fixes?type= is a failure type's fix page (controller.ReadFixPage), read only: 503 without a reader,
// 400 without a type, 404 for one that is not a failure type.
func TestHandleEvalsFixes(t *testing.T) {
	get := func(s *Server, path string) (int, map[string]any) {
		t.Helper()
		rec := httptest.NewRecorder()
		s.handleEvalsFixes(rec, httptest.NewRequest(http.MethodGet, path, nil))
		var doc map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &doc)
		return rec.Code, doc
	}
	if code, _ := get(NewServer(0), "/api/evals/fixes?type=x"); code != http.StatusServiceUnavailable {
		t.Fatalf("no reader: %d", code)
	}
	store := evals.Store{Dir: filepath.Join(t.TempDir(), "evaluations")}
	if err := store.AddFailureType(evals.FailureType{ID: "verify_before_concluding", Description: "d"}); err != nil {
		t.Fatal(err)
	}
	if _, err := controller.AddNote(store, "verify_before_concluding", "a hook", time.Now()); err != nil {
		t.Fatal(err)
	}
	s := NewServer(0)
	s.SetMachineReaders(MachineReaders{FixPage: func(_ context.Context, typ string) (controller.FixPage, error) {
		return controller.ReadFixPage(store, typ, time.Now())
	}})
	code, doc := get(s, "/api/evals/fixes?type=verify_before_concluding")
	notes, _ := doc["notes"].([]any)
	if code != http.StatusOK || doc["type"] != "verify_before_concluding" || len(notes) != 1 {
		t.Errorf("fix page: %d %v", code, doc)
	}
	if code, _ := get(s, "/api/evals/fixes"); code != http.StatusBadRequest {
		t.Errorf("no type: %d, want 400", code)
	}
	if code, _ := get(s, "/api/evals/fixes?type=not_a_type_here"); code != http.StatusNotFound {
		t.Errorf("not a failure type: %d, want 404", code)
	}
}
