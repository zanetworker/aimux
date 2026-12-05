package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// NewItems returns the items on the overview that were not there the last time it was read with statePath
// (~/.aimux/needs-you-seen.json), and records what is there now. The first reading only records, so what
// already needed the owner does not arrive as a flood; an item that went and came back is new again; a state
// file that cannot be read is read as a first reading. The file is locked while it is read and written, so of
// several watchers (the TUI, the dashboard, remote serve) only one returns a new item.
func NewItems(statePath string, o Overview) ([]NeedsYou, error) {
	if err := os.MkdirAll(filepath.Dir(statePath), 0o700); err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(statePath+".lock", os.O_CREATE|os.O_RDWR, 0o600) // #nosec G304 -- aimux's own file
	if err != nil {
		return nil, err
	}
	defer func() { _ = lock.Close() }()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil { // #nosec G115 -- a file descriptor fits an int
		return nil, fmt.Errorf("lock %s: %w", statePath, err)
	}
	defer func() { _ = syscall.Flock(int(lock.Fd()), syscall.LOCK_UN) }() // #nosec G115 -- a file descriptor fits an int

	var seen struct {
		IDs []string `json:"ids"`
	}
	first := true
	if data, err := os.ReadFile(statePath); err == nil && json.Unmarshal(data, &seen) == nil { // #nosec G304
		first = false
	}
	was := make(map[string]bool, len(seen.IDs))
	for _, id := range seen.IDs {
		was[id] = true
	}
	var fresh []NeedsYou
	now := make([]string, 0, len(o.NeedsYou))
	for _, n := range o.NeedsYou {
		now = append(now, n.ID)
		if !first && !was[n.ID] {
			fresh = append(fresh, n)
		}
	}
	data, err := json.Marshal(map[string]any{"ids": now})
	if err != nil {
		return nil, err
	}
	tmp := statePath + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return nil, err
	}
	if err := os.Rename(tmp, statePath); err != nil {
		return nil, err
	}
	return fresh, nil
}

// NeedsYouNote is the notification for new items: a title, and the first item's words with how many more.
func NeedsYouNote(items []NeedsYou) (title, body string) {
	if len(items) == 1 {
		return "aimux: something needs you", items[0].Text
	}
	return fmt.Sprintf("aimux: %d things need you", len(items)), fmt.Sprintf("%s, and %d more", items[0].Text, len(items)-1)
}

// WatchNeedsYou reads the overview every interval and sends what became new since the last reading (NewItems),
// one call per batch, until ctx ends. A reading that failed in part (read's error) records nothing: what it could
// not see is not taken as gone, so it does not come back as new once the reading works.
func WatchNeedsYou(ctx context.Context, read func(context.Context) (Overview, error), statePath string, every time.Duration, send func([]NeedsYou)) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if o, err := read(ctx); err == nil {
			if fresh, err := NewItems(statePath, o); err == nil && len(fresh) > 0 && ctx.Err() == nil {
				send(fresh)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
