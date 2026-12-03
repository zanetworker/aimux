package controller

import (
	"os"
	"os/exec"
	"strings"

	"github.com/zanetworker/aimux/internal/harnessconfig"
)

// ThroughHarnessWrapper is cmd, which runs the harness of provider directly, run instead through wrapper (this
// aimux's executable) as `<wrapper> <provider> <args>` (the command `aimux claude` is registered under), so it gets the preparation `aimux claude` gives: the /model
// picker and the launch record. Only a harness aimux prepares (a PickerWriter host) is wrapped; with no wrapper,
// another harness or no command, cmd is returned as it is. The folder, environment and streams are kept.
func ThroughHarnessWrapper(cmd *exec.Cmd, provider, wrapper string) *exec.Cmd {
	if cmd == nil || wrapper == "" {
		return cmd
	}
	host, known := harnessconfig.HostForProvider(provider)
	if !known {
		return cmd
	}
	if _, prepares := host.(harnessconfig.PickerWriter); !prepares {
		return cmd
	}
	wrapped := exec.Command(wrapper, append([]string{host.Provider()}, cmd.Args[1:]...)...) // #nosec G204 -- this aimux's own executable and the harness's own arguments
	wrapped.Dir, wrapped.Env = cmd.Dir, cmd.Env
	wrapped.Stdin, wrapped.Stdout, wrapped.Stderr = cmd.Stdin, cmd.Stdout, cmd.Stderr
	return wrapped
}

// ThisExecutable is the running aimux's own executable, the wrapper a frontend passes to ThroughHarnessWrapper; ""
// when it cannot be found, which leaves commands unwrapped.
func ThisExecutable() string {
	path, err := os.Executable()
	if err != nil {
		return ""
	}
	return usableExecutable(path)
}

// usableExecutable is path when a file is there, else "": an upgrade can replace the running binary, and
// os.Executable still names the old path.
func usableExecutable(path string) string {
	if info, err := os.Stat(path); err != nil || info.IsDir() {
		return ""
	}
	return path
}

// ShellLine is cmd as one line a shell runs as is (for a terminal pane): its folder first, then each argument
// quoted when it holds anything a shell would read.
func ShellLine(cmd *exec.Cmd) string {
	words := make([]string, len(cmd.Args))
	for i, a := range cmd.Args {
		words[i] = shellWord(a)
	}
	line := strings.Join(words, " ")
	if cmd.Dir != "" {
		line = "cd " + shellWord(cmd.Dir) + " && " + line
	}
	return line
}

// shellWord is s as one shell word: as it is when it holds only safe characters, else single-quoted.
func shellWord(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_./:=@%+,") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
