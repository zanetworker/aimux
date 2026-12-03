package remoteapp

import (
	"fmt"
	"path/filepath"

	"github.com/zanetworker/aimux/internal/modelproxy"
	"github.com/zanetworker/aimux/internal/parts"
	"github.com/zanetworker/aimux/internal/profile"
	"github.com/zanetworker/aimux/internal/profilerun"
)

// sandboxEntrancePort is the sandbox entrance's port when the config file at path turns it on for an enabled
// inference proxy, and 0 otherwise. A file that is missing, cannot be read or has a problem leaves it off: profile
// sandboxes then keep the provider's own route, which needs nothing from the proxy.
func sandboxEntrancePort(path string) int {
	s, err := parts.Load(path)
	if err != nil || !parts.SandboxEntranceOn(s) {
		return 0
	}
	return modelproxy.EntrancePort
}

// modelEntrance is the profile engine's ModelEntrance for home: the entrance as a sandbox reaches it and the
// proxy's lease socket, read from the config file on every turn; an empty address while it is off.
func modelEntrance(home string) func() (string, profilerun.ModelLeases, error) {
	config := filepath.Join(home, ".aimux", "config.yaml")
	socket := filepath.Join(home, ".aimux", "model-proxy.sock")
	return func() (string, profilerun.ModelLeases, error) {
		port := sandboxEntrancePort(config)
		if port == 0 {
			return "", nil, nil
		}
		return fmt.Sprintf("http://%s:%d", profile.SandboxHost, port), modelproxy.LeaseClient{Socket: socket}, nil
	}
}
