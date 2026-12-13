package cmd

import (
	"context"
	"errors"
	"github.com/zanetworker/aimux/internal/config"
	"path/filepath"
	"runtime"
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
	read := func(ctx context.Context) (controller.Overview, error) {
		return needsYouOverview(SystemReader(home, version, cwd)(ctx))
	}
	return func(ctx context.Context) {
		if runtime.GOOS != "darwin" {
			return // the notifications are macOS's
		}
		controller.WatchNeedsYou(ctx, read, filepath.Join(home, ".aimux", "needs-you-seen.json"), needsYouEvery,
			func(items []controller.NeedsYou) {
				// The owner's switch for aimux's notifications, read when there is something to say.
				if cfg, err := config.Load(config.DefaultPath()); err == nil && !cfg.Notifications.Enabled {
					return
				}
				title, body := needsYouNote(items, systemURL, notify.CanLink())
				notify.SendWithURL(title, body, systemURL)
			})
	}
}

// needsYouNote is the notification for new items; when it cannot open the dashboard (none in this process, or
// nothing installed that makes a note a link), it says where to look.
func needsYouNote(items []controller.NeedsYou, systemURL string, canLink bool) (title, body string) {
	title, body = controller.NeedsYouNote(items)
	if systemURL == "" || !canLink {
		body += " · System view: M in aimux"
	}
	return title, body
}

// needsYouOverview is the overview the watcher compares with what it has seen. A part that could not be read
// hides its items, so such a reading is not taken as what is there: an error, and nothing is recorded.
func needsYouOverview(snap controller.SystemSnapshot) (controller.Overview, error) {
	for _, e := range []string{snap.DoctorErr, snap.FindingsErr, snap.BudgetsErr} {
		if e != "" {
			return controller.Overview{}, errors.New(e)
		}
	}
	return controller.SystemOverview(snap), nil
}
