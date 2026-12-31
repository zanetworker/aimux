package tui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/plugin"
)

// headerHintForm is a hint as the header draws it: each "key:desc" becomes
// "key desc" (a word whose only colon is its first character stays as it is),
// after the header's " ❯ " prefix.
func headerHintForm(hint string) string {
	var parts []string
	for _, p := range strings.Fields(hint) {
		if i := strings.Index(p, ":"); i > 0 {
			p = p[:i] + " " + p[i+1:]
		}
		parts = append(parts, p)
	}
	return " ❯ " + strings.Join(parts, "  ")
}

// TestScreen_EveryViewFooterNamesItsOwnKeys: each view other than the agent
// list, the trace and the sessions list (which keep footers of their own) shows
// its own keys on the bottom line, the same keys as the header's hint, not the
// agent list's.
func TestScreen_EveryViewFooterNamesItsOwnKeys(t *testing.T) {
	for _, tc := range []struct {
		name string
		open func(h *harness)
		want string // the bottom line, without its leading space
	}{
		{"costs", func(h *harness) { h.settle(h.press("c")) }, "Esc:back  ?:help"},
		{"teams", func(h *harness) { h.settle(h.command("teams")) }, "Esc:back  ?:help"},
		{"tasks", func(h *harness) { h.settle(h.press("T")) }, "j/k:nav  Enter:open  d:diff  r:round  R:retry  D:drop  g/G:top/bottom  Esc:back"},
		{"jobs", func(h *harness) { h.settle(h.command("jobs")) }, "j/k:move  Enter:log  R:run  p:pause/resume  r:refresh  Esc:back"},
		{"starred", func(h *harness) { h.settle(h.press("B")) }, "j/k:nav  Enter:resume  C:copy-cmd  *:unpin  s:sort  p:preview  Esc:back"},
		{"health", func(h *harness) { h.settle(h.command("health")) }, "Esc:back  :health to refresh"},
		{"plugin", openOnePlugin, "j/k:scroll  d/u:page  r:refresh  Esc:back"},
		{"system overview", openSystem, "j/k:move  Enter:open  a:act  1-7:page  r:refresh  Esc:back"},
		{"system page", func(h *harness) { openSystem(h); h.press("1") }, "j/k:scroll  d/u:page  1-7:page  r:refresh  Esc:overview"},
		{"profiles", func(h *harness) { h.settle(h.press("R")) }, "j/k:move  r:refresh  Esc:back"},
		{"waterfall", func(h *harness) { h.settle(h.press("w")) }, "j/k:move  Enter:trace  [/]:turn  0:all  r:refresh  Esc:back"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, 120, 30)
			h.refresh(fixtureSessions(time.Now())...)
			tc.open(h)
			h.app.statusHint = "" // a load's message ("Reading this machine...") stands in for the keys until the next tick
			lines := strings.Split(h.screen(), "\n")
			if got := lines[len(lines)-1]; got != " "+tc.want {
				t.Errorf("footer = %q, want %q", got, " "+tc.want)
			}
			header := ""
			for _, l := range lines {
				if strings.HasPrefix(l, " ❯ ") {
					header = l
					break
				}
			}
			if want := headerHintForm(tc.want); header != want {
				t.Errorf("header hint = %q, want %q (the footer's keys)", header, want)
			}
		})
	}
}

func openSystem(h *harness) {
	h.app.SetSystemReader(func(context.Context) controller.SystemSnapshot { return controller.SystemSnapshot{} })
	h.settle(h.command("system"))
}

// openOnePlugin opens the only plugin, whose command prints nothing to show.
func openOnePlugin(h *harness) {
	bin := h.t.TempDir()
	if err := os.Symlink("/bin/sh", filepath.Join(bin, "sh")); err != nil {
		h.t.Fatal(err)
	}
	h.t.Setenv("PATH", bin)
	h.app.SetPluginExecutor(plugin.NewExecutor([]plugin.Plugin{{Name: "skills", Tab: "Skills", Command: "printf '{}'"}}))
	h.settle(h.press("P"))
}
