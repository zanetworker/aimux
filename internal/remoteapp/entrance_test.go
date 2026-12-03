package remoteapp

import (
	"os"
	"path/filepath"
	"testing"
)

// The entrance is on for profile sandboxes only when the config file turns it on for an enabled inference proxy,
// and the file has no problem: anything else keeps the provider's own route.
func TestSandboxEntrancePort(t *testing.T) {
	on := "parts:\n  inference-proxy:\n    enabled: true\n    engines:\n      anthropic: {}\n    sandbox_entrance: true\n"
	for name, c := range map[string]struct {
		yaml string
		want int
	}{
		"on":                {on, 7387},
		"stated off":        {"parts:\n  inference-proxy:\n    enabled: true\n    engines:\n      anthropic: {}\n    sandbox_entrance: false\n", 0},
		"not stated":        {"parts:\n  inference-proxy:\n    enabled: true\n", 0},
		"proxy part off":    {"parts:\n  inference-proxy:\n    enabled: false\n    engines:\n      anthropic: {}\n    sandbox_entrance: true\n", 0},
		"without anthropic": {"parts:\n  inference-proxy:\n    enabled: true\n    sandbox_entrance: true\n", 0},
		"no parts section":  {"shell: /bin/zsh\n", 0},
		"not yaml":          {"parts: [\n", 0},
	} {
		path := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(path, []byte(c.yaml), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := sandboxEntrancePort(path); got != c.want {
			t.Errorf("%s: port %d, want %d", name, got, c.want)
		}
	}
	if got := sandboxEntrancePort(filepath.Join(t.TempDir(), "none.yaml")); got != 0 {
		t.Errorf("no file: %d", got)
	}
}

// A file that breaks while the entrance is on keeps it on: a typo in another part, or a read that fails, must not
// put sandboxes back on the direct route. A good file decides again; with no good answer yet, Port says so.
func TestEntranceSetting_KeepsTheLastGoodAnswer(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".aimux"), 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, ".aimux", "config.yaml")
	write := func(s string) {
		if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	on := "parts:\n  inference-proxy:\n    enabled: true\n    engines:\n      anthropic: {}\n    sandbox_entrance: true\n"
	broken := on + "  collector:\n    enabled: maybe\n"
	s := NewEntranceSetting(home)

	write(broken)
	if _, err := s.Port(); err == nil {
		t.Error("a broken file with no good answer before gave an answer")
	}
	write(on)
	if port, err := s.Port(); err != nil || port != 7387 {
		t.Fatalf("on: %d %v", port, err)
	}
	write(broken)
	if port, err := s.Port(); err != nil || port != 7387 {
		t.Errorf("broken after on: %d %v, want the entrance kept", port, err)
	}
	write("parts:\n  inference-proxy:\n    enabled: true\n    engines:\n      anthropic: {}\n    sandbox_entrance: false\n")
	if port, err := s.Port(); err != nil || port != 0 {
		t.Errorf("stated off: %d %v", port, err)
	}
	if gw, err := s.CompileAddr(); err != nil || gw.EntrancePort != 0 {
		t.Errorf("compile addr %+v %v", gw, err)
	}
}

// A file that disappears for a moment (replaced, rolled back) keeps the last answer once one is known; with none
// known, no file is simply off.
func TestEntranceSetting_MissingFile(t *testing.T) {
	home := t.TempDir()
	s := NewEntranceSetting(home)
	if port, err := s.Port(); err != nil || port != 0 {
		t.Errorf("no file, nothing known: %d %v", port, err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".aimux"), 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, ".aimux", "config.yaml")
	if err := os.WriteFile(path, []byte("parts:\n  inference-proxy:\n    enabled: true\n    engines:\n      anthropic: {}\n    sandbox_entrance: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if port, _ := s.Port(); port != 7387 {
		t.Fatalf("on: %d", port)
	}
	_ = os.Remove(path)
	if port, err := s.Port(); err != nil || port != 7387 {
		t.Errorf("file gone after on: %d %v, want the entrance kept", port, err)
	}
}

// With nothing known, compiling fails rather than compiling a direct route that Ensure would apply.
func TestEntranceSetting_CompileAddrRefusesWhenUnknown(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".aimux"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".aimux", "config.yaml"), []byte("parts:\n  collector:\n    enabled: maybe\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewEntranceSetting(home).CompileAddr(); err == nil {
		t.Error("compiled with nothing known")
	}
}

// readEntrance reads the bytes itself: a file that is gone when read says nothing, never "off".
func TestReadEntrance_MissingIsUnknown(t *testing.T) {
	if port, ok := readEntrance(filepath.Join(t.TempDir(), "gone.yaml")); ok || port != 0 {
		t.Errorf("missing: %d %v", port, ok)
	}
}
