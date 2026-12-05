package cmd

import (
	"context"
	"path/filepath"
	"time"

	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/notify"
)

// needsYouEvery is how often a running TUI or dashboard looks for something new that needs the owner.
const needsYouEvery = 5 * time.Minute

// NeedsYouWatcher is what a running TUI or dashboard does in the background: every few minutes it reads this
// machine as the System view does and, when an item that needs the owner is new, sends one macOS notification
// (controller.WatchNeedsYou, state in ~/.aimux/needs-you-seen.json, shared so two of them send it once).
// systemURL, when a dashboard runs in this process, is its System tab, which a click opens; without it the
// note says where to look.
func NeedsYouWatcher(home, version, cwd, systemURL string) func(context.Context) {
	read := func(ctx context.Context) controller.Overview {
		return controller.SystemOverview(SystemReader(home, version, cwd)(ctx))
	}
	return func(ctx context.Context) {
		controller.WatchNeedsYou(ctx, read, filepath.Join(home, ".aimux", "needs-you-seen.json"), needsYouEvery,
			func(items []controller.NeedsYou) {
				title, body := needsYouNote(items, systemURL)
				notify.SendWithURL(title, body, systemURL)
			})
	}
}

// needsYouNote is the notification for new items; without a dashboard to open, it says where to look.
func needsYouNote(items []controller.NeedsYou, systemURL string) (title, body string) {
	title, body = controller.NeedsYouNote(items)
	if systemURL == "" {
		body += " · System view: M in aimux"
	}
	return title, body
}
