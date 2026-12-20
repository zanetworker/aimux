package views

import (
	"errors"
	"fmt"
	"github.com/charmbracelet/x/ansi"
	"os"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/zanetworker/aimux/internal/agent"
	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/trace"
)

// --- Styles ---

var (
	dimStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("#6B7280"))

	// Turn header
	turnHeaderStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#5F87FF")).Bold(true)
	turnRuleStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#374151"))
	turnSelectedBg = lipgloss.NewStyle().
			Background(lipgloss.Color("#1E3A5F"))
	turnMetaStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#9CA3AF"))

	// Section labels
	inputLabelStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#06B6D4")).Bold(true)
	actionLabelStyle = lipgloss.NewStyle().
				Foreground(lipgloss.Color("#F59E0B")).Bold(true)
	outputLabelStyle = lipgloss.NewStyle().
				Foreground(lipgloss.Color("#22C55E")).Bold(true)
	diffLabelStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#A78BFA")).Bold(true)

	// Content
	toolNameStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("#F59E0B"))
	toolArrowStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("#374151"))
	inputTextStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("#E5E7EB"))
	outputTextStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("#D1FAE5"))

	// Tool success/failure
	toolSuccessStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("#22C55E"))
	toolFailStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("#EF4444"))

	// Diff
	diffAddStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("#22C55E"))
	diffRemoveStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("#EF4444"))

	// Stats bar
	statsStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#9CA3AF")).
			Background(lipgloss.Color("#1E293B")).
			Bold(true)

	// Annotation badges
	annotGoodStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#111827")).
			Background(lipgloss.Color("#22C55E")).
			Bold(true)
	annotBadStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#111827")).
			Background(lipgloss.Color("#EF4444")).
			Bold(true)
	annotWasteStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#111827")).
			Background(lipgloss.Color("#F59E0B")).
			Bold(true)

	// Cost style
	costStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("#F59E0B"))

	// Filter
	filterActiveStyle = lipgloss.NewStyle().
				Foreground(lipgloss.Color("#111827")).
				Background(lipgloss.Color("#06B6D4")).
				Bold(true)
)

// --- Messages ---

// AnnotationMsg is emitted when the user annotates a turn. app.go handles
// persistence; this view only tracks the label in memory.
type AnnotationMsg struct {
	Turn  int
	Label string // "" means remove
	Note  string // free-text rationale (set via 'n' key)
}

// --- Data model ---

// TraceTurn is an alias for trace.Turn, kept for backward compatibility
// within the views package. All parsing now happens in the provider layer.
type TraceTurn = trace.Turn

// ToolSpan is an alias for trace.ToolSpan, kept for backward compatibility
// within the views package.
type ToolSpan = trace.ToolSpan

// --- LogsView ---

// TraceParser is a function that reads a file and returns parsed trace turns.
// Each provider supplies its own parser via Provider.ParseTrace.
type TraceParser func(filePath string) ([]trace.Turn, error)

// ErrLiveTrace is returned by a TraceParser with turns that did not come
// from the file (an OTEL fallback): they are valid, but they change while
// the file does not, so the views reload them on every refresh instead of
// skipping an unchanged file.
var ErrLiveTrace = errors.New("trace turns are not from the session file")

// LogsView renders a structured conversation trace grouped by turns.
// Each turn shows INPUT (user), ACTIONS (tools), and OUTPUT (assistant)
// sections inspired by MLflow/Braintrust trace UIs.
type LogsView struct {
	turns           []TraceTurn // what is drawn: raw with every text field made safe (shownCopy)
	raw             []TraceTurn // as parsed, for export and annotations
	filePath        string
	parser          TraceParser
	sessionCost     float64 // session-level cost from agent.EstCostUSD
	sandboxTotal    bool    // sessionCost is the sandbox's ledger total, not the shown session's (agent.SandboxTotal)
	width           int
	height          int
	cursor          int
	expanded        map[int]bool
	pid             int
	filterText      string
	filterMode      bool
	filterInput     TextInput
	annotations     map[int]string
	notes           map[int]string // free-text notes per turn
	noteMode        bool           // true when typing a note
	noteInput       TextInput
	noteTurn        int       // which turn the note is for
	compact         bool      // when true, hides the interactive status bar (for preview pane)
	scrollOffset    int       // line-level scroll offset within the rendered view
	warning         string    // provider-specific warning shown above turns
	showCostPerTurn bool      // when true, shows cost/tokens inline after each turn
	partial         bool      // turns are the end of the session only (a tail read)
	stamp           fileStamp // the file as it was when turns were parsed
	stampPath       string    // the path stamp belongs to; "" when turns may be stale
}

