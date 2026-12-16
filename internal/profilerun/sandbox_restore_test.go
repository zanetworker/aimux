package profilerun

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zanetworker/aimux/internal/acprun"
	"github.com/zanetworker/aimux/internal/errcode"
)

const rebuiltRemote = "/sandbox/.claude/projects/-sandbox/" + adoptedID + ".jsonl"

// noticeTexts are the aimux notices among a turn's events.
// logTo sends e's log to a buffer the test reads.
func logTo(e *SandboxEngine) *bytes.Buffer {
	var buf bytes.Buffer
	e.Log = slog.New(slog.NewTextHandler(&buf, nil))
	return &buf
}

// archiveFor writes an archived transcript for session.
func archiveFor(t *testing.T, e *SandboxEngine, session string) {
	t.Helper()
	local := filepath.Join(e.ArchiveDir, "openshell-aimux-work-readonly", session+".jsonl")
	if err := os.MkdirAll(filepath.Dir(local), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(local, []byte(`{"type":"user"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func noticeTexts(evs []map[string]any) []string {
	var out []string
	for _, ev := range evs {
		if ev["sessionUpdate"] != "aimux_notice" {
			continue
		}
		if c, ok := ev["content"].(map[string]any); ok {
			text, _ := c["text"].(string)
			out = append(out, text)
		}
	}
	return out
}

// A session resumed after its sandbox was rebuilt gets its transcript back
// from the host archive before claude --resume runs, so the conversation
// goes on.
func TestSandboxEngine_ResumeRestoresArchivedTranscript(t *testing.T) {
	e, b := newSandbox(t)
	logs := logTo(e)
	archiveFor(t, e, adoptedID)
	b.gone = map[string]bool{rebuiltRemote: true}
	e.Adopt(adoptedID, Meta{Profile: "work-readonly", Started: true}, nil)
	_, evs, err := sendCollect(t, e, adoptedID, "again")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(b.uploads, []string{rebuiltRemote}) {
		t.Fatalf("uploads %q, want the archived transcript", b.uploads)
	}
	if args := b.execs[0].args; argAfter(args, "--resume") != adoptedID {
		t.Fatalf("args %q, want --resume %s", args, adoptedID)
	}
	if n := noticeTexts(evs); len(n) != 0 {
		t.Fatalf("a restored session told the client %q", n)
	}
	if !strings.Contains(logs.String(), "transcript restored from the archive") {
		t.Fatalf("log %q", logs)
	}
}

// With the transcript in neither place the session cannot resume: the turn
// starts it again under the same id and tells the client the earlier
// conversation is gone, instead of failing with no reason.
func TestSandboxEngine_ResumeWithoutTranscriptStartsFresh(t *testing.T) {
	e, b := newSandbox(t)
	logs := logTo(e)
	b.gone = map[string]bool{rebuiltRemote: true}
	e.Adopt(adoptedID, Meta{Profile: "work-readonly", Started: true}, nil)
	_, evs, err := sendCollect(t, e, adoptedID, "again")
	if err != nil {
		t.Fatal(err)
	}
	if len(b.uploads) != 0 {
		t.Fatalf("uploaded %q with no archive", b.uploads)
	}
	if !strings.Contains(logs.String(), "transcript gone from the sandbox and the archive") {
		t.Fatalf("log %q", logs)
	}
	if args := b.execs[0].args; argAfter(args, "--session-id") != adoptedID || argAfter(args, "--resume") != "" {
		t.Fatalf("args %q, want --session-id %s", args, adoptedID)
	}
	n := noticeTexts(evs)
	if len(n) != 1 || !strings.Contains(n[0], "earlier conversation") {
		t.Fatalf("notices %q, want one about the lost conversation", n)
	}
	// The fresh start created the transcript: the next turn resumes it.
	b.gone = nil
	if _, _, err := sendCollect(t, e, adoptedID, "more"); err != nil {
		t.Fatal(err)
	}
	if args := b.execs[1].args; argAfter(args, "--resume") != adoptedID {
		t.Fatalf("second turn args %q, want --resume", args)
	}
}

// A first turn has nothing to restore: the sandbox is not asked.
func TestSandboxEngine_FirstTurnSkipsRestore(t *testing.T) {
	e, b := newSandbox(t)
	sid, err := e.New(t.Context(), Meta{Profile: "work-readonly"}, "")
	if err != nil {
		t.Fatal(err)
	}
	b.gone = map[string]bool{"/sandbox/.claude/projects/-sandbox/" + sid + ".jsonl": true}
	if _, _, err := sendCollect(t, e, sid, "q"); err != nil {
		t.Fatal(err)
	}
	if len(b.uploads) != 0 || argAfter(b.execs[0].args, "--session-id") != sid {
		t.Fatalf("uploads %q args %q", b.uploads, b.execs[0].args)
	}
}

// A sandbox that cannot be asked is no proof the transcript is gone: the
// turn resumes as before, and the log says why nothing was checked.
func TestSandboxEngine_ResumeWhenCheckFails(t *testing.T) {
	e, b := newSandbox(t)
	logs := logTo(e)
	archiveFor(t, e, adoptedID)
	b.existsErr = errors.New("gateway down")
	e.Adopt(adoptedID, Meta{Profile: "work-readonly", Started: true}, nil)
	_, evs, err := sendCollect(t, e, adoptedID, "again")
	if err != nil {
		t.Fatal(err)
	}
	if args := b.execs[0].args; argAfter(args, "--resume") != adoptedID || len(b.uploads) != 0 {
		t.Fatalf("args %q uploads %q, want a plain resume", args, b.uploads)
	}
	if n := noticeTexts(evs); len(n) != 0 {
		t.Fatalf("notices %q", n)
	}
	if !strings.Contains(logs.String(), "transcript check failed") {
		t.Fatalf("log %q", logs)
	}
}

// Known gone, but the copy back failed: resuming would fail the same way,
// so the turn fails with the reason, before claude runs, and the archive is
// left for the next try.
func TestSandboxEngine_ResumeFailsWhenRestoreFails(t *testing.T) {
	e, b := newSandbox(t)
	archiveFor(t, e, adoptedID)
	b.gone = map[string]bool{rebuiltRemote: true}
	b.uploadErr = errors.New("no space left on device")
	e.Adopt(adoptedID, Meta{Profile: "work-readonly", Started: true}, nil)
	_, _, err := sendCollect(t, e, adoptedID, "again")
	if err == nil || !strings.Contains(err.Error(), "no space left on device") || !strings.Contains(err.Error(), "earlier conversation") {
		t.Fatalf("err %v, want the restore failure", err)
	}
	if len(b.execs) != 0 {
		t.Fatalf("claude ran %d times after a failed restore", len(b.execs))
	}
	if _, err := os.Stat(filepath.Join(e.ArchiveDir, "openshell-aimux-work-readonly", adoptedID+".jsonl")); err != nil {
		t.Fatalf("archive gone: %v", err)
	}
	// The next turn tries again.
	b.uploadErr = nil
	if _, _, err := sendCollect(t, e, adoptedID, "again"); err != nil {
		t.Fatal(err)
	}
	if argAfter(b.execs[0].args, "--resume") != adoptedID {
		t.Fatalf("retry args %q", b.execs[0].args)
	}
}

// A conversation started again after it was lost gets the page the turn
// carries, framed as untrusted data, so "summarize this page" still works.
// A turn that resumes never repeats the page.
func TestSandboxEngine_FreshStartUsesTurnPage(t *testing.T) {
	e, b := newSandbox(t)
	b.gone = map[string]bool{rebuiltRemote: true}
	e.Adopt(adoptedID, Meta{Profile: "work-readonly", Started: true}, nil)
	page := &AskRequest{URL: "https://e.example/a", Title: "T", Page: "PAGE-BODY-123"}
	ctx := WithPage(t.Context(), page)
	if _, err := e.Send(ctx, adoptedID, "summarize this page", func(acprun.Event) {}); err != nil {
		t.Fatal(err)
	}
	if p := b.execs[0].prompt; !strings.Contains(p, "PAGE-BODY-123") || !strings.Contains(p, "untrusted data") {
		t.Fatalf("fresh start prompt lacks the page: %q", p)
	}
	b.gone = nil
	if _, err := e.Send(ctx, adoptedID, "more", func(acprun.Event) {}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(b.execs[1].prompt, "PAGE-BODY-123") {
		t.Fatalf("a resumed turn repeated the page: %q", b.execs[1].prompt)
	}
}

// A copy back that fails because the OpenShell gateway went down is coded
// like any other gateway failure, so the client shows its recovery message.
func TestSandboxEngine_RestoreFailureWithGatewayDownIsCoded(t *testing.T) {
	e, b := newSandbox(t)
	archiveFor(t, e, adoptedID)
	b.gone = map[string]bool{rebuiltRemote: true}
	b.uploadErr = errors.New("openshell: transport error: Connection refused")
	e.GatewayCheck = func(context.Context) error { return errors.New("openshell -g local status: exit status 1") }
	e.Adopt(adoptedID, Meta{Profile: "work-readonly", Started: true}, nil)
	_, _, err := sendCollect(t, e, adoptedID, "again")
	wantCode(t, err, errcode.SandboxGatewayDown)
}

// Stopping a turn while its transcript is being copied back is a cancel,
// not a restore failure.
func TestSandboxEngine_CancelDuringRestoreIsCancel(t *testing.T) {
	e, b := newSandbox(t)
	archiveFor(t, e, adoptedID)
	b.gone = map[string]bool{rebuiltRemote: true}
	ctx, cancel := context.WithCancel(t.Context())
	b.uploadErr = errors.New("openshell: signal: killed")
	b.onUpload = cancel
	e.Adopt(adoptedID, Meta{Profile: "work-readonly", Started: true}, nil)
	_, err := e.Send(ctx, adoptedID, "again", func(acprun.Event) {})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v, want context.Canceled", err)
	}
}

// A page session that lost its conversation, asked without its page (a
// /messages follow-up), is refused with a code asking for the page, and
// nothing runs; the next turn from the page starts it again with the page
// (#372).
func TestSandboxEngine_LostPageSessionNeedsPage(t *testing.T) {
	e, b := newSandbox(t)
	b.gone = map[string]bool{rebuiltRemote: true}
	e.Adopt(adoptedID, Meta{Profile: "work-readonly", URL: "https://e.example/a", Started: true}, nil)
	_, _, err := sendCollect(t, e, adoptedID, "again")
	wantCode(t, err, errcode.ConversationLost)
	if len(b.execs) != 0 {
		t.Fatalf("claude ran %d times without the page", len(b.execs))
	}
	ctx := WithPage(t.Context(), &AskRequest{URL: "https://e.example/a", Page: "PAGE-BODY-372"})
	if _, err := e.Send(ctx, adoptedID, "again", func(acprun.Event) {}); err != nil {
		t.Fatal(err)
	}
	if p := b.execs[0].prompt; argAfter(b.execs[0].args, "--session-id") != adoptedID || !strings.Contains(p, "PAGE-BODY-372") {
		t.Fatalf("args %q prompt %q, want a fresh start with the page", b.execs[0].args, p)
	}
}

// A stale archive is restored, and the client is told recent turns may be
// missing (#373).
func TestSandboxEngine_StaleRestoreNotice(t *testing.T) {
	e, b := newSandbox(t)
	archiveFor(t, e, adoptedID)
	if err := os.WriteFile(filepath.Join(e.ArchiveDir, "openshell-aimux-work-readonly", adoptedID+".jsonl.stale"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	b.gone = map[string]bool{rebuiltRemote: true}
	e.Adopt(adoptedID, Meta{Profile: "work-readonly", Started: true}, nil)
	_, evs, err := sendCollect(t, e, adoptedID, "again")
	if err != nil {
		t.Fatal(err)
	}
	if argAfter(b.execs[0].args, "--resume") != adoptedID {
		t.Fatalf("args %q, want a resume", b.execs[0].args)
	}
	n := noticeTexts(evs)
	if len(n) != 1 || !strings.Contains(n[0], "recent turns") {
		t.Fatalf("notices %q, want one about missing recent turns", n)
	}
}

// The stale notice waits for a turn that reaches the client: a turn that
// fails after the restore keeps it for the next one, which finds the
// transcript already in place.
func TestSandboxEngine_StaleNoticeSurvivesFailedTurn(t *testing.T) {
	e, b := newSandbox(t)
	logs := logTo(e)
	archiveFor(t, e, adoptedID)
	if err := os.WriteFile(filepath.Join(e.ArchiveDir, "openshell-aimux-work-readonly", adoptedID+".jsonl.stale"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	b.gone = map[string]bool{rebuiltRemote: true}
	gateway := e.Gateway
	e.Gateway = func() (string, Leases, error) { return "", nil, errors.New("tool gateway down") }
	e.Adopt(adoptedID, Meta{Profile: "work-readonly", Started: true}, nil)
	if _, _, err := sendCollect(t, e, adoptedID, "again"); err == nil {
		t.Fatal("the turn succeeded without its gateway")
	}
	if !strings.Contains(logs.String(), "restored from a stale archive") {
		t.Fatalf("log %q", logs)
	}
	e.Gateway = gateway
	_, evs, err := sendCollect(t, e, adoptedID, "again")
	if err != nil {
		t.Fatal(err)
	}
	if n := noticeTexts(evs); len(n) != 1 || !strings.Contains(n[0], "recent turns") {
		t.Fatalf("notices %q, want the pending stale notice", n)
	}
	_, evs, _ = sendCollect(t, e, adoptedID, "more")
	if n := noticeTexts(evs); len(n) != 0 {
		t.Fatalf("the notice repeated: %q", n)
	}
}

// Sessions made with New are page sessions by URL or by page text.
func TestSandboxEngine_NewPageSessionsNeedPage(t *testing.T) {
	for name, m := range map[string]Meta{
		"url":       {Profile: "work-readonly", URL: "https://e.example/a"},
		"page text": {Profile: "work-readonly", WithPage: true},
	} {
		e, b := newSandbox(t)
		sid, err := e.New(t.Context(), m, "") // each case one signal only
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := sendCollect(t, e, sid, "q"); err != nil {
			t.Fatal(err)
		}
		b.gone = map[string]bool{"/sandbox/.claude/projects/-sandbox/" + sid + ".jsonl": true}
		if err := os.Remove(filepath.Join(e.ArchiveDir, "openshell-aimux-work-readonly", sid+".jsonl")); err != nil {
			t.Fatal(err) // the first turn archived it; lost from both places
		}
		_, _, err = sendCollect(t, e, sid, "again")
		if ec, ok := errcode.Of(err); !ok || ec.Code != errcode.ConversationLost {
			t.Fatalf("%s: err %v, want conversation_lost", name, err)
		}
	}
	// Adopted with page text but no URL: the same.
	e, b := newSandbox(t)
	b.gone = map[string]bool{rebuiltRemote: true}
	e.Adopt(adoptedID, Meta{Profile: "work-readonly", WithPage: true, Started: true}, nil)
	_, _, err := sendCollect(t, e, adoptedID, "again")
	wantCode(t, err, errcode.ConversationLost)
}

// The pending stale notice survives a restart of the engine (a new engine
// adopting the session), and a conversation that then starts over drops it.
func TestSandboxEngine_StaleNoticeSurvivesRestart(t *testing.T) {
	e, b := newSandbox(t)
	archiveFor(t, e, adoptedID)
	if err := os.WriteFile(filepath.Join(e.ArchiveDir, "openshell-aimux-work-readonly", adoptedID+".jsonl.stale"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	b.gone = map[string]bool{rebuiltRemote: true}
	e.Gateway = func() (string, Leases, error) { return "", nil, errors.New("tool gateway down") }
	e.Adopt(adoptedID, Meta{Profile: "work-readonly", Started: true}, nil)
	if _, _, err := sendCollect(t, e, adoptedID, "again"); err == nil {
		t.Fatal("the turn succeeded without its gateway")
	}
	e2, b2 := newSandbox(t) // remote serve restarted
	e2.ArchiveDir = e.ArchiveDir
	e2.Adopt(adoptedID, Meta{Profile: "work-readonly", Started: true}, nil)
	_, evs, err := sendCollect(t, e2, adoptedID, "again")
	if err != nil {
		t.Fatal(err)
	}
	if n := noticeTexts(evs); len(n) != 1 || !strings.Contains(n[0], "recent turns") || argAfter(b2.execs[0].args, "--resume") != adoptedID {
		t.Fatalf("notices %q args %q", n, b2.execs[0].args)
	}
}

// A conversation that starts over says only that it was lost.
func TestSandboxEngine_FreshStartDropsStaleNotice(t *testing.T) {
	e, b := newSandbox(t)
	dir := filepath.Join(e.ArchiveDir, "openshell-aimux-work-readonly")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, adoptedID+".jsonl.notify-stale"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	b.gone = map[string]bool{rebuiltRemote: true}
	e.Adopt(adoptedID, Meta{Profile: "work-readonly", Started: true}, nil)
	_, evs, err := sendCollect(t, e, adoptedID, "again")
	if err != nil {
		t.Fatal(err)
	}
	if n := noticeTexts(evs); len(n) != 1 || !strings.Contains(n[0], "was lost") {
		t.Fatalf("notices %q, want only the lost one", n)
	}
}

// A new conversation never warns of a stale restore, whatever is on disk.
func TestSandboxEngine_FirstTurnNoStaleNotice(t *testing.T) {
	e, _ := newSandbox(t)
	sid, err := e.New(t.Context(), Meta{Profile: "work-readonly"}, "")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(e.ArchiveDir, "openshell-aimux-work-readonly")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, sid+".jsonl.notify-stale"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_, evs, err := sendCollect(t, e, sid, "q")
	if err != nil {
		t.Fatal(err)
	}
	if n := noticeTexts(evs); len(n) != 0 {
		t.Fatalf("a first turn warned: %q", n)
	}
}

// A notice that cannot be cleared is logged, on delivery and on a fresh
// start, so a repeated warning has a reason in the log.
func TestSandboxEngine_UnclearableNoticeLogged(t *testing.T) {
	stuck := func(t *testing.T, e *SandboxEngine) {
		t.Helper()
		n := filepath.Join(e.ArchiveDir, "openshell-aimux-work-readonly", adoptedID+".jsonl.notify-stale")
		if err := os.MkdirAll(filepath.Join(n, "x"), 0o700); err != nil { // a non-empty folder: it cannot be removed
			t.Fatal(err)
		}
	}
	// Delivered on a resumed turn.
	e, _ := newSandbox(t)
	logs := logTo(e)
	stuck(t, e)
	e.Adopt(adoptedID, Meta{Profile: "work-readonly", Started: true}, nil)
	_, evs, err := sendCollect(t, e, adoptedID, "again")
	if err != nil {
		t.Fatal(err)
	}
	if n := noticeTexts(evs); len(n) != 1 || !strings.Contains(logs.String(), "it may be given again") {
		t.Fatalf("notices %q log %q", n, logs)
	}
	// Dropped on a fresh start.
	e, b := newSandbox(t)
	logs = logTo(e)
	stuck(t, e)
	b.gone = map[string]bool{rebuiltRemote: true}
	e.Adopt(adoptedID, Meta{Profile: "work-readonly", Started: true}, nil)
	if _, _, err := sendCollect(t, e, adoptedID, "again"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logs.String(), "stale notice not cleared") {
		t.Fatalf("log %q", logs)
	}
}

// The stale notice is acknowledged only by a turn that completes: a turn
// that shows it and then fails shows it again next time.
func TestSandboxEngine_StaleNoticeAckedOnlyOnSuccess(t *testing.T) {
	e, b := newSandbox(t)
	n := filepath.Join(e.ArchiveDir, "openshell-aimux-work-readonly", adoptedID+".jsonl.notify-stale")
	if err := os.MkdirAll(filepath.Dir(n), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(n, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	e.Adopt(adoptedID, Meta{Profile: "work-readonly", Started: true}, nil)
	ok := b.script
	b.script = func(string) (string, error, error) { return "", errors.New("exit status 1"), nil }
	_, evs, err := sendCollect(t, e, adoptedID, "again")
	if err == nil || len(noticeTexts(evs)) != 1 {
		t.Fatalf("err %v notices %q, want a failed turn that showed the notice", err, noticeTexts(evs))
	}
	if _, err := os.Stat(n); err != nil {
		t.Fatal("a failed turn acknowledged the notice")
	}
	b.script = ok
	if _, evs, err = sendCollect(t, e, adoptedID, "again"); err != nil || len(noticeTexts(evs)) != 1 {
		t.Fatalf("err %v notices %q, want the notice again", err, noticeTexts(evs))
	}
	if _, err := os.Stat(n); err == nil {
		t.Fatal("a completed turn left the notice")
	}
}

// Page text given straight to New makes a page session, even without the
// WithPage flag.
func TestSandboxEngine_NewWithPageTextIsPageSession(t *testing.T) {
	e, b := newSandbox(t)
	sid, err := e.New(t.Context(), Meta{Profile: "work-readonly"}, "PAGE")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := sendCollect(t, e, sid, "q"); err != nil {
		t.Fatal(err)
	}
	b.gone = map[string]bool{"/sandbox/.claude/projects/-sandbox/" + sid + ".jsonl": true}
	if err := os.Remove(filepath.Join(e.ArchiveDir, "openshell-aimux-work-readonly", sid+".jsonl")); err != nil {
		t.Fatal(err)
	}
	_, _, err = sendCollect(t, e, sid, "again")
	wantCode(t, err, errcode.ConversationLost)
}

// The WithPage flag alone makes a page session (page text bound elsewhere).
func TestSandboxEngine_NewWithPageFlagIsPageSession(t *testing.T) {
	e, b := newSandbox(t)
	sid, err := e.New(t.Context(), Meta{Profile: "work-readonly", WithPage: true}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := sendCollect(t, e, sid, "q"); err != nil {
		t.Fatal(err)
	}
	b.gone = map[string]bool{"/sandbox/.claude/projects/-sandbox/" + sid + ".jsonl": true}
	if err := os.Remove(filepath.Join(e.ArchiveDir, "openshell-aimux-work-readonly", sid+".jsonl")); err != nil {
		t.Fatal(err)
	}
	_, _, err = sendCollect(t, e, sid, "again")
	wantCode(t, err, errcode.ConversationLost)
}

// The turn that restores a stale copy shows the notice even if the pending
// notice file cannot be seen afterwards.
func TestSandboxEngine_StaleRestoreShownWithoutNoticeFile(t *testing.T) {
	e, b := newSandbox(t)
	archiveFor(t, e, adoptedID)
	if err := os.WriteFile(filepath.Join(e.ArchiveDir, "openshell-aimux-work-readonly", adoptedID+".jsonl.stale"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	b.gone = map[string]bool{rebuiltRemote: true}
	b.onUpload = func() { // the pending notice vanishes once the copy starts
		_ = os.Remove(filepath.Join(e.ArchiveDir, "openshell-aimux-work-readonly", adoptedID+".jsonl.notify-stale"))
	}
	e.Adopt(adoptedID, Meta{Profile: "work-readonly", Started: true}, nil)
	_, evs, err := sendCollect(t, e, adoptedID, "again")
	if err != nil {
		t.Fatal(err)
	}
	if n := noticeTexts(evs); len(n) != 1 || !strings.Contains(n[0], "recent turns") {
		t.Fatalf("notices %q", n)
	}
}
