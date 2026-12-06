package controller

import (
	"cmp"
	"sort"
	"strings"

	"github.com/zanetworker/aimux/internal/agent"
)

// SortAgents sorts agents in place by a field: "" (status priority, active
// first), "name", "cost", "cpu", "mem", "age" or "model". Rows equal on the
// field are ordered by project name, then PID, sandbox name and session id,
// so the result does not depend on the order the agents came in: re-sorting
// the rows on screen and sorting a fresh discovery give the same order.
func SortAgents(agents []agent.Agent, field string) {
	byField := fieldOrder(field)
	sort.SliceStable(agents, func(i, j int) bool {
		a, b := agents[i], agents[j]
		c := byField(a, b)
		if c == 0 {
			c = strings.Compare(strings.ToLower(a.ShortProject()), strings.ToLower(b.ShortProject()))
		}
		if c == 0 {
			c = cmp.Compare(a.PID, b.PID)
		}
		if c == 0 { // no PID: sandboxes and Kubernetes agents
			c = strings.Compare(a.SandboxName, b.SandboxName)
		}
		if c == 0 {
			c = strings.Compare(a.SessionID, b.SessionID)
		}
		return c < 0
	})
}

// fieldOrder compares two agents on one sort field: negative when a comes
// first, positive when b does, 0 when they are equal on it.
func fieldOrder(field string) func(a, b agent.Agent) int {
	switch field {
	case "name":
		return func(a, b agent.Agent) int {
			return strings.Compare(strings.ToLower(a.ShortProject()), strings.ToLower(b.ShortProject()))
		}
	case "cost": // highest first
		return func(a, b agent.Agent) int { return cmp.Compare(b.EstCostUSD, a.EstCostUSD) }
	case "cpu": // highest first
		return func(a, b agent.Agent) int { return cmp.Compare(b.CPUPercent, a.CPUPercent) }
	case "mem": // highest first
		return func(a, b agent.Agent) int { return cmp.Compare(b.MemoryMB, a.MemoryMB) }
	case "age": // oldest first
		return func(a, b agent.Agent) int { return a.AgeTime().Compare(b.AgeTime()) }
	case "model":
		return func(a, b agent.Agent) int { return strings.Compare(a.ShortModel(), b.ShortModel()) }
	default: // status priority: Active < Idle < Waiting < Error < Unknown
		return func(a, b agent.Agent) int { return cmp.Compare(a.Status, b.Status) }
	}
}
