package views

import (
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/evals"
	"github.com/zanetworker/aimux/internal/provider"
)

// SystemView is the :system screen. It opens on an overview that fits one screen (controller.SystemOverview: the
// verdict, what needs the owner, a line per page) and shows one page at a time behind it: what `aimux findings`,
// `aimux status`, `aimux model proxy doctor`, `aimux engine list` and `aimux cost --by role` print, and the
// harnesses and sandboxes, from one controller.SystemSnapshot. It only shows.
type SystemView struct {
	health        *provider.SystemHealth // the harnesses and the sandboxes' gateway; nil: not read
	snap          *controller.SystemSnapshot
	width, height int
	offset        int    // lines scrolled past, on a page
	page          string // the open page's id; "" is the overview
	cursor        int    // the selected line of the overview: the items that need the owner, then the pages
	cursorLine    int    // where the selected line was drawn, so View can keep it on screen
	now           func() time.Time
	confirm       *SystemConfirm // an action awaiting the owner's answer; nil when none
}

// SystemConfirm is an action on the overview awaiting the owner's answer, with what it would do, and then what
// was done. The app drives it (controller.ItemActions, Action.Preview, controller.ApplyAction); the view draws it.
type SystemConfirm struct {
	Action  controller.ActionInfo
	Preview controller.Preview
	Second  bool   // asked the second time: the action cannot be undone
	Busy    bool   // being applied
	Result  string // what was done, or why not; "" until then
	Failed  bool
}

// SetConfirm shows an action awaiting the owner's answer, or (nil) closes it.
func (v *SystemView) SetConfirm(c *SystemConfirm) {
	v.confirm = c
	if v.page == "" {
		v.offset = 0
	}
}

// Confirm is the action awaiting the owner's answer, nil when none.
func (v *SystemView) Confirm() *SystemConfirm { return v.confirm }

// SelectedItem is the overview item the cursor is on, when it is on one (not on a page line) and the overview is shown.
func (v *SystemView) SelectedItem() (controller.NeedsYou, bool) {
	if v.page != "" || v.snap == nil {
		return controller.NeedsYou{}, false
	}
	o := v.overview()
	if v.cursor < shown(o) {
		return o.NeedsYou[v.cursor], true
	}
	return controller.NeedsYou{}, false
}

// confirmPanel draws the action awaiting an answer: its label, what it would do, and the question or the outcome.
func (v *SystemView) confirmPanel() string {
	c := v.confirm
	// wrap fits a line to the screen by wrapping it: what an action would do, and what cannot be undone, is
	// read in full, never cut at the edge.
	wrap := func(text string) string {
		if v.width > 6 {
			return lipgloss.NewStyle().Width(v.width - 4).Render(text)
		}
		return text
	}
	indent := func(text string) string { return "  " + strings.ReplaceAll(text, "\n", "\n  ") }
	var b strings.Builder
	b.WriteString(healthTitleStyle.Render("ACTION") + "  " + c.Action.Label + "\n")
	var prompt string
	switch {
	case c.Result != "" && c.Failed:
		b.WriteString(indent(healthFailStyle.Render(wrap("Not done: "+c.Result))) + "\n  " + healthDimStyle.Render("Esc closes") + "\n")
	case c.Result != "":
		b.WriteString(indent(healthOKStyle.Render(wrap("Done: "+c.Result))) + "\n  " + healthDimStyle.Render("Esc closes") + "\n")
	case c.Busy:
		b.WriteString("  " + healthDimStyle.Render("Doing it...") + "\n")
	case c.Second:
		b.WriteString(indent(systemWarnStyle.Render(wrap("This cannot be undone: "+c.Action.Undo+"."))) + "\n  y to go ahead · n cancels\n")
	default:
		prompt = "  y apply · n cancel\n"
	}
	// Long service tables must not push the warning or outcome off screen.
	for _, l := range strings.Split(strings.TrimRight(c.Preview.Text, "\n"), "\n") {
		if l != "" {
			b.WriteString(indent(healthDimStyle.Render(wrap(l))) + "\n")
		}
	}
	return b.String() + prompt + "\n"
}

func NewSystemView() *SystemView { return &SystemView{now: time.Now} }

