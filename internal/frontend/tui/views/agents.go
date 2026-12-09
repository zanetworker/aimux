package views

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/zanetworker/aimux/internal/agent"
	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/sessionstate"
)

// Column widths for the agents table.
const (
	colName   = 22
	colAgent  = 8
	colModel  = 12
	colLoc    = 8 // location: "local" or "k8s"
	colDir    = 8
	colBranch = 12
	colLast   = 14
	colCPU    = 5
	colMem    = 6
	colAge    = 6
	colCostA  = 8
	colROIA   = 8
)

// tableColumn is one column of the agents table: its id and its width.
type tableColumn struct {
	id    string
	width int
}

// tableColumns are the agents table's columns, in the order they are drawn.
var tableColumns = []tableColumn{
	{"name", colName}, {"agent", colAgent}, {"model", colModel}, {"loc", colLoc},
	{"dir", colDir}, {"branch", colBranch}, {"last", colLast}, {"cpu", colCPU},
	{"mem", colMem}, {"age", colAge}, {"cost", colCostA}, {"roi", colROIA},
}

// dropFirst is the order columns are given up in when the table is wider than
// its width: the least used first. Then NAME narrows (to 6), and only then is
// LAST, where "needs you" shows, given up. NAME is never dropped.
var dropFirst = []string{"roi", "mem", "cpu", "loc", "dir", "agent", "branch", "age", "cost", "model"}

// tableWidth is a row's width with these columns: a leading space, the
// columns, and one space between each two.
func tableWidth(cols []tableColumn) int {
	w := 1 + len(cols) - 1
	for _, c := range cols {
		w += c.width
	}
	return w
}

// layoutColumns returns the columns that fit width, in table order, with the
// name column narrowed (to 6 at least) when every other column is gone. With
// no width set (0) every column is drawn.
func layoutColumns(width int) []tableColumn {
	cols := append([]tableColumn(nil), tableColumns...)
	if width <= 0 {
		return cols
	}
	for _, id := range dropFirst {
		if tableWidth(cols) <= width {
			break
		}
		for i, c := range cols {
			if c.id == id {
				cols = append(cols[:i], cols[i+1:]...)
				break
			}
		}
	}
	// What still does not fit: the name gives it up, down to 6; then LAST goes
	// and the name takes the room back.
	over := max(tableWidth(cols)-width, 0)
	cols[0].width = max(cols[0].width-over, 6)
	if tableWidth(cols) > width { // with NAME alone left this changes nothing
		cols = cols[:1]
		cols[0].width = max(width-1, 6)
	}
	return cols
}

// joinCells draws one row: each column's cell, cut or padded to its width.
func joinCells(cols []tableColumn, cells map[string]string) string {
	var b strings.Builder
	b.WriteString(" ")
	for i, c := range cols {
		if i > 0 {
			b.WriteString(" ")
		}
		b.WriteString(padRight(ansi.Truncate(cells[c.id], c.width, ""), c.width))
	}
	return b.String()
}

var (
	// Table header: blue text on dark blue background.
	tableHeaderStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(lipgloss.Color("#5F87FF")).
				Background(lipgloss.Color("#1E293B"))

	// Selected row: dark blue background.
	agentSelectedStyle = lipgloss.NewStyle().Background(lipgloss.Color("#1E3A5F"))

	// Status icon styles.
	agentActiveIcon  = lipgloss.NewStyle().Foreground(lipgloss.Color("#22C55E")).Bold(true)
	agentIdleIcon    = lipgloss.NewStyle().Foreground(lipgloss.Color("#9CA3AF"))
	agentWaitingIcon = lipgloss.NewStyle().Foreground(lipgloss.Color("#F59E0B")).Bold(true)
	agentErrorIcon   = lipgloss.NewStyle().Foreground(lipgloss.Color("#EF4444")).Bold(true)
	agentMutedIcon   = lipgloss.NewStyle().Foreground(lipgloss.Color("#6B7280"))
)

