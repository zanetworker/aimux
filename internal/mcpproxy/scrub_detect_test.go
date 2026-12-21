package mcpproxy

import (
	"slices"
	"testing"
)

func TestContainsTokenShape(t *testing.T) {
	for s, want := range map[string]bool{
		"key sk-ant-SYNTHETIC0000": true,
		"ghp_SYNTHETIC0000":        true,
		"github_pat_SYNTH_0000":    true,
		"sk-learn":                 false,
		"commit 4f9c2a1b7e3d5f60a8b9c0d1e2f3a4b5c6d7e8f9": false, // a long run is not a token shape
		"": false,
	} {
		if got := ContainsTokenShape(s); got != want {
			t.Errorf("ContainsTokenShape(%q) = %v, want %v", s, got, want)
		}
	}
}

func TestSecretEnvValues(t *testing.T) {
	got := SecretEnvValues([]string{"API_TOKEN=abc123", "HOME=/Users/x", "DB=postgres://u:p@h/db", "EMPTY_TOKEN=", "noequals"})
	slices.Sort(got)
	if want := []string{"abc123", "postgres://u:p@h/db"}; !slices.Equal(got, want) {
		t.Fatalf("SecretEnvValues = %q, want %q", got, want)
	}
}
