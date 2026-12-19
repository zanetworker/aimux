package diff

import (
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
)

// RangeStat is what a branch changes against a base: its commits, and the files and lines of its change.
type RangeStat struct {
	Commits    int
	Files      int
	Insertions int
	Deletions  int
}

var shortStat = regexp.MustCompile(`(\d+) files? changed(?:, (\d+) insertions?\(\+\))?(?:, (\d+) deletions?\(-\))?`)

// StatRange is what head changes against base in the repository at dir, as git diff base...head (from their
// merge base, so base moving on adds nothing) and git rev-list base..head count it. A ref that is not there is the
// error.
func StatRange(dir, base, head string) (RangeStat, error) {
	var s RangeStat
	count, err := gitOut(dir, "rev-list", "--count", base+".."+head)
	if err != nil {
		return s, err
	}
	if s.Commits, err = strconv.Atoi(count); err != nil {
		return s, fmt.Errorf("git rev-list --count: %q", count)
	}
	stat, err := gitOut(dir, "diff", "--shortstat", "--no-color", base+"..."+head)
	if err != nil {
		return s, err
	}
	if m := shortStat.FindStringSubmatch(stat); m != nil {
		s.Files, _ = strconv.Atoi(m[1])
		s.Insertions, _ = strconv.Atoi(m[2])
		s.Deletions, _ = strconv.Atoi(m[3])
	}
	return s, nil
}

func gitOut(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-c", "core.hooksPath=/dev/null"}, args...)...) // #nosec G204 -- fixed git subcommands
	cmd.Dir = dir
	cmd.Env = gitEnv(os.Environ())
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(string(out)), nil
}

// gitEnv is env for a read of the repository at a command's folder: no GIT_* variable a caller left (GIT_DIR,
// GIT_INDEX_FILE and the like would point git at another repository), and git's messages in the C locale, so
// --shortstat reads the same everywhere.
func gitEnv(env []string) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if !strings.HasPrefix(kv, "GIT_") && !strings.HasPrefix(kv, "LC_ALL=") {
			out = append(out, kv)
		}
	}
	return append(out, "LC_ALL=C")
}
