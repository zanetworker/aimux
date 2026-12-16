package remoteapi

import (
	"context"
	"reflect"
	"sync"
	"testing"

	"github.com/zanetworker/aimux/internal/acprun"
	"github.com/zanetworker/aimux/internal/profilerun"
)

// Every turn on a page carries the request's page, including a turn that
// reuses the page's session, so an engine that has to start a lost
// conversation again still has the page.
func TestNewSession_PageReachesEveryTurn(t *testing.T) {
	r := newProfileRig(t)
	var mu sync.Mutex
	var got []*profilerun.AskRequest
	r.f.sendF = func(ctx context.Context, _, _ string, _ func(acprun.Event)) (string, error) {
		mu.Lock()
		got = append(got, profilerun.PageFrom(ctx))
		mu.Unlock()
		return "end_turn", nil
	}
	r.serve()
	body := `{"profile":"page","url":"https://e.example/a","title":"T","pageText":"the page","originOnly":true,"text":"q"}`
	for i := 0; i < 2; i++ {
		if resp, out := r.do("POST", "/v1/sessions", body); resp.StatusCode != 202 || out["id"] != "p-1" {
			t.Fatalf("turn %d: %d %v", i, resp.StatusCode, out)
		}
		r.idle("p-1")
	}
	mu.Lock()
	defer mu.Unlock()
	want := profilerun.AskRequest{URL: "https://e.example/a", Title: "T", Page: "the page", OriginOnly: true}
	if len(got) != 2 {
		t.Fatalf("turns %d, want 2", len(got))
	}
	for i, p := range got {
		if p == nil || !reflect.DeepEqual(*p, want) {
			t.Fatalf("turn %d page %+v, want %+v", i, p, want)
		}
	}
}
