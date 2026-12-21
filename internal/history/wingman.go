package history

import (
	"os"
	"path/filepath"
	"strings"
)

// WingmanSessionsDir is the working directory of Wingman's page-lane
// sessions (~/.aimux/wingman/sessions). Claude Code files their transcripts
// under ~/.claude/projects like any other session, and they hold untrusted
// web page text, so session lists and the search index skip them.
func WingmanSessionsDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".aimux", "wingman", "sessions")
}

// WingmanRunsDirName is the folder name, under aimux's archive, of
// research-with-work's own transcripts: a Wingman project dir name
// (IsWingmanProjectDir), so session lists and the search index skip it
// like the page lane's sessions.
func WingmanRunsDirName() string {
	return encodeProjectDir(filepath.Join(filepath.Dir(WingmanSessionsDir()), "runs"))
}

// IsWingmanProjectDir reports whether name, a ~/.claude/projects directory
// name, is a session dir whose cwd is ~/.aimux/wingman or below it. It
// compares encoded names, the way Claude Code encodes a cwd (every
// character but an ASCII letter or digit to '-'; the older '/' and '.'
// only encoding is accepted too).
func IsWingmanProjectDir(name string) bool {
	dir := filepath.Dir(WingmanSessionsDir())
	for _, base := range []string{claudeDirKey(dir), encodeProjectDir(dir)} {
		if name == base || strings.HasPrefix(name, base+"-") {
			return true
		}
	}
	return false
}

// claudeDirKey is Claude Code's folder name for a cwd
// (discovery.ProjectDirKey, which history cannot import).
func claudeDirKey(cwd string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' { // ASCII only: the ranges hold no other rune
			return r
		}
		return '-'
	}, cwd)
}
