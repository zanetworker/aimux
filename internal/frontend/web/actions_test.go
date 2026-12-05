package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/ledger"
)

// The System tab acts on a needs-you item through the same controller functions as aimux findings --fix: it
// lists the actions, previews one, and applies it only against that preview, with the second confirmation an
// action that cannot be undone needs; what was done is in the ledger.
func TestHandleActions(t *testing.T) {
	build := "450"
	ledgerDir := t.TempDir()
	s := NewServer(0)
	s.SetMachineReaders(MachineReaders{
		System: func(context.Context) controller.SystemSnapshot {
			svc := controller.ServiceStatus{ID: "model-proxy", Name: "model proxy", State: controller.ServiceOK}
			if build != "457" { // the service reports an older build until it is upgraded
				svc.Attention = []controller.Attention{{Problem: "build " + build + " is older", Kind: controller.AttentionOlderBuild}}
			}
			return controller.SystemSnapshot{At: time.Now(), Services: controller.StatusOverview{Services: []controller.ServiceStatus{svc}}}
		},
		Actions: controller.ActionDeps{Upgrade: func(_ context.Context, svc string, dry bool) (string, error) {
			if dry {
				return svc + ": " + build + " -> 457", nil
			}
			build = "457"
			return svc + ": upgraded", nil
		}},
		LedgerDir: ledgerDir,
	})
	// serve routes a request as the server's mux does: GET /api/actions, POST /api/actions/{id...}.
	serve := func(srv *Server, method, path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if method == http.MethodPost {
			req.SetPathValue("id", strings.TrimPrefix(path, "/api/actions/"))
			srv.handleAction(rec, req)
		} else {
			srv.handleActions(rec, req)
		}
		return rec
	}
	do := func(method, path, body string) (int, map[string]any) {
		t.Helper()
		rec := serve(s, method, path, body)
		var doc map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &doc)
		return rec.Code, doc
	}

	rec := serve(s, http.MethodGet, "/api/actions", "")
	var list []controller.ActionInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list) != 1 || list[0].ID != "service:model-proxy:older-build/upgrade" {
		t.Fatalf("list = %s", rec.Body.String())
	}
	path := "/api/actions/" + list[0].ID

	code, doc := do(http.MethodPost, path, `{}`)
	preview, _ := doc["preview"].(map[string]any)
	digest, _ := preview["digest"].(string)
	if code != http.StatusOK || preview["text"] != "model-proxy: 450 -> 457" || len(digest) != 64 {
		t.Fatalf("preview: %d %v", code, doc)
	}
	if code, _ := do(http.MethodPost, path, `{"digest":"`+digest+`"}`); code != http.StatusBadRequest || build != "450" {
		t.Fatalf("apply without the second confirmation: %d, build %s", code, build)
	}
	if code, _ := do(http.MethodPost, path, `{"digest":"`+strings.Repeat("0", 64)+`","confirm_undo":true}`); code != http.StatusConflict || build != "450" {
		t.Fatalf("stale apply: %d, build %s", code, build)
	}
	code, doc = do(http.MethodPost, path, `{"digest":"`+digest+`","confirm_undo":true}`)
	if code != http.StatusOK || doc["result"] != "model-proxy: upgraded" || build != "457" {
		t.Fatalf("apply: %d %v, build %s", code, doc, build)
	}
	lines, _, _ := ledger.ReadDir(ledgerDir)
	if len(lines) != 1 || lines[0].Kind != ledger.KindAction {
		t.Errorf("ledger = %+v", lines)
	}
	if code, doc := do(http.MethodPost, "/api/actions/nope", `{}`); code != http.StatusNotFound || doc["error"] == nil {
		t.Errorf("unknown: %d %v", code, doc)
	}
	if code, _ := do(http.MethodPost, path, `not json`); code != http.StatusBadRequest {
		t.Errorf("bad body: %d", code)
	}
	// After the upgrade nothing needs an action: an empty list.
	if rec := serve(s, http.MethodGet, "/api/actions", ""); rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Errorf("after the fix: %d %s", rec.Code, rec.Body.String())
	}
	if rec := serve(NewServer(0), http.MethodGet, "/api/actions", ""); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("no reader: %d", rec.Code)
	}
}
