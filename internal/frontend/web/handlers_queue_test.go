package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/task/store"
)

// GET /api/queue/tasks and /api/queue/tasks/{id} serve what `aimux tasks --json` and `aimux tasks get <id> --json`
// print, from readers the composition root hands the server.
func TestHandleQueueTasks(t *testing.T) {
	serve := func(s *Server, path string) (int, string) {
		t.Helper()
		mux := http.NewServeMux()
		mux.HandleFunc("GET /api/queue/tasks", s.handleQueueTasks)
		mux.HandleFunc("GET /api/queue/tasks/{id}", s.handleQueueTask)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec.Code, rec.Body.String()
	}
	for _, path := range []string{"/api/queue/tasks", "/api/queue/tasks/t-1"} {
		if code, body := serve(NewServer(0), path); code != http.StatusServiceUnavailable || !strings.Contains(body, `"error"`) {
			t.Errorf("%s with no reader: %d %s", path, code, body)
		}
	}

	s := NewServer(0)
	var asked string
	s.SetMachineReaders(MachineReaders{
		TaskList: func(context.Context) (any, error) {
			return []map[string]any{{"id": "t-1", "issue": 348, "status": "ready for review"}}, nil
		},
		TaskScreen: func(_ context.Context, id string) (any, error) {
			asked = id
			if id != "t-1" {
				return nil, fmt.Errorf("%w: no task %s", store.ErrNotFound, id)
			}
			return map[string]any{"id": "t-1", "why": "Waiting for a review."}, nil
		},
	})
	code, body := serve(s, "/api/queue/tasks")
	var rows []map[string]any
	if err := json.Unmarshal([]byte(body), &rows); err != nil || code != http.StatusOK || len(rows) != 1 || rows[0]["status"] != "ready for review" {
		t.Fatalf("list: %d %s", code, body)
	}
	code, body = serve(s, "/api/queue/tasks/t-1")
	if code != http.StatusOK || asked != "t-1" || !strings.Contains(body, "Waiting for a review.") {
		t.Fatalf("one task: %d %s (asked %q)", code, body, asked)
	}
	if code, body = serve(s, "/api/queue/tasks/t-nope"); code != http.StatusNotFound || !strings.Contains(body, "no task t-nope") {
		t.Errorf("an unknown task: %d %s", code, body)
	}
	s.SetMachineReaders(MachineReaders{TaskScreen: func(context.Context, string) (any, error) { return nil, fmt.Errorf("the store is locked") }})
	if code, _ := serve(s, "/api/queue/tasks/t-1"); code != http.StatusInternalServerError {
		t.Errorf("a failed read: %d, want 500", code)
	}
}

// GET /api/queue/tasks/{id}/diff serves a task's change with its findings (controller.ReadTaskDiff), and with
// ?file= one file's patch with its findings placed (ReadTaskFilePatch).
func TestHandleQueueTaskDiff(t *testing.T) {
	serve := func(s *Server, path string) (int, string) {
		t.Helper()
		mux := http.NewServeMux()
		mux.HandleFunc("GET /api/queue/tasks/{id}/diff", s.handleQueueTaskDiff)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec.Code, rec.Body.String()
	}
	if code, _ := serve(NewServer(0), "/api/queue/tasks/t-1/diff"); code != http.StatusServiceUnavailable {
		t.Errorf("with no reader: %d", code)
	}
	s := NewServer(0)
	var gotID, gotFile string
	var gotRound bool
	s.SetMachineReaders(MachineReaders{TaskDiff: func(_ context.Context, id, file string, round bool) (any, error) {
		gotID, gotFile, gotRound = id, file, round
		if id != "t-1" {
			return nil, fmt.Errorf("%w: no task %s", store.ErrNotFound, id)
		}
		return map[string]any{"id": id, "file": file}, nil
	}})
	if code, body := serve(s, "/api/queue/tasks/t-1/diff"); code != http.StatusOK || gotID != "t-1" || gotFile != "" || !strings.Contains(body, `"t-1"`) {
		t.Errorf("the change: %d %s (asked %q %q)", code, body, gotID, gotFile)
	}
	if code, _ := serve(s, "/api/queue/tasks/t-1/diff?file=internal%2Fa%20b.go"); code != http.StatusOK || gotFile != "internal/a b.go" {
		t.Errorf("one file: %d, asked for %q", code, gotFile)
	}
	if code, _ := serve(s, "/api/queue/tasks/t-1/diff?round=1&file=a.go"); code != http.StatusOK || !gotRound || gotFile != "a.go" {
		t.Errorf("a round's file: %d, round %v, file %q", code, gotRound, gotFile)
	}
	if _, _ = serve(s, "/api/queue/tasks/t-1/diff"); gotRound {
		t.Error("the whole change was asked for as a round")
	}
	if code, _ := serve(s, "/api/queue/tasks/t-nope/diff"); code != http.StatusNotFound {
		t.Errorf("an unknown task: %d, want 404", code)
	}
}

// POST /api/queue/tasks/{id}/retry (?abandoned=1) and /drop do what aimux tasks retry and drop do; a refusal is
// 409, an unknown task 404.
func TestHandleQueueTaskActions(t *testing.T) {
	serve := func(s *Server, path string) (int, string) {
		t.Helper()
		mux := http.NewServeMux()
		mux.HandleFunc("POST /api/queue/tasks/{id}/retry", s.handleQueueTaskRetry)
		mux.HandleFunc("POST /api/queue/tasks/{id}/drop", s.handleQueueTaskDrop)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, nil))
		return rec.Code, rec.Body.String()
	}
	if code, _ := serve(NewServer(0), "/api/queue/tasks/t-1/retry"); code != http.StatusServiceUnavailable {
		t.Errorf("with no actions: %d", code)
	}
	s := NewServer(0)
	var did []string
	s.SetMachineReaders(MachineReaders{TaskAction: func(_ context.Context, id, kind string, abandoned bool) (any, error) {
		did = append(did, fmt.Sprintf("%s %s %v", kind, id, abandoned))
		switch id {
		case "t-nope":
			return nil, fmt.Errorf("%w: no task %s", store.ErrNotFound, id)
		case "t-waiting":
			return nil, &controller.TaskRefusal{Msg: "t-waiting is already waiting for a fix"}
		}
		return controller.TaskActionResult{ID: id, Status: "waiting"}, nil
	}})
	if code, body := serve(s, "/api/queue/tasks/t-1/retry?abandoned=1"); code != http.StatusOK || !strings.Contains(body, `"waiting"`) {
		t.Errorf("retry: %d %s", code, body)
	}
	if code, _ := serve(s, "/api/queue/tasks/t-1/drop"); code != http.StatusOK {
		t.Errorf("drop: %d", code)
	}
	if code, body := serve(s, "/api/queue/tasks/t-waiting/retry"); code != http.StatusConflict || !strings.Contains(body, "already waiting") {
		t.Errorf("a refusal: %d %s", code, body)
	}
	if code, _ := serve(s, "/api/queue/tasks/t-nope/drop"); code != http.StatusNotFound {
		t.Errorf("an unknown task: %d", code)
	}
	if strings.Join(did, "; ") != "retry t-1 true; drop t-1 false; retry t-waiting false; drop t-nope false" {
		t.Errorf("actions done = %v", did)
	}
}
