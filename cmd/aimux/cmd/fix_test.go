package cmd

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/ledger"
)

type fixState struct {
	build, to string
	moved     bool
	fail      bool
}

func (s *fixState) deps() controller.ActionDeps {
	return controller.ActionDeps{
		Upgrade: func(_ context.Context, svc string, dry bool) (string, error) {
			if dry {
				return svc + ": " + s.build + " -> " + s.to, nil
			}
			if s.fail {
				return "", errors.New("did not come up")
			}
			s.build = s.to
			return svc + ": upgraded to " + s.to, nil
		},
		Move: func(_ context.Context, svc string, dry bool) (string, error) {
			if dry {
				return svc + ": job would be moved", nil
			}
			s.moved = true
			return svc + ": job moved", nil
		},
	}
}

func fixOverview() controller.Overview {
	return controller.Overview{NeedsYou: []controller.NeedsYou{
		{ID: "service:model-proxy:older-build", Kind: controller.AttentionOlderBuild, Service: "model-proxy"},
		{ID: "service:collector:former-label", Kind: controller.AttentionFormerLabel, Service: "collector"},
	}}
}

func runFixWith(t *testing.T, s *fixState, id string, yes bool, answers string) (string, []ledger.Line, error) {
	t.Helper()
	dir := t.TempDir()
	var out bytes.Buffer
	err := runFix(context.Background(), fixOverview(), id, s.deps(), yes, bufio.NewReader(strings.NewReader(answers)), &out, dir, time.Now)
	lines, _, rerr := ledger.ReadDir(dir)
	if rerr != nil {
		t.Fatal(rerr)
	}
	return out.String(), lines, err
}

