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
		// The copy kept is older than the conversation now: a restore from it must say so.
		if _, serr := os.Stat(local); serr == nil {
			if merr := os.WriteFile(local+staleSuffix, nil, 0o600); merr != nil {
				err = errors.Join(err, merr)
			}
		}
		return fmt.Errorf("archive session %s: %w", sessionID, err)
	}
	if err := os.Remove(local + staleSuffix); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return os.Chmod(local, 0o600)
}

// staleSuffix marks an archive a later archive failed to replace;
// notifySuffix marks a stale restore the client has not been told of.
const (
	staleSuffix  = ".stale"
	notifySuffix = ".notify-stale"
)

// HasStaleNotice reports that session's conversation was restored from a
// stale archive and the client has not been told yet. It takes nothing:
// AckStaleNotice does, once the notice is delivered.
func HasStaleNotice(sandbox, sessionID, archiveDir string) bool {
	if archiveDir == "" || !uuidRE.MatchString(sessionID) || !profile.ValidSandboxName(sandbox) {
		return false
	}
	_, err := os.Stat(archivePath(archiveDir, sandbox, sessionID) + notifySuffix)
	return err == nil
}

// AckStaleNotice forgets session's pending stale notice: it was delivered,
// or the conversation started over.
func AckStaleNotice(sandbox, sessionID, archiveDir string) error {
	if archiveDir == "" || !uuidRE.MatchString(sessionID) || !profile.ValidSandboxName(sandbox) {
		return nil
	}
	if err := os.Remove(archivePath(archiveDir, sandbox, sessionID) + notifySuffix); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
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
	TranscriptPresent       Transcript = iota // in the sandbox already
	TranscriptRestored                        // copied back from the archive
	TranscriptMissing                         // in neither: claude cannot resume it
	TranscriptRestoredStale                   // copied back from an archive older than the last turns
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
	// A mark that cannot be read counts as stale: warn rather than trust.
	_, serr := os.Stat(local + staleSuffix)
	stale := !errors.Is(serr, fs.ErrNotExist)
	if stale {
		// Recorded before the transcript goes in and kept until the engine
		// tells the client (TakeStaleNotice), so a failed turn or a restart
		// at any point does not lose it.
		if err := os.WriteFile(local+notifySuffix, nil, 0o600); err != nil {
			return 0, fmt.Errorf("restore session %s: record the stale notice: %w", sessionID, err)
		}
	}
	if err := b.Upload(ctx, sandbox, local, remote); err != nil {
		// The copy may have landed before the error: the notice stays (a
		// warning given twice beats one lost).
		return 0, fmt.Errorf("restore session %s: %w", sessionID, err)
	}
	if stale {
		return TranscriptRestoredStale, nil
	}
	return TranscriptRestored, nil
}