// fileStamp is a file's size and modification time: Claude Code and the
// other harnesses only append to their transcripts, so an unchanged stamp
// means an unchanged trace.
type fileStamp struct {
	size int64
	mod  time.Time
}

// statStamp returns path's stamp; false when it cannot be read (no path,
// no file yet).
func statStamp(path string) (fileStamp, bool) {
	if path == "" {
		return fileStamp{}, false
	}
	fi, err := os.Stat(path)
	if err != nil {
		return fileStamp{}, false
	}
	return fileStamp{size: fi.Size(), mod: fi.ModTime()}, true
}

// NewLogsView creates a new LogsView for the given PID and log file path.
// The parser function is called during Reload() to parse the session file
// into structured trace turns. If parser is nil, Reload returns no turns.
func NewLogsView(pid int, filePath string, parser TraceParser) *LogsView {
	v := &LogsView{
		pid:         pid,
		filePath:    filePath,
		parser:      parser,
		expanded:    make(map[int]bool),
		annotations: make(map[int]string),
		notes:       make(map[int]string),
	}
	v.Reload()
	return v
}

// FilePath returns the current file path for the trace data source.
func (v *LogsView) FilePath() string {
	return v.filePath
}

// SetWarning sets a provider-specific warning shown above the trace turns.
func (v *LogsView) SetWarning(msg string) {
	v.warning = msg
}

// SetFilePath updates the file path for the trace data source.
// Used when the session file isn't available at creation time
// but is discovered later (e.g., newly launched agents).
func (v *LogsView) SetFilePath(path string) {
	v.filePath = path
}

// SetCostOf sets the cost the trace summary shows: the row's, which for a sandbox row priced from the ledger is the
// sandbox's total over every session recorded in it, and is labelled so.
func (v *LogsView) SetCostOf(a agent.Agent) {
	v.sessionCost, v.sandboxTotal = a.EstCostUSD, a.SandboxTotal()
}

// SetSize sets the available width and height.
func (v *LogsView) SetSize(w, h int) {
	v.width = w
	v.height = h
}

// Turns returns the trace turns as parsed, for export and annotations.
func (v *LogsView) Turns() []TraceTurn {
	return v.raw
}

// shownTurns returns the turns as drawn: every text field safe for the terminal.
func (v *LogsView) shownTurns() []TraceTurn {
	return v.turns
}

// HasActiveFilter returns true if the logs view has a filter, note input, or filter mode active.
func (v *LogsView) HasActiveFilter() bool {
	return v.filterMode || v.filterText != "" || v.noteMode
}

// SetNotes loads notes from external storage.
func (v *LogsView) SetNotes(n map[int]string) {
	if n == nil {
		v.notes = make(map[int]string)
	} else {
		v.notes = n
	}
}

// Notes returns the current notes map for export.
func (v *LogsView) Notes() map[int]string {
	return v.notes
}

// IsAtBottom returns true if the cursor is at the last turn.
// Used to decide whether live trace updates should auto-follow.
func (v *LogsView) IsAtBottom() bool {
	return len(v.turns) == 0 || v.cursor >= len(v.turns)-1
}

// SnapToBottom moves the cursor to the last turn and resets scroll offset.
func (v *LogsView) SnapToBottom() {
	if len(v.turns) > 0 {
		v.cursor = len(v.turns) - 1
	}
	v.scrollOffset = 0
}

// IsAtTop returns true if the cursor is at the first turn with no scroll offset.
func (v *LogsView) IsAtTop() bool {
	return v.cursor == 0 && v.scrollOffset == 0
}

// SelectTurnAt puts the cursor on the turn a moment falls in (controller.TurnAt), so a call found elsewhere by
// its time is on the screen. It reports whether there was a turn to select.
func (v *LogsView) SelectTurnAt(at time.Time) bool {
	i := controller.TurnAt(v.turns, at)
	if i < 0 {
		return false
	}
	v.cursor, v.scrollOffset = i, 0
	return true
}

// ScrollCursorDown moves the cursor down one turn (for external callers).
func (v *LogsView) ScrollCursorDown() {
	if v.cursor < len(v.turns)-1 {
		v.cursor++
		v.scrollOffset = 0
	}
}

// ScrollCursorUp moves the cursor up one turn (for external callers).
func (v *LogsView) ScrollCursorUp() {
	if v.cursor > 0 {
		v.cursor--
		v.scrollOffset = 0
	}
}

// ToggleCostPerTurn toggles the cost-per-turn display mode.
func (v *LogsView) ToggleCostPerTurn() {
	v.showCostPerTurn = !v.showCostPerTurn
}

// NoteMode returns true if the user is currently typing a note.
func (v *LogsView) NoteMode() bool {
	return v.noteMode
}

// NoteInput returns the current note input text and turn number.
func (v *LogsView) NoteInput() (string, int) {
	return v.noteInput.Value(), v.noteTurn
}

