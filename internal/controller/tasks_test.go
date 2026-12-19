package controller

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zanetworker/aimux/internal/parts"
	"github.com/zanetworker/aimux/internal/task"
)

func issue(labels ...string) Issue {
	return Issue{Repo: "zanetworker/aimux", Number: 353, Title: "Esc clears a hidden filter", Body: "Open Costs, press Esc.",
		Labels: labels, State: "OPEN"}
}

func TestTaskFromIssue_LabelsGiveKindAndPriority(t *testing.T) {
	nt, notes, err := TaskFromIssue(issue("ux", "P1", "good first issue"), "", "")
	if err != nil {
		t.Fatal(err)
	}
	if nt.Kind != task.KindUX || nt.Priority != task.P1 || nt.Repo != "zanetworker/aimux" || nt.Issue != 353 ||
		nt.Title != "Esc clears a hidden filter" || nt.Description != "Open Costs, press Esc." || len(notes) != 0 {
		t.Fatalf("task = %+v, notes %v", nt, notes)
	}
}

func TestTaskFromIssue_NoPriorityLabelIsP2AndSaysSo(t *testing.T) {
	nt, notes, err := TaskFromIssue(issue("bug"), "", "")
	if err != nil || nt.Priority != task.P2 {
		t.Fatalf("priority = %s, %v; want p2", nt.Priority, err)
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "p2") {
		t.Fatalf("notes = %v; want one saying p2 was assumed", notes)
	}
}

func TestTaskFromIssue_FlagsWinOverLabels(t *testing.T) {
	nt, _, err := TaskFromIssue(issue("bug", "p3"), task.KindSecurity, task.P0)
	if err != nil || nt.Kind != task.KindSecurity || nt.Priority != task.P0 {
		t.Fatalf("task = %s %s, %v; want security p0", nt.Kind, nt.Priority, err)
	}
}

func TestTaskFromIssue_Refusals(t *testing.T) {
	closed := issue("bug")
	closed.State = "CLOSED"
	for name, tc := range map[string]struct {
		in   Issue
		want error
	}{
		"a feature needs a design session": {issue("feature"), ErrFeatureNotATask},
		"no kind label":                    {issue("p1"), ErrNoKind},
		"two kind labels":                  {issue("bug", "ux"), ErrNoKind},
		"a closed issue":                   {closed, ErrIssueClosed},
	} {
		if _, _, err := TaskFromIssue(tc.in, "", ""); !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", name, err, tc.want)
		}
	}
	// --kind settles a feature or a missing label alike.
	if nt, _, err := TaskFromIssue(issue("feature"), task.KindChore, ""); err != nil || nt.Kind != task.KindChore {
		t.Errorf("a feature with --kind chore: %s, %v", nt.Kind, err)
	}
}

func TestTaskPaths_StoreUnderHomeAndWorktreesBesideTheClone(t *testing.T) {
	store, root := TaskPaths("/Users/x", "/Users/x/src/aimux")
	if store != filepath.Join("/Users/x", ".aimux", "tasks") || root != "/Users/x/src/aimux-worktrees/tasks" {
		t.Fatalf("paths = %s, %s", store, root)
	}
}

