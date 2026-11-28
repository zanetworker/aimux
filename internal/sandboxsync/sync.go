// Package sandboxsync keeps a local copy of a sandbox's session transcript, read through the OpenShell gateway.
// A sandbox need not send anything, and need not be able to reach this machine: the gateway that started it is
// asked for the file, so a sandbox on a cluster is read the same way as one on this machine. The copy is then
// read by whatever reads a local transcript.
package sandboxsync

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Runner runs a command inside a sandbox and returns what it printed.
type Runner func(ctx context.Context, sandbox string, args ...string) ([]byte, error)

// OpenShellExec runs a command with `openshell sandbox exec`, on whichever gateway is selected.
func OpenShellExec(ctx context.Context, sandbox string, args ...string) ([]byte, error) {
	full := append([]string{"sandbox", "exec", "--name", sandbox, "--"}, args...)
	return boundedOutput(exec.CommandContext(ctx, "openshell", full...), maxTranscript) // #nosec G204 -- the sandbox name is checked, the arguments are this package's
}

// boundedOutput is what a command prints, read up to limit bytes. A command that prints more is stopped and is
// an error: what a sandbox prints is not trusted, and must not be held in memory without end.
func boundedOutput(cmd *exec.Cmd, limit int64) ([]byte, error) {
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	out, readErr := io.ReadAll(io.LimitReader(stdout, limit+1))
	if int64(len(out)) > limit {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return out[:limit], fmt.Errorf("more than %d MB of output", limit>>20)
	}
	if err := cmd.Wait(); err != nil {
		return nil, err
	}
	return out, readErr
}

const (
	// maxTranscript is the largest transcript copied. A larger one is refused rather than half copied.
	maxTranscript = 256 << 20
	callTimeout   = 30 * time.Second
)

