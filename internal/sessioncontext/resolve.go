package sessioncontext

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/zanetworker/aimux/internal/history"
)

// ResolveProject is the folder `aimux sessions share --project alias`
// shares: path when given (absolute), else the one folder named alias
// that sessions ran in. No such folder, or several, is an error naming
// them, so the owner can pass the path.
func ResolveProject(alias, path string, sessions []history.Session) (string, error) {
	if path != "" {
		if !filepath.IsAbs(path) {
			return "", fmt.Errorf("--path %q must be absolute", path)
		}
		return filepath.Clean(path), nil
	}
	found := map[string]bool{}
	for _, s := range sessions {
		if d := dirOf(s); d != "" && filepath.Base(d) == alias {
			found[d] = true
		}
	}
	dirs := make([]string, 0, len(found))
	for d := range found {
		dirs = append(dirs, d)
	}
	sort.Strings(dirs)
	switch len(dirs) {
	case 0:
		return "", fmt.Errorf("no session ran in a folder named %q; pass its folder with --path", alias)
	case 1:
		return dirs[0], nil
	}
	return "", fmt.Errorf("several folders are named %q (%s); pick one with --path", alias, strings.Join(dirs, ", "))
}

// ResolveSession is the full id of the one session whose id is, or starts
// with, prefix.
func ResolveSession(prefix string, sessions []history.Session) (string, error) {
	if prefix == "" {
		return "", fmt.Errorf("no session id given")
	}
	var match []string
	for _, s := range sessions {
		if s.ID == prefix {
			return s.ID, nil
		}
		if strings.HasPrefix(s.ID, prefix) {
			match = append(match, s.ID)
		}
	}
	switch len(match) {
	case 0:
		return "", fmt.Errorf("no session matches %q", prefix)
	case 1:
		return match[0], nil
	}
	return "", fmt.Errorf("%q matches %d sessions; give more of the id", prefix, len(match))
}