// SetSnapshot shows a new reading, keeping the scroll position. Its text comes from files and services, so every
// string in it is made plain first: a control character is never written to the terminal.
func (v *SystemView) SetSnapshot(s controller.SystemSnapshot) {
	s = plainSnapshot(s)
	v.snap = &s
	// A new reading may hold fewer items: the selection stays on a line that exists.
	v.cursor = max(0, min(v.cursor, v.selectable()-1))
}

// overviewItems is how many of the items that need the owner the overview lists; the rest are counted, so the
// overview fits a terminal however many there are.
const overviewItems = 5

// shown is how many items the overview lists.
func shown(o controller.Overview) int { return min(len(o.NeedsYou), overviewItems) }

// selectable is how many lines of the overview can be selected: the items listed, then the pages.
func (v *SystemView) selectable() int {
	o := v.overview()
	return shown(o) + len(o.Pages)
}

// SetHealth gives the screen the harnesses installed and the state of the sandboxes' gateway, what the Health
// screen shows, as one of its sections.
func (v *SystemView) SetHealth(h provider.SystemHealth) { v.health = &h }

// ReadAt is when the reading on the screen was taken; zero when there is none yet.
func (v *SystemView) ReadAt() time.Time {
	if v.snap == nil {
		return time.Time{}
	}
	return v.snap.At
}

// SetNow replaces the clock ages are counted from.
func (v *SystemView) SetNow(now func() time.Time) { v.now = now }

func (v *SystemView) SetSize(w, h int) { v.width, v.height = w, h }

// Scroll moves the screen by lines, down when positive. View keeps it inside the page.
func (v *SystemView) Scroll(lines int) { v.offset += lines }

// Page is the open page's id (controller.PageServices and the rest); "" when the overview is shown.
func (v *SystemView) Page() string { return v.page }

// OpenPage opens the page a key names ("1" to "7"), and says whether one was opened.
func (v *SystemView) OpenPage(key string) bool {
	for _, p := range v.overview().Pages {
		if p.Key == key {
			v.page, v.offset = p.ID, 0
			return true
		}
	}
	return false
}

// Back returns from a page to the overview and says so; on the overview there is nothing to go back to here.
func (v *SystemView) Back() bool {
	if v.page == "" {
		return false
	}
	v.page, v.offset = "", 0
	return true
}

// Move selects another line of the overview, down when positive; on a page or action panel it scrolls.
func (v *SystemView) Move(lines int) {
	if v.page != "" || v.confirm != nil {
		v.Scroll(lines)
		return
	}
	v.cursor = max(0, min(v.cursor+lines, v.selectable()-1))
}

// Open acts on the selected line of the overview: an item that names a session hands it back for the caller to
// open; anything else opens the page its details are on. On a page it does nothing.
func (v *SystemView) Open() (session string) {
	if v.page != "" || v.snap == nil || v.confirm != nil {
		return ""
	}
	o := v.overview()
	switch {
	case v.cursor < shown(o):
		item := o.NeedsYou[v.cursor]
		if item.Session != "" {
			return item.Session
		}
		v.page, v.offset = item.Page, 0
	case v.cursor-shown(o) < len(o.Pages):
		v.page, v.offset = o.Pages[v.cursor-shown(o)].ID, 0
	}
	return ""
}

func (v *SystemView) overview() controller.Overview {
	if v.snap == nil {
		return controller.Overview{}
	}
	return controller.SystemOverview(*v.snap)
}

// View renders the page, cut to the screen's height from the scroll position.
func (v *SystemView) View() string {
	if v.snap == nil {
		return healthDimStyle.Render("  Reading this machine...")
	}
	var body string
	switch {
	case v.page != "":
		body = v.pageBody(v.page)
	case v.confirm != nil:
		body = v.confirmPanel()
	default:
		body = v.overviewBody()
	}
	lines := strings.Split(strings.TrimRight(body, "\n"), "\n")
	if v.width > 0 {
		// A table row wider than the screen is cut at its edge; sentences were wrapped when the page was built.
		fit := lipgloss.NewStyle().MaxWidth(v.width)
		for i, line := range lines {
			if lipgloss.Width(line) > v.width {
				lines[i] = fit.Render(line)
			}
		}
	}
	if v.page == "" && v.height > 0 {
		if v.confirm == nil {
			v.offset = max(min(v.offset, v.cursorLine), v.cursorLine-v.height+1)
		}
	}
	if v.height > 0 && len(lines) > v.height {
		v.offset = max(0, min(v.offset, len(lines)-v.height))
		lines = lines[v.offset : v.offset+v.height]
	} else {
		v.offset = 0
	}
	return strings.Join(lines, "\n")
}

