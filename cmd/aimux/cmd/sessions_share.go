package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zanetworker/aimux/internal/history"
	"github.com/zanetworker/aimux/internal/sessioncontext"
)

var errOneTarget = errors.New("give exactly one of --project or --session")

// newSessionsShareCmds are `aimux sessions share`, `unshare` and `shared`:
// which of the owner's sessions a local client (Wingman) may attach to a
// question (internal/sessioncontext).
func newSessionsShareCmds(discover sessionsDiscoverFn, grants func() *sessioncontext.GrantStore) []*cobra.Command {
	var project, path, session string
	share := &cobra.Command{
		Use:   "share --project <name> [--path <folder>] | --session <id>",
		Short: "Let Wingman attach a project's sessions, or one session, to a question",
		Long: "Share a project (every local Claude Code session that ran in its folder) or one session, so Wingman's @session " +
			"picker lists it. Hidden, automated and subagent sessions are never listed. --project names the folder; " +
			"when several folders have that name, pass --path.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if (project == "") == (session == "") {
				return errOneTarget
			}
			all, err := discover(history.DiscoverOpts{}, "")
			if err != nil {
				return fmt.Errorf("session discovery failed: %w", err)
			}
			if project != "" {
				dir, err := sessioncontext.ResolveProject(project, path, all)
				if err != nil {
					return err
				}
				if err := grants().ShareProject(project, dir); err != nil {
					return err
				}
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Shared project %s (%s).\n", project, dir)
				return nil
			}
			id, err := sessioncontext.ResolveSession(session, all)
			if err != nil {
				return err
			}
			if err := grants().ShareSession(id); err != nil {
				return err
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Shared session %s.\n", id)
			return nil
		},
	}
	share.Flags().StringVar(&project, "project", "", "Project name: the name of its folder")
	share.Flags().StringVar(&path, "path", "", "The project's folder, when several have its name")
	share.Flags().StringVar(&session, "session", "", "Session id (or a unique prefix)")

	var unProject, unSession string
	unshare := &cobra.Command{
		Use:   "unshare --project <name> | --session <id>",
		Short: "Stop sharing a project or a session",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if (unProject == "") == (unSession == "") {
				return errOneTarget
			}
			store := grants()
			before, err := store.Load()
			if err != nil {
				return err
			}
			var removed bool
			name := unProject
			// probe is what the removed grant covered, to tell whether
			// another grant still does.
			probe := history.Session{}
			if unProject != "" {
				for _, p := range before.Projects {
					if p.Alias == unProject {
						probe.Cwd = p.Path
					}
				}
				removed, err = store.UnshareProject(unProject)
			} else {
				name = unSession
				probe.ID = "\x00" // never a single-session grant: only projects count below
				if all, derr := discover(history.DiscoverOpts{}, ""); derr == nil {
					for _, x := range all {
						if x.ID == unSession {
							probe.Cwd = x.Cwd
						}
					}
				}
				removed, err = store.UnshareSession(unSession)
			}
			if err != nil {
				return err
			}
			if !removed {
				return fmt.Errorf("%s is not shared (aimux sessions shared lists what is)", name)
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Stopped sharing %s.\n", name)
			after, lerr := store.Load()
			if lerr != nil || probe.Cwd == "" {
				return nil
			}
			if alias, still := after.Match(probe); still {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "It is still shared through project %s (aimux sessions unshare --project %s).\n", alias, alias)
			}
			if unProject != "" {
				names, err := narrowerGrants(after, probe.Cwd, discover)
				for _, n := range names {
					_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Still shared inside it: %s.\n", n)
				}
				if err != nil {
					_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Single shared sessions inside it could not be checked (%v); see aimux sessions shared.\n", err)
				}
			}
			return nil
		},
	}
	unshare.Flags().StringVar(&unProject, "project", "", "Project name as shared")
	unshare.Flags().StringVar(&unSession, "session", "", "Session id as shared")

	shared := &cobra.Command{
		Use:   "shared",
		Short: "List the projects and sessions Wingman may attach",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			g, err := grants().Load()
			if err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			if jsonOutput {
				b, _ := json.MarshalIndent(g, "", "  ")
				_, _ = fmt.Fprintln(w, string(b))
				return nil
			}
			if len(g.Projects)+len(g.Sessions) == 0 {
				_, _ = fmt.Fprintln(w, "Nothing is shared. Share a project with: aimux sessions share --project <name>")
				return nil
			}
			for _, p := range g.Projects {
				_, _ = fmt.Fprintf(w, "project  %-20s %s\n", p.Alias, p.Path)
			}
			for _, s := range g.Sessions {
				_, _ = fmt.Fprintf(w, "session  %s\n", s)
			}
			return nil
		},
	}
	return []*cobra.Command{share, unshare, shared}
}

// defaultGrants is the owner's shares file.
func defaultGrants() *sessioncontext.GrantStore {
	return &sessioncontext.GrantStore{Path: filepath.Clean(sessioncontext.DefaultGrantsPath())}
}

// narrowerGrants names the grants that still share sessions inside dir:
// projects in a folder below it, and single sessions that ran there. An
// error says the single sessions could not be checked.
func narrowerGrants(g sessioncontext.Grants, dir string, discover sessionsDiscoverFn) ([]string, error) {
	inside := func(p string) bool {
		return strings.HasPrefix(filepath.Clean(p), dir+string(filepath.Separator)) || filepath.Clean(p) == dir
	}
	var out []string
	for _, p := range g.Projects {
		if p.Path != dir && inside(p.Path) {
			out = append(out, "project "+p.Alias)
		}
	}
	if len(g.Sessions) == 0 {
		return out, nil
	}
	all, err := discover(history.DiscoverOpts{}, "")
	if err != nil {
		return out, err
	}
	found := map[string]bool{}
	for _, x := range all {
		found[x.ID] = x.Cwd != "" // a session without a folder cannot be placed: unchecked
		if x.Cwd != "" && inside(x.Cwd) && slices.Contains(g.Sessions, x.ID) {
			out = append(out, "session "+x.ID)
		}
	}
	// Discovery skips folders and files it cannot read: a share it did not
	// find may still be inside.
	var missing []string
	for _, id := range g.Sessions {
		if !found[id] {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		return out, fmt.Errorf("shared sessions not found on this Mac or without a recorded folder: %s", strings.Join(missing, ", "))
	}
	return out, nil
}
