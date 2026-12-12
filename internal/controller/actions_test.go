package controller

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/ledger"
)

// runner is a service runner over a little state, as aimux upgrade and setup act on a real one: a dry run
// says what would change, a run changes it.
type runner struct {
	build string // what the service runs now
	to    string
	runs  int
}

func (r *runner) run(_ context.Context, service string, dryRun bool) (string, error) {
	if r.build == r.to {
		return service + ": already on " + r.to, nil
	}
	if dryRun {
		return service + ": " + r.build + " -> " + r.to, nil
	}
	r.runs++
	r.build = r.to
	return service + ": upgraded to " + r.to, nil
}

func staleProxy() NeedsYou {
	return NeedsYou{ID: "service:model-proxy:older-build", Text: "model proxy: build 450 is older than the CLI (457)",
		Kind: AttentionOlderBuild, Service: "model-proxy", Page: PageServices}
}

func TestItemActions_ByKind(t *testing.T) {
	up, mv := &runner{build: "450", to: "457"}, &runner{}
	deps := ActionDeps{Upgrade: up.run, Move: mv.run}

	acts := ItemActions(staleProxy(), deps)
	// Not reversible: a failed upgrade is rolled back, but once the new build answers aimux does not go back.
	if len(acts) != 1 || acts[0].ID != "service:model-proxy:older-build/upgrade" || acts[0].Reversible ||
		acts[0].Label != "Upgrade model-proxy to this build" || !strings.Contains(acts[0].Undo, "stays on this build") ||
		!strings.Contains(acts[0].Undo, "turns in flight") {
		t.Fatalf("stale proxy actions = %+v; want not reversible, saying it stays and that turns in flight end", acts)
	}
	col := ItemActions(NeedsYou{ID: "service:collector:older-build", Kind: AttentionOlderBuild, Service: "collector"}, deps)
	if len(col) != 1 || strings.Contains(col[0].Undo, "turns in flight") {
		t.Errorf("collector upgrade = %+v; only the model proxy ends turns", col)
	}
	// A service upgrade does not move (remote serve, the tool gateway) gets no upgrade action: its item's Fix names
	// the command that updates it.
	for _, svc := range []string{"remote-serve", "tool-gateway", "no-such-service"} {
		if acts := ItemActions(NeedsYou{ID: "service:" + svc + ":older-build", Kind: AttentionOlderBuild, Service: svc}, deps); len(acts) != 0 {
			t.Errorf("%s: actions %+v, want none", svc, acts)
		}
	}

	moved := ItemActions(NeedsYou{ID: "service:collector:former-label", Kind: AttentionFormerLabel, Service: "collector"}, deps)
	if len(moved) != 1 || moved[0].ID != "service:collector:former-label/move" || moved[0].Reversible || moved[0].Undo == "" {
		t.Fatalf("former label actions = %+v; want one move, not reversible, saying what cannot be undone", moved)
	}

	for _, n := range []NeedsYou{
		{ID: "failing-tools"}, // no action aimux can take
		{ID: "service:x:older-build", Kind: AttentionOlderBuild},     // no service to act on
		{ID: "service:model-proxy:degraded", Service: "model-proxy"}, // a kind with no action
	} {
		if got := ItemActions(n, deps); len(got) != 0 {
			t.Errorf("%s: actions %+v, want none", n.ID, got)
		}
	}
	if got := ItemActions(staleProxy(), ActionDeps{}); len(got) != 0 {
		t.Errorf("with no runner, actions %+v, want none", got)
	}
}

// Apply runs only what was previewed: the preview's digest must still match, or nothing is done.
func TestAction_PreviewThenApply(t *testing.T) {
	up := &runner{build: "450", to: "457"}
	a := ItemActions(staleProxy(), ActionDeps{Upgrade: up.run})[0]
	p, err := a.Preview(context.Background())
	if err != nil || p.Text != "model-proxy: 450 -> 457" || len(p.Digest) != 64 {
		t.Fatalf("preview = %+v, %v", p, err)
	}
	if up.runs != 0 {
		t.Fatal("the preview changed something")
	}

	// The world moved on (another upgrade ran): the old preview is refused and nothing runs.
	up.to = "458"
	if _, err := a.Apply(context.Background(), p.Digest); !errors.Is(err, ErrStalePreview) || up.runs != 0 {
		t.Fatalf("stale apply: err %v, runs %d; want ErrStalePreview and no run", err, up.runs)
	}

	p, _ = a.Preview(context.Background())
	out, err := a.Apply(context.Background(), p.Digest)
	if err != nil || out != "model-proxy: upgraded to 458" || up.runs != 1 || up.build != "458" {
		t.Fatalf("apply = %q, %v; runs %d, build %s", out, err, up.runs, up.build)
	}
}

