package controller

import (
	"os"
	"os/exec"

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
	return path
}
