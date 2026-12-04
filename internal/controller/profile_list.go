package controller

import (
	"sort"

	"github.com/zanetworker/aimux/internal/harnessconfig"
	"github.com/zanetworker/aimux/internal/profile"
)

// ProfileInfo is a profile as a list shows it.
type ProfileInfo struct {
	Name      string `json:"name"`
	Runs      string `json:"runs,omitempty"`    // host, sandbox, acp, run
	Harness   string `json:"harness,omitempty"` // the agent it is pinned to; empty: none pinned
	Digest    string `json:"digest,omitempty"`
	Builtin   bool   `json:"builtin"`
	Available bool   `json:"available"`
	// Launchable: it runs on this machine, so `aimux spawn --profile` and the launchers start it.
	Launchable bool `json:"launchable"`
	// Note is the profile in one line, Means in plain words a line each (ProfileNote, DescribeProfile).
	Note  string   `json:"note,omitempty"`
	Means []string `json:"means,omitempty"`
	// Attachable: it runs in a sandbox and a terminal session can start in it (aimux spawn --profile, the TUI's
	// launcher with a sandbox environment). A profile with tool sets is not, yet: its tools need the gateway's token.
	Attachable bool `json:"attachable"`
	// CannotStart is why a profile that runs on this machine still cannot be started here (it lists tool sets,
	// which need a sandbox), in the launch's own words.
	CannotStart string `json:"cannot_start,omitempty"`
	// OwnerDefaults: it starts with the owner's own setup, so the owner's default permission mode applies.
	OwnerDefaults bool `json:"owner_defaults"`
	// Problem is why it does not resolve; the other fields are then empty.
	Problem string `json:"problem,omitempty"`
}

// ListProfiles is every profile, the builtins and the owner's in profileDir: first the ones that start on this
// machine (coding, base, then the owner's by name), then the rest by name. One that does not resolve is listed
// with why. Every frontend lists profiles through this.
func ListProfiles(profileDir string) []ProfileInfo {
	user, _ := profile.LoadDir(profileDir) // what loads is used; a bad file hides only itself
	builtin := map[string]bool{}
	var names []string
	for _, n := range profile.BuiltinNames() {
		builtin[n] = true
		names = append(names, n)
	}
	for n := range user {
		if !builtin[n] {
			names = append(names, n)
		}
	}
	out := make([]ProfileInfo, 0, len(names))
	for _, n := range names {
		info := ProfileInfo{Name: n, Builtin: builtin[n]}
		ref := n
		if builtin[n] {
			ref = "builtin:" + n
		}
		m, err := profile.Resolve(ref, user)
		if err != nil {
			info.Problem = err.Error()
			out = append(out, info)
			continue
		}
		info.Runs, info.Harness, info.Digest, info.Available = m.Runs, m.Harness, m.Digest(), m.Available
		info.OwnerDefaults = m.Settings.InheritUser
		info.Attachable = m.Runs == "sandbox" && m.Available && len(m.Tools) == 0 && SandboxProviderFits(m)
		if m.Runs == "host" && m.Available {
			// Launchable is what the launch itself says: asked with no agent named, as a launcher first shows it.
			if _, err := HostProfileLaunch(m, "", ""); err != nil {
				info.CannotStart = err.Error()
			} else {
				info.Launchable = true
			}
		}
		info.Note, info.Means = ProfileNote(m), DescribeProfile(m)
		out = append(out, info)
	}
	rank := func(p ProfileInfo) int {
		switch {
		case p.Launchable && p.Name == "coding":
			return 0
		case p.Launchable && p.Builtin:
			return 1
		case p.Launchable:
			return 2
		}
		return 3
	}
	sort.SliceStable(out, func(i, j int) bool {
		if ri, rj := rank(out[i]), rank(out[j]); ri != rj {
			return ri < rj
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// LaunchableProfiles is the names of the profiles a launcher offers, in ListProfiles's order.
func LaunchableProfiles(profileDir string) []string {
	var names []string
	for _, p := range ListProfiles(profileDir) {
		if p.Launchable {
			names = append(names, p.Name)
		}
	}
	return names
}

// SandboxProviderFits reports whether a terminal session of sandbox profile m runs the provider the profile names,
// if it names one: the session runs the profile's pinned harness, or the first registered one, as
// sandboxattach.Plan picks it. aimux spawn refuses a profile that does not fit, and the launchers do not offer it.
func SandboxProviderFits(m profile.Manifest) bool {
	if m.Model.Provider == "" {
		return true
	}
	harness := m.Harness
	if harness == "" {
		harness = harnessconfig.Hosts()[0].Name()
	}
	h, ok := harnessconfig.HostFor(harness)
	return ok && h.Provider() == m.Model.Provider
}