// overviewBody is the overview: the verdict, what needs the owner with where its details are, and a line per
// page. An item's text is cut to one line, so the whole of it fits a terminal.
func (v *SystemView) overviewBody() string {
	var b strings.Builder
	o := v.overview()
	render := map[string]func(...string) string{
		controller.FindingFail: healthFailStyle.Render, controller.FindingWarn: systemWarnStyle.Render,
		controller.FindingOK: healthOKStyle.Render,
	}
	b.WriteString(healthTitleStyle.Render("SYSTEM") + "   " + render[o.Level](strings.Join(o.Verdict, " · ")) + "\n\n")
	// fit cuts text to room terminal cells, whole characters at a time.
	fit := func(text string, room int) string {
		if room > 3 && lipgloss.Width(text) > room {
			return ansi.Truncate(text, room, "…")
		}
		return text
	}
	line := 0
	marker := func() string {
		defer func() { line++ }()
		if line == v.cursor {
			v.cursorLine = strings.Count(b.String(), "\n")
			return "❯ "
		}
		return "  "
	}
	b.WriteString(healthTitleStyle.Render("NEEDS YOU") + "\n")
	if len(o.NeedsYou) == 0 {
		b.WriteString(healthDimStyle.Render("  Nothing needs you.") + "\n")
	}
	for _, n := range o.NeedsYou[:shown(o)] {
		where := "page " + pageKey(o, n.Page)
		if n.Session != "" {
			where = "opens the session"
		}
		room := v.width - 8 - len(where)
		if v.width == 0 {
			room = 0
		}
		b.WriteString(marker() + render[n.Level]("! ") + fit(n.Text, room) + "  " + healthDimStyle.Render("↵ "+where) + "\n")
	}
	if rest := len(o.NeedsYou) - shown(o); rest > 0 {
		b.WriteString(healthDimStyle.Render(fmt.Sprintf("    and %d more on the pages below", rest)) + "\n")
	}
	b.WriteString("\n" + healthTitleStyle.Render("PAGES") + healthDimStyle.Render("   1-7 or Enter opens one") + "\n")
	for _, p := range o.Pages {
		lead := fmt.Sprintf("%s %-13s", p.Key, p.Name)
		room := v.width - 6 - len(lead) - 14
		if v.width == 0 {
			room = 0
		}
		text := fit(p.Line, room)
		if p.Level == controller.FindingWarn || p.Level == controller.FindingFail {
			text = render[p.Level](text)
		}
		b.WriteString(marker() + lead + " " + text + "  " + healthDimStyle.Render(p.Window) + "\n")
	}
	return b.String()
}

// pageKey is the key that opens a page, or the page's id when the overview has no such page.
func pageKey(o controller.Overview, id string) string {
	for _, p := range o.Pages {
		if p.ID == id {
			return p.Key
		}
	}
	return id
}