// costColor returns a lipgloss style for the cost value based on thresholds.
func costColor(cost float64) lipgloss.Style {
	switch {
	case cost <= 0:
		return lipgloss.NewStyle().Foreground(lipgloss.Color("#6B7280")) // dim gray
	case cost < 10:
		return lipgloss.NewStyle().Foreground(lipgloss.Color("#E5E7EB")) // default
	case cost < 50:
		return lipgloss.NewStyle().Foreground(lipgloss.Color("#F59E0B")) // yellow
	default:
		return lipgloss.NewStyle().Foreground(lipgloss.Color("#EF4444")) // red
	}
}

func cpuColor(pct float64) lipgloss.Style {
	switch {
	case pct < 10:
		return lipgloss.NewStyle().Foreground(lipgloss.Color("#6B7280"))
	case pct < 50:
		return lipgloss.NewStyle().Foreground(lipgloss.Color("#F59E0B"))
	default:
		return lipgloss.NewStyle().Foreground(lipgloss.Color("#EF4444"))
	}
}

func memColor(mb uint64) lipgloss.Style {
	switch {
	case mb < 500:
		return lipgloss.NewStyle().Foreground(lipgloss.Color("#6B7280"))
	case mb < 1000:
		return lipgloss.NewStyle().Foreground(lipgloss.Color("#F59E0B"))
	default:
		return lipgloss.NewStyle().Foreground(lipgloss.Color("#EF4444"))
	}
}

// treeRow represents a single row in the agents table. Parent rows show the
// session; child rows show individual sub-processes when expanded.
type treeRow struct {
	agent      agent.Agent // the session agent (always set)
	isChild    bool        // true for sub-process rows
	childID    int         // index into GroupPIDs (only for child rows)
	isLast     bool        // last child in the group (for └─ vs ├─)
	isSubagent bool        // true for subagent rows
}

// AgentsView renders the main agents table with columns.
type AgentsView struct {
	agents       []agent.Agent
	rows         []treeRow // flattened tree rows for rendering
	cursor       int
	selectedKey  string       // rowKey of the selected row, kept across refreshes
	expanded     map[int]bool // PID -> expanded state
	width        int
	height       int
	filter       string
	sortField    string          // "", "name", "cost", "age", "model"
	stalePIDs    map[int]bool    // PIDs that came from cache (stale)
	starredFiles map[string]bool // session file paths that are starred
	hourlyRate   float64
}

// NewAgentsView creates a new AgentsView.
func NewAgentsView() *AgentsView {
	return &AgentsView{
		expanded:     make(map[int]bool),
		stalePIDs:    make(map[int]bool),
		starredFiles: make(map[string]bool),
	}
}

// SetAgents updates the list of agents with stable sort order.
// Preserves cursor position by tracking the selected PID across refreshes.
func (v *AgentsView) SetAgents(agents []agent.Agent) {
	// Sort with stable sort to prevent flickering between ticks.
	controller.SortAgents(agents, v.sortField)
	v.agents = agents
	v.buildTreeRows()

	// Restore cursor to the same row if it still exists
	if v.selectedKey != "" {
		for i, r := range v.rows {
			if rowKey(r) == v.selectedKey {
				v.cursor = i
				return
			}
		}
	}
	// Row gone or no previous selection - clamp cursor, and make the row now
	// under it the selection, so the next refresh follows that row.
	if v.cursor >= len(v.rows) {
		v.cursor = max(0, len(v.rows)-1)
	}
	if v.cursor >= 0 && v.cursor < len(v.rows) {
		v.selectedKey = rowKey(v.rows[v.cursor])
	}
}

// SelectAgent moves the cursor to the row of the given agent (matched as a
// row key, so a subagent row and its parent are told apart) and reports
// whether it is shown.
func (v *AgentsView) SelectAgent(a agent.Agent) bool {
	key := rowKey(treeRow{agent: a, isSubagent: a.IsSubagent()})
	if key == "" {
		return false
	}
	for i, r := range v.rows {
		if rowKey(r) == key {
			v.SetCursor(i)
			return true
		}
	}
	return false
}