// Annotations returns the current annotations map.
func (v *LogsView) Annotations() map[int]string {
	return v.annotations
}

// SetAnnotations loads a set of turn annotations from external storage.
func (v *LogsView) SetAnnotations(a map[int]string) {
	if a == nil {
		v.annotations = make(map[int]string)
	} else {
		v.annotations = a
	}
}

// Reload reads and parses the session file into turns using the provider's
// parser. Preserves the cursor position unless new turns were added while
// the cursor was at the bottom (auto-follow mode). It does nothing when the
// file's size and mtime are those of the last parse that gave turns: a
// refresh calls it every few seconds and transcripts reach hundreds of MB.
// An empty or live result (ErrLiveTrace: OTEL data, which grows without
// the file changing) is never trusted that way.
func (v *LogsView) Reload() {
	if v.parser == nil {
		v.turns, v.raw = nil, nil
		return
	}

	stamp, stamped := statStamp(v.filePath)
	if stamped && len(v.turns) > 0 && v.stampPath == v.filePath && stamp == v.stamp {
		return
	}

	turns, err := v.parser(v.filePath)
	live := errors.Is(err, ErrLiveTrace)
	if err != nil && !live {
		v.turns, v.raw = nil, nil
		v.stampPath = ""
		return
	}
	v.SetTurns(turns)
	if stamped && len(turns) > 0 && !live {
		v.stamp, v.stampPath = stamp, v.filePath
	} else {
		v.stampPath = ""
	}
}

// SetTurns replaces the turns with ones parsed elsewhere (the preview parses
// off the UI goroutine), keeping the cursor as Reload does.
func (v *LogsView) SetTurns(turns []trace.Turn) {
	prevCount := len(v.turns)
	prevCursor := v.cursor
	atBottom := prevCursor >= prevCount-1

	v.raw = turns
	v.turns, _ = shownCopy(turns).([]trace.Turn)

	if len(v.turns) == 0 {
		v.cursor = 0
		return
	}

	if atBottom && len(v.turns) > prevCount {
		// Was following -- stay at the new bottom
		v.cursor = len(v.turns) - 1
	} else if prevCursor < len(v.turns) {
		// Stay at the same position
		v.cursor = prevCursor
	} else {
		v.cursor = len(v.turns) - 1
	}
}

// SetPartial marks the turns as the end of the session only, so the summary
// says "last N turns" rather than presenting N as the session's total.
func (v *LogsView) SetPartial(partial bool) {
	v.partial = partial
}

// visibleTurns returns the turns that match the current filter.
func (v *LogsView) visibleTurns() []TraceTurn {
	if v.filterText == "" {
		return v.turns
	}
	needle := strings.ToLower(v.filterText)
	var result []TraceTurn
	for _, t := range v.turns {
		if turnMatchesFilter(t, needle) {
			result = append(result, t)
		}
	}
	return result
}

func turnMatchesFilter(t TraceTurn, needle string) bool {
	for _, line := range t.UserLines {
		if strings.Contains(strings.ToLower(line), needle) {
			return true
		}
	}
	for _, a := range t.Actions {
		if strings.Contains(strings.ToLower(a.Name), needle) {
			return true
		}
		if strings.Contains(strings.ToLower(a.Snippet), needle) {
			return true
		}
	}
	for _, line := range t.OutputLines {
		if strings.Contains(strings.ToLower(line), needle) {
			return true
		}
	}
	return false
}

// annotation labels cycle: good -> bad -> wasteful -> (remove)
var annotationCycle = []string{"good", "bad", "wasteful", ""}

