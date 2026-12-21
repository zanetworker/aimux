package history

import "testing"

func TestIsMachinePrompt(t *testing.T) {
	for text, want := range map[string]bool{
		"Stop hook feedback: x": true, "[SYSTEM NOTIFICATION - x]": true, "<command-name>/clear</command-name>": true,
		"Another Claude session sent a message": true, "[Image #1]": true, "fix the router": false,
	} {
		if got := IsMachinePrompt(text); got != want {
			t.Errorf("IsMachinePrompt(%q) = %v, want %v", text, got, want)
		}
	}
}
