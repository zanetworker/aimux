package controller

import (
	"strconv"
	"strings"
	"testing"

	"github.com/zanetworker/aimux/internal/agent"
)

// TestSortAgents_TiesDoNotDependOnInputOrder: rows equal on the sort field come
// out in one order whatever order they came in, so pressing s (sorting the
// rows on screen) and a refresh (sorting discovery's order) agree.
func TestSortAgents_TiesDoNotDependOnInputOrder(t *testing.T) {
	mk := func() []agent.Agent {
		return []agent.Agent{
			{PID: 3, WorkingDir: "/src/web", Status: agent.StatusIdle},
			{PID: 1, WorkingDir: "/src/api", Status: agent.StatusIdle},
			{PID: 2, WorkingDir: "/src/docs", Status: agent.StatusIdle},
			{PID: 4, WorkingDir: "/other/api", Status: agent.StatusIdle}, // same project name as PID 1
		}
	}
	reversed := func(a []agent.Agent) []agent.Agent {
		out := make([]agent.Agent, len(a))
		for i := range a {
			out[len(a)-1-i] = a[i]
		}
		return out
	}
	order := func(a []agent.Agent) string {
		var s []string
		for _, x := range a {
			s = append(s, x.ShortProject()+"#"+strconv.Itoa(x.PID))
		}
		return strings.Join(s, ",")
	}
	for _, field := range []string{"", "name", "cost", "cpu", "mem", "age", "model"} {
		a, b := mk(), reversed(mk())
		SortAgents(a, field)
		SortAgents(b, field)
		if order(a) != order(b) {
			t.Errorf("sort %q: %s from one order, %s from the reverse", field, order(a), order(b))
		}
		if want := "api#1,api#4,docs#2,web#3"; order(a) != want {
			t.Errorf("sort %q of all-equal rows = %s, want %s (project, then PID)", field, order(a), want)
		}
	}
}

// TestSortAgents_EqualRowsKeepTheirOrder: rows equal on every key (the field,
// the project, the PID) stay in the order they came in, as a stable sort must.
func TestSortAgents_EqualRowsKeepTheirOrder(t *testing.T) {
	for _, field := range []string{"", "name", "cost"} {
		a := []agent.Agent{
			{PID: 7, Name: "first", WorkingDir: "/src/api"},
			{PID: 7, Name: "second", WorkingDir: "/src/api"},
		}
		SortAgents(a, field)
		if a[0].Name != "first" || a[1].Name != "second" {
			t.Errorf("sort %q swapped equal rows: %s, %s", field, a[0].Name, a[1].Name)
		}
	}
}