// Update handles key messages for turn navigation. Returns a tea.Cmd when
// an annotation change needs to propagate to app.go for persistence.
func (v *LogsView) Update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case tea.KeyMsg:
		// Note input mode
		if v.noteMode {
			return v.handleNoteKey(msg)
		}
		// Filter mode input
		if v.filterMode {
			return v.handleFilterKey(msg)
		}

		visible := v.visibleTurns()
		if len(visible) == 0 && msg.String() != "/" && msg.String() != "esc" {
			return nil
		}

		switch msg.String() {
		case "j", "down":
			// If current turn is expanded, scroll line-by-line within it
			if v.cursor < len(visible) && v.expanded[visible[v.cursor].Number] {
				v.scrollOffset++
				// Clamping happens in View()
			} else if v.cursor < len(visible)-1 {
				v.cursor++
				v.scrollOffset = 0
			} else {
				// Wrap to first turn
				v.cursor = 0
				v.scrollOffset = 0
			}
		case "k", "up":
			if v.cursor < len(visible) && v.expanded[visible[v.cursor].Number] && v.scrollOffset > 0 {
				v.scrollOffset--
			} else if v.cursor > 0 {
				v.cursor--
				v.scrollOffset = 0
			} else {
				// Wrap to last turn
				v.cursor = len(visible) - 1
				v.scrollOffset = 0
			}
		case "J":
			// Fast scroll down (10 lines) within expanded turn
			if v.cursor < len(visible) && v.expanded[visible[v.cursor].Number] {
				v.scrollOffset += 10
			}
		case "K":
			// Fast scroll up (10 lines) within expanded turn
			if v.cursor < len(visible) && v.expanded[visible[v.cursor].Number] && v.scrollOffset > 0 {
				v.scrollOffset -= 10
				if v.scrollOffset < 0 {
					v.scrollOffset = 0
				}
			}
		case "n":
			// Jump to next turn, wrap to first
			v.scrollOffset = 0
			if v.cursor < len(visible)-1 {
				v.cursor++
			} else {
				v.cursor = 0
			}
		case "p":
			// Jump to previous turn, wrap to last
			v.scrollOffset = 0
			if v.cursor > 0 {
				v.cursor--
			} else {
				v.cursor = len(visible) - 1
			}
		case "c":
			// Collapse all expanded turns
			v.expanded = make(map[int]bool)
			v.scrollOffset = 0
		case "g":
			v.cursor = 0
			v.scrollOffset = 0
		case "G":
			v.cursor = len(visible) - 1
			v.scrollOffset = 0
		case "enter":
			if len(visible) > 0 && v.cursor < len(visible) {
				turnNum := visible[v.cursor].Number
				v.expanded[turnNum] = !v.expanded[turnNum]
				v.scrollOffset = 0 // reset scroll when toggling
			}
		case " ":
			// Space jumps to next turn, wrap to first
			v.scrollOffset = 0
			if v.cursor < len(visible)-1 {
				v.cursor++
			} else {
				v.cursor = 0
			}
		case "d":
			// Page down: scroll by half the visible height (lines, not turns)
			halfPage := v.height / 2
			if halfPage < 1 {
				halfPage = 5
			}
			v.scrollOffset += halfPage
		case "u":
			// Page up: scroll by half the visible height
			halfPage := v.height / 2
			if halfPage < 1 {
				halfPage = 5
			}
			v.scrollOffset -= halfPage
			if v.scrollOffset < 0 {
				v.scrollOffset = 0
			}
		case "/":
			v.filterMode = true
			v.filterInput.Reset()
			return nil
		case "esc":
			if v.filterText != "" {
				v.filterText = ""
				v.cursor = 0
				return nil
			}
		case "a":
			// Cycle annotation on current turn (a = annotate)
			if len(visible) == 0 || v.cursor >= len(visible) {
				return nil
			}
			turnNum := visible[v.cursor].Number
			current := v.annotations[turnNum]
			next := ""
			for i, label := range annotationCycle {
				if label == current {
					next = annotationCycle[(i+1)%len(annotationCycle)]
					break
				}
			}
			if next == "" && current == "" {
				// First press when no annotation: set to "good"
				next = "good"
			}
			if next == "" {
				delete(v.annotations, turnNum)
			} else {
				v.annotations[turnNum] = next
			}
			return func() tea.Msg {
				return AnnotationMsg{Turn: turnNum, Label: next}
			}
		case "N":
			// Open note input for current turn
			if len(visible) == 0 || v.cursor >= len(visible) {
				return nil
			}
			turnNum := visible[v.cursor].Number
			// Must have an annotation label first
			if v.annotations[turnNum] == "" {
				return nil
			}
			v.noteMode = true
			v.noteTurn = turnNum
			v.noteInput.SetValue(v.notes[turnNum]) // pre-fill with existing note
			return nil
		}
	}
	return nil
}

// handleNoteKey processes keystrokes while in note input mode.
func (v *LogsView) handleNoteKey(msg tea.KeyMsg) tea.Cmd {
	switch msg.String() {
	case "enter":
		v.noteMode = false
		turnNum := v.noteTurn
		note := v.noteInput.Value()
		if note != "" {
			v.notes[turnNum] = note
		} else {
			delete(v.notes, turnNum)
		}
		label := v.annotations[turnNum]
		return func() tea.Msg {
			return AnnotationMsg{Turn: turnNum, Label: label, Note: note}
		}
	case "esc":
		v.noteMode = false
		v.noteInput.Reset()
		return nil
	default:
		v.noteInput.HandleKey(msg)
		return nil
	}
}

func (v *LogsView) handleFilterKey(msg tea.KeyMsg) tea.Cmd {
	switch msg.String() {
	case "enter":
		v.filterMode = false
		v.filterText = v.filterInput.Value()
		v.cursor = 0
		return nil
	case "esc":
		v.filterMode = false
		v.filterInput.Reset()
		return nil
	default:
		v.filterInput.HandleKey(msg)
		return nil
	}
}

