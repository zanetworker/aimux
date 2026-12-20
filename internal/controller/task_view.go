package controller

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/zanetworker/aimux/internal/diff"
	"github.com/zanetworker/aimux/internal/discovery"
	"github.com/zanetworker/aimux/internal/task"
	"github.com/zanetworker/aimux/internal/task/store"
	"github.com/zanetworker/aimux/internal/task/worktree"
)

// TaskBranch is a task's branch as this clone has it: where its worktree is, whether the branch is here, its tip,
// and what it changes against origin/main.
type TaskBranch struct {
	Name     string
	Worktree string // "" when the task has no worktree in this clone
	Exists   bool
	Tip      string
	Stat     diff.RangeStat
	StatErr  error // why Stat could not be read (no origin/main here): unknown, not an empty change
}

// TaskStep is one fix or review of a round: its model, the commit a fix left, its session and what it cost.
type TaskStep struct {
	Model   string
	Commit  string
	Session string
	Cost    Price
}

// TaskRound is a fix and the review of it; Review is nil while the fix waits for one.
type TaskRound struct {
	N       int
	Fix     TaskStep
	Review  *TaskStep
	Read    string // the commit the round's review read; "" before it is reviewed, or when it recorded none
	Verdict string // ReviewVerdictWord's word
	Counts  [4]int // findings by severity, P0 to P3
}

// TaskFinding is an open finding with the command that shows its file's change.
type TaskFinding struct {
	store.Finding
	Show string `json:"show,omitempty"`
}

// TaskCommand is a labelled command the owner can run.
type TaskCommand struct {
	Label   string
	Command string
}

// TaskDetail is everything the task screen shows, in every frontend: the task, why it is in its state, its branch,
// its rounds and what they cost, the open findings, how to read the change and what the owner can do next.
type TaskDetail struct {
	Task      task.Task
	Status    string // TaskStatusWord, or "changed since review" when an approval no longer covers the branch
	Why       string
	Branch    TaskBranch
	Reviewed  string // the commit the last review read
	Moved     bool   // approved, but the branch is not at the commit that review read
	Rounds    []TaskRound
	Spent     Price
	Sessions  int
	OpenRound int
	Open      []TaskFinding
	Read      []TaskCommand
	Actions   []TaskCommand
}

// TaskView builds the task screen from what the store, git and the ledger say: history is every attempt in the
// order they ran, reviews every review, branch the task's branch in this clone and prices each session's spend.
func TaskView(t task.Task, history []store.AttemptRecord, reviews []store.Review, branch TaskBranch, prices map[string]Price) TaskDetail {
	v := TaskDetail{Task: t, Status: TaskStatusWord(t.Status), Branch: branch}
	byID := map[string]store.AttemptRecord{}
	seen := map[string]bool{}
	for _, a := range history {
		byID[a.ID] = a
		if a.Session != "" && !seen[a.Session] {
			seen[a.Session] = true
			v.Sessions++
			p := prices[a.Session]
			v.Spent.USD += p.USD
			v.Spent.Priced = v.Spent.Priced || p.Priced
			v.Spent.Floor = v.Spent.Floor || p.Floor || !p.Priced
		}
	}
	step := func(a store.AttemptRecord) TaskStep {
		return TaskStep{Model: a.Model, Commit: a.Head, Session: a.Session, Cost: prices[a.Session]}
	}
	// Each review answers the latest ready fix before it; one from before fixes recorded their commit has none.
	lastFix := func(beforeGen int) (store.AttemptRecord, bool) {
		var fix store.AttemptRecord
		found := false
		for _, a := range history {
			if a.Step == store.StepFix && a.EndReason == store.EndBranchReady && a.Generation < beforeGen {
				fix, found = a, true
			}
		}
		return fix, found
	}
	reviewedGen := 0
	for _, r := range reviews {
		ra := byID[r.Attempt]
		fix, _ := lastFix(ra.Generation)
		rs := step(ra)
		round := TaskRound{N: r.Round, Fix: step(fix), Review: &rs, Read: r.Head, Verdict: ReviewVerdictWord(string(r.Verdict))}
		for _, f := range r.Findings {
			if i := severityIndex(f.Severity); i >= 0 {
				round.Counts[i]++
			}
		}
		v.Rounds = append(v.Rounds, round)
		reviewedGen = max(reviewedGen, ra.Generation)
		v.Reviewed = r.Head
	}
	if fix, ok := lastFix(int(^uint(0) >> 1)); ok && fix.Generation > reviewedGen {
		v.Rounds = append(v.Rounds, TaskRound{N: len(reviews) + 1, Fix: step(fix)})
	}

	ref := "task/" + t.ID
	if branch.Name != "" {
		ref = branch.Name
	}
	// The commands run in the clone, where the task's branch is: TaskView is only given a branch from it.
	git := "git"
	if n := len(reviews); n > 0 {
		last := reviews[n-1]
		v.OpenRound = last.Round
		for _, f := range last.Findings {
			show := ""
			// The reviewer's own words: quoted, so a pasted command runs nothing else; a name with control
			// characters, which the screen could not show as it is, gets no command.
			if f.File != "" && !strings.ContainsFunc(f.File, unicode.IsControl) {
				// A literal pathspec from the repository's root: pages/[id].tsx is that file, from any folder.
				show = fmt.Sprintf("%s diff origin/main...%s -- %s", git, ref, shellQuote(":(top,literal)"+f.File))
			}
			v.Open = append(v.Open, TaskFinding{Finding: f, Show: show})
		}
	}

	v.Why = why(t, history, reviews, &v)
	if t.Status == task.StatusApproved && v.Moved {
		v.Status = "changed since review"
	}

	if branch.Exists {
		v.Read = append(v.Read, TaskCommand{"The whole change", fmt.Sprintf("%s diff origin/main...%s", git, ref)})
		// From what the review before the round read (the branch can move after a fix), to the round's fix.
		if n := len(v.Rounds); n >= 2 && v.Rounds[n-2].Read != "" && v.Rounds[n-1].Fix.Commit != "" {
			v.Read = append(v.Read, TaskCommand{fmt.Sprintf("What round %d changed", v.Rounds[n-1].N),
				fmt.Sprintf("%s diff %s..%s", git, v.Rounds[n-2].Read, v.Rounds[n-1].Fix.Commit)})
		}
	}
	if n := len(v.Rounds); n > 0 {
		if s := v.Rounds[n-1].Fix.Session; s != "" {
			v.Read = append(v.Read, TaskCommand{"The last fix", "aimux timeline " + s})
		}
		if r := v.Rounds[n-1].Review; r != nil && r.Session != "" {
			v.Read = append(v.Read, TaskCommand{"The last review", "aimux timeline " + r.Session})
		}
	}
	v.Actions = actions(t, &v, ref)
	return v
}

