package controller

import (
	"errors"
	"fmt"
	"maps"
	"net/url"
	"path/filepath"
	"slices"
	"strings"

	"github.com/zanetworker/aimux/internal/parts"
	"github.com/zanetworker/aimux/internal/task"
	"github.com/zanetworker/aimux/internal/task/store"
)

var (
	// ErrFeatureNotATask is an issue labelled feature: a feature starts with a design session, not an agent fix.
	ErrFeatureNotATask = errors.New("a feature is designed first, not handed to an agent")
	// ErrNoKind is an issue whose labels name no kind, or more than one.
	ErrNoKind = errors.New("the issue's labels do not say what kind of work it is")
	// ErrIssueClosed is a closed issue.
	ErrIssueClosed = errors.New("the issue is closed")
	// ErrNotAFix is a kind no runner fixes (research, spike) or no kind at all.
	ErrNotAFix = errors.New("a task's kind is bug, ux, chore or security")
	// ErrNotGitHub is a remote that is not a GitHub repository.
	ErrNotGitHub = errors.New("not a GitHub repository")
)

// Issue is what a task needs of a GitHub issue.
type Issue struct {
	Repo   string // owner/name
	Number int
	Title  string
	Body   string
	Labels []string
	State  string // OPEN or CLOSED, as gh reports it
}

// kindLabels are the labels that say a task's kind.
var kindLabels = map[string]task.Kind{"bug": task.KindBug, "ux": task.KindUX, "chore": task.KindChore, "security": task.KindSecurity}

// TaskFromIssue makes the task for an open issue. kind and priority, when given, win over the labels; otherwise
// the kind comes from one bug, ux, chore or security label and the priority from a p0 to p3 label, p2 when there
// is none (said in notes). A feature is refused unless kind is given.
func TaskFromIssue(is Issue, kind task.Kind, priority task.Priority) (store.NewTask, []string, error) {
	if kind != "" && !slices.Contains(slices.Collect(maps.Values(kindLabels)), kind) {
		return store.NewTask{}, nil, fmt.Errorf("%w, not %s", ErrNotAFix, kind)
	}
	if !strings.EqualFold(is.State, "OPEN") {
		return store.NewTask{}, nil, fmt.Errorf("%w: %s#%d", ErrIssueClosed, is.Repo, is.Number)
	}
	var kinds []task.Kind
	var priorities []task.Priority
	feature := false
	for _, l := range is.Labels {
		l = strings.ToLower(strings.TrimSpace(l))
		if k, ok := kindLabels[l]; ok {
			kinds = append(kinds, k)
		}
		if p := task.Priority(l); p.Valid() {
			priorities = append(priorities, p)
		}
		feature = feature || l == "feature"
	}
	switch {
	case kind != "":
	case feature:
		return store.NewTask{}, nil, fmt.Errorf("%w: %s#%d is labelled feature; to hand it over anyway, name its kind with --kind", ErrFeatureNotATask, is.Repo, is.Number)
	case len(kinds) != 1:
		return store.NewTask{}, nil, fmt.Errorf("%w: %s#%d needs one of the labels bug, ux, chore or security, or --kind", ErrNoKind, is.Repo, is.Number)
	default:
		kind = kinds[0]
	}
	var notes []string
	if priority == "" {
		slices.SortFunc(priorities, func(a, b task.Priority) int { return a.Rank() - b.Rank() })
		priority = task.P2
		if len(priorities) > 0 {
			priority = priorities[0]
		} else {
			notes = append(notes, "no priority label (p0 to p3): taken as p2")
		}
	}
	return store.NewTask{Repo: is.Repo, Issue: is.Number, Title: is.Title, Kind: kind, Priority: priority,
		Description: is.Body}, notes, nil
}

