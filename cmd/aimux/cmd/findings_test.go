package cmd

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zanetworker/aimux/internal/controller"
)

func TestFindings_Text(t *testing.T) {
	report := controller.FindingsReport{Files: 2, Findings: []controller.UsageFinding{
		{ID: "sandboxes", Level: controller.FindingWarn, Title: "2 sandboxes are in Error",
			Rows: []controller.FindingRow{{Name: "eng-coding", Value: "in Error"}, {Name: "wingman-work", Value: "in Error"}},
			Fix:  "restart the gateway, which relaunches them"},
		{ID: "slow-tools", Level: controller.FindingNote, Title: "where tool time goes",
			Rows: []controller.FindingRow{{Name: "Bash", Value: "40.2m over 153 calls, 15.8s each"}}, Fix: "aimux cost --by tool"},
	}}
	var out bytes.Buffer
	if err := writeFindings(&out, report, "7d", false); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Worth a look, from the last 7d",
		"! 2 sandboxes are in Error",
		"    eng-coding    in Error",
		"    wingman-work  in Error",
		"    do: restart the gateway, which relaunches them",
		"  where tool time goes",
		"    Bash  40.2m over 153 calls, 15.8s each",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in:\n%s", want, out.String())
		}
	}
	// What a service needs is a sentence, and is shown whole.
	out.Reset()
	_ = writeFindings(&out, controller.FindingsReport{Files: 1, Findings: []controller.UsageFinding{{ID: "services", Level: controller.FindingWarn, Title: "1 service needs attention",
		Rows: []controller.FindingRow{{Name: "model proxy: build 394 is older than the CLI (398)", Value: "aimux upgrade model-proxy"}}}}}, "7d", false)
	if !strings.Contains(out.String(), "model proxy: build 394 is older than the CLI (398)  aimux upgrade model-proxy") {
		t.Errorf("a service's line was cut:\n%s", out.String())
	}
	// Nothing found is said, and so is the reason there is little to find from.
	out.Reset()
	_ = writeFindings(&out, controller.FindingsReport{Findings: []controller.UsageFinding{}}, "24h", false)
	if !strings.Contains(out.String(), "Nothing worth a look in the last 24h.") || !strings.Contains(out.String(), "No ledger has been written") {
		t.Errorf("empty: %s", out.String())
	}
	out.Reset()
	_ = writeFindings(&out, report, "7d", true)
	var decoded controller.FindingsReport
	if err := json.Unmarshal(out.Bytes(), &decoded); err != nil || len(decoded.Findings) != 2 || decoded.Findings[0].Rows[1].Name != "wingman-work" {
		t.Errorf("JSON: %v %s", err, out.String())
	}
}

// Only the names of the configured servers are read: nothing of an entry, which may hold a key.
func TestClaudeMCPServers_NamesOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".claude.json")
	if err := os.WriteFile(path, []byte(`{"numStartups": 3, "mcpServers": {"slack": {"command": "x", "env": {"TOKEN": "SECRET"}}, "claude.ai Gmail": {"type": "http", "url": "https://example.test"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := claudeMCPServers(path); !slices.Equal(got, []string{"claude.ai Gmail", "slack"}) {
		t.Errorf("servers %v", got)
	}
	for name, content := range map[string]string{"missing": "", "not json": "{", "no servers": `{"numStartups": 1}`} {
		p := filepath.Join(t.TempDir(), name)
		if content != "" {
			_ = os.WriteFile(p, []byte(content), 0o600)
		}
		if got := claudeMCPServers(p); len(got) != 0 {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// --fix prints text and asks questions: with --json it refuses rather than mix the two. An unknown id is
// said, with what there is.
func TestFindingsFix_Command(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	saved := jsonOutput
	defer func() { jsonOutput = saved }()

	jsonOutput = true
	c := newFindingsCmd()
	c.SetArgs([]string{"--fix", "anything"})
	c.SetOut(&bytes.Buffer{})
	c.SetErr(&bytes.Buffer{})
	if err := c.Execute(); err == nil || !strings.Contains(err.Error(), "--json") {
		t.Errorf("--fix with --json: %v", err)
	}

	jsonOutput = false
	c = newFindingsCmd()
	c.SetArgs([]string{"--fix", "nope"})
	c.SetOut(&bytes.Buffer{})
	c.SetErr(&bytes.Buffer{})
	if err := c.Execute(); err == nil || !strings.Contains(err.Error(), "nope:") {
		t.Errorf("--fix nope: %v", err)
	}
}

// A row name longer than the name column (remote serve's problem, with what can keep its restart from taking
// effect) is not cut: it goes on lines of its own, wrapped at 95 columns, and its value under it, whole; the other
// rows keep their columns.
func TestFindings_LongRowNameIsWrappedWhole(t *testing.T) {
	long := "remote serve: no health answer; " + remoteCaveat
	var out bytes.Buffer
	_ = writeFindings(&out, controller.FindingsReport{Files: 1, Findings: []controller.UsageFinding{{ID: "services", Level: controller.FindingWarn,
		Title: "2 services need attention", Rows: []controller.FindingRow{
			{Name: "model proxy: build 394 is older than the CLI (398)", Value: "aimux upgrade model-proxy"},
			{Name: long, Value: remoteFix}}}}}, "7d", false)
	want := `    model proxy: build 394 is older than the CLI (398)  aimux upgrade model-proxy
    remote serve: no health answer; if Wingman's fallback holds the socket, the restarted serve
      refuses until the fallback exits after 30 idle minutes or its pid, named in the job's
      log, is stopped
      ` + remoteFix + `
`
	if !strings.Contains(out.String(), want) {
		t.Errorf("findings:\n%s\nwant to contain:\n%s", out.String(), want)
	}
	// A name of exactly the column's width stays in it.
	out.Reset()
	edge := strings.Repeat("x", findingNameWidth)
	_ = writeFindings(&out, controller.FindingsReport{Files: 1, Findings: []controller.UsageFinding{{ID: "services", Title: "t",
		Rows: []controller.FindingRow{{Name: edge, Value: "v"}, {Name: "short", Value: "w"}}}}}, "7d", false)
	if !strings.Contains(out.String(), "    "+edge+"  v\n") {
		t.Errorf("a %d-column name left its column:\n%s", findingNameWidth, out.String())
	}
	// It sets the column's width: a shorter name beside it is padded to it.
	if pad := "    short" + strings.Repeat(" ", findingNameWidth-len("short")) + "  w\n"; !strings.Contains(out.String(), pad) {
		t.Errorf("a shorter name is not padded to the %d-column name:\n%s", findingNameWidth, out.String())
	}
}

// Names are measured in terminal cells: a name of 40 full-width characters (80 cells) goes on a line of its own,
// and one of 36 (72 cells) stays in the column, its value lined up with a narrow name's.
func TestFindings_NamesMeasuredInCells(t *testing.T) {
	var out bytes.Buffer
	wide, fits := strings.Repeat("界", 40), strings.Repeat("界", 36)
	_ = writeFindings(&out, controller.FindingsReport{Files: 1, Findings: []controller.UsageFinding{{ID: "services", Title: "t",
		Rows: []controller.FindingRow{{Name: wide, Value: "v1"}, {Name: fits, Value: "v2"}, {Name: "ab", Value: "v3"}}}}}, "7d", false)
	got := out.String()
	for _, want := range []string{"    " + wide + "\n      v1\n", "    " + fits + "  v2\n", "    ab" + strings.Repeat(" ", 70) + "  v3\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
}