// why is the task's state in words: what it waits for, or why it waits for the owner.
func why(t task.Task, history []store.AttemptRecord, reviews []store.Review, v *TaskDetail) string {
	var last store.AttemptRecord
	if n := len(history); n > 0 {
		last = history[n-1]
	}
	open := 0
	if n := len(reviews); n > 0 {
		c := v.Rounds[n-1].Counts
		open = c[0] + c[1]
	}
	switch t.Status {
	case task.StatusPending:
		switch {
		case len(history) == 0:
			return "Waiting for its first fix."
		case last.EndReason == store.EndCrashed || last.EndReason == store.EndDeadline:
			return "Waiting for another fix: the last attempt ended " + strings.ReplaceAll(string(last.EndReason), "_", " ") + detailOf(last) + "."
		case len(reviews) > 0 && open > 0:
			return fmt.Sprintf("Waiting for a fix that answers round %d's findings: %d P0/P1.", reviews[len(reviews)-1].Round, open)
		}
		return "Waiting for a fix."
	case task.StatusClaimed:
		return fmt.Sprintf("A session is working on it: the %s on %s, started %s.", last.Step, last.Model, last.Started.Local().Format("15:04"))
	case task.StatusInProgress:
		if n := len(v.Rounds); n > 0 {
			return "Waiting for a review of commit " + short(v.Rounds[n-1].Fix.Commit) + "."
		}
		return "Waiting for a review."
	case task.StatusBlocked:
		switch {
		case last.Detail != "":
			return "Blocked: " + last.Detail
		case len(reviews) > 0 && open > 0:
			last := reviews[len(reviews)-1]
			switch last.Stop {
			case store.StopStuck:
				return fmt.Sprintf("Stuck: a P0/P1 the last fix was asked to fix came back in round %d (%d P0/P1 open), so more rounds would not help.", last.Round, open)
			case store.StopCeiling:
				return fmt.Sprintf("Stopped after %d rounds, the most a task gets; round %d still has %d P0/P1 open.", store.MaxRounds, last.Round, open)
			}
			return fmt.Sprintf("The review rounds are used up; round %d still has %d P0/P1 open.", last.Round, open)
		}
		return "Blocked; aimux tasks retry puts it back in its queue."
	case task.StatusApproved:
		round := 0
		if n := len(reviews); n > 0 {
			round = reviews[n-1].Round
		}
		switch {
		case !v.Branch.Exists:
			v.Moved = true
			return fmt.Sprintf("Approved at commit %s, but its branch is not in this clone.", short(v.Reviewed))
		case v.Branch.Tip != "" && v.Branch.Tip != v.Reviewed:
			v.Moved = true
			return fmt.Sprintf("Approved at commit %s, but the branch has moved to %s since: that approval no longer covers it.", short(v.Reviewed), short(v.Branch.Tip))
		case len(reviews) > 0 && !reviews[len(reviews)-1].ReplaceFree:
			v.Moved = true // retry reviews it again
			return fmt.Sprintf("Approved at commit %s by a review from before reviews ignored git replace refs: it needs another review before accept takes it (aimux tasks retry).", short(v.Reviewed))
		}
		return fmt.Sprintf("Approved: round %d found nothing blocking in commit %s.", round, short(v.Reviewed))
	case task.StatusDead:
		return "Dropped."
	case task.StatusCompleted:
		return "Done."
	}
	return ""
}

