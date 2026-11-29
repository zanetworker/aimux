package controller

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/zanetworker/aimux/internal/agent"
	"github.com/zanetworker/aimux/internal/profile"
)

// DescribeProfile says what a profile means, a short line each, in the order an owner asks: where the session
// runs, what of theirs it loads, what it reaches, which tools it gets, and which agent may run it. A limit that
// nothing holds where the profile runs says so.
func DescribeProfile(m profile.Manifest) []string {
	onHost := m.Runs == "host"
	var out []string
	switch m.Runs {
	case "host":
		out = append(out, "runs on this machine")
	case "sandbox":
		out = append(out, "runs in a sandbox")
	case "acp":
		out = append(out, "runs as a side-panel session with no tools")
	default:
		out = append(out, "runs as a pipeline of other profiles")
	}
	// Only the host can load the owner's settings; the other engines always start clean.
	if m.Settings.InheritUser && onHost {
		out = append(out, "your settings, skills, hooks and MCP servers")
	} else {
		out = append(out, "starts clean: none of your settings, skills, hooks or MCP servers")
	}
	if m.Runs == "run" {
		out = append(out, "network: each stage reaches what its own profile allows")
	} else {
		out = append(out, "network: "+networkWords(m, onHost))
	}
	if len(m.Files.Read) > 0 || len(m.Files.Write) > 0 {
		files := fmt.Sprintf("files: %d to read, %d to write", len(m.Files.Read), len(m.Files.Write))
		if onHost {
			files += " (not enforced on this machine)"
		}
		out = append(out, files)
	}
	if len(m.Tools) > 0 {
		out = append(out, "tools: "+strings.Join(m.Tools, ", "))
	}
	out = append(out, agentWords(m.Harness))
	return out
}

// ProfileNote is a profile in one line, for a row or a preview.
func ProfileNote(m profile.Manifest) string {
	parts := []string{m.Runs}
	if !m.Settings.InheritUser {
		parts = append(parts, "clean")
	}
	network := "network: " + networkWords(m, false)
	if m.Runs == "host" && m.Network.Default == "deny" {
		network += " (not enforced)"
	}
	return strings.Join(append(parts, network), " · ")
}

func networkWords(m profile.Manifest, sayUnenforced bool) string {
	if m.Network.Default != "deny" {
		return "everything"
	}
	names := map[string]string{"model": "the model", "gateway": "the tool gateway", "web": "the web, read only"}
	var reach []string
	for _, a := range m.Network.Allow {
		if n, ok := names[a]; ok {
			reach = append(reach, n)
		}
	}
	words := "nothing"
	switch len(reach) {
	case 0:
	case 1:
		words = reach[0] + " only"
	default:
		words = strings.Join(reach[:len(reach)-1], ", ") + " and " + reach[len(reach)-1]
	}
	if sayUnenforced {
		words += " (not enforced on this machine)"
	}
	return words
}

// agentWords names the agent a profile is pinned to, in the name people use for it where one is known.
func agentWords(harness string) string {
	switch harness {
	case "":
		return "no agent pinned: the one you start it with, if it can do what the profile asks"
	case "claude-code":
		return "Claude Code only"
	}
	return harness + " only"
}

// SessionProfiles puts the profile a session was started from on the agents of a list: Agent.Profile and a line
// saying what it means (Agent.ProfileNote), which each list shows in its own way. It reads the ledger's index,
// where `aimux spawn --profile` recorded the launch. Apply never waits for that reading: it serves the last one
// and, when that is older than the TTL, starts another on the side, so a list is never held up by the ledger.
type SessionProfiles struct {
	LedgerDir string
	// Resolve is the profile by name, as it is now; nil: names only.
	Resolve func(name string) (profile.Manifest, error)
	TTL     time.Duration // how long one reading of the ledger serves; 0: 15 s

	mu      sync.Mutex
	reading bool
	readAt  time.Time
	shown   map[string]shownProfile // by session
}

// shownProfile is a session's profile as a list shows it.
type shownProfile struct {
	name, note string
	launcher   string // what of aimux started it
	// ownerDefaults: the profile, still the one the session started from, loads the owner's own setup.
	ownerDefaults bool
}

// ProfileChangedNote is what stands for a profile's meaning when the profile is no longer the one the session
// was started from: describing today's would misdescribe a session that is still running under the old one.
const ProfileChangedNote = "changed since this session started"

