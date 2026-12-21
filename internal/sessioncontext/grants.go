// Package sessioncontext lets a confined client (Wingman) attach one of
// the owner's local agent sessions to a question: the owner's share grants,
// a catalog of shared sessions behind short-lived opaque references, and
// the extraction of a capped, secret-scanned context from a transcript.
// It is aimux core: remoteapi and any later adapter call it; no client
// assembles session context itself.
package sessioncontext

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/zanetworker/aimux/internal/filelock"
	"github.com/zanetworker/aimux/internal/history"
)

// ProjectGrant shares every eligible session under Path; Alias is the
// name clients see instead of the path.
type ProjectGrant struct {
	Alias string `json:"alias"`
	Path  string `json:"path"`
}

// Grants is what the owner has shared: whole projects and single sessions.
type Grants struct {
	Projects []ProjectGrant `json:"projects,omitempty"`
	Sessions []string       `json:"sessions,omitempty"`
}

// GrantStore keeps the grants in an owner-only JSON file.
type GrantStore struct {
	Path string
	mu   sync.Mutex
}

// DefaultGrantsPath is ~/.aimux/session-shares.json.
func DefaultGrantsPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".aimux", "session-shares.json")
}

var (
	aliasRE   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	sessionRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,127}$`)
)

// Load reads the grants; a missing file is no grants. A file that anyone
// but the owner can read or write is refused: it decides what leaves.
func (g *GrantStore) Load() (Grants, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.load()
}

func (g *GrantStore) load() (Grants, error) {
	fi, err := os.Stat(g.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return Grants{}, nil
	}
	if err != nil {
		return Grants{}, fmt.Errorf("session shares: %w", err)
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return Grants{}, fmt.Errorf("session shares file %s has mode %v; it must be owner-only (chmod 600)", g.Path, fi.Mode().Perm())
	}
	data, err := os.ReadFile(g.Path) //nolint:gosec // G304: the owner's own shares file
	if err != nil {
		return Grants{}, fmt.Errorf("session shares: %w", err)
	}
	var out Grants
	if err := json.Unmarshal(data, &out); err != nil {
		return Grants{}, fmt.Errorf("session shares file %s: %w", g.Path, err)
	}
	if err := out.validate(); err != nil {
		return Grants{}, fmt.Errorf("session shares file %s: %w", g.Path, err)
	}
	return out, nil
}

// validate holds a loaded file to the rules ShareProject and ShareSession
// write by: an entry that breaks them (an empty path would match every
// folder) refuses the whole file.
func (gr Grants) validate() error {
	bound := map[string]string{}
	for _, p := range gr.Projects {
		if prev, ok := bound[p.Alias]; ok && prev != p.Path {
			return fmt.Errorf("project alias %q names two folders (%s and %s)", p.Alias, prev, p.Path)
		}
		bound[p.Alias] = p.Path
		if err := checkProject(p.Alias, p.Path); err != nil {
			return err
		}
		if filepath.Clean(p.Path) != p.Path {
			return fmt.Errorf("project path %q is not clean", p.Path)
		}
	}
	for _, s := range gr.Sessions {
		if !sessionRE.MatchString(s) {
			return fmt.Errorf("session id %q is not a session id", s)
		}
	}
	return nil
}

// checkProject is ShareProject's rule for an alias and its folder.
func checkProject(alias, path string) error {
	if !aliasRE.MatchString(alias) {
		return fmt.Errorf("project alias %q: use letters, digits, dot, dash or underscore", alias)
	}
	if !filepath.IsAbs(path) || filepath.Clean(path) == string(filepath.Separator) {
		return fmt.Errorf("project path %q must be an absolute folder below /", path)
	}
	return nil
}

// save writes gr atomically with owner-only permissions.
func (g *GrantStore) save(gr Grants) error {
	dir := filepath.Dir(g.Path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("session shares: %w", err)
	}
	data, err := json.MarshalIndent(gr, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".session-shares-*")
	if err != nil {
		return fmt.Errorf("session shares: %w", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }() // gone after the rename; cleans up a failed write
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("session shares: %w", err)
	}
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("session shares: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("session shares: %w", err)
	}
	if err := os.Rename(tmp.Name(), g.Path); err != nil {
		return fmt.Errorf("session shares: %w", err)
	}
	return nil
}

// update runs one read-modify-write of the file under an exclusive lock
// on a sibling lock file, so separate stores (separate CLI processes)
// never lose each other's change.
func (g *GrantStore) update(f func(*Grants) error) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(g.Path), 0o700); err != nil {
		return fmt.Errorf("session shares: %w", err)
	}
	unlock, err := filelock.Lock(g.Path + ".lock")
	if err != nil {
		return err
	}
	defer unlock()
	gr, err := g.load()
	if err != nil {
		return err
	}
	if err := f(&gr); err != nil {
		return err
	}
	return g.save(gr)
}

// ShareProject shares the sessions under path (absolute, not the root) as
// alias (a short name, no slashes). Sharing the same pair again is a no-op;
// an alias already naming another path is refused.
func (g *GrantStore) ShareProject(alias, path string) error {
	if err := checkProject(alias, path); err != nil {
		return err
	}
	path = filepath.Clean(path)
	return g.update(func(gr *Grants) error {
		for _, p := range gr.Projects {
			if p.Alias == alias {
				if p.Path == path {
					return nil
				}
				return fmt.Errorf("project alias %q already shares %s; unshare it first", alias, p.Path)
			}
		}
		gr.Projects = append(gr.Projects, ProjectGrant{Alias: alias, Path: path})
		return nil
	})
}

// ShareSession shares one session by id.
func (g *GrantStore) ShareSession(id string) error {
	if !sessionRE.MatchString(id) {
		return fmt.Errorf("session id %q is not a session id", id)
	}
	return g.update(func(gr *Grants) error {
		if !slices.Contains(gr.Sessions, id) {
			gr.Sessions = append(gr.Sessions, id)
		}
		return nil
	})
}

// UnshareProject removes the project shared as alias; false when none was.
func (g *GrantStore) UnshareProject(alias string) (removed bool, err error) {
	err = g.update(func(gr *Grants) error {
		n := len(gr.Projects)
		gr.Projects = slices.DeleteFunc(gr.Projects, func(p ProjectGrant) bool { return p.Alias == alias })
		removed = len(gr.Projects) != n
		return nil
	})
	return removed, err
}

// UnshareSession removes a single-session share; false when none was.
func (g *GrantStore) UnshareSession(id string) (removed bool, err error) {
	err = g.update(func(gr *Grants) error {
		n := len(gr.Sessions)
		gr.Sessions = slices.DeleteFunc(gr.Sessions, func(s string) bool { return s == id })
		removed = len(gr.Sessions) != n
		return nil
	})
	return removed, err
}

// dirOf is the folder a session ran in: its recorded cwd, cleaned; "" when
// it recorded none. Session.Project is never used: it is rebuilt from
// Claude's folder name, which maps /, . and - alike, so it can name
// another folder.
func dirOf(s history.Session) string {
	if s.Cwd == "" {
		return ""
	}
	return filepath.Clean(s.Cwd)
}

// Match reports whether s is shared and the project alias clients see for
// it: a project grant's alias (the first whose folder holds the session),
// else, for a single-session share, the name of its folder.
func (gr Grants) Match(s history.Session) (alias string, ok bool) {
	dir := dirOf(s)
	if dir != "" {
		for _, p := range gr.Projects {
			if dir == p.Path || strings.HasPrefix(dir, p.Path+string(filepath.Separator)) {
				return p.Alias, true
			}
		}
	}
	if slices.Contains(gr.Sessions, s.ID) {
		if dir == "" {
			return "session", true
		}
		return filepath.Base(dir), true
	}
	return "", false
}
