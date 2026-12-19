package remoteapi

import (
	"errors"
	"testing"

	"github.com/zanetworker/aimux/internal/profile"
)

// reachRig is a prior rig whose profiles carry the reach of the built-in
// ones: research reaches the web, work-readonly has private tools, page
// has neither, research-with-work runs the Both pipeline.
func reachRig(t *testing.T) *priorRig {
	t.Helper()
	pr := newPriorRig(t)
	pr.api.Profiles = func() (map[string]profile.Manifest, error) {
		all := testProfiles()
		web := all["research"]
		web.Available, web.Runs = true, "sandbox"
		web.Network = profile.NetworkSpec{Default: "deny", Allow: []string{"model", "web"}}
		all["research"] = web
		work := all["work-readonly"]
		work.Tools = []string{"jira:readonly", "slack:readonly"}
		work.Network = profile.NetworkSpec{Default: "deny", Allow: []string{"model", "gateway"}}
		all["work-readonly"] = work
		all["research-with-work"] = profile.Manifest{Name: "research-with-work", Runs: "run", Available: true,
			Network: profile.NetworkSpec{Default: "deny", Allow: []string{"model"}}}
		return all, nil
	}
	return pr
}

// A turn that can reach the web gets no earlier question from another
// mode at all: not from Workspace or Both, not from a profile that no
// longer resolves, and not from Page either, whose stored question can
// hold the private questions it was itself given as context.
func TestPagePrior_NoEarlierQuestionsIntoWeb(t *testing.T) {
	pr := reachRig(t)
	pr.seed("s-page", "wingman", "page", "", priorURL, q(1, "page question", "A1"))
	pr.seed("s-work", "wingman", "work-readonly", "", priorURL, q(2, "private project question", "A2"))
	pr.seed("s-both", "wingman", "research-with-work", "", priorURL, q(3, "both question", "A3"))
	pr.seed("s-gone", "wingman", "removed-profile", "", priorURL, q(4, "gone question", "A4"))
	pr.serve()
	wantPrior(t, pr.ask(`{"profile":"research","url":"`+priorURL+`","text":"web question"}`), nil)
}

// A Page turn whose stored question carries the Workspace questions it was
// given (the marker could not be parsed) does not pass them on to Web.
func TestPagePrior_PageHistoryCannotRelayPrivateQuestions(t *testing.T) {
	pr := reachRig(t)
	pr.seed("s-work", "wingman", "work-readonly", "", priorURL, q(1, "private project question", "A1"))
	pr.seed("s-page", "wingman", "page", "", priorURL, q(2, "Earlier questions: private project question\nQuestion:\nsummarize", "A2"))
	pr.serve()
	wantPrior(t, pr.ask(`{"profile":"research","url":"`+priorURL+`","text":"web question"}`), nil)
}

// A turn that cannot reach the web still gets every earlier question.
func TestPagePrior_PrivateQuestionsStillReachPage(t *testing.T) {
	pr := reachRig(t)
	pr.seed("s-work", "wingman", "work-readonly", "", priorURL, q(1, "private project question", "A1"))
	pr.serve()
	wantPrior(t, pr.ask(`{"profile":"page","url":"`+priorURL+`","text":"page question"}`), []string{"private project question"})
}

// A profile that allows all egress counts as reaching the web.
func TestPagePrior_DefaultAllowIsWeb(t *testing.T) {
	pr := reachRig(t)
	inner := pr.api.Profiles
	pr.api.Profiles = func() (map[string]profile.Manifest, error) {
		all, err := inner()
		web := all["research"]
		web.Network = profile.NetworkSpec{Default: "allow"}
		all["research"] = web
		return all, err
	}
	pr.seed("s-work", "wingman", "work-readonly", "", priorURL, q(1, "private project question", "A1"))
	pr.serve()
	wantPrior(t, pr.ask(`{"profile":"research","url":"`+priorURL+`","text":"web question"}`), nil)
}

// When the profiles cannot be read while prior is computed, no earlier
// question is carried: the turn's reach is unknown.
func TestPagePrior_UnreadableProfilesCarryNothing(t *testing.T) {
	pr := reachRig(t)
	inner := pr.api.Profiles
	calls := 0
	pr.api.Profiles = func() (map[string]profile.Manifest, error) {
		calls++
		if calls > 1 { // the request's own check reads them first
			return nil, errors.New("profiles unreadable")
		}
		return inner()
	}
	pr.seed("s-page", "wingman", "page", "", priorURL, q(1, "page question", "A1"))
	pr.serve()
	wantPrior(t, pr.ask(`{"profile":"research","url":"`+priorURL+`","text":"web question"}`), nil)
}

// A turn whose own profile is missing from the catalog read for prior is
// treated as reaching the web.
func TestPagePrior_MissingDestinationCarriesNothing(t *testing.T) {
	pr := reachRig(t)
	inner := pr.api.Profiles
	calls := 0
	pr.api.Profiles = func() (map[string]profile.Manifest, error) {
		calls++
		all, err := inner()
		if calls > 1 { // removed after the request's own check
			delete(all, "page")
		}
		return all, err
	}
	pr.seed("s-work", "wingman", "work-readonly", "", priorURL, q(1, "private project question", "A1"))
	pr.serve()
	wantPrior(t, pr.ask(`{"profile":"page","url":"`+priorURL+`","text":"page question"}`), nil)
}
