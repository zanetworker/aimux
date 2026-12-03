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
