// Package task defines the unified Task model and loaders for both
// Redis (K8s agents) and local filesystem (Claude Code teams).
// This is a core package — it must not import bubbletea, lipgloss, or any TUI package.
package task

import "time"

// Status represents the lifecycle state of a task.
type Status string

const (
	StatusPending    Status = "pending"
	StatusClaimed    Status = "claimed"
	StatusInProgress Status = "in_progress"
	StatusBlocked    Status = "blocked"  // waits for the owner: an agent was blocked or gave the task back
	StatusApproved   Status = "approved" // reviewed with nothing blocking: waits for the owner to accept it
	StatusCompleted  Status = "completed"
	StatusFailed     Status = "failed"
	StatusDead       Status = "dead"
)

// Location indicates where a task originates from.
type Location string

const (
	LocationLocal Location = "local"
	LocationK8s   Location = "k8s"
	// LocationAimux is a task aimux owns: it creates it, starts agents for it, reviews and merges it.
	LocationAimux Location = "aimux"
)

// Kind is what sort of work an aimux task is; it decides the checks it needs and who may merge it.
type Kind string

const (
	KindBug      Kind = "bug"
	KindUX       Kind = "ux"
	KindChore    Kind = "chore"
	KindSecurity Kind = "security"
	KindResearch Kind = "research"
	KindSpike    Kind = "spike"
)

// Valid reports whether k is one of the kinds aimux runs. Features are not a kind: they are designed by the
// owner and sliced into tasks of these kinds.
func (k Kind) Valid() bool {
	switch k {
	case KindBug, KindUX, KindChore, KindSecurity, KindResearch, KindSpike:
		return true
	}
	return false
}

// Priority is an aimux task's priority, p0 the most urgent.
type Priority string

const (
	P0 Priority = "p0"
	P1 Priority = "p1"
	P2 Priority = "p2"
	P3 Priority = "p3"
)

// Rank orders priorities, 0 for p0; an unknown priority ranks last.
func (p Priority) Rank() int {
	switch p {
	case P0:
		return 0
	case P1:
		return 1
	case P2:
		return 2
	case P3:
		return 3
	}
	return 4
}

// Valid reports whether p is p0 to p3.
func (p Priority) Valid() bool { return p.Rank() < 4 }

// Task is the unified task model shared across local, K8s and aimux sources.
type Task struct {
	ID            string
	Status        Status
	Prompt        string
	RequiredRole  string
	Assignee      string
	DependsOn     []string
	ResultSummary string
	ResultRef     string
	SourceBranch  string
	Error         string
	RetryCount    int
	CreatedAt     time.Time
	CompletedAt   time.Time
	Location      Location

	// The fields below are set for aimux tasks (LocationAimux) only.
	Repo     string   // owner/name on GitHub
	Issue    int      // the GitHub issue, 0 for a local-only task
	Kind     Kind     // bug, ux, chore, security, research, spike
	Priority Priority // p0 to p3
	Outcome  string   // what should be true when it is done
	Run      string   // the batch it was added in, "" when added alone
	// Description is the issue's text as it was when the task was added: the session cannot read GitHub.
	Description string
}

// IsTerminal returns true if the task is in a final state.
func (t *Task) IsTerminal() bool {
	return t.Status == StatusCompleted || t.Status == StatusFailed || t.Status == StatusDead
}

// IsActive returns true if the task is currently being worked on.
func (t *Task) IsActive() bool {
	return t.Status == StatusClaimed || t.Status == StatusInProgress
}
