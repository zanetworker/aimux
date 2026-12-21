package clientscope

import (
	"strings"
	"testing"
)

// Attaching the owner's sessions is on by default for Wingman only, can be
// turned off in clients.yaml, and is never possible for the device client
// (the tailnet routes): it is a local capability.
func TestSessionContext_DefaultsAndFile(t *testing.T) {
	d := Defaults().Clients
	if !d["wingman"].SessionContext || d["device"].SessionContext || d["cli"].SessionContext {
		t.Fatalf("defaults wingman %v device %v cli %v", d["wingman"].SessionContext, d["device"].SessionContext, d["cli"].SessionContext)
	}
	s, err := Load(write(t, "clients:\n  wingman:\n    session_context: false\n"))
	if err != nil || s.Clients["wingman"].SessionContext {
		t.Fatalf("err %v, wingman %v", err, s.Clients["wingman"].SessionContext)
	}
	s, err = Load(write(t, "clients:\n  wingman:\n    max_sessions: 3\n"))
	if err != nil || !s.Clients["wingman"].SessionContext {
		t.Fatalf("an entry without the key: err %v, wingman %v", err, s.Clients["wingman"].SessionContext)
	}
	_, err = Load(write(t, "clients:\n  device:\n    session_context: true\n"))
	if err == nil || !strings.Contains(err.Error(), "session_context") {
		t.Fatalf("device session_context: err %v, want a refusal", err)
	}
}
