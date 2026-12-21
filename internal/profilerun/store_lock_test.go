package profilerun

import (
	"fmt"
	"path/filepath"
	"sync"
	"testing"
)

// Two stores on one file (two remote serve processes) never lose each
// other's change: MarkAttached survives an unrelated Put racing it, and
// SetHidden only sets Hidden.
func TestStore_ConcurrentWritersKeepEachOthersChanges(t *testing.T) {
	for i := 0; i < 40; i++ {
		path := filepath.Join(t.TempDir(), "profiles.json")
		a, b := &Store{Path: path}, &Store{Path: path}
		if err := a.Put("p1", Meta{Profile: "page", AttachTracked: true}); err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		wg.Add(3)
		go func() { defer wg.Done(); _ = a.MarkAttached("p1") }()
		go func() { defer wg.Done(); _ = b.Put(fmt.Sprintf("other-%d", i), Meta{Profile: "page"}) }()
		go func() { defer wg.Done(); _ = (&Store{Path: path}).SetHidden("p1") }()
		wg.Wait()
		m, ok := (&Store{Path: path}).Get("p1")
		if !ok || !m.Attached || !m.Hidden || !m.AttachTracked {
			t.Fatalf("round %d: p1 = %+v, want attached, hidden and tracked", i, m)
		}
		if _, ok := a.Get(fmt.Sprintf("other-%d", i)); !ok {
			t.Fatalf("round %d: the other session's record was lost", i)
		}
	}
}

func TestStore_SetHiddenUnknownSession(t *testing.T) {
	if err := newStore(t).SetHidden("nope"); err == nil {
		t.Fatal("an unknown session was hidden")
	}
}
