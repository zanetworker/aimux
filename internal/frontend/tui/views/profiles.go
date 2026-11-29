package views

import (
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/zanetworker/aimux/internal/controller"
)

var (
	profileNameStyle     = lipgloss.NewStyle().Bold(true)
	profileSelectedStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#E5E7EB")).Background(lipgloss.Color("#374151"))
	profileDimStyle      = lipgloss.NewStyle().Foreground(lipgloss.Color("#6B7280"))
	profileWarnStyle     = lipgloss.NewStyle().Foreground(lipgloss.Color("#D97706"))
)

// profileListWidth is the left column: a profile's name and where it runs.
const profileListWidth = 30

// ProfilesView is the profiles screen: every profile in a list and, beside it, the selected one in plain words
// with how to start it. It shows what controller.ListProfiles read and decides nothing itself.
type ProfilesView struct {
	profiles      []controller.ProfileInfo
	read          bool
	cursor        int
	width, height int
}

// NewProfilesView is an empty profiles screen, saying it is reading until SetProfiles.
func NewProfilesView() *ProfilesView { return &ProfilesView{} }

// SetProfiles shows a new reading, keeping the cursor on the profile it was on when that one is still listed.
func (v *ProfilesView) SetProfiles(profiles []controller.ProfileInfo) {
	was := ""
	if sel, ok := v.Selected(); ok {
		was = sel.Name
	}
	v.profiles, v.read = profiles, true
	for i, p := range profiles {
		if p.Name == was {
			v.cursor = i
			return
		}
	}
	v.cursor = max(0, min(v.cursor, len(profiles)-1))
}

func (v *ProfilesView) SetSize(w, h int) { v.width, v.height = w, h }

// Move moves the cursor by n profiles, stopping at either end.
func (v *ProfilesView) Move(n int) {
	v.cursor = max(0, min(v.cursor+n, len(v.profiles)-1))
}

// Selected is the profile under the cursor.
func (v *ProfilesView) Selected() (controller.ProfileInfo, bool) {
	if v.cursor < 0 || v.cursor >= len(v.profiles) {
		return controller.ProfileInfo{}, false
	}
	return v.profiles[v.cursor], true
}

func (v *ProfilesView) View() string {
	if !v.read {
		return profileDimStyle.Render("  Reading the profiles...")
	}
	if len(v.profiles) == 0 {
		return profileDimStyle.Render("  No profiles.")
	}
	width := v.width
	if width <= 0 {
		width = 100
	}
	listWidth := min(profileListWidth, max(width/3, 16))
	left := v.list(listWidth)
	right := v.detail(max(width-listWidth-3, 20))
	rows := max(len(left), len(right))
	if v.height > 0 {
		rows = min(rows, v.height)
	}
	var b strings.Builder
	for i := 0; i < rows; i++ {
		l, r := "", ""
		if i < len(left) {
			l = left[i]
		}
		if i < len(right) {
			r = right[i]
		}
		line := l + strings.Repeat(" ", max(listWidth-lipgloss.Width(l), 0)) + profileDimStyle.Render(" │ ") + r
		if lipgloss.Width(line) > width {
			line = lipgloss.NewStyle().MaxWidth(width).Render(line)
		}
		b.WriteString(line)
		if i < rows-1 {
			b.WriteString("\n")
		}
	}
	return b.String()
}

// list is the left column, scrolled so the cursor is in view.
func (v *ProfilesView) list(width int) []string {
	first := 0
	if v.height > 0 && v.cursor >= v.height {
		first = v.cursor - v.height + 1
	}
	var lines []string
	for i := first; i < len(v.profiles); i++ {
		p := v.profiles[i]
		runs := p.Runs
		if p.Problem != "" {
			runs = "!"
		}
		name := truncate(plain(p.Name), max(width-len(runs)-4, 4))
		text := " " + name + strings.Repeat(" ", max(width-len(name)-len(runs)-2, 1)) + runs
		switch {
		case i == v.cursor:
			lines = append(lines, profileSelectedStyle.Render(text))
		case p.Launchable:
			lines = append(lines, text)
		default:
			lines = append(lines, profileDimStyle.Render(text))
		}
	}
	return lines
}

// detail is the selected profile: its name, what it means a line each, and how it is started.
func (v *ProfilesView) detail(width int) []string {
	p, ok := v.Selected()
	if !ok {
		return nil
	}
	wrap := func(style lipgloss.Style, text string) []string {
		return strings.Split(style.Width(width).Render(text), "\n")
	}
	title := plain(p.Name)
	if !p.Builtin {
		title += "  (yours)"
	}
	lines := wrap(profileNameStyle, title)
	if p.Problem != "" {
		lines = append(lines, "")
		lines = append(lines, wrap(profileWarnStyle, "Does not resolve: "+plain(p.Problem))...)
		return lines
	}
	lines = append(lines, "")
	for _, m := range p.Means {
		lines = append(lines, wrap(lipgloss.NewStyle(), "  "+m)...)
	}
	lines = append(lines, "")
	switch {
	case p.Launchable:
		lines = append(lines, wrap(profileDimStyle, "Start it:  aimux spawn --profile "+plain(p.Name))...)
	case p.CannotStart != "":
		lines = append(lines, wrap(profileWarnStyle, "Cannot start here: "+plain(p.CannotStart))...)
	case !p.Available:
		lines = append(lines, wrap(profileWarnStyle, "Not available on this machine yet.")...)
	default:
		lines = append(lines, wrap(profileDimStyle, "Starts through aimux remote serve (the phone and the side panel ask for it), not from here.")...)
	}
	if p.Digest != "" {
		digest := p.Digest
		if len(digest) > 19 {
			digest = digest[:19]
		}
		lines = append(lines, wrap(profileDimStyle, "Digest:    "+digest)...)
	}
	return lines
}
