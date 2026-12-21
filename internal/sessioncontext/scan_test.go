package sessioncontext

import (
	"strings"
	"testing"
)

// Synthetic credentials: shaped like real ones, valid for nothing.
//
//nolint:gosec // G101: synthetic test values
const (
	fakeAnthropicKey = "sk-ant-api03-SYNTHETICmarker0000000000000000aaaa"
	fakeGitHubToken  = "ghp_SYNTHETIC0123456789abcdefABCDEF0123" // gitleaks:allow (synthetic fixture)
	fakeAWSKey       = "AKIASYNTHETIC0000000"                    // gitleaks:allow (synthetic fixture)
	fakeEnvSecret    = "envsecret-SYNTHETIC-7f3c9e"              // gitleaks:allow (synthetic fixture)
)

func TestScan_BlocksHighConfidenceCredentialsWithoutEchoingThem(t *testing.T) {
	sc := NewScanner([]string{"MY_SERVICE_TOKEN=" + fakeEnvSecret, "HOME=/Users/x", "SSH_AUTH_SOCK=/private/tmp/agent.sock"})
	cases := map[string]string{ //nolint:gosec // G101: synthetic test values
		"anthropic key": "use " + fakeAnthropicKey + " here",
		"github token":  "token " + fakeGitHubToken,
		"aws key":       "id=" + fakeAWSKey,
		"private key":   "-----BEGIN OPENSSH PRIVATE KEY-----\nabc",
		"bearer":        "Authorization: Bearer abcdEFGH1234ijklMNOP5678",
		"url password":  "postgres://admin:hunter2pass@db.internal:5432/x",
		"slack token":   "xoxb-1234567890-abcdefghij", // gitleaks:allow (synthetic fixture)
		"known env":     "the value was " + fakeEnvSecret + " yesterday",
	}
	for name, text := range cases {
		reason, err := sc.Scan(text)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if reason == "" {
			t.Errorf("%s: not blocked", name)
			continue
		}
		for _, v := range []string{fakeAnthropicKey, fakeGitHubToken, fakeAWSKey, fakeEnvSecret, "hunter2pass", "abcdEFGH1234ijklMNOP5678", "xoxb-"} {
			if strings.Contains(reason, v) {
				t.Errorf("%s: reason %q repeats the value", name, reason)
			}
		}
	}
}

func TestScan_PassesOrdinaryCodingText(t *testing.T) {
	sc := NewScanner([]string{"SSH_AUTH_SOCK=/private/tmp/agent.sock", "AUTH_MODE=oauth"})
	for _, text := range []string{
		"commit 4f9c2a1b7e3d5f60a8b9c0d1e2f3a4b5c6d7e8f9 fixed it",
		"session 0b7c5a2e-8f1d-4c3b-9a6e-2d4f8b1c7e90 is the one",
		"we use a bearer token in the header",
		"see /private/tmp/agent.sock and the oauth flow",
		"sk-learn is not a key; neither is task-1234",
		"",
	} {
		if reason, err := sc.Scan(text); err != nil || reason != "" {
			t.Errorf("Scan(%q) = %q %v, want clean", text, reason, err)
		}
	}
}