// IndexOfSelected returns the index in agents of the selected row's agent, or
// -1. Callers that work on the agent list (not the rows on screen) use it to
// start from the selection.
func (v *AgentsView) IndexOfSelected(agents []agent.Agent) int {
	if v.cursor < 0 || v.cursor >= len(v.rows) {
		return -1
	}
	key := rowKey(v.rows[v.cursor])
	if key == "" {
		return -1
	}
	for i, a := range agents {
		if rowKey(treeRow{agent: a, isSubagent: a.IsSubagent()}) == key {
			return i
		}
	}
	return -1
}

// buildTreeRows builds the flat list of treeRows from the filtered agents.
// Parent rows are always present; child rows appear only for expanded agents.
// Subagent rows are nested under their parent agent.
func (v *AgentsView) buildTreeRows() {
	filtered := v.filtered()
	v.rows = make([]treeRow, 0, len(filtered))

	// Separate parents and subagents
	var parents []agent.Agent
	subByParent := make(map[int][]agent.Agent)
	for _, a := range filtered {
		if a.IsSubagent() {
			subByParent[a.ParentPID] = append(subByParent[a.ParentPID], a)
		} else {
			parents = append(parents, a)
		}
	}

	for _, a := range parents {
		v.rows = append(v.rows, treeRow{agent: a})

		// Existing process group expansion
		if v.expanded[a.PID] && a.GroupCount > 1 && len(a.GroupPIDs) > 0 {
			for i, pid := range a.GroupPIDs {
				if pid == a.PID {
					continue
				}
				v.rows = append(v.rows, treeRow{
					agent:   a,
					isChild: true,
					childID: i,
					isLast:  i == len(a.GroupPIDs)-1,
				})
			}
		}

		// Subagent children (always shown)
		subs := subByParent[a.PID]
		for i, sub := range subs {
			v.rows = append(v.rows, treeRow{
				agent:      sub,
				isChild:    true,
				isSubagent: true,
				isLast:     i == len(subs)-1,
			})
		}
	}
}

// rowKey identifies a row across refreshes. A process-group child row maps
// to its parent session, as the cursor returns to the parent. Rows without a
// PID (in-process subagents, Kubernetes agents, OpenShell sandboxes) are named
// by their subagent ID, sandbox name or session ID; the sandbox name comes
// first because a just-launched sandbox's launch session ID is dropped by later
// discovery. A row with none of these gets "", and the cursor keeps its index.
func rowKey(r treeRow) string {
	a := r.agent
	switch {
	case a.PID != 0:
		return "pid:" + strconv.Itoa(a.PID)
	case r.isSubagent && a.Subagent.ID != "":
		return "sub:" + a.Subagent.ID
	case r.isSubagent:
		return ""
	case a.SandboxName != "":
		return "sandbox:" + a.SandboxName
	case a.SessionID != "":
		return "session:" + a.SessionID
	}
	return ""
}

// SetSize sets the available width and height.
func (v *AgentsView) SetSize(w, h int) {
	v.width = w
	v.height = h
}

// SetFilter sets a filter string for agents and rebuilds the visible rows
// immediately so the table reflects the filter without waiting for the next
// discovery tick.
func (v *AgentsView) SetFilter(f string) {
	v.filter = f
	v.buildTreeRows()
	v.cursor, v.selectedKey = 0, ""
	if len(v.rows) > 0 {
		v.SetCursor(0) // also selects that row, so the next refresh keeps it
	}
}

// SetStalePIDs sets the map of PIDs that came from cache (stale).
func (v *AgentsView) SetStarredFiles(files map[string]bool) {
	v.starredFiles = files
}

func (v *AgentsView) SetHourlyRate(rate float64) {
	v.hourlyRate = rate
}

func (v *AgentsView) SetStalePIDs(pids map[int]bool) {
	v.stalePIDs = pids
}