// View renders the trace view with structured turns.
func (v *LogsView) View() string {
	visible := v.visibleTurns()

	if len(visible) == 0 && len(v.turns) == 0 {
		return dimStyle.Render("  No trace entries found for this session.")
	}

	// Render all lines, tracking where the cursor turn starts
	var allLines []string

	// Provider warning
	if v.warning != "" {
		warnStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#F59E0B"))
		allLines = append(allLines, warnStyle.Render("  "+v.warning))
		allLines = append(allLines, "") // spacer
	}

	// Stats summary at the top
	allLines = append(allLines, v.renderStats())
	allLines = append(allLines, "") // spacer

	// Filter indicator
	if v.filterText != "" {
		allLines = append(allLines, "  "+filterActiveStyle.Render(" FILTER: "+v.filterText+" ")+
			dimStyle.Render(fmt.Sprintf("  %d/%d turns", len(visible), len(v.turns))))
		allLines = append(allLines, "") // spacer
	}

	if len(visible) == 0 {
		allLines = append(allLines, dimStyle.Render("  No turns match the current filter."))
	}

	cursorLineStart := len(allLines)

	for i, turn := range visible {
		if i == v.cursor {
			cursorLineStart = len(allLines)
		}

		isSelected := i == v.cursor
		isExpanded := v.expanded[turn.Number]

		lines := v.renderTurn(turn, isSelected, isExpanded)
		allLines = append(allLines, lines...)
	}

	// Scroll window: start at cursor turn header, then apply line-level offset
	visibleHeight := v.height - 1 // a row for the status bar
	if v.compact {
		visibleHeight = v.height // no status bar in compact mode
	}
	if visibleHeight < 1 {
		visibleHeight = len(allLines)
	}

	// Base position: show the selected turn's header at the top
	start := cursorLineStart + v.scrollOffset
	if start < 0 {
		start = 0
		v.scrollOffset = -cursorLineStart // clamp
	}

	end := start + visibleHeight
	if end > len(allLines) {
		end = len(allLines)
		start = end - visibleHeight
		if start < 0 {
			start = 0
		}
	}

	// Clamp scroll offset so it doesn't go past the content
	maxOffset := len(allLines) - cursorLineStart - visibleHeight
	if maxOffset < 0 {
		maxOffset = 0
	}
	if v.scrollOffset > maxOffset {
		v.scrollOffset = maxOffset
	}

	var b strings.Builder
	for i := start; i < end; i++ {
		b.WriteString(allLines[i])
		b.WriteString("\n")
	}

	// Status bar (hidden in compact/preview mode)
	if !v.compact {
		status := fmt.Sprintf(" Turn %d/%d", v.cursor+1, len(visible))
		if v.scrollOffset > 0 {
			status += fmt.Sprintf("  +%d lines", v.scrollOffset)
		}
		b.WriteString(dimStyle.Render(status))
		if v.filterMode {
			b.WriteString("  " + lipgloss.NewStyle().Foreground(lipgloss.Color("#06B6D4")).Bold(true).Render("/") + v.filterInput.BeforeCursor() + lipgloss.NewStyle().Foreground(lipgloss.Color("#06B6D4")).Render("█") + v.filterInput.AfterCursor())
		}
	}

	return b.String()
}

// renderStats produces the top-of-view session summary line.
func (v *LogsView) renderStats() string {
	totalTurns := len(v.turns)
	totalActions := 0
	totalErrors := 0
	toolCounts := make(map[string]int)

	for _, t := range v.turns {
		for _, a := range t.Actions {
			totalActions++
			toolCounts[a.Name]++
			if !a.Success {
				totalErrors++
			}
		}
	}

	turnsLabel := fmt.Sprintf("%d turns", totalTurns)
	if v.partial {
		turnsLabel = "last " + turnsLabel
	}
	parts := []string{
		turnsLabel,
		fmt.Sprintf("%d actions", totalActions),
	}

	if totalErrors > 0 {
		parts = append(parts, toolFailStyle.Render(fmt.Sprintf("%d errors", totalErrors)))
	} else {
		parts = append(parts, fmt.Sprintf("%d errors", totalErrors))
	}

	// Use session-level cost if available (includes cache pricing);
	// fall back to sum of per-turn costs.
	displayCost, label := v.sessionCost, "total"
	if displayCost <= 0 {
		for _, t := range v.turns {
			displayCost += t.CostUSD
		}
	} else if v.sandboxTotal {
		label = "sandbox total"
	}
	parts = append(parts, costStyle.Render(fmt.Sprintf("$%.2f %s", displayCost, label)))

	// Top tool counts
	type toolCount struct {
		name  string
		count int
	}
	var sorted []toolCount
	for name, count := range toolCounts {
		sorted = append(sorted, toolCount{name, count})
	}
	// Simple sort by count descending
	for i := 0; i < len(sorted); i++ {
		for j := i + 1; j < len(sorted); j++ {
			if sorted[j].count > sorted[i].count {
				sorted[i], sorted[j] = sorted[j], sorted[i]
			}
		}
	}
	var toolParts []string
	for i, tc := range sorted {
		if i >= 5 {
			break
		}
		toolParts = append(toolParts, fmt.Sprintf("%s:%d", shortToolName(tc.name), tc.count))
	}
	if len(toolParts) > 0 {
		parts = append(parts, strings.Join(toolParts, " "))
	}

	w := v.width
	if w <= 0 {
		w = 80 // no size yet
	}
	// Cut to the pane, so in the split view the line never runs into the session pane's header.
	return ansi.Truncate("  "+statsStyle.Render(" "+strings.Join(parts, " | ")+" "), w, "...")
}