// pageBody is one page: its title with the window its figures cover and the command that prints the same, then
// what that command shows.
func (v *SystemView) pageBody(id string) string {
	var b strings.Builder
	s, now := v.snap, v.now()
	o := v.overview()
	section := func(title, command string) {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		window := ""
		for _, p := range o.Pages {
			if p.ID == id {
				window = "   " + p.Window
			}
		}
		b.WriteString(healthTitleStyle.Render(title) + healthDimStyle.Render(window+"   "+command) + "\n")
	}
	// sentence writes text wrapped to the screen: lead before its first line, the same indent before the rest.
	sentence := func(lead, text string, render func(string) string) {
		indent := strings.Repeat(" ", lipgloss.Width(lead))
		for i, line := range wrapWords(text, v.width-len(indent)) {
			if i > 0 {
				lead = indent
			}
			b.WriteString(lead + render(line) + "\n")
		}
	}
	asIs := func(s string) string { return s }
	unread := func(why string) {
		sentence("  ", "Could not be read: "+why, func(s string) string { return healthFailStyle.Render(s) })
	}
	note := func(text string) { sentence("  ", text, func(s string) string { return healthDimStyle.Render(s) }) }
	header := func(format string, columns ...any) {
		b.WriteString(healthSectionStyle.Render("  "+fmt.Sprintf(format, columns...)) + "\n")
	}

	if id == controller.PageFindings {
		section("WORTH A LOOK", "aimux findings")
		switch {
		case s.FindingsErr != "":
			unread(s.FindingsErr)
		case len(s.Findings.Findings) == 0:
			note("Nothing worth a look in the last 7 days.")
		}
		for i, f := range s.Findings.Findings {
			if i > 0 {
				b.WriteString("\n")
			}
			mark, render := "  ", asIs
			if f.Level == controller.FindingWarn {
				mark, render = "! ", func(s string) string { return systemWarnStyle.Render(s) }
			}
			sentence("  "+mark, f.Title, render)
			width := 0
			for _, row := range f.Rows {
				width = max(width, lipgloss.Width(row.Name))
			}
			width = min(width, 44)
			for _, row := range f.Rows {
				sentence(fmt.Sprintf("      %-*s  ", width, row.Name), row.Value, asIs)
			}
			if f.Fix != "" {
				sentence("      do: ", f.Fix, func(s string) string { return healthDimStyle.Render(s) })
			}
		}
		if s.Findings.Incomplete {
			note("The ledger has lines that could not be read, so this may be short.")
		}
	}

	if id == controller.PageEvals {
		section("CORRECTIONS", "aimux evals corrections")
		note("E opens the Evals view: corrections by pattern, read whole, reviewed in place.")
		switch {
		case s.CorrectionsErr != "":
			note("The corrections could not be read: " + s.CorrectionsErr)
		case len(s.Corrections.Items) == 0 && s.Corrections.Unreadable > 0:
			note("No readable corrections in the last 7 days; the list may be incomplete.")
		case len(s.Corrections.Items) == 0:
			note("No corrections recorded in the last 7 days. aimux evals detect reads your finished sessions and records where you corrected the agent.")
		default:
			header("%-13s %-16s %-34s %s", "WHEN", "PROJECT", "TYPE", "WHAT YOU SAID")
			for _, c := range s.Corrections.Items {
				kind := "(preference)"
				if c.Kind == evals.KindError {
					kind = "-"
					if c.FailureType != nil {
						kind = *c.FailureType
					}
				}
				fmt.Fprintf(&b, "  %-13s %-16s %-34s %s\n", c.CapturedAt.Local().Format("Jan 02 15:04"), clipRunes(dash(c.Project), 16),
					clipRunes(kind, 34), clipRunes(c.Said.Text, 90))
			}
		}
		if s.Corrections.Unreadable > 0 {
			note(fmt.Sprintf("%d lines of the corrections file could not be read.", s.Corrections.Unreadable))
		}
	}

	if id == controller.PageMachine {
		section("HARNESSES AND SANDBOXES", "aimux findings")
		if v.health != nil {
			health := HealthView{health: *v.health}
			b.WriteString(strings.TrimRight(health.Body(), "\n") + "\n")
		} else {
			note("Reading the harnesses and sandboxes...")
		}
	}

	if id == controller.PageServices {
		section("SERVICES", "aimux status")
		header("%-14s %-14s %-22s %-6s %-17s %s", "SERVICE", "STATE", "BUILD", "UP", "ADDRESS", "LAST ACTIVITY")
		for _, svc := range s.Services.Services {
			build, up := controller.BuildNumber(svc.Build), "-"
			if build == "" {
				build = "-"
			}
			if svc.BuildNote != "" {
				build += " (" + svc.BuildNote + ")"
			}
			if svc.StartedAt != nil {
				up = age(now.Sub(*svc.StartedAt))
			}
			activity := svc.ActivityNote
			switch {
			case svc.Reason != "":
				activity = svc.Reason // for a service that is not well, why matters more than when it last worked
			case svc.LastActivity != nil:
				activity = strings.TrimSpace(svc.ActivityNote + " " + age(now.Sub(*svc.LastActivity)) + " ago")
			}
			fmt.Fprintf(&b, "  %-14s %s %-22s %-6s %-17s %s\n", svc.Name, levelCell(string(svc.State), 14), build, up, dash(svc.Address), dash(activity))
		}
		if items := s.Services.Attention(); len(items) > 0 {
			for _, item := range items {
				sentence("  ", item.Problem, asIs)
				if item.Fix != "" {
					sentence("    "+healthDimStyle.Render("fix:")+" ", item.Fix, asIs)
				}
			}
		} else {
			note("Nothing needs attention. This aimux is build " + controller.BuildNumber(s.Services.CLIBuild) + ".")
		}
	}

	if id == controller.PageProxy {
		section("MODEL PROXY", "aimux model proxy doctor")
		if s.DoctorErr != "" {
			unread(s.DoctorErr)
		} else {
			fmt.Fprintf(&b, "  %s Checked on port %d.\n", controller.ProxyHeadline(s.Doctor.Findings), s.Doctor.Port)
			passing := 0
			for _, f := range s.Doctor.Findings {
				if f.Level == controller.FindingOK {
					passing++
					continue
				}
				sentence("  "+levelCell(f.Level, 5)+" ", f.Detail, asIs)
				if f.Fix != "" {
					sentence("        "+healthDimStyle.Render("what to do:")+" ", f.Fix, asIs)
				}
			}
			if passing > 0 {
				note(fmt.Sprintf("%d %s", passing, map[bool]string{true: "check passes", false: "checks pass"}[passing == 1]))
			}
			// How much of each plan is left, as the proxy last saw it; nothing until an answer has said.
			for _, line := range s.Doctor.Allowance {
				sentence("  ", line, asIs)
			}
		}
	}

	if id == controller.PageEngines {
		section("ENGINES AND ROLES", "aimux engine list")
		if s.EnginesErr != "" {
			unread(s.EnginesErr)
		} else {
			header("%-14s %-12s %-8s %-18s %s", "ENGINE", "IN THE FILE", "RUNNING", "TYPE", "KEY")
			differ, said := false, false
			for _, e := range s.Engines {
				file, running, differs := e.Words()
				differ, said = differ || differs, said || running != "-"
				fmt.Fprintf(&b, "  %-14s %-12s %-8s %-18s %s\n", e.Name, file, running, e.Type, dash(e.KeyAt))
			}
			switch {
			case len(s.Engines) > 0 && !said:
				note(fmt.Sprintf("The inference proxy on port %d did not say which engines it runs: it does not answer, or it is a build from before it said.", s.EnginesPort))
			case differ:
				sentence("  ", "The running proxy and the file differ. To make them match: aimux setup --apply", asIs)
			}
			b.WriteString("\n")
			header("%-14s %-12s %-28s %s", "ROLE", "USES", "MODEL", "ANSWERED BY")
			for _, r := range s.Roles {
				model := dash(r.Model)
				if r.Model == "" && r.Role == "main" {
					model = "chosen in the session"
				}
				fmt.Fprintf(&b, "  %-14s %-12s %-28s %s\n", r.Role, dash(r.Entry), model, strings.TrimSpace(dash(r.Engine)+" "+r.Note))
			}
			if len(s.Subagents) > 0 {
				b.WriteString("\n")
				header("%-28s %-20s %-24s %s", "SUBAGENT", "DEFINED IN", "NAMES THE MODEL", "RUNS ON")
				for _, a := range s.Subagents {
					runs := "the session's model"
					switch {
					case a.RunsOn != "" && a.FromRole:
						runs = a.RunsOn + " (the subagent role)"
					case a.RunsOn != "":
						runs = a.RunsOn
					}
					fmt.Fprintf(&b, "  %-28s %-20s %-24s %s\n", truncate(a.Name, 28), a.DefinedIn, dash(a.Model), runs)
				}
			}
		}
		// Budgets: where each stands this period, yellow past its warning, red at its limit.
		if len(s.Budgets) > 0 || s.BudgetsErr != "" {
			b.WriteString("\n")
			section("BUDGETS", "aimux engine list")
			if s.BudgetsErr != "" {
				unread(s.BudgetsErr)
			}
			for _, bu := range s.Budgets {
				line := controller.BudgetLine(bu)
				switch bu.State {
				case controller.BudgetReached:
					line = healthFailStyle.Render(line)
				case controller.BudgetWarn:
					line = systemWarnStyle.Render(line)
				}
				b.WriteString("  " + line + "\n")
			}
		}
	}

	if id == controller.PageCalls {
		section("MODEL CALLS", "aimux cost --since 24h --by role")
		switch {
		case s.MeterErr != "":
			unread(s.MeterErr)
		case s.Meter.Files == 0:
			note("No ledger has been written on this machine yet.")
		case len(s.Meter.Rows) == 0 && s.Meter.Unmatched == 0:
			note("No model calls passed the proxy in the last day.")
		}
		if s.MeterErr == "" && len(s.Meter.Rows) > 0 {
			header("%-14s %8s %8s %10s %10s %10s  %s", "ROLE", "CALLS", "FAILED", "INPUT", "CACHED", "OUTPUT", "ENGINES")
			for _, r := range s.Meter.Rows {
				approx := func(n int64) string {
					if r.Estimated {
						return "~" + formatTokens(n)
					}
					return formatTokens(n)
				}
				fmt.Fprintf(&b, "  %-14s %8d %8d %10s %10s %10s  %s\n", dash(r.Key), r.Requests, r.Failed,
					approx(r.InputTokens), approx(r.CachedTokens), approx(r.OutputTokens), dash(strings.Join(r.Engines, ", ")))
			}
		}
		if s.MeterErr == "" && s.Meter.Files > 0 {
			note("Counted from the ledger: calls and tokens, not money.")
			for _, n := range controller.MeterNotes(s.Meter) {
				note(n)
			}
		}
	}
	return b.String()
}

