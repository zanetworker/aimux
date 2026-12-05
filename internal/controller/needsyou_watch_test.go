package controller

import (
	"errors"
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func items(ids ...string) Overview {
	o := Overview{}
	for _, id := range ids {
		o.NeedsYou = append(o.NeedsYou, NeedsYou{ID: id, Text: "text of " + id})
	}
	return o
}

func ids(ns []NeedsYou) string {
	var out []string
	for _, n := range ns {
		out = append(out, n.ID)
	}
	return strings.Join(out, ",")
}

// The first reading only records what is there (no flood of old items); later readings return what was not
// there the last time; an item that went and came back is new again.
func TestNewItems(t *testing.T) {
	state := filepath.Join(t.TempDir(), "needs-you-seen.json")
	steps := []struct {
		o    Overview
		want string
	}{
		{items("a", "b"), ""},
		{items("a", "b"), ""},
		{items("a", "b", "c"), "c"},
		{items("c"), ""},
		{items("a", "c"), "a"},
		{items(), ""},
	}
	for i, s := range steps {
		got, err := NewItems(state, s.o)
		if err != nil {
			t.Fatal(err)
		}
		if ids(got) != s.want {
			t.Errorf("step %d: new = %q, want %q", i, ids(got), s.want)
		}
	}
	if info, err := os.Stat(state); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("state file: %v, mode %v", err, info.Mode().Perm())
	}
}

// Two watchers (the TUI and the dashboard) reading the same new item: only one of them returns it.
func TestNewItems_OneWatcherNotifies(t *testing.T) {
	state := filepath.Join(t.TempDir(), "seen.json")
	if _, err := NewItems(state, items("a")); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	total := 0
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := NewItems(state, items("a", "b"))
			if err != nil {
				t.Error(err)
			}
			mu.Lock()
			total += len(got)
			mu.Unlock()
		}()
	}
	wg.Wait()
	if total != 1 {
		t.Errorf("b was returned %d times, want once", total)
	}
}

func TestNewItems_BadStateStartsOver(t *testing.T) {
	state := filepath.Join(t.TempDir(), "seen.json")
	if err := os.WriteFile(state, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := NewItems(state, items("a")); err != nil || len(got) != 0 {
		t.Errorf("a broken state file: %v, %v; want it read as a first reading", got, err)
	}
}

func TestNeedsYouNote(t *testing.T) {
	title, body := NeedsYouNote([]NeedsYou{{Text: "model proxy: build 558 is older"}})
	if title != "aimux: something needs you" || body != "model proxy: build 558 is older" {
		t.Errorf("one: %q %q", title, body)
	}
	title, body = NeedsYouNote([]NeedsYou{{Text: "first"}, {Text: "second"}, {Text: "third"}})
	if title != "aimux: 3 things need you" || body != "first, and 2 more" {
		t.Errorf("three: %q %q", title, body)
	}
}

// The watch reads, notices what is new, and sends one note per batch; it stops with its context.
func TestWatchNeedsYou(t *testing.T) {
	state := filepath.Join(t.TempDir(), "seen.json")
	var mu sync.Mutex
	reads := 0
	var sent [][]NeedsYou
	read := func(context.Context) (Overview, error) {
		mu.Lock()
		defer mu.Unlock()
		reads++
		if reads == 1 {
			return items("a"), nil
		}
		return items("a", "b"), nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		WatchNeedsYou(ctx, read, state, 10*time.Millisecond, func(n []NeedsYou) {
			mu.Lock()
			sent = append(sent, n)
			mu.Unlock()
		})
		close(done)
	}()
	time.Sleep(80 * time.Millisecond)
	cancel()
	<-done
	mu.Lock()
	defer mu.Unlock()
	if len(sent) != 1 || ids(sent[0]) != "b" {
		t.Errorf("sent = %v; want one note, for b", sent)
	}
}

// A reading that failed records nothing: what it could not see is not taken as gone, so it does not arrive as new
// when the reading works again.
func TestWatchNeedsYou_FailedReadingRecordsNothing(t *testing.T) {
	state := filepath.Join(t.TempDir(), "seen.json")
	if _, err := NewItems(state, items("a", "b")); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	reads := 0
	var sent []string
	read := func(context.Context) (Overview, error) {
		mu.Lock()
		defer mu.Unlock()
		reads++
		switch reads {
		case 1:
			return items("a"), errors.New("findings: timed out") // b not seen because the read failed
		default:
			return items("a", "b"), nil
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		WatchNeedsYou(ctx, read, state, 10*time.Millisecond, func(n []NeedsYou) {
			mu.Lock()
			sent = append(sent, ids(n))
			mu.Unlock()
		})
		close(done)
	}()
	time.Sleep(60 * time.Millisecond)
	cancel()
	<-done
	mu.Lock()
	defer mu.Unlock()
	if len(sent) != 0 {
		t.Errorf("sent %v after a failed reading; b never left", sent)
	}
}
