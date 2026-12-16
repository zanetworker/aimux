package sandboxlaunch

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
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
	got, err := Restore(context.Background(), b, "aimux-work-readonly", sid, archived(t))
	if err != nil || got != TranscriptPresent || len(b.uploads) != 0 || string(b.have[remote]) != "live" {
		t.Fatalf("present: %v %v uploads %q", got, err, b.uploads)
	}

	// Gone from a rebuilt sandbox, kept in the archive: copied back.
	b = &rsBackend{have: map[string][]byte{}}
	got, err = Restore(context.Background(), b, "aimux-work-readonly", sid, archived(t))
	if err != nil || got != TranscriptRestored || !slices.Equal(b.uploads, []string{remote}) || string(b.have[remote]) != "{\"type\":\"user\"}\n" {
		t.Fatalf("restored: %v %v uploads %q", got, err, b.uploads)
	}

	// Gone from both.
	b = &rsBackend{have: map[string][]byte{}}
	got, err = Restore(context.Background(), b, "aimux-work-readonly", sid, t.TempDir())
	if err != nil || got != TranscriptMissing || len(b.uploads) != 0 {
		t.Fatalf("missing: %v %v uploads %q", got, err, b.uploads)
	}
	// No archive folder configured counts as no archive.
	got, err = Restore(context.Background(), b, "aimux-work-readonly", sid, "")
	if err != nil || got != TranscriptMissing {
		t.Fatalf("no archive dir: %v %v", got, err)
	}

	// The sandbox cannot be asked: an error, nothing copied.
	b = &rsBackend{have: map[string][]byte{}, existsErr: errors.New("gateway down")}
	if _, err = Restore(context.Background(), b, "aimux-work-readonly", sid, archived(t)); !errors.Is(err, ErrTranscriptUnchecked) || len(b.uploads) != 0 {
		t.Fatalf("exists error: %v uploads %q", err, b.uploads)
	}

	// Known missing but the copy back failed: an error that is not "unchecked".
	b = &rsBackend{have: map[string][]byte{}, uploadErr: errors.New("disk full")}
	if _, err = Restore(context.Background(), b, "aimux-work-readonly", sid, archived(t)); err == nil || errors.Is(err, ErrTranscriptUnchecked) {
		t.Fatalf("upload error: %v", err)
	}

	// Names that could escape the folders are refused before anything runs.
	b = &rsBackend{have: map[string][]byte{}}
	if _, err = Restore(context.Background(), b, "aimux-work-readonly", "../x", archived(t)); err == nil {
		t.Fatal("a non-UUID session was accepted")
	}
	if _, err = Restore(context.Background(), b, "../evil", sid, archived(t)); err == nil {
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
