package history

import (
	"path/filepath"
	"strings"
	"testing"
)

// claudeKey is Claude Code's folder name for a cwd: every character that
// is not an ASCII letter or digit becomes '-' (discovery.ProjectDirKey).
func claudeKey(cwd string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x80 && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			return r
		}
		return '-'
	}, cwd)
}

// A home whose path holds characters other than '/' and '.' (dev_user,
// a space) still has its Wingman sessions recognized, so they never reach
// session lists or the search index.
func TestIsWingmanProjectDir_ClaudeEncoding(t *testing.T) {
	for _, home := range []string{"/Users/dev_user", "/Users/a b", "/home/x+y"} {
		t.Setenv("HOME", home)
		dir := claudeKey(WingmanSessionsDir())
		if !IsWingmanProjectDir(dir) {
			t.Errorf("home %q: %s not recognized", home, dir)
		}
		if !IsWingmanProjectDir(claudeKey(filepath.Join(WingmanSessionsDir(), "sub"))) {
			t.Errorf("home %q: a folder below not recognized", home)
		}
		if IsWingmanProjectDir(claudeKey(filepath.Join(home, "work"))) {
			t.Errorf("home %q: an ordinary project taken for Wingman's", home)
		}
	}
}

// Each edge of the kept character classes: a-z, A-Z and 0-9 stay, the
// characters just outside them (` { @ [ / :) and non-ASCII become '-'.
func TestClaudeDirKey_ClassEdges(t *testing.T) {
	if got, want := claudeDirKey("`az{@AZ[/09:é"), "-az--AZ--09--"; got != want {
		t.Fatalf("claudeDirKey = %q, want %q", got, want)
	}
}
