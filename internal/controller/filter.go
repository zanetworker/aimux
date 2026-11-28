package controller

import (
	"strings"

	"github.com/zanetworker/aimux/internal/agent"
)

// FilterAgents returns agents matching the query string. The match is
// case-insensitive and checks the shown Name, the start of the SessionID (six characters or more, as a table shows it), SandboxName, Location, ShortProject, ShortModel, Status, Source,
// ProviderName, ShortDir, and LastAction. An empty query returns all agents.
func FilterAgents(agents []agent.Agent, query string) []agent.Agent {
	if query == "" {
		return agents
	}
	q := strings.ToLower(query)
	var out []agent.Agent
	for _, a := range agents {
		if strings.Contains(strings.ToLower(a.Name), q) ||
			(len(q) >= 6 && strings.HasPrefix(strings.ToLower(a.SessionID), q)) ||
			strings.Contains(strings.ToLower(a.SandboxName), q) ||
			strings.Contains(strings.ToLower(a.Location), q) ||
			strings.Contains(strings.ToLower(a.ShortProject()), q) ||
			strings.Contains(strings.ToLower(a.ShortModel()), q) ||
			strings.Contains(strings.ToLower(a.Status.String()), q) ||
			strings.Contains(strings.ToLower(a.Source.String()), q) ||
			strings.Contains(strings.ToLower(a.ProviderName), q) ||
			strings.Contains(strings.ToLower(a.ShortDir()), q) ||
			strings.Contains(strings.ToLower(a.LastAction), q) {
			out = append(out, a)
		}
	}
	return out
}