// A preview that fails keeps what the command said and is ErrPreviewFailed, so nothing is taken as done.
func TestAction_RunnerErrorsAreReturned(t *testing.T) {
	boom := func(context.Context, string, bool) (string, error) { return "model-proxy: not installed", errors.New("launchctl failed") }
	a := ItemActions(staleProxy(), ActionDeps{Upgrade: boom})[0]
	p, err := a.Preview(context.Background())
	if !errors.Is(err, ErrPreviewFailed) || !strings.Contains(err.Error(), "launchctl failed") || p.Text != "model-proxy: not installed" {
		t.Errorf("preview = %+v, %v", p, err)
	}
	if _, err := a.Apply(context.Background(), strings.Repeat("0", 64)); !errors.Is(err, ErrPreviewFailed) {
		t.Errorf("apply over a failing preview = %v, want ErrPreviewFailed", err)
	}
	runFails := func(_ context.Context, _ string, dry bool) (string, error) {
		if dry {
			return "would", nil
		}
		return "half done", errors.New("did not come up")
	}
	b := ItemActions(staleProxy(), ActionDeps{Upgrade: runFails})[0]
	p, _ = b.Preview(context.Background())
	out, err := b.Apply(context.Background(), p.Digest)
	if err == nil || errors.Is(err, ErrPreviewFailed) || out != "half done" {
		t.Errorf("apply = %q, %v; want what it printed and the run's error", out, err)
	}
}

// An action is found by its own ID, or by its item's when that item has exactly one.
func TestFindAction(t *testing.T) {
	up := &runner{build: "450", to: "457"}
	deps := ActionDeps{Upgrade: up.run}
	o := Overview{NeedsYou: []NeedsYou{staleProxy(), {ID: "failing-tools", Text: "2 tools fail often"}}}
	for _, id := range []string{"service:model-proxy:older-build/upgrade", "service:model-proxy:older-build"} {
		if a, err := FindAction(o, id, deps); err != nil || a.ID != "service:model-proxy:older-build/upgrade" {
			t.Errorf("FindAction(%q) = %+v, %v", id, a, err)
		}
	}
	if _, err := FindAction(o, "failing-tools", deps); err == nil || !strings.Contains(err.Error(), "no action") {
		t.Errorf("item without action: %v", err)
	}
	_, err := FindAction(o, "nope", deps)
	if err == nil || !strings.Contains(err.Error(), "service:model-proxy:older-build/upgrade") {
		t.Errorf("unknown ID: %v; want the actions there are", err)
	}
}

// Each applied action is a ledger line, so whether acting on it helped can be read back.
func TestRecordAction(t *testing.T) {
	dir := t.TempDir()
	at := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	if err := RecordAction(dir, "service:model-proxy:older-build", "service:model-proxy:older-build/upgrade", nil, at); err != nil {
		t.Fatal(err)
	}
	if err := RecordAction(dir, "sandboxes:dev-1", "sandboxes:dev-1/delete", errors.New("gateway down"), at.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	lines, _, err := ledger.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, l := range lines {
		got = append(got, string(l.Kind)+" "+l.Item+" "+l.Action+" "+l.Outcome)
	}
	want := []string{
		"action service:model-proxy:older-build service:model-proxy:older-build/upgrade ok",
		"action sandboxes:dev-1 sandboxes:dev-1/delete failed",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("lines:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// A sandbox in Error can be deleted: not reversible, and the second question names the sandbox.
func TestItemActions_SandboxDelete(t *testing.T) {
	deleted := ""
	del := func(_ context.Context, name string, dry bool) (string, error) {
		if dry {
			return "sandbox " + name + ": Error", nil
		}
		deleted = name
		return "deleted " + name, nil
	}
	item := NeedsYou{ID: "sandboxes:dev-1", Kind: AttentionSandboxError, Row: "dev-1"}
	acts := ItemActions(item, ActionDeps{DeleteSandbox: del})
	if len(acts) != 1 || acts[0].ID != "sandboxes:dev-1/delete" || acts[0].Reversible ||
		acts[0].Label != "Delete sandbox dev-1" || !strings.Contains(acts[0].Undo, "dev-1") {
		t.Fatalf("actions = %+v", acts)
	}
	p, err := acts[0].Preview(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if out, err := acts[0].Apply(context.Background(), p.Digest); err != nil || deleted != "dev-1" || out != "deleted dev-1" {
		t.Errorf("apply = %q, %v; deleted %q", out, err, deleted)
	}
	if got := ItemActions(NeedsYou{ID: "sandboxes:x", Kind: AttentionSandboxError}, ActionDeps{DeleteSandbox: del}); len(got) != 0 {
		t.Errorf("a sandbox item with no name got %+v", got)
	}
	if got := ItemActions(item, ActionDeps{}); len(got) != 0 {
		t.Errorf("no runner, got %+v", got)
	}
}
