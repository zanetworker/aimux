package controller

import (
	"sort"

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
		info.Launchable = m.Runs == "host" && m.Available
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