// levelCell is a state or level in its colour, padded to width as plain text would be.
func levelCell(level string, width int) string {
	style := healthDimStyle
	switch level {
	case string(controller.ServiceOK):
		style = healthOKStyle
	case string(controller.ServiceDown), controller.FindingFail:
		style = healthFailStyle
	case string(controller.ServiceDegraded), controller.FindingWarn:
		style = systemWarnStyle
	}
	return style.Render(level) + strings.Repeat(" ", max(0, width-len(level)))
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// age is a duration as its largest unit: 5s, 3m, 2h, 4d.
func age(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	switch {
	case d >= 24*time.Hour:
		return fmt.Sprintf("%dd", int(d/(24*time.Hour)))
	case d >= time.Hour:
		return fmt.Sprintf("%dh", int(d/time.Hour))
	case d >= time.Minute:
		return fmt.Sprintf("%dm", int(d/time.Minute))
	}
	return fmt.Sprintf("%ds", int(d/time.Second))
}

// wrapWords breaks text into lines of at most width columns at its spaces. A word longer than a line stays
// whole on a line of its own, to be cut at the screen's edge. A width too small to wrap to gives one line.
func wrapWords(text string, width int) []string {
	words := strings.Fields(text)
	if len(words) == 0 {
		return []string{""}
	}
	if width < 10 {
		return []string{strings.Join(words, " ")}
	}
	lines, line := []string{}, words[0]
	for _, word := range words[1:] {
		if lipgloss.Width(line)+1+lipgloss.Width(word) > width {
			lines, line = append(lines, line), word
			continue
		}
		line += " " + word
	}
	return append(lines, line)
}

// plain is s without control characters, each replaced by a space: what was text stays readable, and nothing in
// it can move the cursor, clear the screen or retitle the terminal.
func plain(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
}

func plainAll(list []string) []string {
	out := make([]string, len(list))
	for i, s := range list {
		out[i] = plain(s)
	}
	return out
}

// plainSnapshot is s with every string that came from a file or a service made plain. The slices are copied:
// the caller's snapshot is left as it was.
func plainSnapshot(s controller.SystemSnapshot) controller.SystemSnapshot {
	s.DoctorErr, s.EnginesErr, s.MeterErr = plain(s.DoctorErr), plain(s.EnginesErr), plain(s.MeterErr)
	s.Services.CLIBuild = plain(s.Services.CLIBuild)
	services := make([]controller.ServiceStatus, len(s.Services.Services))
	for i, svc := range s.Services.Services {
		svc.Name, svc.Reason, svc.Build, svc.BuildNote = plain(svc.Name), plain(svc.Reason), plain(svc.Build), plain(svc.BuildNote)
		svc.Address, svc.ActivityNote, svc.State = plain(svc.Address), plain(svc.ActivityNote), controller.ServiceState(plain(string(svc.State)))
		attention := make([]controller.Attention, len(svc.Attention))
		for j, a := range svc.Attention {
			// The whole item is kept (its kind, service and ID name the problem); only its text is made plain.
			a.Problem, a.Fix = plain(a.Problem), plain(a.Fix)
			attention[j] = a
		}
		svc.Attention = attention
		services[i] = svc
	}
	s.Services.Services = services
	findings := make([]controller.ProxyFinding, len(s.Doctor.Findings))
	for i, f := range s.Doctor.Findings {
		findings[i] = controller.ProxyFinding{ID: plain(f.ID), Level: plain(f.Level), Detail: plain(f.Detail), Fix: plain(f.Fix)}
	}
	s.Doctor.Findings = findings
	s.Doctor.Allowance = plainAll(s.Doctor.Allowance)
	engines := make([]controller.EngineRow, len(s.Engines))
	for i, e := range s.Engines {
		e.Name, e.Type, e.Auth, e.URL, e.KeyAt = plain(e.Name), plain(e.Type), plain(e.Auth), plain(e.URL), plain(e.KeyAt)
		engines[i] = e
	}
	s.Engines = engines
	roles := make([]controller.RoleRow, len(s.Roles))
	for i, r := range s.Roles {
		roles[i] = controller.RoleRow{Role: plain(r.Role), Entry: plain(r.Entry), Model: plain(r.Model), Engine: plain(r.Engine), Note: plain(r.Note)}
	}
	s.Roles = roles
	subagents := make([]controller.SubagentRow, len(s.Subagents))
	for i, a := range s.Subagents {
		a.Name, a.DefinedIn, a.Model, a.RunsOn = plain(a.Name), plain(a.DefinedIn), plain(a.Model), plain(a.RunsOn)
		subagents[i] = a
	}
	s.Subagents = subagents
	budgets := make([]controller.BudgetState, len(s.Budgets))
	for i, bu := range s.Budgets {
		bu.Engine, bu.Currency = plain(bu.Engine), plain(bu.Currency)
		budgets[i] = bu
	}
	s.Budgets, s.BudgetsErr = budgets, plain(s.BudgetsErr)
	rows := make([]controller.MeterRow, len(s.Meter.Rows))
	for i, r := range s.Meter.Rows {
		r.Key, r.Engines = plain(r.Key), plainAll(r.Engines)
		rows[i] = r
	}
	s.Meter.Rows = rows
	s.FindingsErr = plain(s.FindingsErr)
	found := make([]controller.UsageFinding, len(s.Findings.Findings))
	for i, f := range s.Findings.Findings {
		f.ID, f.Level, f.Title, f.Fix = plain(f.ID), plain(f.Level), plain(f.Title), plain(f.Fix)
		rows := make([]controller.FindingRow, len(f.Rows))
		for j, r := range f.Rows {
			r.Name, r.Value = plain(r.Name), plain(r.Value) // its Ref names the problem it repeats: kept
			rows[j] = r
		}
		f.Rows = rows
		found[i] = f
	}
	s.Findings.Findings = found
	s.CorrectionsErr = plain(s.CorrectionsErr)
	corrections := make([]evals.Correction, len(s.Corrections.Items))
	for i, c := range s.Corrections.Items {
		// Copied, so the reader's list is not changed; only what the page and the overview show is made plain.
		c.Project, c.Said.Text = plain(c.Project), plain(c.Said.Text)
		if c.FailureType != nil {
			ft := plain(*c.FailureType)
			c.FailureType = &ft
		}
		corrections[i] = c
	}
	s.Corrections.Items = corrections
	return s
}

// clipRunes keeps at most n characters of s, never splitting one, and marks a cut with an ellipsis.
func clipRunes(s string, n int) string {
	r := []rune(strings.Join(strings.Fields(s), " "))
	if len(r) <= n {
		return string(r)
	}
	if n < 1 {
		return ""
	}
	return string(r[:n-1]) + "…"
}
