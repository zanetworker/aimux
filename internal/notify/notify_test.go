package notify

import (
	"strings"
	"testing"
)

func TestBuildAppleScript(t *testing.T) {
	tests := []struct {
		name  string
		title string
		body  string
		sound bool
		want  string
	}{
		{
			"without sound",
			"aimux: myapp",
			"Agent needs permission",
			false,
			`display notification "Agent needs permission" with title "aimux: myapp"`,
		},
		{
			"with sound",
			"aimux: myapp",
			"Agent crashed",
			true,
			`display notification "Agent crashed" with title "aimux: myapp" sound name "default"`,
		},
		{
			"escapes quotes",
			`title with "quotes"`,
			`body with "quotes"`,
			false,
			`display notification "body with \"quotes\"" with title "title with \"quotes\""`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := buildAppleScript(tt.title, tt.body, tt.sound)
			if got != tt.want {
				t.Errorf("buildAppleScript(%q, %q, %v)\n got: %s\nwant: %s",
					tt.title, tt.body, tt.sound, got, tt.want)
			}
		})
	}
}

func TestSendDoesNotPanic(t *testing.T) {
	// Verify no panic — actual osascript may not be available in CI
	Send("test", "body")
	SendWithSound("test", "body")
}

// A backslash before a quote cannot end the AppleScript string early: text is text, never script.
func TestBuildAppleScript_BackslashCannotBreakOut(t *testing.T) {
	got := buildAppleScript(`t`, `a\" & do shell script "touch /tmp/x" & "`, false)
	want := `display notification "a\\\" & do shell script \"touch /tmp/x\" & \"" with title "t"`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// terminal-notifier is given each value as its own argument (no shell), grouped so a newer note replaces an
// older one, opening the link when there is one.
func TestNotifierArgs(t *testing.T) {
	got := strings.Join(notifierArgs("aimux: 2 things need you", "first, and 1 more", "http://127.0.0.1:3000/#system"), "|")
	want := "-title|aimux: 2 things need you|-message|first, and 1 more|-group|aimux-needs-you|-open|http://127.0.0.1:3000/#system"
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if got := strings.Join(notifierArgs("t", "b", ""), "|"); got != "-title|t|-message|b|-group|aimux-needs-you" {
		t.Errorf("no link: %s", got)
	}
}
