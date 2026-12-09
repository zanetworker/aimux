package views

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/zanetworker/aimux/internal/agent"
	"github.com/zanetworker/aimux/internal/subagent"
)

func layoutFixture() []agent.Agent {
	start := time.Now().Add(-2 * time.Hour)
	return []agent.Agent{
		{PID: 1, Name: "api", ProviderName: "claude", Model: "claude-sonnet-4-6", WorkingDir: "/src/api",
			GitBranch: "feat/auth", Status: agent.StatusActive, StartTime: start, LastActivity: start, EstCostUSD: 1.5},
		{Name: "Explore", ParentPID: 1, ProviderName: "claude", Model: "claude-sonnet-4-6", Status: agent.StatusActive,
			StartTime: start, LastActivity: start, Subagent: subagent.Info{ID: "sub-1", Type: "Explore"}},
		{PID: 2, Name: "web", ProviderName: "codex", Model: "gpt-5", WorkingDir: "/src/web",
			GitBranch: "main", Status: agent.StatusIdle, StartTime: start, LastActivity: start},
	}
}

func headerOf(view string) string { return strings.Split(view, "\n")[0] }

// TestAgentsView_FitsItsWidth: no line of the table is wider than the width
// it is given, at any width.
func TestAgentsView_FitsItsWidth(t *testing.T) {
	for w := 24; w <= 220; w++ {
		v := NewAgentsView()
		v.SetSize(w, 20)
		v.SetAgents(layoutFixture())
		for i, line := range strings.Split(v.View(), "\n") {
			if got := lipgloss.Width(line); got > w {
				t.Fatalf("width %d: line %d is %d wide: %q", w, i, got, line)
			}
		}
	}
}

// TestAgentsView_ColumnsKeptByUse: as the width shrinks the table drops the
// least used columns first; NAME and LAST (where "needs you" shows) stay.
func TestAgentsView_ColumnsKeptByUse(t *testing.T) {
	for _, tc := range []struct {
		width      int
		want, gone []string
	}{
		{200, []string{"NAME", "AGENT", "MODEL", "LOC", "DIR", "BRANCH", "LAST", "CPU", "MEM", "AGE", "COST", "ROI"}, nil},
		{96, []string{"NAME", "AGENT", "MODEL", "BRANCH", "LAST", "AGE", "COST"}, []string{"ROI", "MEM", "CPU", "LOC", "DIR"}},
		{72, []string{"NAME", "MODEL", "LAST", "AGE", "COST"}, []string{"AGENT", "BRANCH", "ROI"}},
		{40, []string{"NAME", "LAST"}, []string{"MODEL", "COST"}},
	} {
		v := NewAgentsView()
		v.SetSize(tc.width, 20)
		v.SetAgents(layoutFixture())
		h := headerOf(v.View())
		for _, c := range tc.want {
			if !strings.Contains(h, c) {
				t.Errorf("width %d: header %q lacks %s", tc.width, h, c)
			}
		}
		for _, c := range tc.gone {
			if strings.Contains(h, " "+c+" ") || strings.HasSuffix(strings.TrimRight(h, " "), c) {
				t.Errorf("width %d: header %q still has %s", tc.width, h, c)
			}
		}
	}
}

// TestAgentsView_SubagentRowsLineUp: a subagent row's model sits under the
// MODEL header, as a session row's does.
func TestAgentsView_SubagentRowsLineUp(t *testing.T) {
	v := NewAgentsView()
	v.SetSize(200, 20)
	v.SetAgents(layoutFixture())
	lines := strings.Split(v.View(), "\n")
	// Display columns, not bytes: the tree glyphs and icons are several bytes.
	displayCol := func(line, sub string) int { return lipgloss.Width(line[:strings.Index(line, sub)]) }
	col := displayCol(lines[0], "MODEL")
	var sub string
	for _, l := range lines {
		if strings.Contains(l, "Explore") {
			sub = l
		}
	}
	if sub == "" {
		t.Fatal("no subagent row")
	}
	if got := displayCol(sub, "sonnet"); got != col {
		t.Errorf("subagent's model at column %d, MODEL header at %d:\n%s\n%s", got, col, lines[0], sub)
	}
}