func TestRepoFromRemote_GitHubAddressesInEveryForm(t *testing.T) {
	for in, want := range map[string]string{
		"https://github.com/zanetworker/aimux.git": "zanetworker/aimux", "https://github.com/zanetworker/aimux": "zanetworker/aimux",
		"git@github.com:zanetworker/aimux.git": "zanetworker/aimux", "ssh://git@github.com/zanetworker/aimux.git": "zanetworker/aimux",
		"https://github.com/zanetworker/aimux/":             "zanetworker/aimux",
		"https://user:tok@github.com/zanetworker/aimux.git": "zanetworker/aimux", "ssh://git@github.com:22/zanetworker/aimux.git": "zanetworker/aimux",
	} {
		if got, err := RepoFromRemote(in); err != nil || got != want {
			t.Errorf("RepoFromRemote(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"https://gitlab.com/a/b.git", "/srv/git/a.git", "https://github.com/onlyowner", "https://github.com/a/b/c", "",
		"https://github.com.evil.example/a/b.git", "git@gitlab.com:a/b.git", "file:///github.com/a/b.git",
		"https://github.com:443/a/b.git?access_token=t", "https://github.com/a/b.git#frag"} { // a query or fragment can carry a token
		if got, err := RepoFromRemote(in); err == nil {
			t.Errorf("RepoFromRemote(%q) = %q; want an error: not a GitHub repository", in, got)
		}
	}
}

func TestRepoFromRemote_TheErrorNeverRepeatsTheAddress(t *testing.T) {
	_, err := RepoFromRemote("https://user:tok-123@gitlab.example/a/b.git")
	if err == nil || strings.Contains(err.Error(), "tok-123") || strings.Contains(err.Error(), "user") {
		t.Fatalf("err = %v; an address can hold credentials and is never repeated", err)
	}
}

func TestTaskFromIssue_OnlyAKindARunnerFixesCanBeGiven(t *testing.T) {
	for _, k := range []task.Kind{task.KindResearch, task.KindSpike, "nonsense"} {
		if _, _, err := TaskFromIssue(issue("bug"), k, ""); !errors.Is(err, ErrNotAFix) {
			t.Errorf("--kind %s: err = %v, want ErrNotAFix", k, err)
		}
	}
}

func TestTaskFromIssue_TheMostUrgentOfSeveralPriorityLabelsWins(t *testing.T) {
	nt, _, err := TaskFromIssue(issue("bug", "p3", "p1", "p2"), "", "")
	if err != nil || nt.Priority != task.P1 {
		t.Fatalf("priority = %s, %v; want p1", nt.Priority, err)
	}
}

func TestVendor_TheCompanyBehindAModelByItsEngineType(t *testing.T) {
	settings, err := parts.Parse([]byte("parts:\n  inference-proxy:\n    enabled: true\n    engines:\n      anthropic: {}\n      corp:\n        type: vertex\n        project: p\n        location: global\n"))
	if err != nil {
		t.Fatal(err)
	}
	proxy := settings.Parts["inference-proxy"]
	for model, want := range map[string]string{"claude-opus-5-5": "anthropic", "corp:claude-opus-5-5": "anthropic",
		"codex:gpt-6.3-astra": "openai", "gone:claude-opus-5-5": ""} { // an engine the settings no longer have: unknown
		if got := Vendor(proxy, model); got != want {
			t.Errorf("Vendor(%s) = %s, want %s", model, got, want)
		}
	}
}

// The words a task's status, a review's verdict and the next step read as, the same in every frontend.
func TestTaskWords(t *testing.T) {
	for s, want := range map[task.Status]string{
		task.StatusPending: "waiting", task.StatusClaimed: "running", task.StatusInProgress: "ready for review",
		task.StatusBlocked: "needs you", task.StatusApproved: "ready to merge", task.StatusCompleted: "done", "odd": "odd",
	} {
		if got := TaskStatusWord(s); got != want {
			t.Errorf("TaskStatusWord(%q) = %q, want %q", s, got, want)
		}
	}
	for v, want := range map[string]string{"approve": "approved", "changes": "changes requested", "": ""} {
		if got := ReviewVerdictWord(v); got != want {
			t.Errorf("ReviewVerdictWord(%q) = %q, want %q", v, got, want)
		}
	}
	const id = "t-510a994e1bdec236"
	for _, tc := range []struct {
		status    task.Status
		say, run  string
		notThisID bool // the command runs the queue, not this task: the words must not promise this one
	}{
		{task.StatusPending, "most urgent", "aimux tasks start", true},
		{task.StatusInProgress, "once no fix is waiting", "aimux tasks start", true},
		{task.StatusBlocked, "task/" + id, "aimux tasks retry " + id, false},
		{task.StatusApproved, "task/" + id, "", false},
		{task.StatusCompleted, "", "", false},
		{task.StatusClaimed, "", "", false},
	} {
		say, run := TaskNextStep(task.Task{ID: id, Repo: "zanetworker/aimux", Status: tc.status})
		if tc.notThisID && (!strings.Contains(say, "checkout of zanetworker/aimux") || strings.Contains(say, id)) {
			t.Errorf("TaskNextStep(%s) = %q: want it to name the repository to run from and not promise this task", tc.status, say)
		}
		if !strings.Contains(say, tc.say) || (tc.say == "") != (say == "") || run != tc.run {
			t.Errorf("TaskNextStep(%s) = %q, %q; want words naming %q and command %q", tc.status, say, run, tc.say, tc.run)
		}
	}
}
