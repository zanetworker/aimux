package notify

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// Send sends a macOS notification without sound. No-op on non-darwin.
func Send(title, body string) {
	send(title, body, false)
}

// SendWithSound sends a macOS notification with the default sound. No-op on non-darwin.
func SendWithSound(title, body string) {
	send(title, body, true)
}

func send(title, body string, sound bool) {
	if runtime.GOOS != "darwin" {
		return
	}
	script := buildAppleScript(title, body, sound)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = exec.CommandContext(ctx, "osascript", "-e", script).Run() // #nosec G204
	}()
}

func buildAppleScript(title, body string, sound bool) string {
	// Backslashes first, then quotes: a backslash in the text must not escape the quote that ends the string.
	esc := strings.NewReplacer(`\`, `\\`, `"`, `\"`)
	title, body = esc.Replace(title), esc.Replace(body)
	script := fmt.Sprintf(`display notification "%s" with title "%s"`, body, title)
	if sound {
		script += ` sound name "default"`
	}
	return script
}

// SendWithURL sends a macOS notification that opens url when clicked, through terminal-notifier when it is
// installed; without it, a plain notification (no link) whose text is the same. No-op on non-darwin.
func SendWithURL(title, body, url string) {
	if runtime.GOOS != "darwin" {
		return
	}
	bin, err := exec.LookPath("terminal-notifier")
	if err != nil || url == "" {
		send(title, body, false)
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = exec.CommandContext(ctx, bin, notifierArgs(title, body, url)...).Run() // #nosec G204 -- each value is its own argument
	}()
}

// notifierArgs is terminal-notifier's command line: each value its own argument, one group so a newer note
// replaces an older one, and the link to open when there is one.
func notifierArgs(title, body, url string) []string {
	args := []string{"-title", title, "-message", body, "-group", "aimux-needs-you"}
	if url != "" {
		args = append(args, "-open", url)
	}
	return args
}

// CanLink says whether a notification here can open a link when clicked (terminal-notifier is installed).
func CanLink() bool {
	if runtime.GOOS != "darwin" {
		return false
	}
	_, err := exec.LookPath("terminal-notifier")
	return err == nil
}