var (
	sandboxName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
	sessionName = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

// Transcript is a sandbox's session as copied to this machine.
type Transcript struct {
	SessionID string
	Path      string // the local copy; empty when the sandbox has no such transcript
}

// Syncer copies transcripts into Dir, one folder per sandbox.
type Syncer struct {
	Dir string
	Run Runner // nil: OpenShellExec
	// Every is the least time between two looks at the same sandbox and session; within it the copy as it stands
	// is returned. Zero looks every time.
	Every time.Duration

	mu   sync.Mutex // guards seen and each entry's at and got
	seen map[string]*seen
}

// seen is what is known of one sandbox and session. look is held for the length of a read, so one runs at a time.
type seen struct {
	look sync.Mutex
	at   time.Time
	got  Transcript
}

func (s *Syncer) entry(key string) *seen {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.seen == nil {
		s.seen = map[string]*seen{}
	}
	if s.seen[key] == nil {
		s.seen[key] = &seen{}
	}
	return s.seen[key]
}

// fresh returns the entry's copy and whether it was looked at within Every.
func (s *Syncer) fresh(e *seen) (Transcript, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return e.got, !e.at.IsZero() && s.Every > 0 && time.Since(e.at) < s.Every
}

func checkNames(sandbox, session string) error {
	if !sandboxName.MatchString(sandbox) {
		return fmt.Errorf("%q is not a sandbox's name", sandbox)
	}
	if session != "" && !sessionName.MatchString(session) {
		return fmt.Errorf("%q is not a session id", session)
	}
	return nil
}

// Cached returns the copy as it stands and never waits for the sandbox: when it is due for another look, one is
// started behind the caller, unless one is already running. It is for a view that reads on the thread it draws
// on; the first call for a sandbox returns nothing, and a later one the copy.
func (s *Syncer) Cached(sandbox, session string) Transcript {
	if checkNames(sandbox, session) != nil {
		return Transcript{}
	}
	e := s.entry(sandbox + "/" + session)
	got, fresh := s.fresh(e)
	if !fresh && e.look.TryLock() {
		go func() {
			defer e.look.Unlock()
			// A look that fails leaves the copy as it stands; the next call that finds it due tries again.
			_, _ = s.look(context.Background(), e, sandbox, session)
		}()
	}
	return got
}

// look reads the sandbox once and records what it found. The caller holds e.look.
func (s *Syncer) look(ctx context.Context, e *seen, sandbox, session string) (Transcript, error) {
	got, err := s.sync(ctx, sandbox, session)
	if err != nil {
		return Transcript{}, fmt.Errorf("read the transcript of sandbox %s: %w", sandbox, err)
	}
	s.mu.Lock()
	e.at, e.got = time.Now(), got
	s.mu.Unlock()
	return got, nil
}

// Transcript brings the local copy of a sandbox's transcript up to date and returns it: the session named, or the
// one written most recently when session is empty. Only what was appended since the last copy is fetched. A
// sandbox with no such transcript is not an error.
func (s *Syncer) Transcript(ctx context.Context, sandbox, session string) (Transcript, error) {
	if err := checkNames(sandbox, session); err != nil {
		return Transcript{}, err
	}
	e := s.entry(sandbox + "/" + session)
	e.look.Lock() // one look at a time
	defer e.look.Unlock()
	if got, fresh := s.fresh(e); fresh {
		return got, nil
	}
	return s.look(ctx, e, sandbox, session)
}

func (s *Syncer) sync(ctx context.Context, sandbox, session string) (Transcript, error) {
	run := s.Run
	if run == nil {
		run = OpenShellExec
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()

	// The look: the newest transcript's size and path. Session transcripts sit one folder below projects;
	// a subagent's are deeper and are not matched. session is a checked id, so it is safe inside the script.
	pattern := "*.jsonl"
	if session != "" {
		pattern = session + ".jsonl"
	}
	out, err := run(ctx, sandbox, "sh", "-c",
		`f=$(ls -t "$HOME"/.claude/projects/*/`+pattern+` 2>/dev/null | head -1); [ -n "$f" ] || exit 0; printf '%s\t%s\n' "$(wc -c < "$f" | tr -d ' ')" "$f"`)
	if err != nil {
		return Transcript{}, err
	}
	size, remote, found := strings.Cut(strings.TrimRight(string(out), "\n"), "\t")
	if !found {
		return Transcript{}, nil // no transcript there
	}
	total, err := strconv.ParseInt(size, 10, 64)
	// What a sandbox prints is not trusted: the path must be a plain absolute one, and its file's name a session id.
	id := strings.TrimSuffix(filepath.Base(remote), ".jsonl")
	if err != nil || total < 0 || !filepath.IsAbs(remote) || strings.ContainsAny(remote, "\n\r\x00") || !sessionName.MatchString(id) {
		return Transcript{}, errors.New("the sandbox named a transcript that is not one")
	}
	if total > maxTranscript {
		return Transcript{}, fmt.Errorf("the transcript is %d MB, more than the %d MB copied", total>>20, maxTranscript>>20)
	}
	dir := filepath.Join(s.Dir, sandbox)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Transcript{}, err
	}
	local := filepath.Join(dir, id+".jsonl")
	// Another program may keep the same copy (the TUI and the dashboard): the size is read and the bytes appended
	// under a lock on the copy, so no part is appended twice.
	unlock, err := lockFile(local + ".lock")
	if err != nil {
		return Transcript{}, err
	}
	defer unlock()
	have := int64(0)
	if info, err := os.Stat(local); err == nil {
		have = info.Size()
	}
	got := Transcript{SessionID: id, Path: local}
	if have == total {
		return got, nil
	}
	flags := os.O_CREATE | os.O_WRONLY | os.O_APPEND
	if have > total {
		have, flags = 0, os.O_CREATE|os.O_WRONLY|os.O_TRUNC // shorter than the copy: it was rewritten
	}
	// The fetch: from the first byte the copy lacks. The path goes as an argument, never through a shell.
	more, err := run(ctx, sandbox, "tail", "-c", "+"+strconv.FormatInt(have+1, 10), remote)
	if err != nil {
		return Transcript{}, err
	}
	if int64(len(more)) > maxTranscript {
		return Transcript{}, errors.New("the sandbox sent more than a transcript holds")
	}
	file, err := os.OpenFile(local, flags, 0o600) // #nosec G304 -- inside the cache folder, under checked names
	if err != nil {
		return Transcript{}, err
	}
	if _, err := file.Write(more); err != nil {
		_ = file.Close()
		return Transcript{}, err
	}
	return got, file.Close()
}

// lockFile takes an exclusive lock on path, creating it, and returns what releases it.
func lockFile(path string) (func(), error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600) // #nosec G304 -- beside the copy, in the cache folder
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX); err != nil { // #nosec G115 -- a file descriptor
		_ = file.Close()
		return nil, err
	}
	return func() {
		_ = syscall.Flock(int(file.Fd()), syscall.LOCK_UN) // #nosec G115 -- a file descriptor
		_ = file.Close()
	}, nil
}