func TestRunFix_PreviewAskApplyRecord(t *testing.T) {
	s := &fixState{build: "450", to: "457"}
	out, lines, err := runFixWith(t, s, "service:model-proxy:older-build", false, "y\ny\n")
	if err != nil || s.build != "457" {
		t.Fatalf("err %v, build %s", err, s.build)
	}
	for _, want := range []string{"Upgrade model-proxy to this build", "model-proxy: 450 -> 457", "Apply? [y/N]",
		"cannot be undone: the service stays on this build", "model-proxy: upgraded to 457"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if len(lines) != 1 || lines[0].Kind != ledger.KindAction || lines[0].Outcome != ledger.OutcomeOK ||
		lines[0].Action != "service:model-proxy:older-build/upgrade" {
		t.Errorf("ledger lines = %+v", lines)
	}
}

func TestRunFix_NoMeansNothingChanges(t *testing.T) {
	s := &fixState{build: "450", to: "457"}
	out, lines, err := runFixWith(t, s, "service:model-proxy:older-build", false, "n\n")
	if !errors.Is(err, errFixDeclined) || s.build != "450" || len(lines) != 0 || !strings.Contains(out, "450 -> 457") {
		t.Errorf("err %v, build %s, lines %d, out %q", err, s.build, len(lines), out)
	}
}

// An action that cannot be undone is asked twice, the second time naming what cannot be undone.
func TestRunFix_IrreversibleAskedTwice(t *testing.T) {
	s := &fixState{}
	out, _, err := runFixWith(t, s, "service:collector:former-label", false, "y\nn\n")
	if !errors.Is(err, errFixDeclined) || s.moved {
		t.Fatalf("after yes then no: err %v, moved %v", err, s.moved)
	}
	if !strings.Contains(out, "cannot be undone: the job is not moved back to its old name") {
		t.Errorf("second question does not name what cannot be undone:\n%s", out)
	}
	if _, _, err := runFixWith(t, s, "service:collector:former-label", false, "y\ny\n"); err != nil || !s.moved {
		t.Errorf("after yes, yes: err %v, moved %v", err, s.moved)
	}
}

// --yes answers for the owner; nothing is asked.
func TestRunFix_YesAsksNothing(t *testing.T) {
	s := &fixState{}
	out, lines, err := runFixWith(t, s, "service:collector:former-label/move", true, "")
	if err != nil || !s.moved || strings.Contains(out, "[y/N]") || len(lines) != 1 {
		t.Errorf("err %v, moved %v, lines %d, out %q", err, s.moved, len(lines), out)
	}
}

func TestRunFix_FailureIsRecordedAndReturned(t *testing.T) {
	s := &fixState{build: "450", to: "457", fail: true}
	_, lines, err := runFixWith(t, s, "service:model-proxy:older-build", true, "")
	if err == nil || !strings.Contains(err.Error(), "did not come up") {
		t.Errorf("err = %v", err)
	}
	if len(lines) != 1 || lines[0].Outcome != "failed" {
		t.Errorf("ledger lines = %+v, want one failed", lines)
	}
}

func TestRunFix_UnknownIDNamesTheActions(t *testing.T) {
	_, lines, err := runFixWith(t, &fixState{}, "nope", true, "")
	if err == nil || !strings.Contains(err.Error(), "service:collector:former-label/move") || len(lines) != 0 {
		t.Errorf("err = %v, lines %d", err, len(lines))
	}
}

// A preview that fails is shown with what the command said, and nothing is recorded: nothing was done.
func TestRunFix_FailedPreviewNotRecorded(t *testing.T) {
	dir := t.TempDir()
	deps := controller.ActionDeps{Upgrade: func(context.Context, string, bool) (string, error) {
		return "model-proxy: its job is not installed", errors.New("launchctl failed")
	}}
	var out bytes.Buffer
	err := runFix(context.Background(), fixOverview(), "service:model-proxy:older-build", deps, true, bufio.NewReader(strings.NewReader("")), &out, dir, time.Now)
	lines, _, _ := ledger.ReadDir(dir)
	if !errors.Is(err, controller.ErrPreviewFailed) || len(lines) != 0 || !strings.Contains(out.String(), "its job is not installed") {
		t.Errorf("err %v, lines %d, out %q", err, len(lines), out.String())
	}
}

// When the ledger line cannot be written, the action stands and the owner is told it was not recorded.
func TestRunFix_LedgerFailureIsSaid(t *testing.T) {
	notADir := t.TempDir() + "/file"
	if err := os.WriteFile(notADir, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &fixState{}
	var out bytes.Buffer
	err := runFix(context.Background(), fixOverview(), "service:collector:former-label", s.deps(), true, bufio.NewReader(strings.NewReader("")), &out, notADir, time.Now)
	if !s.moved || err == nil || !strings.Contains(err.Error(), "not recorded") {
		t.Errorf("moved %v, err %v", s.moved, err)
	}
}

// The real runners, as the System overview uses them, over a fresh home: a dry run says what it would do and
// changes nothing; a service in no part cannot be moved.
func TestActionRunners_DryRunsOverAFreshHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	deps := ActionRunners(home, "v0.14.0-1-gabc")
	// No launchd job in a fresh home: the dry run says why it cannot upgrade, and that is an error.
	text, err := deps.Upgrade(context.Background(), "collector", true)
	if err == nil || !strings.Contains(text, "dry run") || !strings.Contains(text, "collector: it has no launchd job") {
		t.Errorf("upgrade dry run = %q, %v", text, err)
	}
	if entries, _ := os.ReadDir(home + "/.aimux/services"); len(entries) != 0 {
		t.Errorf("a dry run wrote %d service folders", len(entries))
	}
	if _, err := deps.Move(context.Background(), "collector", true); err != nil {
		t.Errorf("move dry run: %v", err)
	}
	if _, err := deps.Move(context.Background(), "nope", true); err == nil || !strings.Contains(err.Error(), "no part") {
		t.Errorf("move of a service in no part: %v", err)
	}
}

// An action that failed and could not be recorded says both.
func TestRunFix_FailureAndLedgerFailureSaysBoth(t *testing.T) {
	notADir := t.TempDir() + "/file"
	if err := os.WriteFile(notADir, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &fixState{build: "450", to: "457", fail: true}
	var out bytes.Buffer
	err := runFix(context.Background(), fixOverview(), "service:model-proxy:older-build", s.deps(), true, bufio.NewReader(strings.NewReader("")), &out, notADir, time.Now)
	if err == nil || !strings.Contains(err.Error(), "did not come up") || !strings.Contains(err.Error(), "not recorded") {
		t.Errorf("err = %v; want the failure and that it was not recorded", err)
	}
}

// The sandbox deleter previews from the sandboxes as listed now, naming the gateway and the sandbox's id: a
// sandbox that changed state, went, was recreated under its name, or a gateway switched makes the preview
// differ and the delete is refused. Only a sandbox still in Error is deleted, on the gateway it was listed on.
func TestSandboxDeleter(t *testing.T) {
	list := []controller.SandboxState{
		{Name: "dev-1", Phase: "Error", ID: "id-1", Gateway: "local", Endpoint: "http://127.0.0.1:8090"},
		{Name: "dev-2", Phase: "Deleting", ID: "id-2", Gateway: "local"},
		{Name: "dev-3", Phase: "Ready", ID: "id-3", Gateway: "local"},
	}
	var deleted []string
	run := sandboxDeleter(func() ([]controller.SandboxState, error) { return list, nil },
		func(_ context.Context, gateway, name string) error {
			deleted = append(deleted, gateway+"/"+name)
			return nil
		})
	ctx := context.Background()
	text, err := run(ctx, "dev-1", true)
	if err != nil || text != "sandbox dev-1 (id-1) on gateway local (http://127.0.0.1:8090) is in Error\nopenshell -g local sandbox delete dev-1" || len(deleted) != 0 {
		t.Errorf("preview = %q, %v; deleted %v", text, err, deleted)
	}
	for name, want := range map[string]string{"dev-2": "already being deleted", "dev-3": "no longer in Error (Ready)", "gone": "no sandbox named gone"} {
		if _, err := run(ctx, name, true); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", name, err, want)
		}
	}
	// Recreated under its name: same text but for the id, so an old preview no longer matches.
	list[0].ID = "id-9"
	if again, _ := run(ctx, "dev-1", true); again == text {
		t.Errorf("a recreated sandbox previews the same: %q", again)
	}
	if out, err := run(ctx, "dev-1", false); err != nil || out != "deleted sandbox dev-1 on gateway local" || strings.Join(deleted, ",") != "local/dev-1" {
		t.Errorf("apply = %q, %v; deleted %v", out, err, deleted)
	}
	// An openshell that gives no ids (an older one, listed from its table) cannot be told apart from a
	// sandbox recreated under the name: no delete, and how to do it by hand.
	noIDs := sandboxDeleter(func() ([]controller.SandboxState, error) {
		return []controller.SandboxState{{Name: "dev-1", Phase: "Error", Gateway: "local"}}, nil
	}, nil)
	if _, err := noIDs(ctx, "dev-1", true); err == nil || !strings.Contains(err.Error(), "openshell -g local sandbox delete dev-1") {
		t.Errorf("without ids: %v", err)
	}
	unreachable := sandboxDeleter(func() ([]controller.SandboxState, error) { return nil, errors.New("gateway not answering") }, nil)
	if _, err := unreachable(ctx, "dev-1", true); err == nil || !strings.Contains(err.Error(), "gateway not answering") {
		t.Errorf("an unreachable gateway is not a missing sandbox: %v", err)
	}
	failing := sandboxDeleter(func() ([]controller.SandboxState, error) { return list, nil },
		func(context.Context, string, string) error { return errors.New("gateway down") })
	if _, err := failing(ctx, "dev-1", false); err == nil || !strings.Contains(err.Error(), "gateway down") {
		t.Errorf("failed delete: %v", err)
	}
}

func TestParseSandboxesJSON(t *testing.T) {
	data := `{"next_page_token":"","sandboxes":[{"id":"6023a731","name":"wingman-work","phase":"Error","created_at":"2026-11-10 11:10:34","labels":{}},
		{"id":"77","name":"ops-agent","phase":"Ready"}]}`
	got, err := parseSandboxesJSON([]byte(data), "local")
	want := []controller.SandboxState{{Name: "wingman-work", Phase: "Error", ID: "6023a731", Gateway: "local"}, {Name: "ops-agent", Phase: "Ready", ID: "77", Gateway: "local"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, %v", got, err)
	}
	if _, err := parseSandboxesJSON([]byte("not json"), "local"); err == nil {
		t.Error("bad JSON parsed")
	}
}

func TestActiveGateway(t *testing.T) {
	list := "  NAME           ENDPOINT                 TYPE    SOURCE  AUTH\n* local          http://127.0.0.1:8090    local   user    plaintext\n  remote-1       https://x                remote  user    oidc\n"
	if name, endpoint := activeGateway(list); name != "local" || endpoint != "http://127.0.0.1:8090" {
		t.Errorf("active = %q %q, want local http://127.0.0.1:8090", name, endpoint)
	}
	if name, endpoint := activeGateway("* only\n"); name != "only" || endpoint != "" {
		t.Errorf("a line with a name and no endpoint = %q %q", name, endpoint)
	}
	if name, _ := activeGateway("  NAME  ENDPOINT\n  a  http://x\n*\n"); name != "" {
		t.Errorf("none marked: %q, want empty", name)
	}
}

// An aimux older than a service does not "upgrade" it to its own older build.
func TestOlderTarget(t *testing.T) {
	for _, c := range []struct {
		from, to string
		older    bool
	}{
		{"v0.14.0-558-gabc", "v0.14.0-599-gdef", false},
		{"v0.14.0-599-gdef", "v0.14.0-558-gabc", true},
		{"", "v0.14.0-599-gdef", false},
		{"v0.14.0-599-gdef", "v0.14.0-599-gdef", false},
	} {
		got := olderTarget([]controller.UpgradeResult{{Name: "collector", From: c.from, To: c.to}})
		if (got != "") != c.older {
			t.Errorf("%s -> %s: %q, want older=%v", c.from, c.to, got, c.older)
		}
	}
}

// The downgrade check comes before anything is changed: the runner's dry run is checked first.
func TestUpgradeRunner_ChecksBeforeChanging(t *testing.T) {
	var calls []bool
	run := checkedUpgrade(func(_ context.Context, _ string, dry bool) ([]controller.UpgradeResult, string, error) {
		calls = append(calls, dry)
		return []controller.UpgradeResult{{Name: "collector", From: "v0.14.0-599-gdef", To: "v0.14.0-558-gabc"}}, "table", nil
	})
	if _, err := run(context.Background(), "collector", false); err == nil || !strings.Contains(err.Error(), "newer than this aimux") {
		t.Errorf("err = %v", err)
	}
	if len(calls) != 1 || !calls[0] {
		t.Errorf("calls (dry?) = %v; want one dry run and no real one", calls)
	}
}