// Selected returns the currently selected agent, or nil.
// If the cursor is on a child row, the parent session agent is returned.
func (v *AgentsView) Selected() *agent.Agent {
	if v.cursor >= 0 && v.cursor < len(v.rows) {
		r := &v.rows[v.cursor]
		return &r.agent
	}
	return nil
}

// Agents returns the current unfiltered agents list.
func (v *AgentsView) Agents() []agent.Agent {
	return v.agents
}

// Cursor returns the current cursor position.
func (v *AgentsView) Cursor() int {
	return v.cursor
}

// SetCursor moves the cursor to the given index, clamping to valid bounds,
// and updates the selected PID for cursor preservation across refreshes.
func (v *AgentsView) SetCursor(idx int) {
	if idx < 0 {
		idx = 0
	}
	if idx >= len(v.rows) {
		idx = len(v.rows) - 1
	}
	v.cursor = idx
	if idx >= 0 && idx < len(v.rows) {
		v.selectedKey = rowKey(v.rows[idx])
	}
}

// SortField returns the current sort field name.
func (v *AgentsView) SortField() string {
	return v.sortField
}

// Update handles key messages for navigation.
func (v *AgentsView) Update(msg tea.Msg) {
	if len(v.rows) == 0 {
		return
	}
	switch msg := msg.(type) {
	case tea.KeyMsg:
		switch msg.String() {
		case "j", "down":
			if v.cursor < len(v.rows)-1 {
				v.cursor++
			}
		case "k", "up":
			if v.cursor > 0 {
				v.cursor--
			}
		case "g":
			v.cursor = 0
		case "G":
			v.cursor = len(v.rows) - 1
		case "tab", "x":
			// Toggle expand/collapse for the selected agent's process tree.
			if v.cursor >= 0 && v.cursor < len(v.rows) {
				r := v.rows[v.cursor]
				pid := r.agent.PID
				if r.agent.GroupCount > 1 {
					v.expanded[pid] = !v.expanded[pid]
					v.buildTreeRows()
					// Keep cursor on the parent row after rebuild.
					for i, row := range v.rows {
						if !row.isChild && row.agent.PID == pid {
							v.cursor = i
							break
						}
					}
				}
			}
		case "s":
			// Cycle sort field
			switch v.sortField {
			case "":
				v.sortField = "name"
			case "name":
				v.sortField = "cost"
			case "cost":
				v.sortField = "cpu"
			case "cpu":
				v.sortField = "mem"
			case "mem":
				v.sortField = "age"
			case "age":
				v.sortField = "model"
			default:
				v.sortField = ""
			}
			// Re-sort now, not at the next refresh: the header shows the new
			// field at once, and the rows must match it. SetAgents keeps the
			// cursor on the selected row.
			v.SetAgents(v.agents)
		}
	}
	// Track the selected row for cursor preservation across refreshes
	if v.cursor >= 0 && v.cursor < len(v.rows) {
		v.selectedKey = rowKey(v.rows[v.cursor])
	}
}

// padRight pads a string with spaces so its visual (display) width reaches
// the target. Unlike fmt's %-*s, this correctly handles multi-byte UTF-8
// characters and ANSI escape sequences.
func padRight(s string, width int) string {
	w := lipgloss.Width(s)
	if w >= width {
		return s
	}
	return s + strings.Repeat(" ", width-w)
}

