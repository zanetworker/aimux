package sandboxlaunch

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"

	"github.com/zanetworker/aimux/internal/profile"
)

// uuidRE is the canonical form Claude Code names its transcripts with.
var uuidRE = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// Archive copies a finished session's transcript out of the sandbox to
// archiveDir/openshell-<sandbox>/<sessionID>.jsonl (0600). The search index
// scans archiveDir/<any project>/*.jsonl, so the copy stays searchable after
// the sandbox is gone.
func Archive(ctx context.Context, b Backend, sandbox, sessionID, archiveDir string) error {
	if !uuidRE.MatchString(sessionID) {
		return fmt.Errorf("session id %q is not a UUID", sessionID)
	}
	if !profile.ValidSandboxName(sandbox) {
		return fmt.Errorf("invalid sandbox name %q", sandbox)
	}
	local := archivePath(archiveDir, sandbox, sessionID)
	if err := os.MkdirAll(filepath.Dir(local), 0o700); err != nil {
		return err
	}
	if err := b.Download(ctx, sandbox, transcriptPath(sessionID), local); err != nil {
		return fmt.Errorf("archive session %s: %w", sessionID, err)
	}
	return os.Chmod(local, 0o600)
}

func archivePath(archiveDir, sandbox, sessionID string) string {
	return filepath.Join(archiveDir, "openshell-"+sandbox, sessionID+".jsonl")
}

func transcriptPath(sessionID string) string {
	return "/sandbox/.claude/projects/-sandbox/" + sessionID + ".jsonl"
}

// Transcript is where a session's transcript was found before a resume.
type Transcript int

const (
	TranscriptPresent  Transcript = iota // in the sandbox already
	TranscriptRestored                   // copied back from the archive
	TranscriptMissing                    // in neither: claude cannot resume it
)

// ErrTranscriptUnchecked is a Restore that could not ask the sandbox whether
// the transcript is there; nothing was copied.
var ErrTranscriptUnchecked = errors.New("could not check the transcript in the sandbox")

// Restore makes sure a session about to be resumed has its transcript in the
// sandbox: a rebuilt sandbox has lost it, and Archive kept a copy on the
// host after each turn. An empty archiveDir means no archive. verify, when
// set, runs once a copy is about to go in (a missing transcript means the
// sandbox was rebuilt): its error stops the copy.
func Restore(ctx context.Context, b Backend, sandbox, sessionID, archiveDir string, verify func(context.Context) error) (Transcript, error) {
	if !uuidRE.MatchString(sessionID) {
		return 0, fmt.Errorf("session id %q is not a UUID", sessionID)
	}
	if !profile.ValidSandboxName(sandbox) {
		return 0, fmt.Errorf("invalid sandbox name %q", sandbox)
	}
	remote := transcriptPath(sessionID)
	ok, err := b.Exists(ctx, sandbox, remote)
	if err != nil {
		return 0, fmt.Errorf("%w: %w", ErrTranscriptUnchecked, err)
	}
	if ok {
		return TranscriptPresent, nil
	}
	if archiveDir == "" {
		return TranscriptMissing, nil
	}
	local := archivePath(archiveDir, sandbox, sessionID)
	if _, err := os.Stat(local); errors.Is(err, fs.ErrNotExist) {
		return TranscriptMissing, nil
	} else if err != nil {
		return 0, err
	}
	if verify != nil {
		if err := verify(ctx); err != nil {
			return 0, err
		}
	}
	if err := b.Upload(ctx, sandbox, local, remote); err != nil {
		return 0, fmt.Errorf("restore session %s: %w", sessionID, err)
	}
	return TranscriptRestored, nil
}
