package cmd

import (
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"
)

// resumeBuilderFn returns the command that resumes a session and the folder to run it in. It
// refuses a session started from a profile that starts clean (controller.ResumeRefusal), so the
// dry run's JSON can say profile_checked: clients rely on that to tell a checked command from an
// older build's, which did not check.
type resumeBuilderFn func(sessionID string, danger bool) (command, workDir string, err error)

func newResumeCmd(builder resumeBuilderFn, execFn func(sessionID string, danger bool), skipPermissions bool) *cobra.Command {
	danger := skipPermissions
	var dryRun bool

	cmd := &cobra.Command{
		Use:   "resume <session-id>",
		Short: "Resume a past session",
		Long:  "Resume an AI agent session by its ID. Use --dry-run to preview the command without executing.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			sessionID := args[0]

			if builder == nil {
				return fmt.Errorf("resume not configured")
			}

			command, workDir, err := builder(sessionID, danger)
			if err != nil {
				return err
			}

			if dryRun {
				if jsonOutput {
					result := map[string]any{
						"command":         command,
						"work_dir":        workDir,
						"dry_run":         true,
						"profile_checked": true,
					}
					b, _ := json.MarshalIndent(result, "", "  ")
					_, _ = fmt.Fprintln(cmd.OutOrStdout(), string(b))
				} else {
					_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Would run: %s\n", command)
					if workDir != "" {
						_, _ = fmt.Fprintf(cmd.OutOrStdout(), "In: %s\n", workDir)
					}
				}
				return nil
			}

			if execFn != nil {
				execFn(sessionID, danger)
			}
			return nil
		},
	}

	cmd.Flags().BoolVarP(&danger, "danger", "d", skipPermissions, "Resume with --dangerously-skip-permissions")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Show the resume command without executing")
	return cmd
}