// View renders the agents table with headers and status icons.
func (v *AgentsView) View() string {
	var b strings.Builder

	// Build sort-indicator-aware column headers.
	nameHeader := "NAME"
	if v.sortField == "name" {
		nameHeader = "NAME \u25bc"
	}
	modelHeader := "MODEL"
	if v.sortField == "model" {
		modelHeader = "MODEL \u25bc"
	}
	ageHeader := "AGE"
	if v.sortField == "age" {
		ageHeader = "AGE \u25bc"
	}
	cpuHeader := "CPU"
	if v.sortField == "cpu" {
		cpuHeader = "CPU\u25bc"
	}
	memHeader := "MEM"
	if v.sortField == "mem" {
		memHeader = "MEM\u25bc"
	}
	costHeader := "COST"
	if v.sortField == "cost" {
		costHeader = "COST \u25bc"
	}

	// The columns that fit this width (the least used go first).
	cols := layoutColumns(v.width)
	if v.sortField != "" {
		visible := false
		for _, c := range cols {
			if c.id == v.sortField {
				visible = true
				break
			}
		}
		if !visible {
			nameHeader = strings.ToUpper(v.sortField) + "▼  NAME"
		}
	}

	// Header row: blue on dark blue.
	header := joinCells(cols, map[string]string{
		"name": nameHeader, "agent": "AGENT", "model": modelHeader, "loc": "LOC", "dir": "DIR",
		"branch": "BRANCH", "last": "LAST", "cpu": cpuHeader, "mem": memHeader, "age": ageHeader,
		"cost": costHeader, "roi": "ROI",
	})
	// Pad header to full width
	if lipgloss.Width(header) < v.width {
		header += strings.Repeat(" ", v.width-lipgloss.Width(header))
	}
	b.WriteString(tableHeaderStyle.Render(header))
	b.WriteString("\n")

	if len(v.rows) == 0 {
		b.WriteString(agentMutedIcon.Render("  No agents found."))
		return b.String()
	}

	// Determine visible range based on height (reserve 2 for header + border).
	visibleHeight := v.height - 2
	if visibleHeight < 1 {
		visibleHeight = len(v.rows)
	}
	start := 0
	if v.cursor >= visibleHeight {
		start = v.cursor - visibleHeight + 1
	}
	end := start + visibleHeight
	if end > len(v.rows) {
		end = len(v.rows)
	}

	for idx := start; idx < end; idx++ {
		r := v.rows[idx]
		var row string

		if r.isChild {
			row = v.renderChildRow(r, cols)
		} else {
			row = v.renderParentRow(r, cols)
		}
		if v.width > 0 {
			row = ansi.Truncate(row, v.width, "") // a process row is free text: never wider than the table
		}

		if idx == v.cursor {
			if lipgloss.Width(row) < v.width {
				row += strings.Repeat(" ", v.width-lipgloss.Width(row))
			}
			b.WriteString(agentSelectedStyle.Render(row))
		} else {
			b.WriteString(row)
		}
		b.WriteString("\n")
	}

	return b.String()
}

