package controller

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/zanetworker/aimux/internal/history"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/zanetworker/aimux/internal/discovery"
)

// ResumeRefusal is why a session must not be resumed, "" when it may: the one check every path that builds a
// resume command asks first (a resume opened here, a restart with another permission mode, a command copied or
// run elsewhere). It refuses an id that is no session id (a transcript renamed to session.backup.jsonl has its
// file name for an id, and one starting with a hyphen would be read as a flag), a session started from a profile
// that leaves out the owner's setup, which a resume would load, and a ledger that cannot be read, since then
// which profile the session came from is not known. An empty id is not refused: each caller says there is none.
func ResumeRefusal(p *SessionProfiles, sessionID string) string {
	if sessionID == "" {
		return ""
	}
	if !sessionIDRE.MatchString(sessionID) {
		return fmt.Sprintf("Cannot resume: %q is not a session id", sessionID)
	}
	clean, err := p.cleanOf(sessionID)
	switch {
	case err != nil:
		return fmt.Sprintf("Not resumed: cannot read the ledger to see which profile this session was started from (%v)", err)
	case clean.name == "":
		return ""
	case !clean.current:
		return fmt.Sprintf("Not resumed: started from profile %q, which left out your setup and has changed or is gone since; a resume would load your setup", clean.name)
	default:
		return fmt.Sprintf("Not resumed: started from profile %q, which leaves out your setup, and a resume would load it; start a new one with aimux spawn --profile %s", clean.name, clean.name)
	}
}

// ContinueTarget is the session a resume that names none (claude --continue in dir) should resume instead, by its
// id, or why there is none: the newest transcript in the folder Claude Code keeps dir's sessions in, which is the
// one --continue would take, when it says inside that it is the session its name says and ResumeRefusal lets that
// session be resumed. The caller resumes that id, never --continue, which would choose again and might take a
// session written since. No folder, no transcript in it, or one that cannot be read or names another session is
// refused. projectsDir is Claude Code's transcripts folder, "" for ~/.claude/projects.
func ContinueTarget(p *SessionProfiles, dir, projectsDir string) (id, refusal string) {
	if dir == "" {
		return "", "Not resumed: the session has no id and no folder, so which session a resume would take is not known"
	}
	if projectsDir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Sprintf("Not resumed: no home folder, so the sessions of %s cannot be found (%v)", dir, err)
		}
		projectsDir = filepath.Join(home, ".claude", "projects")
	}
	// Wingman's page sessions hold untrusted web content and run with none of the owner's setup: never one of them.
	key := discovery.ProjectDirKey(dir)
	wingman := filepath.Dir(history.WingmanSessionsDir())
	if history.IsWingmanProjectDir(key) || dir == wingman || strings.HasPrefix(dir, wingman+string(filepath.Separator)) {
		return "", "Not resumed: " + dir + " holds Wingman's page sessions, which are never resumed"
	}
	folder := filepath.Join(projectsDir, key)
	newest, err := newestTranscript(folder)
	if err != nil {
		return "", fmt.Sprintf("Not resumed: cannot read the sessions of %s to see which one a resume would take (%v)", dir, err)
	}
	if newest == "" {
		return "", "Not resumed: no session of " + dir + " is recorded, so there is none to resume"
	}
	id = strings.TrimSuffix(newest, ".jsonl")
	// Its name, what it says inside and the folder it was recorded in must all agree: two folders can share a key.
	if session, cwd := transcriptSession(filepath.Join(folder, newest)); !sessionIDRE.MatchString(id) || session != id || cwd != dir {
		return "", fmt.Sprintf("Not resumed: the newest transcript of %s (%s) cannot be read as that session, so which session a resume would take is not known", dir, newest)
	}
	if refusal := ResumeRefusal(p, id); refusal != "" {
		return "", refusal
	}
	return id, ""
}

// transcriptSession is the session id and working folder a Claude Code transcript records on its first line that
// names a session, both "" when it cannot be read or names none. It reads only up to that line.
func transcriptSession(file string) (session, cwd string) {
	f, err := os.Open(file) // #nosec G304 -- a transcript in the owner's projects folder
	if err != nil {
		return "", ""
	}
	defer func() { _ = f.Close() }()
	r := bufio.NewReader(f)
	for {
		line, err := r.ReadBytes('\n')
		var entry struct {
			SessionID string `json:"sessionId"`
			Cwd       string `json:"cwd"`
		}
		if json.Unmarshal(line, &entry) == nil && entry.SessionID != "" {
			return entry.SessionID, entry.Cwd
		}
		if err != nil {
			return "", ""
		}
	}
}

// newestTranscript is the name of the most recently written .jsonl file in folder (a link by its target's time),
// "" when it holds none; no folder at all is none.
func newestTranscript(folder string) (string, error) {
	entries, err := os.ReadDir(folder)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var name string
	var at time.Time
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		info, err := os.Stat(filepath.Join(folder, e.Name())) // a link's target, as Claude Code reads it
		if err != nil {
			return "", err
		}
		if name == "" || info.ModTime().After(at) {
			name, at = e.Name(), info.ModTime()
		}
	}
	return name, nil
}