// NewSessionProfiles reads the ledger under home and the owner's profiles in profileDir (with the builtins).
func NewSessionProfiles(home, profileDir string) *SessionProfiles {
	return &SessionProfiles{
		LedgerDir: filepath.Join(home, ".aimux", "ledger"),
		Resolve: func(name string) (profile.Manifest, error) {
			user, _ := profile.LoadDir(profileDir) // what loads is used; a bad file hides only itself
			return profile.Resolve(name, user)
		},
	}
}

// Apply sets the profile of each agent whose session has one, from the last reading. An agent with none, and
// every agent before the first reading or when the ledger cannot be read, is left as it was.
func (p *SessionProfiles) Apply(agents []agent.Agent) {
	if p == nil {
		return // a frontend built without one shows no profiles
	}
	p.mu.Lock()
	ttl := p.TTL
	if ttl == 0 {
		ttl = 15 * time.Second
	}
	if !p.reading && (p.shown == nil || time.Since(p.readAt) >= ttl) {
		p.reading = true
		go p.Refresh()
	}
	shown := p.shown
	p.mu.Unlock()
	for i := range agents {
		a := &agents[i]
		if s, ok := shown[a.SessionID]; ok && a.SessionID != "" {
			a.Profile, a.ProfileNote, a.Launcher = s.name, s.note, s.launcher
		}
	}
}

// Refresh reads the ledger now. Apply calls it on the side; a caller that must not show a list without profiles
// calls it first.
func (p *SessionProfiles) Refresh() {
	_ = p.refresh()
}

// refresh reads the ledger and keeps the reading. One that failed keeps the last and is the error returned.
func (p *SessionProfiles) refresh() error {
	shown, err := p.load()
	p.mu.Lock()
	defer p.mu.Unlock()
	p.readAt, p.reading = time.Now(), false
	if err != nil {
		if p.shown == nil {
			p.shown = map[string]shownProfile{}
		}
		return err
	}
	p.shown = shown
	return nil
}

// load is every session's profile from the ledger. No ledger folder is no profiles; an index that cannot be
// opened or read is an error, which is not the same as knowing there are none.
func (p *SessionProfiles) load() (map[string]shownProfile, error) {
	shown := map[string]shownProfile{}
	ix, ok, err := openLedgerIndex(p.LedgerDir)
	if err != nil || !ok {
		return shown, err
	}
	defer func() { _ = ix.Close() }()
	rows, err := ix.DB().Query(`SELECT id, profile, profile_digest, launcher FROM sessions WHERE profile != '' OR launcher != ''`)
	if err != nil {
		return shown, err
	}
	defer func() { _ = rows.Close() }()
	now := map[string]*profile.Manifest{} // each profile resolved once per reading; nil: it no longer resolves
	for rows.Next() {
		var id, name, digest, launcher string
		if rows.Scan(&id, &name, &digest, &launcher) != nil {
			continue
		}
		if name == "" {
			// Started by aimux from no profile: the owner's own setup, as a session typed by hand has.
			shown[id] = shownProfile{launcher: launcher, ownerDefaults: true}
			continue
		}
		m, seen := now[name]
		if !seen && p.Resolve != nil {
			if resolved, err := p.Resolve(name); err == nil {
				m = &resolved
			}
			now[name] = m
		}
		s := shownProfile{name: name, launcher: launcher}
		switch {
		case m == nil:
		case digest != "" && m.Digest() != digest:
			s.note = ProfileChangedNote
		default:
			s.note = ProfileNote(*m)
			s.ownerDefaults = m.Settings.InheritUser
		}
		shown[id] = s
	}
	return shown, rows.Err()
}

// DefaultMode is the permission mode a session takes when none is asked for, on a start or a resume alike:
// the owner's configured default, unless the session was started from a profile that does not load the owner's
// own setup, which takes none (the harness's own mode). A profile that has changed since, or no longer
// resolves, is treated as one that does not: a global "bypass" must not reach a session that was started
// restricted. The ledger is read now, every time: a reading from before the session was recorded would say it
// has no profile. A ledger that cannot be read gives no default either, since that is not knowing.
func (p *SessionProfiles) DefaultMode(sessionID, configured string) string {
	if p == nil || configured == "" || sessionID == "" {
		return configured
	}
	if err := p.refresh(); err != nil {
		return ""
	}
	p.mu.Lock()
	s, started := p.shown[sessionID]
	p.mu.Unlock()
	if started && !s.ownerDefaults {
		return ""
	}
	return configured
}