// --- Turn rendering ---

func (v *LogsView) renderTurn(t TraceTurn, selected, expanded bool) []string {
	lines := v.renderTurnLines(t, selected, expanded)
	if v.width <= 0 {
		return lines // no size yet
	}
	// Every line is cut to the pane, so in the split view no part of a turn (a long diff line, the
	// cost line `$` adds, or a pane narrower than minTurnWidth) runs into the session beside it.
	tail := "..."
	if v.width < minTurnWidth {
		tail = ""
	}
	for i, l := range lines {
		lines[i] = ansi.Truncate(l, v.width, tail)
	}
	return lines
}

// minTurnWidth is the narrowest a turn is laid out for; a narrower pane shows it cut.
const minTurnWidth = 20

func (v *LogsView) renderTurnLines(t TraceTurn, selected, expanded bool) []string {
	w := v.width
	if w <= 0 {
		w = 80 // no size yet
	} else if w < minTurnWidth {
		w = minTurnWidth
	}

	var lines []string

	// Turn header
	lines = append(lines, v.renderTurnHeader(t, selected, expanded, w))

	if !expanded {
		return lines
	}

	innerW := w - 4 // indentation

	// -- INPUT section --
	lines = append(lines, v.sectionHeader("INPUT", inputLabelStyle, innerW))
	if len(t.UserLines) > 0 {
		lines = append(lines, renderMarkdownLines(t.UserLines, innerW)...)
	} else {
		lines = append(lines, "    "+dimStyle.Render("(no input)"))
	}
	lines = append(lines, "") // spacer

	// -- ACTIONS section --
	if len(t.Actions) > 0 {
		lines = append(lines, v.sectionHeader(fmt.Sprintf("ACTIONS (%d)", len(t.Actions)), actionLabelStyle, innerW))
		for i, action := range t.Actions {
			connector := "├─"
			if i == len(t.Actions)-1 {
				connector = "└─"
			}

			// Success/failure indicator
			var indicator string
			if action.Success {
				indicator = toolSuccessStyle.Render("✓")
			} else {
				indicator = toolFailStyle.Render("✗")
			}

			line := "    " + toolArrowStyle.Render(connector) + " " +
				indicator + " " +
				toolNameStyle.Render(padRight(shownText(action.Name), 8))
			if action.Snippet != "" {
				line += " " + dimStyle.Render(shownText(action.Snippet))
			}
			// Show error message for failed tools
			if !action.Success && action.ErrorMsg != "" {
				line += "  " + toolFailStyle.Render("\""+shownText(action.ErrorMsg)+"\"")
			}
			// Cut to the pane by display columns, styling kept: a long step name (an MCP step is
			// server.tool) may leave no room at all for its input or error.
			lines = append(lines, ansi.Truncate(line, w, "..."))
		}
		lines = append(lines, "") // spacer
	}

	// -- DIFF section (for Edit/Write actions) --
	hasDiffs := false
	for _, a := range t.Actions {
		if a.Name == "Edit" && (a.OldString != "" || a.NewString != "") {
			hasDiffs = true
			break
		}
		if a.Name == "Write" && a.Content != "" {
			hasDiffs = true
			break
		}
	}
	if hasDiffs {
		lines = append(lines, v.sectionHeader("DIFF", diffLabelStyle, innerW))
		for _, a := range t.Actions {
			isEdit := a.Name == "Edit" && (a.OldString != "" || a.NewString != "")
			isWrite := a.Name == "Write" && a.Content != ""
			if !isEdit && !isWrite {
				continue
			}

			filePath := a.FilePath
			if filePath == "" {
				filePath = a.Snippet
			}
			if len(filePath) > innerW-10 {
				filePath = "..." + filePath[len(filePath)-innerW+13:]
			}

			// Every diff line is cut to the pane, so in the split view the trace never runs into the
			// live session beside it.
			if isWrite {
				lines = append(lines, ansi.Truncate("    "+toolNameStyle.Render("Wr")+" "+diffAddStyle.Render(shownText(filePath))+" "+dimStyle.Render("(new file)"), w, "..."))
				for _, dl := range strings.Split(a.Content, "\n") {
					lines = append(lines, diffLine(diffAddStyle, "+ ", dl, w))
				}
			} else {
				lines = append(lines, ansi.Truncate("    "+toolNameStyle.Render("Ed")+" "+dimStyle.Render(shownText(filePath)), w, "..."))
				for _, dl := range strings.Split(a.OldString, "\n") {
					lines = append(lines, diffLine(diffRemoveStyle, "- ", dl, w))
				}
				for _, dl := range strings.Split(a.NewString, "\n") {
					lines = append(lines, diffLine(diffAddStyle, "+ ", dl, w))
				}
			}
			lines = append(lines, "") // spacer between files
		}
	}

	// -- OUTPUT section --
	lines = append(lines, v.sectionHeader("OUTPUT", outputLabelStyle, innerW))
	if len(t.OutputLines) > 0 {
		lines = append(lines, renderMarkdownLines(t.OutputLines, innerW)...)
	} else {
		lines = append(lines, "    "+dimStyle.Render("(no output)"))
	}

	// -- Cost per turn (if enabled and data available) --
	if v.showCostPerTurn && t.CostUSD > 0 {
		costParts := []string{}
		if t.Model != "" {
			costParts = append(costParts, t.Model)
		}
		if t.TokensIn > 0 || t.TokensOut > 0 {
			costParts = append(costParts, fmt.Sprintf("%s tokens", formatTokenCount(t.TokensIn+t.TokensOut)))
		}
		costParts = append(costParts, fmt.Sprintf("$%.3f", t.CostUSD))
		costLine := "              [" + strings.Join(costParts, " | ") + "]"
		lines = append(lines, dimStyle.Render(costLine))
	}

	// Bottom rule
	lines = append(lines, "  "+turnRuleStyle.Render(strings.Repeat("─", w-4)))
	lines = append(lines, "") // spacer between turns

	return lines
}

