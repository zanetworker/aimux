package tui

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// goldenName is the naming rule for golden screens: <view>-<state>-<W>x<H>,
// where <view> is a viewType constant without "view", lower-cased
// (viewLogs: logs), and <state> says what the screen shows.
var goldenName = regexp.MustCompile(`^([a-z]+)-([a-z0-9]+(?:-[a-z0-9]+)*)-(\d+)x(\d+)\.golden$`)

// viewNames reads the viewType constants from app.go, so a view added there
// is covered by this guard with nothing else to update.
func viewNames(t *testing.T) []string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), "app.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, decl := range f.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		inBlock := false
		for _, spec := range gen.Specs {
			vs := spec.(*ast.ValueSpec)
			if id, ok := vs.Type.(*ast.Ident); ok && id.Name == "viewType" {
				inBlock = true
			}
			if !inBlock {
				continue
			}
			for _, n := range vs.Names {
				if strings.HasPrefix(n.Name, "view") {
					names = append(names, strings.ToLower(strings.TrimPrefix(n.Name, "view")))
				}
			}
		}
	}
	if len(names) == 0 {
		t.Fatal("found no viewType constants in app.go")
	}
	return names
}

// TestScreens_EveryViewHasAGoldenScreen: each view has at least one golden
// screen that a test compares with, and every golden file is named
// <view>-<state>-<W>x<H> after a view that exists and is named, as a string
// literal, by a test (a golden left behind by a deleted test counts for
// nothing). Under -update the files may not be written yet, so it skips.
func TestScreens_EveryViewHasAGoldenScreen(t *testing.T) {
	if *updateGolden {
		t.Skip("-update writes the golden screens; run again without it to check coverage")
	}
	views := viewNames(t)
	sources := testSources(t)
	known := make(map[string]bool, len(views))
	for _, v := range views {
		known[v] = true
	}
	files, err := filepath.Glob(filepath.Join("testdata", "screens", "*.golden"))
	if err != nil {
		t.Fatal(err)
	}
	covered := make(map[string]bool)
	for _, f := range files {
		m := goldenName.FindStringSubmatch(filepath.Base(f))
		switch {
		case m == nil:
			t.Errorf("%s: name is not <view>-<state>-<W>x<H>.golden", filepath.Base(f))
		case !known[m[1]]:
			t.Errorf("%s: %q is not a view (views: %s)", filepath.Base(f), m[1], strings.Join(views, ", "))
		case !strings.Contains(sources, `"`+strings.TrimSuffix(filepath.Base(f), ".golden")+`"`):
			t.Errorf("%s: no test names it; delete the file or compare a screen with it", filepath.Base(f))
		default:
			covered[m[1]] = true
		}
	}
	var missing []string
	for _, v := range views {
		if !covered[v] {
			missing = append(missing, v)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Errorf("views with no golden screen: %s (add a test in screens_views_test.go and run it with -update)", strings.Join(missing, ", "))
	}
}

func TestGoldenName(t *testing.T) {
	for name, ok := range map[string]bool{
		"agents-empty-120x30.golden":    true,
		"logs-one-session-80x24.golden": true,
		"help-120x40.golden":            false, // no state
		"view-costs-120x30.golden":      true,  // well formed; the guard rejects "view" as no view
		"Agents-empty-120x30.golden":    false,
		"agents-empty-120x30":           false,
		"agents-empty.golden":           false,
	} {
		if got := goldenName.MatchString(name); got != ok {
			t.Errorf("%s: matches = %v, want %v", name, got, ok)
		}
	}
}

// testSources is the text of the package's test files, where golden screens
// are named as string literals.
func testSources(t *testing.T) string {
	t.Helper()
	files, err := filepath.Glob("*_test.go")
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, f := range files {
		data, err := os.ReadFile(f) // #nosec G304 -- this package's own test files
		if err != nil {
			t.Fatal(err)
		}
		b.Write(data)
	}
	return b.String()
}
