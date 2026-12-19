package evals

import (
	"regexp"
	"testing"
)

var twelveHex = regexp.MustCompile(`^[0-9a-f]{12}$`)

// A case's key comes from ids only: the same session, turn and ordinal always give the same key, any change of one
// gives another, and nothing about the correction's words enters it.
func TestCaseKey(t *testing.T) {
	k := CaseKey("session-1", "turn-7", 0)
	if !twelveHex.MatchString(k) {
		t.Fatalf("key %q is not 12 hex digits", k)
	}
	if CaseKey("session-1", "turn-7", 0) != k {
		t.Error("the same ids gave another key")
	}
	for name, other := range map[string]string{
		"another session": CaseKey("session-2", "turn-7", 0),
		"another turn":    CaseKey("session-1", "turn-8", 0),
		"another ordinal": CaseKey("session-1", "turn-7", 1),
		// The separator keeps ids from running together: "a\nb"+"c" is not "a"+"b\nc".
		"ids that run together": CaseKey("session-1\nturn-7", "0", 0),
	} {
		if other == k {
			t.Errorf("%s gave the same key", name)
		}
	}
}

// LegacyKey is continuous learning's key, byte for byte (cl_regression.py case_key): the expected values were
// computed by that Python function, including non-ASCII text, empty fields and a newline inside a field.
func TestLegacyKey_MatchesContinuousLearning(t *testing.T) {
	for _, c := range []struct{ session, prompt, correction, want string }{
		{"s1", "fix the test", "no, use X", "e00c4e9fb14b"},
		{"2b6e", "Ärger mit dem Build — warum?", "nein: erst prüfen", "7e1e275e761d"},
		{"x", "", "", "d1329c6d1284"},
		{"x", "a\nb", "c", "a8d9cc6343c8"},
	} {
		if got := LegacyKey(c.session, c.prompt, c.correction); got != c.want {
			t.Errorf("LegacyKey(%q, %q, %q) = %s, want %s", c.session, c.prompt, c.correction, got, c.want)
		}
	}
}