// TestHeader_HeightIsWhatItDraws: the height the header reports, which the
// app subtracts from the screen, is the number of lines it draws, at any width.
func TestHeader_HeightIsWhatItDraws(t *testing.T) {
	for _, hint := range []string{"", "j/k:nav  Enter:open  ?:help"} {
		for w := 40; w <= 220; w += 4 {
			h := NewHeaderView()
			h.SetWidth(w)
			h.SetHint(hint)
			h.SetAgents(layoutFixture())
			if drawn := lipgloss.Height(h.View()); h.Height() != drawn {
				t.Fatalf("width %d hint %q: Height() = %d, View draws %d lines", w, hint, h.Height(), drawn)
			}
		}
	}
}

// TestHeader_NarrowIsOneSummaryLine: when the info boxes do not fit in one
// row, the header shows their figures on one line instead of wrapping them;
// where they fit, the boxes stay.
func TestHeader_NarrowIsOneSummaryLine(t *testing.T) {
	h := NewHeaderView()
	h.SetAgents(layoutFixture()) // the boxes are 73 wide
	h.SetWidth(60)
	view := h.View()
	if strings.Contains(view, "╭") {
		t.Errorf("boxes drawn at 60 columns, want one summary line:\n%s", view)
	}
	first := strings.Split(view, "\n")[0]
	for _, want := range []string{"Agents 3", "●2 working", "○1 idle", "$1.50"} {
		if !strings.Contains(first, want) {
			t.Errorf("summary line %q lacks %q", first, want)
		}
	}
	if lipgloss.Width(first) > 60 {
		t.Errorf("summary line is %d wide, want at most 60", lipgloss.Width(first))
	}

	h.SetWidth(100)
	if !strings.Contains(h.View(), "╭") {
		t.Errorf("no boxes at 100 columns, where they fit:\n%s", h.View())
	}
}

// TestTableWidth: a leading space, the columns, one space between each two.
func TestTableWidth(t *testing.T) {
	for _, tc := range []struct {
		cols []tableColumn
		want int
	}{
		{nil, 0},
		{[]tableColumn{{"name", 22}}, 23},
		{[]tableColumn{{"name", 22}, {"last", 14}}, 38},
		{[]tableColumn{{"name", 22}, {"model", 12}, {"last", 14}}, 51},
	} {
		if got := tableWidth(tc.cols); got != tc.want {
			t.Errorf("tableWidth(%v) = %d, want %d", tc.cols, got, tc.want)
		}
	}
	if got := tableWidth(tableColumns); got != 129 {
		t.Errorf("tableWidth(all) = %d, want 129", got)
	}
}

// TestLayoutColumns_Boundaries: a width exactly a table's width keeps it; one
// less drops the next column; below NAME alone, NAME narrows to 6 at least.
func TestLayoutColumns_Boundaries(t *testing.T) {
	ids := func(cols []tableColumn) string {
		var s []string
		for _, c := range cols {
			s = append(s, c.id)
		}
		return strings.Join(s, ",")
	}
	all := "name,agent,model,loc,dir,branch,last,cpu,mem,age,cost,roi"
	if got := ids(layoutColumns(129)); got != all {
		t.Errorf("at 129: %s, want all", got)
	}
	if got := ids(layoutColumns(128)); got != "name,agent,model,loc,dir,branch,last,cpu,mem,age,cost" {
		t.Errorf("at 128: %s, want roi dropped", got)
	}
	if got := ids(layoutColumns(0)); got != all {
		t.Errorf("with no width: %s, want all", got)
	}
	if got := layoutColumns(23); ids(got) != "name,last" || got[0].width != 7 {
		t.Errorf("at 23: %v, want name (7) and last: the name narrows before LAST goes", got)
	}
	if got := layoutColumns(15); got[0].width != 14 || tableWidth(got) != 15 {
		t.Errorf("at 15: %v, want name narrowed to 14", got)
	}
	if got := layoutColumns(3); got[0].width != 6 {
		t.Errorf("at 3: name width %d, want the floor of 6", got[0].width)
	}
	if tableColumns[0].width != colName {
		t.Error("layoutColumns changed the shared column list")
	}
}

// TestJoinCells: cells in column order, each cut or padded to its width, one
// space between, a leading space.
func TestJoinCells(t *testing.T) {
	cols := []tableColumn{{"a", 3}, {"b", 4}}
	if got := joinCells(cols, map[string]string{"a": "xy", "b": "123456"}); got != " xy  1234" {
		t.Errorf("joinCells = %q, want %q", got, " xy  1234")
	}
	if got := joinCells(cols, map[string]string{}); got != "         " {
		t.Errorf("empty cells = %q, want spaces", got)
	}
}

