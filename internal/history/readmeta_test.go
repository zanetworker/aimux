package history

import (
	"os"
	"path/filepath"
	"testing"
)

// ReadMeta tells a missing sidecar (no error) from one that cannot be
// read or parsed (an error), which LoadMeta folds into an empty record.
func TestReadMeta_MissingVersusUnreadable(t *testing.T) {
	f := filepath.Join(t.TempDir(), "s.jsonl")
	if m, err := ReadMeta(f); err != nil || m.Hidden {
		t.Fatalf("missing: %+v %v", m, err)
	}
	if err := os.WriteFile(MetaPath(f), []byte(`{"hidden":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if m, err := ReadMeta(f); err != nil || !m.Hidden {
		t.Fatalf("valid: %+v %v", m, err)
	}
	if err := os.WriteFile(MetaPath(f), []byte(`{"hidden": tr`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadMeta(f); err == nil {
		t.Fatal("malformed sidecar read without error")
	}
}
