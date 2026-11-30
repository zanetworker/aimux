package provider

import (
	"errors"
	"fmt"

	"github.com/zanetworker/aimux/internal/config"
)

// Modes are the permission modes a session can be started in, in aimux's words, the same for every harness:
// the harness's own default; plan (look, change nothing); acceptEdits (edit in the workspace, ask for the
// rest); dontAsk (never ask, stay inside what is allowed); bypass (never ask, no limits). Each provider says
// what a mode is for its harness (ModeMapper).
var Modes = []string{"default", "plan", "acceptEdits", "bypass", "dontAsk"}

// ErrModeUnsupported: the harness has no way to start in the mode asked for.
var ErrModeUnsupported = errors.New("permission mode not supported")

// ModeMapper is a provider that turns a mode into its harness's flags. An unknown mode is ErrModeUnsupported:
// a launch must refuse it, since starting with no flag at all can mean fewer limits than asked for.
type ModeMapper interface {
	ModeArgs(mode string) ([]string, error)
}

// ModeArgs: Claude Code's permission flags.
func (c *Claude) ModeArgs(mode string) ([]string, error) {
	switch mode {
	case "", "default":
		return nil, nil
	case "plan", "acceptEdits", "dontAsk", "bypass":
		return config.ModeFlags(mode), nil
	}
	return nil, fmt.Errorf("%w: claude has no mode %q (%v)", ErrModeUnsupported, mode, Modes)
}

// codexDefaultMode is what Codex starts with when nothing else is right: its workspace sandbox.
var codexDefaultMode = []string{"--sandbox", "workspace-write"}

// ModeArgs: Codex's sandbox and approval flags. Its older words (read-only, full-auto, full-access) are the
// modes they meant; --full-auto itself is no longer a Codex flag (it was the workspace sandbox, asking on request).
func (c *Codex) ModeArgs(mode string) ([]string, error) {
	switch mode {
	case "", "default":
		return append([]string(nil), codexDefaultMode...), nil
	case "plan", "read-only":
		return []string{"--sandbox", "read-only"}, nil
	case "acceptEdits", "full-auto":
		return []string{"--sandbox", "workspace-write", "--ask-for-approval", "on-request"}, nil
	case "dontAsk":
		return []string{"--sandbox", "workspace-write", "--ask-for-approval", "never"}, nil
	case "bypass", "full-access":
		return []string{"--dangerously-bypass-approvals-and-sandbox"}, nil
	}
	return nil, fmt.Errorf("%w: codex has no mode %q (%v)", ErrModeUnsupported, mode, Modes)
}

// CanonicalMode is mode in aimux's words: a harness's older word becomes the mode it meant, anything else is
// returned as it is. A list that offers Modes matches a configured mode through this.
func CanonicalMode(mode string) string {
	switch mode {
	case "read-only":
		return "plan"
	case "full-auto":
		return "acceptEdits"
	case "full-access":
		return "bypass"
	}
	return mode
}

// CheckMode says whether the provider named name can start in mode, before anything is built or recorded. A
// provider that says nothing about modes accepts any.
func CheckMode(name, mode string) error {
	_, err := ModeArgsFor(name, mode)
	return err
}

// ModeArgsFor is the flags the provider named gives for a mode. A provider that says nothing about modes
// gives none and no error, since nothing of its command line is aimux's to set.
func ModeArgsFor(name, mode string) ([]string, error) {
	var m ModeMapper
	switch name {
	case "claude":
		m = &Claude{}
	case "codex":
		m = &Codex{}
	default:
		return nil, nil
	}
	return m.ModeArgs(mode)
}
