// Command tuicheck drives the real aimux TUI in a tmux pane inside the e2e
// container, where ps shows only the stand-in agents and the seeded sessions
// are the only ones on disk. Each step sends keys and waits until the screen
// shows what it wants and no longer shows what it wants gone; a step that is
// not met in time fails with the screen. The run ends with q, and aimux must
// exit with status 0.
//
// Run by entrypoint.sh after the discovery check, from /work.
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// step is one interaction: keys in tmux send-keys names ("j", "Enter",
// "Escape", "C-g"), then conditions on the screen.
type step struct {
	name string
	keys []string
	want []string // all must be on the screen
	gone []string // none may be on the screen
}

// steps is the walk through the TUI over the four seeded sessions
// (payments-api working, infra waiting, web and docs idle).
var steps = []step{
	{name: "agents listed", want: []string{
		"Agents 4", "●1 working ◐1 needs you ○2 idle",
		"payments-api", "docs", "web", "infra", "needs you",
	}},
	{name: "cursor moves, preview follows", keys: []string{"j"}, want: []string{"Dir: /work/docs"}},
	{name: "trace view", keys: []string{"t"}, want: []string{"Agents > Logs", "Document the new idempotency header"}},
	{name: "back to agents", keys: []string{"Escape"}, want: []string{"NAME", "Dir: /work/docs"}, gone: []string{"Agents > Logs"}},
	{name: "costs", keys: []string{"c"}, want: []string{"Agents > Costs", "TOTAL", "80.6K", "31.7K"}},
	{name: "back from costs", keys: []string{"Escape"}, want: []string{"NAME"}, gone: []string{"Agents > Costs"}},
	{name: "help", keys: []string{"?"}, want: []string{"Agents > Help", "Status Icons"}},
	{name: "back from help", keys: []string{"Escape"}, want: []string{"NAME"}, gone: []string{"Agents > Help"}},
	{name: "split view opens the session", keys: []string{"Enter"}, want: []string{
		"SESSION: docs",
		"Added api/idempotency.md",       // drawn by the stand-in claude in the embedded terminal
		"Ctrl+f:fullscreen  Ctrl+]:exit", // the trace pane's hint names the key that leaves
		"Ctrl+f:split  Ctrl+]:exit",      // and so does the session pane's
	}, gone: []string{"Esc:exit"}}, // Esc goes to the agent's terminal, it does not leave
	{name: "the key the hint names leaves the split view", keys: []string{"C-]"}, want: []string{"NAME"}, gone: []string{"SESSION: docs"}},
}

const (
	width, height = 160, 45

	stepTimeout time.Duration = 15e9  // 15 s for a step's screen to appear
	pollEvery   time.Duration = 100e6 // 100 ms between screen reads
)

func main() {
	os.Exit(exitCode(walk("/work", "aimux", steps, stepTimeout), os.Stderr))
}

// walk starts command in a pane in dir, runs the steps in order (printing each
// one met), then presses q: the program must exit with status 0.
func walk(dir, command string, steps []step, timeout time.Duration) error {
	p, err := startPane(width, height, dir, command)
	if err != nil {
		return err
	}
	for _, s := range steps {
		if err := p.run(s, timeout); err != nil {
			return err
		}
		fmt.Println("ok:", s.name)
	}
	if err := p.send("q"); err != nil {
		return err
	}
	status, err := p.exitStatus(timeout)
	if err != nil {
		return err
	}
	if status != 0 {
		screen, _ := p.screen() // for the report only; the status is the error
		return fmt.Errorf("%s exited with status %d after q\n%s", command, status, screen)
	}
	fmt.Println("ok: q quits with status 0")
	return nil
}

// exitCode reports err on w and returns the process exit code for it.
func exitCode(err error, w io.Writer) int {
	if err != nil {
		_, _ = fmt.Fprintln(w, "FAIL:", err) // the exit code carries the failure if stderr is gone
		return 1
	}
	return 0
}

// unmet returns the step's conditions the screen does not meet, in order:
// wanted text that is missing, then text that should be gone.
func unmet(screen string, s step) []string {
	var out []string
	for _, w := range s.want {
		if !strings.Contains(screen, w) {
			out = append(out, fmt.Sprintf("missing %q", w))
		}
	}
	for _, g := range s.gone {
		if strings.Contains(screen, g) {
			out = append(out, fmt.Sprintf("still shown %q", g))
		}
	}
	return out
}

// pane is one tmux session running the program under test. The pane stays
// after the program exits (remain-on-exit), so its exit status can be read.
type pane struct{ target string }

func startPane(w, h int, dir, command string) (*pane, error) {
	p := &pane{target: "tuicheck"}
	// One tmux invocation: the option is set before the program can exit.
	_, err := tmux("-f", "/dev/null",
		"new-session", "-d", "-s", p.target, "-x", strconv.Itoa(w), "-y", strconv.Itoa(h), "-c", dir, command,
		";", "set-option", "-t", p.target, "remain-on-exit", "on")
	if err != nil {
		return nil, fmt.Errorf("start %q: %w", command, err)
	}
	return p, nil
}

// tmux runs one tmux command, bounded by stepTimeout, and returns its
// output; a failure carries what tmux wrote on stderr.
func tmux(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), stepTimeout)
	defer cancel()
	var stderr strings.Builder
	cmd := exec.CommandContext(ctx, "tmux", args...) // #nosec G204 -- tmux with argv from this program
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("tmux %s: %v: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}

func (p *pane) send(keys ...string) error {
	for _, k := range keys {
		if _, err := tmux("send-keys", "-t", p.target, k); err != nil {
			return fmt.Errorf("send %q: %w", k, err)
		}
	}
	return nil
}

// screen is the pane's visible text; an error means it could not be read
// (the pane or the tmux server is gone).
func (p *pane) screen() (string, error) {
	out, err := tmux("capture-pane", "-p", "-t", p.target)
	if err != nil {
		return "", fmt.Errorf("capture the screen: %w", err)
	}
	return out, nil
}

// run sends the step's keys and waits until the screen meets its conditions.
func (p *pane) run(s step, timeout time.Duration) error {
	if err := p.send(s.keys...); err != nil {
		return fmt.Errorf("step %q: %w", s.name, err)
	}
	deadline := time.Now().Add(timeout)
	for {
		screen, err := p.screen()
		if err != nil {
			return fmt.Errorf("step %q: %w", s.name, err)
		}
		missing := unmet(screen, s)
		if len(missing) == 0 {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("step %q not met after %s: %s\n%s", s.name, timeout, strings.Join(missing, ", "), screen)
		}
		time.Sleep(pollEvery)
	}
}

// exitStatus waits for the program to exit and returns its status.
func (p *pane) exitStatus(timeout time.Duration) (int, error) {
	deadline := time.Now().Add(timeout)
	for {
		out, err := tmux("display-message", "-p", "-t", p.target, "#{pane_dead} #{pane_dead_status}")
		if err != nil {
			return 0, fmt.Errorf("read pane state: %w", err)
		}
		dead, status, _ := strings.Cut(strings.TrimSpace(out), " ")
		if dead == "1" {
			return strconv.Atoi(status)
		}
		if time.Now().After(deadline) {
			screen, _ := p.screen() // for the report only; the timeout is the error
			return 0, fmt.Errorf("program still running after %s\n%s", timeout, screen)
		}
		time.Sleep(pollEvery)
	}
}
