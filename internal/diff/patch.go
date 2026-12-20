package diff

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
)

// FileChange is one file a range changes: its path and git's status letter for it (A added, M modified, D deleted,
// T type changed). Renames are a deletion and an addition, so every path is a file of one side.
type FileChange struct {
	Path   string
	Status string
}

// FilesRange is what head changes against base in the repository at dir, file by file, sorted as git lists them.
func FilesRange(dir, base, head string) ([]FileChange, error) {
	out, err := gitRaw(dir, "diff", "--name-status", "--no-renames", "-z", base+".."+head)
	if err != nil {
		return nil, err
	}
	fields := strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
	var files []FileChange
	for i := 0; i+1 < len(fields); i += 2 {
		files = append(files, FileChange{Status: fields[i], Path: fields[i+1]})
	}
	return files, nil
}

// PatchRange is the patch of one file between base and head in the repository at dir, the path taken literally
// (a name that reads as a pathspec is still that one file). A patch over max bytes is cut at the last whole line
// that fits, and cut says so.
func PatchRange(dir, base, head, file string, max int) (patch string, cut bool, err error) {
	args := []string{"-c", "core.hooksPath=/dev/null", "-c", "core.quotePath=false", "diff", "--no-color", "--no-ext-diff", "--no-textconv",
		base + ".." + head, "--", ":(top,literal)" + file}
	cmd := exec.Command("git", args...) // #nosec G204 -- fixed git subcommands
	cmd.Dir = dir
	cmd.Env = gitEnv(os.Environ())
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", false, err
	}
	if err := cmd.Start(); err != nil {
		return "", false, err
	}
	// Only max+1 bytes are ever held: one past the limit says there is more, and git is stopped there.
	read, readErr := io.ReadAll(io.LimitReader(stdout, int64(max)+1))
	cut = len(read) > max
	if cut {
		_ = cmd.Process.Kill()
	}
	waitErr := cmd.Wait()
	switch {
	case readErr != nil:
		return "", false, readErr
	case waitErr != nil && !cut:
		return "", false, fmt.Errorf("git diff %s..%s -- %s: %w: %s", base, head, file, waitErr, strings.TrimSpace(stderr.String()))
	case !cut:
		return string(read), false, nil
	}
	out := string(read[:max])
	return out[:strings.LastIndexByte(out, '\n')+1], true, nil // through the last whole line; none: nothing
}

// PatchLine is one line of a patch: its text as git wrote it, and its line in the new file (0 for a removed line
// or a header), the number a reviewer reading the new file gives.
type PatchLine struct {
	Text string
	New  int
}

var hunkHeader = regexp.MustCompile(`^@@ -\d+(?:,\d+)? \+(\d+)(?:,\d+)? @@`)

// ParsePatch numbers a patch's lines on the new side.
func ParsePatch(patch string) []PatchLine {
	if patch == "" {
		return nil
	}
	lines := strings.Split(strings.TrimSuffix(patch, "\n"), "\n")
	out := make([]PatchLine, 0, len(lines))
	next, inHunk := 0, false
	for _, text := range lines {
		l := PatchLine{Text: text}
		switch {
		case hunkHeader.MatchString(text):
			next, _ = strconv.Atoi(hunkHeader.FindStringSubmatch(text)[1])
			inHunk = true
		case !inHunk, strings.HasPrefix(text, `\`): // a header, or "\ No newline at end of file"
		case strings.HasPrefix(text, "-"):
		case strings.HasPrefix(text, "+"), strings.HasPrefix(text, " "), text == "":
			l.New = next
			next++
		default: // the next file's header
			inHunk = false
		}
		out = append(out, l)
	}
	return out
}

// gitRaw runs a read-only git command in dir and returns its standard output exactly as written.
func gitRaw(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-c", "core.hooksPath=/dev/null", "-c", "core.quotePath=false"}, args...)...) // #nosec G204 -- fixed git subcommands
	cmd.Dir = dir
	cmd.Env = gitEnv(os.Environ())
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}
