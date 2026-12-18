package sandboxlaunch

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// localSandbox runs the command after "--" on this machine, as openshell
// runs it in the sandbox: the scripts are tested by running them.
func localSandbox(t *testing.T) Runner {
	return func(ctx context.Context, stdin io.Reader, argv ...string) (io.ReadCloser, error) {
		i := slices.Index(argv, "--")
		if i < 0 {
			t.Fatalf("no -- in %q", argv)
		}
		cmd := exec.CommandContext(ctx, argv[i+1], argv[i+2:]...) //nolint:gosec // G204: the backend's own argv
		cmd.Stdin = stdin
		out, err := cmd.Output()
		if err != nil {
			code := -1
			var ee *exec.ExitError
			if errors.As(err, &ee) {
				code = ee.ExitCode()
			}
			return &fakeOut{Reader: strings.NewReader(string(out)), err: &CommandError{Name: "sh", Err: err, Code: code}}, nil
		}
		return &fakeOut{Reader: strings.NewReader(string(out))}, nil
	}
}

func localCLI(t *testing.T) Backend {
	return NewCLIBackend(localSandbox(t), t.TempDir())
}

// Exists answers from what the check prints, so openshell failing (it
// exits 1 for a sandbox that is gone or not Ready) is an error, never
// "absent".
func TestCLIExists(t *testing.T) {
	dir := t.TempDir()
	present := filepath.Join(dir, "a.jsonl")
	if err := os.WriteFile(present, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	b := localCLI(t)
	if ok, err := b.Exists(context.Background(), "aimux-x", present); !ok || err != nil {
		t.Fatalf("present: %v %v", ok, err)
	}
	if ok, err := b.Exists(context.Background(), "aimux-x", filepath.Join(dir, "gone.jsonl")); ok || err != nil {
		t.Fatalf("absent: %v %v", ok, err)
	}

	for name, tc := range map[string]struct {
		out string
		err error
	}{
		"openshell exit 1": {"", &CommandError{Name: "openshell", Err: errExit, Code: 1}},
		"no exit":          {"", errors.New("boom")},
		"garbled":          {"maybe\n", nil},
	} {
		f := &fakeRunner{respond: func([]string) (string, error) { return tc.out, tc.err }}
		if ok, err := newTestCLI(f, t.TempDir()).Exists(context.Background(), "aimux-x", "/sandbox/a.jsonl"); ok || err == nil {
			t.Errorf("%s: Exists = %v, %v; want an error", name, ok, err)
		}
	}

	f := &fakeRunner{respond: func([]string) (string, error) { return "", nil }}
	fb := newTestCLI(f, t.TempDir())
	if _, err := fb.Exists(context.Background(), "aimux-x", "relative"); err == nil {
		t.Fatal("a relative path was accepted")
	}
	if _, err := fb.Exists(context.Background(), "-g", "/a"); err == nil {
		t.Fatal("a flag-like sandbox was accepted")
	}
	if len(f.calls) != 0 {
		t.Fatalf("ran %q for a rejected call", f.calls)
	}
}

// Upload writes the file 0600, creating its folder, never replaces a file
// already there, and leaves no temporary file when the write fails.
func TestCLIUpload(t *testing.T) {
	src := filepath.Join(t.TempDir(), "s.jsonl")
	if err := os.WriteFile(src, []byte("line1\nline2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	b := localCLI(t)
	dir := t.TempDir()
	dst := filepath.Join(dir, "p", "a.jsonl")
	if err := b.Upload(context.Background(), "aimux-x", src, dst); err != nil {
		t.Fatalf("Upload: %v", err)
	}
	got, err := os.ReadFile(dst) //nolint:gosec // G304: test temp dir
	if err != nil || string(got) != "line1\nline2\n" {
		t.Fatalf("content %q %v", got, err)
	}
	if st, _ := os.Stat(dst); st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v, want 0600", st.Mode().Perm())
	}

	// A file already there is kept.
	if err := os.WriteFile(dst, []byte("live"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = b.Upload(context.Background(), "aimux-x", src, dst)
	if got, _ := os.ReadFile(dst); string(got) != "live" { //nolint:gosec // G304: test temp dir
		t.Fatalf("an existing file was replaced: %q", got)
	}
	if entries, _ := os.ReadDir(filepath.Dir(dst)); len(entries) != 1 {
		t.Fatalf("left files behind: %v", entries)
	}

	if os.Geteuid() == 0 {
		t.Log("root writes into a read-only folder: the failed-write case is skipped")
	} else {
		uploadIntoReadOnly(t, b, src)
	}

	for name, tc := range map[string][3]string{
		"relative remote": {"aimux-x", src, "a.jsonl"},
		"flag sandbox":    {"-g", src, "/a"},
		"missing local":   {"aimux-x", filepath.Join(t.TempDir(), "nope"), "/a"},
	} {
		f := &fakeRunner{respond: func([]string) (string, error) { return "", nil }}
		if err := newTestCLI(f, t.TempDir()).Upload(context.Background(), tc[0], tc[1], tc[2]); err == nil || len(f.calls) != 0 {
			t.Errorf("%s: err %v, calls %q", name, err, f.calls)
		}
	}
}

// rsBackend is a sandbox holding the files in have.
type rsBackend struct {
	recBackend
	have      map[string][]byte
	existsErr error
	uploadErr error
	uploads   []string
}

func (r *rsBackend) Exists(_ context.Context, _, remote string) (bool, error) {
	_, ok := r.have[remote]
	return ok, r.existsErr
}

func (r *rsBackend) Upload(_ context.Context, _, local, remote string) error {
	b, err := os.ReadFile(local) //nolint:gosec // G304: test temp dir
	if err != nil {
		return err
	}
	if r.uploadErr != nil {
		return r.uploadErr
	}
	r.uploads = append(r.uploads, remote)
	r.have[remote] = b
	return nil
}

func TestRestore(t *testing.T) {
	remote := "/sandbox/.claude/projects/-sandbox/" + sid + ".jsonl"
	archived := func(t *testing.T) string {
		dir := t.TempDir()
		p := filepath.Join(dir, "openshell-aimux-work-readonly", sid+".jsonl")
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("{\"type\":\"user\"}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return dir
	}

	// In the sandbox already: nothing is copied, even with an archive.
	b := &rsBackend{have: map[string][]byte{remote: []byte("live")}}
	got, err := Restore(context.Background(), b, "aimux-work-readonly", sid, archived(t), nil)
	if err != nil || got != TranscriptPresent || len(b.uploads) != 0 || string(b.have[remote]) != "live" {
		t.Fatalf("present: %v %v uploads %q", got, err, b.uploads)
	}

	// Gone from a rebuilt sandbox, kept in the archive: copied back.
	b = &rsBackend{have: map[string][]byte{}}
	got, err = Restore(context.Background(), b, "aimux-work-readonly", sid, archived(t), nil)
	if err != nil || got != TranscriptRestored || !slices.Equal(b.uploads, []string{remote}) || string(b.have[remote]) != "{\"type\":\"user\"}\n" {
		t.Fatalf("restored: %v %v uploads %q", got, err, b.uploads)
	}

	// Gone from both.
	b = &rsBackend{have: map[string][]byte{}}
	got, err = Restore(context.Background(), b, "aimux-work-readonly", sid, t.TempDir(), nil)
	if err != nil || got != TranscriptMissing || len(b.uploads) != 0 {
		t.Fatalf("missing: %v %v uploads %q", got, err, b.uploads)
	}
	// No archive folder configured counts as no archive.
	got, err = Restore(context.Background(), b, "aimux-work-readonly", sid, "", nil)
	if err != nil || got != TranscriptMissing {
		t.Fatalf("no archive dir: %v %v", got, err)
	}

	// The sandbox cannot be asked: an error, nothing copied.
	b = &rsBackend{have: map[string][]byte{}, existsErr: errors.New("gateway down")}
	if _, err = Restore(context.Background(), b, "aimux-work-readonly", sid, archived(t), nil); !errors.Is(err, ErrTranscriptUnchecked) || len(b.uploads) != 0 {
		t.Fatalf("exists error: %v uploads %q", err, b.uploads)
	}

	// Known missing but the copy back failed: an error that is not "unchecked".
	b = &rsBackend{have: map[string][]byte{}, uploadErr: errors.New("disk full")}
	if _, err = Restore(context.Background(), b, "aimux-work-readonly", sid, archived(t), nil); err == nil || errors.Is(err, ErrTranscriptUnchecked) {
		t.Fatalf("upload error: %v", err)
	}

	// Names that could escape the folders are refused before anything runs.
	b = &rsBackend{have: map[string][]byte{}}
	if _, err = Restore(context.Background(), b, "aimux-work-readonly", "../x", archived(t), nil); err == nil {
		t.Fatal("a non-UUID session was accepted")
	}
	if _, err = Restore(context.Background(), b, "../evil", sid, archived(t), nil); err == nil {
		t.Fatal("a sandbox name with a path was accepted")
	}
}

// uploadIntoReadOnly: a folder the upload cannot write is an error and
// leaves nothing behind.
func uploadIntoReadOnly(t *testing.T, b Backend, src string) {
	t.Helper()
	ro := filepath.Join(t.TempDir(), "ro")
	if err := os.Mkdir(ro, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(ro, 0o700) }) //nolint:gosec // G302: a test folder made writable again so TempDir can remove it
	if err := b.Upload(context.Background(), "aimux-x", src, filepath.Join(ro, "a.jsonl")); err == nil {
		t.Fatal("a failed write succeeded")
	}
	if entries, _ := os.ReadDir(ro); len(entries) != 0 {
		t.Fatalf("a failed write left %v", entries)
	}

}

// verify runs only when a copy is about to go in, and its refusal stops it.
func TestRestore_VerifiesBeforeUpload(t *testing.T) {
	remote := "/sandbox/.claude/projects/-sandbox/" + sid + ".jsonl"
	dir := t.TempDir()
	p := filepath.Join(dir, "openshell-aimux-work-readonly", sid+".jsonl")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	calls := 0
	refuse := func(context.Context) error { calls++; return errors.New("not ours") }

	b := &rsBackend{have: map[string][]byte{remote: []byte("live")}}
	if got, err := Restore(context.Background(), b, "aimux-work-readonly", sid, dir, refuse); err != nil || got != TranscriptPresent || calls != 0 {
		t.Fatalf("present: %v %v calls %d", got, err, calls)
	}
	b = &rsBackend{have: map[string][]byte{}}
	if got, err := Restore(context.Background(), b, "aimux-work-readonly", sid, t.TempDir(), refuse); err != nil || got != TranscriptMissing || calls != 0 {
		t.Fatalf("missing: %v %v calls %d", got, err, calls)
	}
	if _, err := Restore(context.Background(), b, "aimux-work-readonly", sid, dir, refuse); err == nil || calls != 1 || len(b.uploads) != 0 {
		t.Fatalf("refused: %v calls %d uploads %q", err, calls, b.uploads)
	}
}

// A file larger than one exec's stdin goes in several pieces and arrives
// whole, 0600, with no piece over the limit.
func TestCLIUpload_Chunks(t *testing.T) {
	src := filepath.Join(t.TempDir(), "s.jsonl")
	data := []byte("0123456789abcdefghij-tail")
	if err := os.WriteFile(src, data, 0o600); err != nil {
		t.Fatal(err)
	}
	b := localCLI(t)
	b.(*cliBackend).uploadChunk = 7
	dst := filepath.Join(t.TempDir(), "p", "a.jsonl")
	if err := b.Upload(context.Background(), "aimux-x", src, dst); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(dst); string(got) != string(data) { //nolint:gosec // G304: test temp dir
		t.Fatalf("content %q", got)
	}
	if st, _ := os.Stat(dst); st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode().Perm())
	}
	if entries, _ := os.ReadDir(filepath.Dir(dst)); len(entries) != 1 {
		t.Fatalf("left %v", entries)
	}

	f := &fakeRunner{respond: func([]string) (string, error) { return "", nil }}
	fb := newTestCLI(f, t.TempDir())
	fb.(*cliBackend).uploadChunk = 7
	if err := fb.Upload(context.Background(), "aimux-x", src, "/sandbox/a.jsonl"); err != nil {
		t.Fatal(err)
	}
	if len(f.stdins) < 4 {
		t.Fatalf("%d execs for %d bytes in pieces of 7", len(f.stdins), len(data))
	}
	for i, in := range f.stdins {
		if len(in) > 7 {
			t.Fatalf("exec %d got %d bytes", i, len(in))
		}
	}
}

// A piece that fails stops the upload, removes the partial file and
// reports the error.
func TestCLIUpload_ChunkFailureCleansUp(t *testing.T) {
	src := filepath.Join(t.TempDir(), "s.jsonl")
	if err := os.WriteFile(src, []byte("0123456789abcdefghij"), 0o600); err != nil {
		t.Fatal(err)
	}
	n := 0
	f := &fakeRunner{respond: func([]string) (string, error) {
		n++
		if n == 2 {
			return "", errExit
		}
		return "", nil
	}}
	b := newTestCLI(f, t.TempDir())
	b.(*cliBackend).uploadChunk = 7
	if err := b.Upload(context.Background(), "aimux-x", src, "/sandbox/a.jsonl"); err == nil {
		t.Fatal("a failed piece succeeded")
	}
	last := f.calls[len(f.calls)-1]
	if !strings.Contains(strings.Join(last, " "), "rm -f") {
		t.Fatalf("no cleanup after the failed piece: %q", last)
	}
	if len(f.calls) != 3 {
		t.Fatalf("%d calls, want 2 pieces and the cleanup", len(f.calls))
	}
}

// A turn stopped during the upload still removes the staged file: the
// cleanup does not run under the cancelled context.
func TestCLIUpload_CleanupAfterCancel(t *testing.T) {
	src := filepath.Join(t.TempDir(), "s.jsonl")
	if err := os.WriteFile(src, []byte("0123456789abcdefghij"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	n := 0
	f := &fakeRunner{respond: func([]string) (string, error) {
		n++
		if n == 1 {
			cancel()
			return "", context.Canceled
		}
		return "", nil
	}}
	b := newTestCLI(f, t.TempDir())
	b.(*cliBackend).uploadChunk = 7
	if err := b.Upload(ctx, "aimux-x", src, "/sandbox/a.jsonl"); err == nil {
		t.Fatal("a cancelled upload succeeded")
	}
	last := len(f.calls) - 1
	if !strings.Contains(strings.Join(f.calls[last], " "), "rm -f") || f.ctxErrs[last] != nil {
		t.Fatalf("cleanup %q ran with ctx err %v", f.calls[last], f.ctxErrs[last])
	}
	if d := f.deadlines[last]; d.IsZero() || time.Until(d) > uploadCleanupTimeout || time.Until(d) < 5*time.Second {
		t.Fatalf("cleanup deadline %v, want one within %v and long enough to run", d, uploadCleanupTimeout)
	}
}

// The pieces end exactly at the file's end: a file of two whole pieces is
// two execs and the move; an empty file is one exec and the move. The move
// is told the size, so it refuses a staging file that is missing or short.
func TestCLIUpload_PieceBoundaries(t *testing.T) {
	for name, tc := range map[string]struct {
		data   string
		pieces int
	}{
		"two whole pieces": {"0123456789abcd", 2},
		"one short piece":  {"0123", 1},
		"empty":            {"", 1},
	} {
		src := filepath.Join(t.TempDir(), "s.jsonl")
		if err := os.WriteFile(src, []byte(tc.data), 0o600); err != nil {
			t.Fatal(err)
		}
		f := &fakeRunner{respond: func([]string) (string, error) { return "", nil }}
		b := newTestCLI(f, t.TempDir())
		b.(*cliBackend).uploadChunk = 7
		if err := b.Upload(context.Background(), "aimux-x", src, "/sandbox/a.jsonl"); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(f.calls) != tc.pieces+1 {
			t.Fatalf("%s: %d calls, want %d pieces and the move", name, len(f.calls), tc.pieces)
		}
		move := f.calls[len(f.calls)-1]
		if move[len(move)-1] != strconv.Itoa(len(tc.data)) {
			t.Fatalf("%s: move %q not told the size %d", name, move, len(tc.data))
		}
	}
}

// Against a real shell: a piece appended to a staging file that is gone
// fails, and a short staging file is never moved into place.
func TestCLIUpload_ScriptsRefuseMissingOrShortStaging(t *testing.T) {
	dir := t.TempDir()
	target, tmp := filepath.Join(dir, "a.jsonl"), filepath.Join(dir, "a.jsonl.restore.x")
	sh := func(script string, in string, args ...string) error {
		cmd := exec.Command("sh", append([]string{"-c", script, "sh"}, args...)...) //nolint:gosec // G204: the package's own scripts
		cmd.Stdin = strings.NewReader(in)
		return cmd.Run()
	}
	if err := sh(uploadAppend, "more", target, tmp); err == nil {
		t.Fatal("appended to a staging file that does not exist")
	}
	if _, err := os.Stat(tmp); err == nil {
		t.Fatal("the append created the staging file")
	}
	if err := os.WriteFile(tmp, []byte("short"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := sh(uploadFinish, "", target, tmp, "100"); err == nil {
		t.Fatal("moved a short staging file")
	}
	if _, err := os.Stat(target); err == nil {
		t.Fatal("a short file reached the target")
	}
	if _, err := os.Stat(tmp); err == nil {
		t.Fatal("the short staging file was left")
	}
	if err := os.WriteFile(tmp, []byte("exact"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := sh(uploadFinish, "", target, tmp, "5"); err != nil {
		t.Fatalf("a whole file was refused: %v", err)
	}
	if got, _ := os.ReadFile(target); string(got) != "exact" { //nolint:gosec // G304: test temp dir
		t.Fatalf("target %q", got)
	}
}

// The default piece stays under openshell's 4 MiB stdin limit and is not
// so small that a transcript takes hundreds of execs.
func TestDefaultUploadChunk(t *testing.T) {
	// Under the 1 MiB request cap of older gateways (OpenShell #3685) with
	// room for the request's own framing, and not so small that a transcript
	// takes many execs.
	if defaultUploadChunk > 1<<20-64<<10 || defaultUploadChunk < 256<<10 {
		t.Fatalf("defaultUploadChunk = %d", defaultUploadChunk)
	}
}

// A backend with no piece size set uses the default, not pieces of nothing.
func TestCLIUpload_ZeroChunkUsesDefault(t *testing.T) {
	src := filepath.Join(t.TempDir(), "s.jsonl")
	if err := os.WriteFile(src, []byte("whole"), 0o600); err != nil {
		t.Fatal(err)
	}
	f := &fakeRunner{respond: func([]string) (string, error) { return "", nil }}
	b := newTestCLI(f, t.TempDir())
	b.(*cliBackend).uploadChunk = 0
	if err := b.Upload(context.Background(), "aimux-x", src, "/sandbox/a.jsonl"); err != nil {
		t.Fatal(err)
	}
	if len(f.stdins) != 2 || f.stdins[0] != "whole" {
		t.Fatalf("stdins %q, want the file in one piece and the move", f.stdins)
	}
}

// A failed upload's cleanup gets long enough for one exec on a slow
// gateway, but cannot hold a stopped turn for long.
func TestUploadCleanupTimeout(t *testing.T) {
	if uploadCleanupTimeout < 5*time.Second || uploadCleanupTimeout > time.Minute {
		t.Fatalf("uploadCleanupTimeout = %v", uploadCleanupTimeout)
	}
}

// A failed archive marks the archive stale; the next good one clears the
// mark; a restore from a stale archive says so (#373).
func TestArchive_StaleMark(t *testing.T) {
	dir := t.TempDir()
	mark := filepath.Join(dir, "openshell-aimux-work-readonly", sid+".jsonl.stale")
	good := &dlBackend{}
	if err := Archive(context.Background(), good, "aimux-work-readonly", sid, dir); err != nil {
		t.Fatal(err)
	}
	bad := &dlBackend{recBackend: recBackend{err: errors.New("cat: no such file")}}
	if err := Archive(context.Background(), &failDownload{bad}, "aimux-work-readonly", sid, dir); err == nil {
		t.Fatal("a failed archive succeeded")
	}
	if st, err := os.Stat(mark); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("stale mark %v %v", st, err)
	}
	remote := "/sandbox/.claude/projects/-sandbox/" + sid + ".jsonl"
	rb := &rsBackend{have: map[string][]byte{}}
	if got, err := Restore(context.Background(), rb, "aimux-work-readonly", sid, dir, nil); err != nil || got != TranscriptRestoredStale || len(rb.uploads) != 1 || rb.uploads[0] != remote {
		t.Fatalf("restore from a stale archive: %v %v %q", got, err, rb.uploads)
	}
	if err := Archive(context.Background(), good, "aimux-work-readonly", sid, dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(mark); err == nil {
		t.Fatal("a good archive left the stale mark")
	}
	rb = &rsBackend{have: map[string][]byte{}}
	if got, _ := Restore(context.Background(), rb, "aimux-work-readonly", sid, dir, nil); got != TranscriptRestored {
		t.Fatalf("restore after a good archive: %v", got)
	}
	// A failed archive with no earlier copy marks nothing: there is nothing to restore.
	empty := t.TempDir()
	_ = Archive(context.Background(), &failDownload{bad}, "aimux-work-readonly", sid, empty)
	if _, err := os.Stat(filepath.Join(empty, "openshell-aimux-work-readonly", sid+".jsonl.stale")); err == nil {
		t.Fatal("marked an archive that does not exist")
	}
}

// failDownload is a sandbox whose transcript cannot be read.
type failDownload struct{ *dlBackend }

func (f *failDownload) Download(context.Context, string, string, string) error {
	return errors.New("cat: no such file")
}

// A stale mark that cannot be written, or a stale mark that cannot be
// cleared, is reported, never dropped.
func TestArchive_StaleMarkErrors(t *testing.T) {
	dir := t.TempDir()
	good := &dlBackend{}
	if err := Archive(context.Background(), good, "aimux-work-readonly", sid, dir); err != nil {
		t.Fatal(err)
	}
	mark := filepath.Join(dir, "openshell-aimux-work-readonly", sid+".jsonl.stale")
	if err := os.MkdirAll(filepath.Join(mark, "x"), 0o700); err != nil { // a folder where the mark goes
		t.Fatal(err)
	}
	bad := &failDownload{&dlBackend{}}
	if err := Archive(context.Background(), bad, "aimux-work-readonly", sid, dir); err == nil || !strings.Contains(err.Error(), ".stale") {
		t.Fatalf("err %v, want the mark failure named", err)
	}
	if err := Archive(context.Background(), good, "aimux-work-readonly", sid, dir); err == nil {
		t.Fatal("a mark that could not be cleared was ignored")
	}
}

// A stale restore leaves a pending notice on disk until the engine takes
// it, so a restart between the restore and the notice does not lose it.
func TestRestore_PendingStaleNotice(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "openshell-aimux-work-readonly", sid+".jsonl")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{p, p + ".stale"} {
		if err := os.WriteFile(f, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if HasStaleNotice("aimux-work-readonly", sid, dir) {
		t.Fatal("a notice before any restore")
	}
	if got, err := Restore(context.Background(), &rsBackend{have: map[string][]byte{}}, "aimux-work-readonly", sid, dir, nil); err != nil || got != TranscriptRestoredStale {
		t.Fatalf("%v %v", got, err)
	}
	if !HasStaleNotice("aimux-work-readonly", sid, dir) {
		t.Fatal("the pending notice was not kept")
	}
	if err := AckStaleNotice("aimux-work-readonly", sid, dir); err != nil || HasStaleNotice("aimux-work-readonly", sid, dir) {
		t.Fatalf("ack: %v", err)
	}
	// Dropped without being given (the conversation started over).
	if _, err := Restore(context.Background(), &rsBackend{have: map[string][]byte{}}, "aimux-work-readonly", sid, dir, nil); err != nil {
		t.Fatal(err)
	}
	_ = AckStaleNotice("aimux-work-readonly", sid, dir) // dropped: the conversation started over
	if HasStaleNotice("aimux-work-readonly", sid, dir) {
		t.Fatal("a dropped notice was given")
	}
}

// A stale mark that cannot be read counts as stale: warn rather than trust.
func TestRestore_UnreadableMarkIsStale(t *testing.T) {
	dir := t.TempDir()
	parent := filepath.Join(dir, "openshell-aimux-work-readonly")
	p := filepath.Join(parent, sid+".jsonl")
	if err := os.MkdirAll(parent, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(p+".stale", p+".stale"); err != nil { // a loop: Stat fails, not with ErrNotExist
		t.Fatal(err)
	}
	if got, err := Restore(context.Background(), &rsBackend{have: map[string][]byte{}}, "aimux-work-readonly", sid, dir, nil); err != nil || got != TranscriptRestoredStale {
		t.Fatalf("%v %v, want stale", got, err)
	}
}

// The pending notice is written before the transcript goes in: a notice
// that cannot be recorded stops the restore, and a failed upload leaves no
// notice behind.
func TestRestore_NoticeBeforeUpload(t *testing.T) {
	dir := t.TempDir()
	parent := filepath.Join(dir, "openshell-aimux-work-readonly")
	p := filepath.Join(parent, sid+".jsonl")
	if err := os.MkdirAll(parent, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{p, p + ".stale"} {
		if err := os.WriteFile(f, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(p+".notify-stale", 0o700); err != nil { // occupied: the notice cannot be written
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p+".notify-stale", "x"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	b := &rsBackend{have: map[string][]byte{}}
	if _, err := Restore(context.Background(), b, "aimux-work-readonly", sid, dir, nil); err == nil || len(b.uploads) != 0 {
		t.Fatalf("err %v uploads %q, want no upload without a recorded notice", err, b.uploads)
	}
	if err := os.RemoveAll(p + ".notify-stale"); err != nil {
		t.Fatal(err)
	}
	b = &rsBackend{have: map[string][]byte{}, uploadErr: errors.New("connection reset")}
	if _, err := Restore(context.Background(), b, "aimux-work-readonly", sid, dir, nil); err == nil {
		t.Fatal("a failed upload succeeded")
	}
	// The copy may have landed before the error: the notice stays.
	if _, err := os.Stat(p + ".notify-stale"); err != nil {
		t.Fatal("a failed upload dropped the pending notice")
	}
}

// HasStaleNotice reports a pending notice without taking it; AckStaleNotice
// takes it once delivered, and a notice not delivered stays.
func TestStaleNotice_CheckThenAck(t *testing.T) {
	dir := t.TempDir()
	n := filepath.Join(dir, "openshell-aimux-work-readonly", sid+".jsonl.notify-stale")
	if HasStaleNotice("aimux-work-readonly", sid, dir) {
		t.Fatal("a notice with none recorded")
	}
	if err := os.MkdirAll(filepath.Dir(n), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(n, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if !HasStaleNotice("aimux-work-readonly", sid, dir) {
		t.Fatal("the recorded notice was not seen")
	}
	if !HasStaleNotice("aimux-work-readonly", sid, dir) {
		t.Fatal("checking took the notice")
	}
	if err := AckStaleNotice("aimux-work-readonly", sid, dir); err != nil || HasStaleNotice("aimux-work-readonly", sid, dir) {
		t.Fatalf("ack: %v", err)
	}
	if err := AckStaleNotice("aimux-work-readonly", sid, dir); err != nil {
		t.Fatalf("a second ack: %v", err)
	}
	if HasStaleNotice("aimux-work-readonly", sid, "") || HasStaleNotice("aimux-work-readonly", "../x", dir) {
		t.Fatal("a notice for no archive or a bad id")
	}
}

// A pending notice that cannot be removed is an error, so the engine can
// say it may be given again.
func TestAckStaleNotice_RemoveFailure(t *testing.T) {
	dir := t.TempDir()
	n := filepath.Join(dir, "openshell-aimux-work-readonly", sid+".jsonl.notify-stale")
	if err := os.MkdirAll(filepath.Join(n, "x"), 0o700); err != nil { // a non-empty folder: Remove fails
		t.Fatal(err)
	}
	if err := AckStaleNotice("aimux-work-readonly", sid, dir); err == nil {
		t.Fatal("a notice that could not be removed was acknowledged")
	}
}
