package controller

import (
	"errors"
	"reflect"
	"testing"
	"time"
)

// Usage and SessionView are the same reports the typed functions give, chosen by the grouping.
func TestUsageAndSessionView(t *testing.T) {
	now := time.Now().UTC()
	dir := meterLedger(t, toolLedger(now)...)
	for by, want := range map[string]func() (any, error){
		"":         func() (any, error) { return Meter(dir, MeterOptions{By: MeterBySession, Since: now.Add(-7 * 24 * time.Hour)}) },
		"role":     func() (any, error) { return Meter(dir, MeterOptions{By: MeterByRole, Since: now.Add(-7 * 24 * time.Hour)}) },
		"tool":     func() (any, error) { return ToolMeter(dir, MeterOptions{By: MeterByTool, Since: now.Add(-7 * 24 * time.Hour)}) },
		"subagent": func() (any, error) { return SubagentWork(dir, MeterOptions{By: MeterBySubagent, Since: now.Add(-7 * 24 * time.Hour)}) },
	} {
		got, err := Usage(dir, "7d", by, "", now)
		expected, _ := want()
		if err != nil || !reflect.DeepEqual(got, expected) {
			t.Errorf("by %q: %+v (%v)\nwant %+v", by, got, err, expected)
		}
	}
	if _, err := Usage(dir, "7d", "week", "", now); !errors.Is(err, ErrMeterBy) {
		t.Errorf("unknown grouping: %v", err)
	}
	if _, err := Usage(dir, "soon", "", "", now); !errors.Is(err, ErrMeterSince) {
		t.Errorf("unknown span: %v", err)
	}
	calls, err := SessionView(dir, "0b61f1d5", "")
	wantCalls, _ := Timeline(dir, "0b61f1d5")
	if err != nil || !reflect.DeepEqual(calls, wantCalls) {
		t.Errorf("calls: %v", err)
	}
	agents, err := SessionView(dir, "0b61f1d5", "agent")
	wantAgents, _ := SessionProfile(dir, "0b61f1d5")
	if err != nil || !reflect.DeepEqual(agents, wantAgents) {
		t.Errorf("agents: %v", err)
	}
	spans, err := SessionView(dir, "0b61f1d5", "span")
	wantSpans, _ := SessionWaterfall(dir, "0b61f1d5")
	if err != nil || !reflect.DeepEqual(spans, wantSpans) || len(wantSpans.Spans) == 0 {
		t.Errorf("spans: %v", err)
	}
	if _, err := SessionView(dir, "0b61f1d5", "week"); !errors.Is(err, ErrSessionBy) {
		t.Errorf("unknown view: %v", err)
	}
	if _, err := SessionView(dir, "nope", "call"); !errors.Is(err, ErrNoSession) {
		t.Errorf("unknown session: %v", err)
	}
}
