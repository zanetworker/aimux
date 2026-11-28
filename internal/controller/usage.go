package controller

import (
	"errors"
	"fmt"
	"time"
)

// ErrSessionBy is a view of a session that does not exist.
var ErrSessionBy = errors.New("unknown view")

// Usage is the meter for any grouping, for a front that passes the report on as it is (the dashboard's
// endpoint, the MCP tool): the model-call meter for session, model, day or role, the tool meter for tool, the
// subagent runs for subagent. since, by and session are read by ParseMeterOptions.
func Usage(dir, since, by, session string, now time.Time) (any, error) {
	opts, err := ParseMeterOptions(since, by, session, now)
	if err != nil {
		return nil, err
	}
	switch opts.By {
	case MeterByTool:
		return ToolMeter(dir, opts)
	case MeterBySubagent:
		return SubagentWork(dir, opts)
	}
	return Meter(dir, opts)
}

// SessionView is one session from the ledger as a front passes it on: every call in order (by "call", or
// empty), summed per agent (by "agent"), or as spans on a clock for a view that draws them (by "span").
func SessionView(dir, session, by string) (any, error) {
	switch by {
	case "", "call":
		return Timeline(dir, session)
	case "agent":
		return SessionProfile(dir, session)
	case "span":
		return SessionWaterfall(dir, session)
	}
	return nil, fmt.Errorf("%w %q: choose call, agent or span", ErrSessionBy, by)
}
