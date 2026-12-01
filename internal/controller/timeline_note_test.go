package controller

import (
	"strings"
	"testing"
)

// A row the Timeline cannot open says why: a sandbox's calls skip the model proxy, which is a different reason
// from a session that has not written its id yet.
func TestTimelineUnavailable(t *testing.T) {
	if got := TimelineUnavailable("0fd19e22-3d75-4a7e-9c1f-111111111111", ""); got != "" {
		t.Errorf("a session with an id: %q, want nothing", got)
	}
	got := TimelineUnavailable("", "eng-coding")
	for _, want := range []string{"eng-coding", "model proxy", "ledger"} {
		if !strings.Contains(got, want) {
			t.Errorf("sandbox note %q lacks %q", got, want)
		}
	}
	if got := TimelineUnavailable("not-a-uuid", ""); !strings.Contains(got, "no session id yet") {
		t.Errorf("a row without an id: %q", got)
	}
	// A sandbox row with an id is still opened: the ledger may hold it once its calls go through the proxy.
	if got := TimelineUnavailable("0fd19e22-3d75-4a7e-9c1f-111111111111", "eng-coding"); got != "" {
		t.Errorf("a sandbox row with an id: %q, want it opened", got)
	}
}

// A session the ledger has no record of: the sandbox it runs in is named, since that is why.
func TestTimelineNoRecord(t *testing.T) {
	if got := TimelineNoRecord(""); !strings.Contains(got, "did not go through the model proxy") || strings.Contains(got, "sandbox") {
		t.Errorf("host session: %q", got)
	}
	if got := TimelineNoRecord("eng-coding"); !strings.Contains(got, "sandbox eng-coding") || !strings.Contains(got, "model proxy") {
		t.Errorf("sandbox session: %q", got)
	}
}
