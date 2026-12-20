package diff

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// rangeRepo is a repository whose branch "task" changes a.go, adds "b c.go" (a space in its name), deletes d.go
// and adds a file named like a pathspec, against main.
func rangeRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q", "-b", "main")
	gitIn(t, dir, "config", "user.email", "t@example.com")
	gitIn(t, dir, "config", "user.name", "t")
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("a.go", "one\ntwo\nthree\nfour\nfive\nsix\nseven\neight\nnine\nten\n")
	write("d.go", "gone\n")
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "commit", "-qm", "base")
	gitIn(t, dir, "checkout", "-q", "-b", "task")
	write("a.go", "one\ntwo\nTHREE\nfour\nfive\nsix\nseven\neight\nnine\nten\neleven\n")
	write("b c.go", "new\n")
	write(":(glob)*", "odd\n")
	if err := os.Remove(filepath.Join(dir, "d.go")); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-qm", "fix")
	return dir
}

func TestFilesRange(t *testing.T) {
	dir := rangeRepo(t)
	files, err := FilesRange(dir, "main", "task")
	if err != nil {
		t.Fatal(err)
	}
	want := []FileChange{{Path: ":(glob)*", Status: "A"}, {Path: "a.go", Status: "M"}, {Path: "b c.go", Status: "A"}, {Path: "d.go", Status: "D"}}
	if len(files) != len(want) {
		t.Fatalf("files = %+v, want %+v", files, want)
	}
	for i := range want {
		if files[i] != want[i] {
			t.Errorf("file %d = %+v, want %+v", i, files[i], want[i])
		}
	}
	if _, err := FilesRange(dir, "main", "no-such-ref"); err == nil {
		t.Error("a missing ref listed files")
	}
	if files, err := FilesRange(dir, "task", "task"); err != nil || len(files) != 0 {
		t.Errorf("no change: %+v, %v", files, err)
	}
}

func TestPatchRange(t *testing.T) {
	dir := rangeRepo(t)
	p, cut, err := PatchRange(dir, "main", "task", "a.go", 1<<20)
	if err != nil || cut || !strings.Contains(p, "+THREE") || !strings.Contains(p, "-three") || !strings.Contains(p, "+eleven") {
		t.Fatalf("a.go: cut %v, %v\n%s", cut, err, p)
	}
	// A path that reads as a pathspec is taken literally: only that file.
	if p, _, err := PatchRange(dir, "main", "task", ":(glob)*", 1<<20); err != nil || !strings.Contains(p, "+odd") || strings.Contains(p, "THREE") {
		t.Errorf("the file named like a pathspec: %v\n%s", err, p)
	}
	if p, _, err := PatchRange(dir, "main", "task", "b c.go", 1<<20); err != nil || !strings.Contains(p, "+new") {
		t.Errorf("a name with a space: %v\n%s", err, p)
	}
	// Over the limit: cut at a line, and said so.
	p, cut, err = PatchRange(dir, "main", "task", "a.go", 40)
	if err != nil || !cut || len(p) > 40 || (p != "" && !strings.HasSuffix(p, "\n")) {
		t.Errorf("cut at 40 bytes: cut %v, %d bytes, %v\n%q", cut, len(p), err, p)
	}
	if _, _, err := PatchRange(dir, "main", "no-such-ref", "a.go", 1<<20); err == nil {
		t.Error("a missing ref gave a patch")
	}
}

// ParsePatch numbers each line on the side a reviewer reads: the new file's line for a line kept or added, 0 for a
// removed line or a header.
func TestParsePatch(t *testing.T) {
	dir := rangeRepo(t)
	p, _, _ := PatchRange(dir, "main", "task", "a.go", 1<<20)
	lines := ParsePatch(p)
	at := func(text string) PatchLine {
		t.Helper()
		for _, l := range lines {
			if l.Text == text {
				return l
			}
		}
		t.Fatalf("no line %q in:\n%s", text, p)
		return PatchLine{}
	}
	if l := at("+THREE"); l.New != 3 {
		t.Errorf("+THREE is new line %d, want 3", l.New)
	}
	if l := at("-three"); l.New != 0 {
		t.Errorf("a removed line has new line %d, want 0", l.New)
	}
	if l := at(" four"); l.New != 4 {
		t.Errorf("a kept line is new line %d, want 4", l.New)
	}
	if l := at("+eleven"); l.New != 11 {
		t.Errorf("+eleven is new line %d, want 11", l.New)
	}
	for _, l := range lines {
		if strings.HasPrefix(l.Text, "@@") || strings.HasPrefix(l.Text, "diff ") || strings.HasPrefix(l.Text, "+++") {
			if l.New != 0 {
				t.Errorf("header %q numbered %d", l.Text, l.New)
			}
		}
	}
	if got := ParsePatch(""); len(got) != 0 {
		t.Errorf("no patch: %+v", got)
	}
}

// A patch far over the limit is cut without git's whole output ever being held: the read stops at the limit.
func TestPatchRange_AHugePatchIsReadOnlyToTheLimit(t *testing.T) {
	dir := rangeRepo(t)
	gitIn(t, dir, "checkout", "-q", "task")
	big := strings.Repeat("a generated line of text that goes on for a while\n", 200000) // about 10 MB
	if err := os.WriteFile(filepath.Join(dir, "big.txt"), []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "add", "big.txt")
	gitIn(t, dir, "commit", "-qm", "big")
	p, cut, err := PatchRange(dir, "main", "task", "big.txt", 4096)
	if err != nil || !cut || len(p) > 4096 || !strings.HasSuffix(p, "\n") || !strings.Contains(p, "+a generated line") {
		t.Errorf("cut %v, %d bytes, %v", cut, len(p), err)
	}
	if _, _, err := PatchRange(dir, "main", "task", "big.txt", 4096); err != nil {
		t.Errorf("a second cut read: %v", err)
	}
}

// A patch exactly at the limit is whole: only one past it is cut.
func TestPatchRange_ExactlyAtTheLimit(t *testing.T) {
	dir := rangeRepo(t)
	whole, _, err := PatchRange(dir, "main", "task", "a.go", 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	p, cut, err := PatchRange(dir, "main", "task", "a.go", len(whole))
	if err != nil || cut || p != whole {
		t.Errorf("at the limit: cut %v, %v", cut, err)
	}
	if _, cut, _ := PatchRange(dir, "main", "task", "a.go", len(whole)-1); !cut {
		t.Error("one byte under the patch was not cut")
	}
}

// git's "\ No newline at end of file" is no line of either file: it is not numbered, and the lines after it are.
func TestParsePatch_NoNewlineAtEndOfFile(t *testing.T) {
	patch := "@@ -1,2 +1,2 @@\n a\n-b\n\\ No newline at end of file\n+B\n\\ No newline at end of file\n"
	lines := ParsePatch(patch)
	var marker, added PatchLine
	for _, l := range lines {
		switch l.Text {
		case `\ No newline at end of file`:
			marker = l
		case "+B":
			added = l
		}
	}
	if marker.New != 0 || added.New != 2 {
		t.Errorf("marker numbered %d, +B numbered %d (want 0 and 2): %+v", marker.New, added.New, lines)
	}
}
