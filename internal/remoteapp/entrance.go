package remoteapp

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/zanetworker/aimux/internal/modelproxy"
	"github.com/zanetworker/aimux/internal/parts"
	"github.com/zanetworker/aimux/internal/profile"
	"github.com/zanetworker/aimux/internal/profilerun"
)

// readEntrance is the sandbox entrance's port as the config file at path states it (0: off), and ok false when
// the file cannot be read or has a problem, so it says nothing either way.
func readEntrance(path string) (port int, ok bool) {
	// The bytes are read once, here: a file that is gone when read says nothing either way (EntranceSetting
	// decides what that means), never "off", as an empty parts.Load would.
	data, err := os.ReadFile(path) //nolint:gosec // G304: the owner's own config file
	if err != nil {
		return 0, false
	}
	s, err := parts.Parse(data)
	if err != nil || len(s.Validate()) > 0 {
		return 0, false
	}
	if parts.SandboxEntranceOn(s) {
		return modelproxy.EntrancePort, true
	}
	return 0, true
}

// sandboxEntrancePort is readEntrance's port, 0 when the file says nothing.
func sandboxEntrancePort(path string) int {
	port, _ := readEntrance(path)
	return port
}

// EntranceSetting is whether profile sandboxes reach a model through the sandbox entrance, read from home's config
// file each time it is asked. A file that cannot be read or has a problem keeps the last good answer: a typo in
// another part must not put sandboxes back on the direct route, or onto the entrance.
type EntranceSetting struct {
	path   string
	mu     sync.Mutex
	port   int
	known  bool
	socket string
}

// NewEntranceSetting reads the setting from home/.aimux/config.yaml.
func NewEntranceSetting(home string) *EntranceSetting {
	return &EntranceSetting{path: filepath.Join(home, ".aimux", "config.yaml"), socket: filepath.Join(home, ".aimux", "model-proxy.sock")}
}

// ErrEntranceSettingUnknown is a config file that cannot be read or has a problem, with no good answer before it.
var ErrEntranceSettingUnknown = errors.New("the config file cannot be read or has a problem, so whether sandboxes use the sandbox entrance is not known; aimux setup --check names the problem")

// Port is the entrance's port (0: off): what the file says now, else the last good answer, else an error.
func (s *EntranceSetting) Port() (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if port, ok := readEntrance(s.path); ok {
		s.port, s.known = port, true
	} else if _, err := os.Stat(s.path); errors.Is(err, os.ErrNotExist) && !s.known {
		// No config file and nothing known before: no parts section, so the entrance is off. Once a file has
		// been read, one that disappears for a moment (replaced, rolled back) keeps that answer.
		s.port, s.known = 0, true
	}
	if !s.known {
		return 0, ErrEntranceSettingUnknown
	}
	return s.port, nil
}

// CompileAddr is how a profile compiles now: with the entrance's port when it is on. With nothing known it is an
// error, so no policy is compiled that Ensure would then apply.
func (s *EntranceSetting) CompileAddr() (profile.GatewayAddr, error) {
	port, err := s.Port()
	return profile.GatewayAddr{EntrancePort: port}, err
}

// ModelEntrance is the profile engine's ModelEntrance: the entrance as a sandbox reaches it and the proxy's lease
// socket while it is on, an empty address while it is off, and an error while nothing is known.
func (s *EntranceSetting) ModelEntrance() (string, profilerun.ModelLeases, error) {
	port, err := s.Port()
	if err != nil || port == 0 {
		return "", nil, err
	}
	return fmt.Sprintf("http://%s:%d", profile.SandboxHost, port), modelproxy.LeaseClient{Socket: s.socket}, nil
}