// actions is what the owner can do next, most likely first, each with its command.
func actions(t task.Task, v *TaskDetail, ref string) []TaskCommand {
	drop := TaskCommand{"Drop it", "aimux tasks drop " + t.ID}
	switch t.Status {
	case task.StatusPending:
		return []TaskCommand{{"Run the next fix of " + t.Repo + " (fixes come first, most urgent first)", "aimux tasks start"}, drop}
	case task.StatusInProgress:
		return []TaskCommand{{"Run the next review of " + t.Repo + " (once no fix is waiting)", "aimux tasks start"}, drop}
	case task.StatusBlocked:
		out := []TaskCommand{{"Put it back in its queue", "aimux tasks retry " + t.ID}}
		if v.Branch.Worktree != "" {
			out = append(out, TaskCommand{"Finish it yourself, then retry for a review", "cd " + v.Branch.Worktree})
		}
		return append(out, drop)
	case task.StatusApproved:
		if v.Moved {
			if !v.Branch.Exists {
				return []TaskCommand{drop}
			}
			return []TaskCommand{{"Have it reviewed again", "aimux tasks retry " + t.ID}, drop}
		}
		// The commit the review read, not the branch, which may move after this screen. The merge itself is the
		// owner's own git command: a copied one could run in another checkout (GIT_DIR, GIT_COMMON_DIR) or, as git's
		// merge strategy does, overwrite an ignored file the commit brings.
		// accept publishes the commit the review read, not the branch, which may move after this screen.
		return []TaskCommand{{"Open its pull request (you merge it on GitHub)", "aimux tasks accept " + t.ID},
			{"Ask for changes", "aimux tasks revise " + t.ID + ` "<what to change>"`},
			{"Or merge this reviewed commit yourself", v.Reviewed}, drop}
	}
	return nil
}

func detailOf(a store.AttemptRecord) string {
	if a.Detail == "" {
		return ""
	}
	return " (" + a.Detail + ")"
}

// plainPath is a path a shell reads as it is, with nothing to quote.
var plainPath = regexp.MustCompile(`^[A-Za-z0-9_./-]+$`)

// shellQuote is s as a POSIX shell reads it back: as it is when it holds nothing a shell would read otherwise,
// quoted otherwise.
func shellQuote(s string) string {
	if plainPath.MatchString(s) && !strings.HasPrefix(s, "-") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'"
}

func short(sha string) string { return sha[:min(len(sha), 12)] }

func severityIndex(s string) int {
	switch s {
	case "P0":
		return 0
	case "P1":
		return 1
	case "P2":
		return 2
	case "P3":
		return 3
	}
	return -1
}

// ReadTaskDetail gathers what TaskView needs and builds the screen: the task, its attempts and reviews from st, its
// branch from clone ("" when this is not a clone of the task's repository: no branch then) with its worktree under
// worktreeRoot, and each session's spend from the ledger in ledgerDir ("" or no ledger: none known). An unknown
// task is store.ErrNotFound.
func ReadTaskDetail(ctx context.Context, st *store.Store, id, clone, worktreeRoot, ledgerDir string) (TaskDetail, error) {
	all, err := st.List(ctx, store.Filter{})
	if err != nil {
		return TaskDetail{}, err
	}
	i := slices.IndexFunc(all, func(t task.Task) bool { return t.ID == id })
	if i < 0 {
		return TaskDetail{}, fmt.Errorf("%w: no task %s; see: aimux tasks", store.ErrNotFound, id)
	}
	history, err := st.History(ctx, id)
	if err != nil {
		return TaskDetail{}, err
	}
	reviews, err := st.Reviews(ctx, id)
	if err != nil {
		return TaskDetail{}, err
	}
	branch := TaskBranch{Name: "task/" + id}
	if clone != "" {
		if tip, err := diffGit(clone, "rev-parse", "--verify", "-q", "refs/heads/"+branch.Name); err == nil {
			branch.Exists, branch.Tip = true, tip
			branch.Stat, branch.StatErr = diff.StatRange(clone, "origin/main", branch.Name)
		}
		if wt := filepath.Join(worktreeRoot, id); worktreeRoot != "" {
			if info, err := os.Stat(wt); err == nil && info.IsDir() {
				branch.Worktree = wt
			}
		}
	}
	prices := map[string]Price{}
	if ledgerDir != "" {
		if reading, err := (&SessionSpend{LedgerDir: ledgerDir}).load(); err == nil {
			prices = reading.spent
		}
	}
	return TaskView(all[i], history, reviews, branch, prices), nil
}