// TestParentRow_NameFitsANarrowedColumn: in a narrow table the name column
// narrows and the row stays within the width (whether the tag stays is
// TestParentRow_ProfileTagKeptNameFills).
func TestParentRow_NameFitsANarrowedColumn(t *testing.T) {
	for _, a := range []agent.Agent{
		{PID: 1, Name: "a-rather-long-session-name", Profile: "research", Status: agent.StatusIdle},
		{PID: 2, Name: "a-rather-long-session-name", GroupCount: 3, GroupPIDs: []int{2, 3, 4}, Status: agent.StatusIdle},
	} {
		v := NewAgentsView()
		v.SetSize(18, 10)
		v.SetAgents([]agent.Agent{a})
		row := strings.Split(v.View(), "\n")[1]
		if w := lipgloss.Width(row); w > 18 {
			t.Errorf("%+v: row is %d wide at 18: %q", a.Name, w, row)
		}
	}
}

// nameCell is the name column of a row: its first nameW columns after the
// leading space.
func nameCell(row string, nameW int) string {
	return ansi.Cut(row, 1, 1+nameW)
}

// TestParentRow_ProfileTagKeptNameFills: a session started from a profile
// shows the whole tag; the name gives up exactly the room the tag needs, so
// name and tag fill the name column. A column too narrow for both keeps the
// name and drops the tag.
func TestParentRow_ProfileTagKeptNameFills(t *testing.T) {
	session := agent.Agent{PID: 1, Name: "a-rather-long-session-name", Profile: "research", Status: agent.StatusIdle}
	v := NewAgentsView()
	v.SetSize(200, 10)
	v.SetAgents([]agent.Agent{session})
	cell := strings.TrimRight(nameCell(strings.Split(v.View(), "\n")[1], colName), " ")
	if !strings.HasSuffix(cell, "‹research›") {
		t.Errorf("name cell %q lost the profile tag", cell)
	}
	if got := lipgloss.Width(cell); got != colName {
		t.Errorf("name cell is %d wide, want the column's %d (the name takes the rest): %q", got, colName, cell)
	}

	narrow := NewAgentsView()
	narrow.SetSize(18, 10) // name column 17: marks 4 + name 4 + tag 11 do not fit
	narrow.SetAgents([]agent.Agent{session})
	cell = nameCell(strings.Split(narrow.View(), "\n")[1], 17)
	if strings.Contains(cell, "‹") || !strings.Contains(cell, "a-rather") {
		t.Errorf("narrow name cell %q: want the name kept and the tag dropped", cell)
	}
}

// TestParentRow_GroupBadge: a grouped session's name gives up 7 columns for
// the marks and the xN badge.
func TestParentRow_GroupBadge(t *testing.T) {
	name := "a-rather-long-session-name"
	v := NewAgentsView()
	v.SetSize(200, 10)
	v.SetAgents([]agent.Agent{{PID: 2, Name: name, GroupCount: 3, GroupPIDs: []int{2, 3, 4}, Status: agent.StatusIdle}})
	cell := ansi.Strip(nameCell(strings.Split(v.View(), "\n")[1], colName))
	if want := truncate(name, colName-7) + " x3"; !strings.Contains(cell, want) {
		t.Errorf("name cell %q, want it to hold %q", cell, want)
	}
}

// TestAgentsView_ProcessRowsCutToWidth: an expanded process group's rows are
// free text; in a narrow table they are cut to its width. With no width set
// they are drawn whole.
func TestAgentsView_ProcessRowsCutToWidth(t *testing.T) {
	grouped := agent.Agent{PID: 2, Name: "web", GroupCount: 2, GroupPIDs: []int{2, 4242424}, Status: agent.StatusIdle}
	v := NewAgentsView()
	v.SetSize(12, 10)
	v.SetAgents([]agent.Agent{grouped})
	v.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("x")}) // expand
	for i, l := range strings.Split(v.View(), "\n") {
		if w := lipgloss.Width(l); w > 12 {
			t.Errorf("line %d is %d wide at 12: %q", i, w, l)
		}
	}
	unsized := NewAgentsView()
	unsized.SetAgents([]agent.Agent{grouped})
	unsized.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("x")})
	if !strings.Contains(unsized.View(), "PID 4242424") {
		t.Errorf("with no width the process row is not drawn whole:\n%s", unsized.View())
	}
}