// renderParentRow renders a session row with status icon, name, and columns.
func (v *AgentsView) renderParentRow(r treeRow, cols []tableColumn) string {
	a := r.agent
	nameW := cols[0].width // the name column, narrowed in a narrow table
	icon := v.renderStatusIcon(a.Status, a.LastActivity)

	starPrefix := " "
	if v.starredFiles[a.SessionFile] {
		starPrefix = lipgloss.NewStyle().Foreground(lipgloss.Color("#F59E0B")).Render("★")
	}

	name := shownText(a.Name) // transcript and git text: drawn, never run
	if name == "" {
		name = a.ShortProject()
	}
	// The profile the session was started from, or that aimux started it at all (from no profile): kept whole
	// after the name, which gives up the room for it. A session started by hand has no tag.
	profileTag := ""
	switch {
	case a.Profile != "":
		profileTag = " ‹" + truncate(a.Profile, 10) + "›" // with the marks before the name and four letters of it, fits the column
	case a.Launcher != "":
		profileTag = " ‹" + truncate(a.Launcher, 10) + "›"
	}
	// A name column too narrow for the marks, 4 letters of the name and the
	// tag (a narrow terminal) keeps the name and drops the tag.
	if lipgloss.Width(starPrefix+"▸"+icon+" ")+4+lipgloss.Width(profileTag) > nameW {
		profileTag = ""
	}
	room := nameW - lipgloss.Width(profileTag)
	if a.GroupCount > 1 {
		badge := agentMutedIcon.Render(fmt.Sprintf("x%d", a.GroupCount))
		name = truncate(name, max(room-7, 4)) + " " + badge
	} else {
		name = truncate(name, max(room-3, 4))
	}
	nameCol := starPrefix + "▸" + icon + " " + name
	if profileTag != "" {
		// Whatever the marks before the name take, the name gives up, so the tag is never the part cut off.
		if a.GroupCount <= 1 {
			over := max(lipgloss.Width(nameCol)+lipgloss.Width(profileTag)-nameW, 0)
			name = truncate(name, max(lipgloss.Width(name)-over, 4))
			nameCol = starPrefix + "▸" + icon + " " + name
		}
		nameCol += lipgloss.NewStyle().Foreground(lipgloss.Color("#6B7280")).Render(profileTag)
	}

	// Render project badges after the name column.
	var badgeStr string
	for _, b := range a.Badges {
		style := lipgloss.NewStyle().Foreground(lipgloss.Color("#6B7280"))
		if b.Color != "" {
			style = style.Foreground(lipgloss.Color(b.Color))
		}
		badgeStr += style.Render(" [" + b.Value + "]")
	}
	nameCol += badgeStr

	// Clamp nameCol to the name column's width so subsequent columns align
	// (MaxWidth leaves a narrower one as it is).
	nameCol = lipgloss.NewStyle().MaxWidth(nameW).Render(nameCol)

	costRendered := costColor(a.EstCostUSD).Render(a.FormatCost())

	locRaw := agentLocation(a)
	locTrunc := truncate(locRaw, colLoc)
	var loc string
	switch locRaw {
	case "remote":
		loc = lipgloss.NewStyle().Foreground(lipgloss.Color("#37A3A3")).Render(padRight(locTrunc, colLoc))
	case "k8s":
		loc = lipgloss.NewStyle().Foreground(lipgloss.Color("#A772EF")).Render(padRight(locTrunc, colLoc))
	default:
		loc = lipgloss.NewStyle().Foreground(lipgloss.Color("#6B7280")).Render(padRight(locTrunc, colLoc))
	}

	branchDisplay := truncate(shownText(a.GitBranch), colBranch)
	if branchDisplay == "" {
		branchDisplay = padRight("", colBranch)
	} else if a.GitBranch == "main" || a.GitBranch == "master" {
		branchDisplay = lipgloss.NewStyle().Foreground(lipgloss.Color("#6B7280")).Render(padRight(branchDisplay, colBranch))
	} else {
		branchDisplay = lipgloss.NewStyle().Foreground(lipgloss.Color("#A78BFA")).Render(padRight(branchDisplay, colBranch))
	}

	cpuRendered := cpuColor(a.CPUPercent).Render(a.FormatCPU())
	memRendered := memColor(a.MemoryMB).Render(a.FormatMemory())

	row := joinCells(cols, map[string]string{
		"name":   nameCol,
		"agent":  truncate(a.ProviderName, colAgent),
		"model":  truncate(shownText(a.ShortModel()), colModel),
		"loc":    loc,
		"dir":    truncate(a.ShortDir(), colDir),
		"branch": branchDisplay,
		"last":   lastCol(a),
		"cpu":    cpuRendered,
		"mem":    memRendered,
		"age":    a.FormatAge(),
		"cost":   costRendered,
		"roi":    v.renderAgentROI(a),
	})

	// Apply dim styling if this agent is stale (from cache)
	if v.stalePIDs[a.PID] {
		dimStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#4B5563"))
		row = dimStyle.Render(row)
	}

	return row
}

// lastCol is the LAST column: "needs you" in the waiting colour while the
// session waits for the owner (the state service's activity), else the
// last action.
func lastCol(a agent.Agent) string {
	if a.Activity == string(sessionstate.NeedsYou) {
		return agentWaitingIcon.Render(padRight(sessionstate.NeedsYou.Label(), colLast))
	}
	return padRight(truncate(shownText(a.LastAction), colLast), colLast)
}

// roiClock is the time ROI is measured at; tests set it.
var roiClock = time.Now