// diffLine renders one line of an edit's diff for a pane w columns wide: tabs become four spaces
// (a terminal would expand them past the pane), other control characters and escape codes from the
// transcript are dropped as shownText drops them, and the line is cut at the pane's edge.
func diffLine(style lipgloss.Style, prefix, text string, w int) string {
	text = shownText(strings.ReplaceAll(strings.TrimRight(text, "\r"), "\t", "    "))
	return ansi.Truncate("    "+style.Render(prefix+text), w, "...")
}

func (v *LogsView) renderTurnHeader(t TraceTurn, selected, expanded bool, w int) string {
	arrow := "▸"
	if expanded {
		arrow = "▾"
	}

	num := turnHeaderStyle.Render(fmt.Sprintf(" %s Turn %d", arrow, t.Number))

	// Subagent type label
	if t.Subagent.Type != "" {
		num += dimStyle.Render(fmt.Sprintf(" [%s]", t.Subagent.Type))
	}

	// Each part has a rank: when the header does not fit the pane, the highest rank goes first
	// (the action bar, then tokens, duration and time); cost and the label (rank 0) always stay.
	type metaPart struct {
		text string
		rank int
	}
	var parts []metaPart
	if !t.Timestamp.IsZero() {
		parts = append(parts, metaPart{t.Timestamp.Format("15:04"), 2})
	}

	// Cost
	if t.CostUSD > 0 {
		parts = append(parts, metaPart{costStyle.Render(fmt.Sprintf("$%.2f", t.CostUSD)), 0})
	}

	// Duration
	dur := t.Duration()
	if dur > 0 {
		parts = append(parts, metaPart{dimStyle.Render(fmt.Sprintf("+%ds", int(dur.Seconds()))), 3})
	}

	if t.TokensIn > 0 || t.TokensOut > 0 {
		parts = append(parts, metaPart{fmt.Sprintf("%s/%s tok",
			formatTokenCount(t.TokensIn), formatTokenCount(t.TokensOut)), 4})
	}

	// Action bar: colored blocks showing tool types used
	if len(t.Actions) > 0 {
		bar := renderActionBar(t.Actions)
		parts = append(parts, metaPart{bar, 5})
	}

	// Annotation badge + note
	if label, ok := v.annotations[t.Number]; ok && label != "" {
		badge := renderAnnotationBadge(label)
		if note, hasNote := v.notes[t.Number]; hasNote && note != "" {
			noteStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#F59E0B")).Italic(true)
			truncNote := note
			if len(truncNote) > 30 {
				truncNote = truncNote[:27] + "..."
			}
			badge += " " + noteStyle.Render("\""+truncNote+"\"")
		}
		parts = append(parts, metaPart{badge, 0})
	}

	join := func() string {
		var texts []string
		for _, p := range parts {
			texts = append(texts, p.text)
		}
		if len(texts) == 0 {
			return ""
		}
		return turnMetaStyle.Render(" ") + strings.Join(texts, turnMetaStyle.Render(" "))
	}
	for lipgloss.Width(num+join()) > w {
		drop := -1
		for i, p := range parts {
			if p.rank > 0 && (drop < 0 || p.rank > parts[drop].rank) {
				drop = i
			}
		}
		if drop < 0 {
			break
		}
		parts = append(parts[:drop], parts[drop+1:]...)
	}
	var meta []string
	for _, p := range parts {
		meta = append(meta, p.text)
	}

	metaStr := ""
	if len(meta) > 0 {
		metaStr = turnMetaStyle.Render(" ") + strings.Join(meta, turnMetaStyle.Render(" "))
	}

	// User prompt preview in collapsed mode
	prompt := ""
	if !expanded && len(t.UserLines) > 0 {
		p := t.UserLines[0]
		maxP := w - lipgloss.Width(num) - lipgloss.Width(metaStr) - 6
		if maxP > 10 {
			if len(p) > maxP {
				p = p[:maxP-3] + "..."
			}
			prompt = " " + inputTextStyle.Render(p)
		}
	}

	line := num + metaStr + prompt

	// Fill with rule
	lineW := lipgloss.Width(line)
	if lineW < w-2 {
		line += " " + turnRuleStyle.Render(strings.Repeat("─", w-lineW-2))
	}

	// What still does not fit (a long subagent label, a pane narrower than cost and label) is cut.
	line = ansi.Truncate(line, w, "")
	if selected {
		return turnSelectedBg.Render(padRight(line, w))
	}
	return line
}