// diffGit runs a read-only git command in dir and returns its trimmed output.
func diffGit(dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(context.Background(), "git", append([]string{"-c", "core.hooksPath=/dev/null"}, args...)...) // #nosec G204 -- fixed git subcommands
	cmd.Dir = dir
	cmd.Env = worktree.CleanGitEnv(os.Environ())
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

// ApprovalCurrent says whether task id's branch in clone is at the commit its last review read: whether its
// approval still covers it. No clone, no branch or no review is false. It reads only the reviews and the tip.
func ApprovalCurrent(ctx context.Context, st *store.Store, id, clone string) (bool, error) {
	if clone == "" {
		return false, nil
	}
	reviews, err := st.Reviews(ctx, id)
	if err != nil || len(reviews) == 0 {
		return false, err
	}
	tip, err := diffGit(clone, "rev-parse", "--verify", "-q", "refs/heads/task/"+id)
	if err != nil {
		return false, nil // no branch here
	}
	last := reviews[len(reviews)-1]
	return tip == last.Head && last.ReplaceFree, nil // an older review may have read through replace refs
}

// RunnerAlive says whether the runner that claimed a task at claimedAt as process pid still runs: the process is
// there and started no later than the claim (a process that started after it reused the pid). A start time that
// cannot be read counts as the claimer's.
func RunnerAlive(pid int, claimedAt time.Time) bool {
	if pid <= 0 || syscall.Kill(pid, 0) != nil {
		return false
	}
	started := discovery.ProcessStartTime(pid)
	return started.IsZero() || !started.After(claimedAt.Add(2*time.Second)) // ps reports whole seconds
}

// AttemptAlive says whether anything of a task attempt still runs: its runner (RunnerAlive), or any process of
// its session's group, which a command the agent started stays in whatever its command line says. Without a group
// recorded, a process naming its session counts. When which processes run cannot be read, it is alive.
func AttemptAlive(c store.Claim) bool {
	// Nothing of a claim made before the machine last started runs: a pid or group with its number is another's.
	if booted, err := bootTime(); err == nil && booted.After(c.ClaimedAt) {
		return false
	}
	if RunnerAlive(c.PID, c.ClaimedAt) {
		return true
	}
	if c.Group > 0 {
		err := syscall.Kill(-c.Group, 0)
		return err == nil || errors.Is(err, syscall.EPERM) // EPERM: there, though not ours to signal
	}
	if c.Session == "" {
		return false
	}
	// No group recorded: a claim from an older build, or a runner killed between starting the session and
	// recording its group. The harness names its session on its command line from the start.
	out, err := exec.Command("ps", "-axo", "args=").Output() // #nosec G204 -- fixed arguments
	if err != nil {
		return true
	}
	for _, line := range strings.Split(string(out), "\n") {
		if slices.Contains(strings.Fields(line), c.Session) {
			return true
		}
	}
	return false
}

// bootTime is when the machine last started (a variable so tests can move it).
var bootTime = func() (time.Time, error) {
	out, _ := exec.Command("sysctl", "-n", "kern.boottime").Output() // #nosec G204 -- fixed arguments; no output does not parse
	return parseBootTime(string(out))
}

// parseBootTime reads sysctl's kern.boottime: "{ sec = 1734567890, usec = 123456 } Wed Dec 18 ...".
func parseBootTime(s string) (time.Time, error) {
	var sec, usec int64
	if _, err := fmt.Sscanf(s, "{ sec = %d, usec = %d }", &sec, &usec); err != nil {
		return time.Time{}, fmt.Errorf("kern.boottime %q: %w", strings.TrimSpace(s), err)
	}
	return time.Unix(sec, usec*1000), nil
}