func TestAgentsView_HiddenSortIndicator(t *testing.T) {
	v := NewAgentsView()
	v.SetSize(72, 20)
	v.SetAgents(layoutFixture())
	for _, field := range []string{"NAME", "COST", "CPU", "MEM", "AGE", "MODEL"} {
		v.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})
		header := headerOf(v.View())
		if !strings.Contains(strings.ReplaceAll(header, " ", ""), field+"▼") || strings.Count(header, "▼") != 1 {
			t.Errorf("%s sort: %s", field, header)
		}
	}
}

func TestAgentsView_EarlyROI(t *testing.T) {
	for _, tc := range []struct {
		age  time.Duration
		cost float64
		want string
	}{
		{0, 1, "--"}, {10 * time.Second, .5, "--"}, {time.Minute, 5.25, "-$4"}, {time.Minute, 1.5, "$0"}, {2 * time.Minute, .5, "$2"},
	} {
		v := NewAgentsView()
		v.SetSize(200, 20)
		v.SetAgents([]agent.Agent{{PID: 1, Name: "sample", StartTime: time.Now().Add(-tc.age), EstCostUSD: tc.cost}})
		cols := strings.Fields(strings.Split(v.View(), "\n")[1])
		if got := cols[len(cols)-1]; got != tc.want {
			t.Errorf("age=%s cost=%v: got ROI %s, want %s", tc.age, tc.cost, got, tc.want)
		}
	}
}

// TestAgentsView_ROIAtExactlyOneMinute: ROI waits until a session has run a
// full minute, measured on the view's clock.
func TestAgentsView_ROIAtExactlyOneMinute(t *testing.T) {
	start := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	defer func(c func() time.Time) { roiClock = c }(roiClock)
	for _, tc := range []struct {
		after time.Duration
		want  string
	}{{59 * time.Second, "--"}, {time.Minute, "-$4"}} {
		roiClock = func() time.Time { return start.Add(tc.after) }
		v := NewAgentsView()
		v.SetSize(200, 20)
		v.SetAgents([]agent.Agent{{PID: 1, Name: "sample", StartTime: start, EstCostUSD: 5.25}})
		cols := strings.Fields(strings.Split(v.View(), "\n")[1])
		if got := cols[len(cols)-1]; got != tc.want {
			t.Errorf("after %s: ROI %s, want %s", tc.after, got, tc.want)
		}
	}
}

// TestAgentsView_ROINoCostNoFigure: a session with no cost known shows --,
// however long it has run.
func TestAgentsView_ROINoCostNoFigure(t *testing.T) {
	start := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	defer func(c func() time.Time) { roiClock = c }(roiClock)
	roiClock = func() time.Time { return start.Add(2 * time.Hour) }
	v := NewAgentsView()
	v.SetSize(200, 20)
	v.SetAgents([]agent.Agent{{PID: 1, Name: "sample", StartTime: start, EstCostUSD: 0}})
	cols := strings.Fields(strings.Split(v.View(), "\n")[1])
	if got := cols[len(cols)-1]; got != "--" {
		t.Errorf("no cost after 2h: ROI %s, want --", got)
	}
}

// TestAgentsView_ROISandboxRowNoFigure: a sandbox row's age is the sandbox's life, not time worked, so it shows no
// ROI even with a cost; a session in a sandbox (it has a session id) still has one.
func TestAgentsView_ROISandboxRowNoFigure(t *testing.T) {
	start := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	defer func(c func() time.Time) { roiClock = c }(roiClock)
	roiClock = func() time.Time { return start.Add(2 * time.Hour) }
	for _, tc := range []struct {
		a    agent.Agent
		want string
	}{
		{agent.Agent{Name: "box", SandboxName: "box", Location: "remote", StartTime: start, EstCostUSD: 0.08, CostFromLedger: true}, "--"},
		{agent.Agent{PID: 1, Name: "box", SessionID: "s", SandboxName: "box", StartTime: start, EstCostUSD: 0.08}, "$150"},
	} {
		v := NewAgentsView()
		v.SetSize(200, 20)
		v.SetAgents([]agent.Agent{tc.a})
		cols := strings.Fields(strings.Split(v.View(), "\n")[1])
		if got := cols[len(cols)-1]; got != tc.want {
			t.Errorf("session %q: ROI %s, want %s", tc.a.SessionID, got, tc.want)
		}
	}
}