// RepoFromRemote is the owner/name of the GitHub repository a remote's address names, in any of git's forms
// (https, scp-like ssh, ssh://); ErrNotGitHub for any other address.
func RepoFromRemote(address string) (string, error) {
	rest, ok := "", false
	if strings.Contains(address, "://") {
		// A URL, perhaps with a user, a token or a port: its host decides.
		u, err := url.Parse(address)
		// No query or fragment: git prints the whole address when a fetch fails, and they can carry a token.
		if err == nil && u.Hostname() == "github.com" && slices.Contains([]string{"https", "http", "ssh", "git"}, u.Scheme) &&
			u.RawQuery == "" && !u.ForceQuery && u.Fragment == "" {
			rest, ok = strings.TrimPrefix(u.Path, "/"), true
		}
	} else {
		rest, ok = strings.CutPrefix(address, "git@github.com:") // the scp-like form
	}
	parts := strings.Split(strings.TrimSuffix(strings.TrimSuffix(rest, "/"), ".git"), "/")
	if !ok || len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", fmt.Errorf("%w: the origin is not a github.com/<owner>/<name> address", ErrNotGitHub) // never repeated: it can hold credentials
	}
	return parts[0] + "/" + parts[1], nil
}

// Vendor is the company behind a model, by the type of its engine in proxy (the inference proxy's settings), so
// an engine's name does not decide: Anthropic's models on the anthropic engine or any vertex-type engine, OpenAI's
// on the codex engine, otherwise the engine's own name, and "" for an engine the settings do not have (unknown).
// A review runs on another vendor than the fix.
func Vendor(proxy parts.PartSettings, model string) string {
	engine := parts.ModelEngine(model)
	switch view := proxy.Engine(engine); {
	case engine == parts.EngineAnthropic || view.Type == parts.TypeVertex:
		return "anthropic"
	case engine == parts.EngineCodex:
		return "openai"
	case !view.On:
		return "" // an engine the settings no longer have: whose models it ran cannot be told
	default:
		return engine
	}
}

// TaskPaths are where tasks are kept: the store under home, and the task worktrees in a tasks folder beside the
// clone's other worktrees (<clone>-worktrees/tasks), where aimux's marker tells them from the owner's.
func TaskPaths(home, clone string) (storeDir, worktreeRoot string) {
	return filepath.Join(home, ".aimux", "tasks"), filepath.Join(filepath.Dir(clone), filepath.Base(clone)+"-worktrees", "tasks")
}

// TaskStatusWord is how a task's status reads, in every frontend.
func TaskStatusWord(s task.Status) string {
	switch s {
	case task.StatusPending:
		return "waiting"
	case task.StatusClaimed:
		return "running"
	case task.StatusInProgress:
		return "ready for review"
	case task.StatusBlocked:
		return "needs you"
	case task.StatusApproved:
		return "ready to merge"
	case task.StatusCompleted:
		return "done"
	}
	return string(s)
}

// ReviewVerdictWord is how a review's verdict reads: approve is approved, changes is changes requested.
func ReviewVerdictWord(verdict string) string {
	switch verdict {
	case "approve":
		return "approved"
	case "changes":
		return "changes requested"
	}
	return verdict
}

// TaskNextStep is what the owner does next with a task: a line saying it, and the command to run, "" when there
// is none. Both empty for a task that is done or running. aimux tasks start takes no task: in the checkout it runs
// in, it runs the most urgent waiting fix, and a review only when no fix is waiting, so the words for a waiting
// task name its repository and never promise this one.
func TaskNextStep(t task.Task) (say, run string) {
	switch t.Status {
	case task.StatusPending:
		return "Waiting for a fix. Run from a checkout of " + t.Repo + ", aimux tasks start runs the most urgent waiting fix there, which may be another task's:", "aimux tasks start"
	case task.StatusInProgress:
		return "Ready for review. Run from a checkout of " + t.Repo + ", aimux tasks start reviews the most urgent ready fix there once no fix is waiting (the review role must be set):", "aimux tasks start"
	case task.StatusBlocked:
		return "Needs you: read its branch task/" + t.ID + ", then put it back in its queue:", "aimux tasks retry " + t.ID
	case task.StatusApproved:
		return "Ready to merge: the branch task/" + t.ID + " passed review.", ""
	}
	return "", ""
}
