package filelock

import (
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Lock is exclusive across holders of separate file handles (as separate
// processes are), and released when the returned func runs.
func TestLock_Exclusive(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.lock")
	var inside, overlaps atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			unlock, err := Lock(path)
			if err != nil {
				t.Error(err)
				return
			}
			if inside.Add(1) > 1 {
				overlaps.Add(1)
			}
			time.Sleep(2 * time.Millisecond)
			inside.Add(-1)
			unlock()
		}()
	}
	wg.Wait()
	if overlaps.Load() != 0 {
		t.Fatalf("%d overlapping holders", overlaps.Load())
	}
}

func TestLock_MissingFolderFails(t *testing.T) {
	if _, err := Lock(filepath.Join(t.TempDir(), "no", "such", "x.lock")); err == nil {
		t.Fatal("locked a file in a missing folder")
	}
}
