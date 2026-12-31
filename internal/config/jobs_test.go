package config

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestLoad_Jobs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("jobs:\n  launchd:\n    label_prefixes: [com.me., org.us.]\n    health_command: [python3, ~/health.py, jobs]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Jobs.Launchd; !slices.Equal(got.LabelPrefixes, []string{"com.me.", "org.us."}) || !slices.Equal(got.HealthCommand, []string{"python3", "~/health.py", "jobs"}) {
		t.Errorf("jobs = %+v", got)
	}
	if d := Default().Jobs.Launchd; d.LabelPrefixes != nil || d.HealthCommand != nil {
		t.Errorf("default jobs = %+v, want none set", d)
	}
}