// renderAgentROI computes and renders the ROI value for an active agent.
// Uses baseline 1.5x multiplier and active time from StartTime. A sandbox row has none: its StartTime is the
// sandbox's creation, not time worked.
func (v *AgentsView) renderAgentROI(a agent.Agent) string {
	duration := roiClock().Sub(a.StartTime)
	if a.EstCostUSD <= 0 || a.StartTime.IsZero() || duration < time.Minute || a.SandboxRow() {
		return lipgloss.NewStyle().Foreground(lipgloss.Color("#6B7280")).Render("--")
	}
	rate := v.hourlyRate
	if rate <= 0 {
		rate = 150.0
	}
	durationMin := duration.Minutes()
	mult := 1.5
	timeSavedMin := durationMin*mult - durationMin
	valueUSD := timeSavedMin * (rate / 60.0)
	netROI := valueUSD - a.EstCostUSD
	var roiStr string
	if netROI >= 1000 {
		roiStr = fmt.Sprintf("$%.1fK", netROI/1000)
	} else {
		dollars := int64(math.Round(netROI))
		if dollars < 0 {
			return lipgloss.NewStyle().Foreground(lipgloss.Color("#EF4444")).Render(fmt.Sprintf("-$%d", -dollars))
		}
		roiStr = fmt.Sprintf("$%d", dollars)
	}
	return lipgloss.NewStyle().Foreground(lipgloss.Color("#34D399")).Render(roiStr)
}

// renderChildRow renders a sub-process row with tree glyphs and process info.
func (v *AgentsView) renderChildRow(r treeRow, cols []tableColumn) string {
	glyph := "├─"
	if r.isLast {
		glyph = "└─"
	}

	if r.isSubagent {
		label := r.agent.Subagent.Type
		if label == "" {
			label = "subagent"
		}
		// The session row's columns, so the cells line up under the header;
		// the name column holds the tree glyph, the status icon and the type.
		a := r.agent
		return joinCells(cols, map[string]string{
			"name":  "  " + glyph + " " + a.Status.Icon() + " " + shownText(label), // 2: "general-purpose" fits the 22 columns
			"agent": truncate(a.ProviderName, colAgent),
			"model": truncate(shownText(a.ShortModel()), colModel),
			"age":   a.FormatAge(),
			"cost":  a.FormatCost(),
		})
	}

	treeGlyph := agentMutedIcon.Render("   " + glyph + " ")

	pid := 0
	if r.childID >= 0 && r.childID < len(r.agent.GroupPIDs) {
		pid = r.agent.GroupPIDs[r.childID]
	}

	pidStr := agentIdleIcon.Render(fmt.Sprintf("PID %d", pid))
	info := processInfo(pid)
	if info != "" {
		info = agentMutedIcon.Render("  " + info)
	}
	return treeGlyph + pidStr + info
}

func (v *AgentsView) renderStatusIcon(s agent.Status, lastActivity time.Time) string {
	icon := s.Icon()

	// Check for fading status color first.
	if fadeColor := agent.StatusFadeColor(s, lastActivity); fadeColor != "" {
		return lipgloss.NewStyle().Foreground(lipgloss.Color(fadeColor)).Render(icon)
	}

	switch s {
	case agent.StatusActive:
		return agentActiveIcon.Render(icon)
	case agent.StatusIdle:
		return agentIdleIcon.Render(icon)
	case agent.StatusWaitingPermission:
		return agentWaitingIcon.Render(icon)
	case agent.StatusError:
		return agentErrorIcon.Render(icon)
	default:
		return agentMutedIcon.Render(icon)
	}
}

func (v *AgentsView) filtered() []agent.Agent {
	return controller.FilterAgents(v.agents, v.filter)
}

func agentLocation(a agent.Agent) string {
	if a.Location != "" {
		return a.Location
	}
	if strings.HasPrefix(a.WorkingDir, "k8s://") {
		return "k8s"
	}
	return "local"
}

func truncate(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	if maxLen <= 3 {
		return s[:maxLen]
	}
	return s[:maxLen-3] + "..."
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