func renderAnnotationBadge(label string) string {
	switch label {
	case "good":
		return annotGoodStyle.Render("[GOOD]")
	case "bad":
		return annotBadStyle.Render("[BAD]")
	case "wasteful":
		return annotWasteStyle.Render("[WASTE]")
	default:
		return dimStyle.Render("[" + strings.ToUpper(label) + "]")
	}
}

// renderActionBar creates a compact visual summary of tool calls.
// Shows abbreviated tool names as colored tags, e.g.: Read Edit Bash
func renderActionBar(actions []ToolSpan) string {
	readStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#06B6D4"))
	writeStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#F59E0B"))
	bashStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#A78BFA"))
	searchStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#34D399"))
	otherStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#9CA3AF"))

	// Deduplicate and count tool types
	counts := make(map[string]int)
	order := make([]string, 0)
	for _, a := range actions {
		if counts[a.Name] == 0 {
			order = append(order, a.Name)
		}
		counts[a.Name]++
	}

	var parts []string
	for _, name := range order {
		count := counts[name]
		label := shortToolName(name)
		if count > 1 {
			label += fmt.Sprintf("x%d", count)
		}

		var style lipgloss.Style
		switch name {
		case "Read":
			style = readStyle
		case "Write", "Edit":
			style = writeStyle
		case "Bash":
			style = bashStyle
		case "Grep", "Glob", "WebSearch":
			style = searchStyle
		default:
			style = otherStyle
		}
		parts = append(parts, style.Render(label))

		if len(parts) >= 5 {
			remaining := len(order) - 5
			if remaining > 0 {
				parts = append(parts, otherStyle.Render(fmt.Sprintf("+%d", remaining)))
			}
			break
		}
	}

	return strings.Join(parts, " ")
}

func shortToolName(name string) string {
	switch name {
	case "Read":
		return "Rd"
	case "Write":
		return "Wr"
	case "Edit":
		return "Ed"
	case "Bash":
		return "Sh"
	case "Grep":
		return "Gr"
	case "Glob":
		return "Gl"
	case "Task":
		return "Tk"
	case "WebSearch":
		return "Ws"
	case "WebFetch":
		return "Wf"
	default:
		if len(name) > 3 {
			return name[:3]
		}
		return name
	}
}

func (v *LogsView) sectionHeader(label string, style lipgloss.Style, w int) string {
	rendered := style.Render("  " + label + " ")
	ruleLen := w - lipgloss.Width(rendered)
	if ruleLen < 0 {
		ruleLen = 0
	}
	return rendered + turnRuleStyle.Render(strings.Repeat("─", ruleLen))
}

// --- Helpers ---

func formatTokenCount(n int64) string {
	if n >= 1000000 {
		return fmt.Sprintf("%.1fM", float64(n)/1000000)
	}
	if n >= 1000 {
		return fmt.Sprintf("%.1fk", float64(n)/1000)
	}
	return fmt.Sprintf("%d", n)
}
