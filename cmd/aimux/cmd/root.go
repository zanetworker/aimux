package cmd

import (
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/spf13/cobra"
)

var jsonOutput bool

var rootCmd = &cobra.Command{
	Use:   "aimux",
	Short: "AI agent multiplexer",
	Long:  "aimux — TUI dashboard for managing multiple AI coding agent sessions",
	RunE: func(cmd *cobra.Command, args []string) error {
		webFlag, _ := cmd.Flags().GetBool("web")
		if webFlag {
			if runBothFn != nil {
				return runBothFn(cmd, args)
			}
			return nil
		}
		if runTUIFn != nil {
			return runTUIFn(cmd, args)
		}
		return nil
	},
	SilenceUsage:  true,
	SilenceErrors: true,
}

var (
	runTUIFn  func(cmd *cobra.Command, args []string) error
	runBothFn func(cmd *cobra.Command, args []string) error
)

func init() {
	rootCmd.PersistentFlags().BoolVar(&jsonOutput, "json", false, "Output in JSON format")
	rootCmd.Flags().Bool("web", false, "Launch TUI + web dashboard")
	rootCmd.AddCommand(newStatusCmd())
	rootCmd.AddCommand(newUpgradeCmd())
	rootCmd.AddCommand(newCostCmd())
	rootCmd.AddCommand(newModelsCmd())
	rootCmd.AddCommand(newTimelineCmd())
	rootCmd.AddCommand(newTasksCmd())
	rootCmd.AddCommand(newJobsCmd())
	rootCmd.AddCommand(newFindingsCmd())
	rootCmd.AddCommand(newEvalsCmd())
}

func Execute(version string) {
	rootCmd.Version = version
	rootCmd.SetVersionTemplate("aimux {{.Version}}\n")
	if err := rootCmd.Execute(); err != nil {
		out := NewOutputWriter(jsonOutput)
		code := out.WriteError(errorMessage(rootCmd, err), ExitError, nil)
		os.Exit(code)
	}
}

func SetRunTUI(fn func(cmd *cobra.Command, args []string) error) {
	runTUIFn = fn
}

func SetRunBoth(fn func(cmd *cobra.Command, args []string) error) {
	runBothFn = fn
}

// maxNestedSuggestions caps the hint so a short word cannot list half the tree.
const maxNestedSuggestions = 5

// errorMessage is the text Execute prints for err. For an unknown top-level
// command that cobra found no top-level suggestion for, it appends the nested
// commands whose name matches the word exactly or within cobra's suggestion
// distance (cobra only suggests top-level names). Other errors pass unchanged.
func errorMessage(root *cobra.Command, err error) string {
	msg := err.Error()
	// cobra's format: unknown command %q for %q, then its own suggestions.
	var word, path string
	if _, serr := fmt.Sscanf(msg, "unknown command %q for %q", &word, &path); serr != nil || path != root.CommandPath() {
		return msg
	}
	if root.DisableSuggestions || len(root.SuggestionsFor(word)) > 0 {
		return msg
	}
	matches := nestedSuggestions(root, word)
	if len(matches) == 0 {
		return msg
	}
	if len(matches) == 1 {
		return fmt.Sprintf("%s\n\nDid you mean: %s  (%s)", msg, matches[0].CommandPath(), matches[0].Short)
	}
	var b strings.Builder
	b.WriteString(msg + "\n\nDid you mean one of these:")
	for _, c := range matches {
		fmt.Fprintf(&b, "\n\t%s  (%s)", c.CommandPath(), c.Short)
	}
	return b.String()
}

// nestedSuggestions returns the available commands anywhere in the tree whose
// name or alias equals word (only those, when any exist), else those within
// the root's suggestion distance of it, closest first. errorMessage calls it
// only when cobra matched no top-level name with that same distance, so the
// matches are nested ones.
func nestedSuggestions(root *cobra.Command, word string) []*cobra.Command {
	maxDist := root.SuggestionsMinimumDistance
	if maxDist <= 0 {
		maxDist = 2 // cobra's default
	}
	type match struct {
		cmd  *cobra.Command
		dist int
	}
	var found []match
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		for _, sub := range c.Commands() {
			if !sub.IsAvailableCommand() {
				continue
			}
			best := -1
			for _, name := range append([]string{sub.Name()}, sub.Aliases...) {
				if d := levenshtein(strings.ToLower(word), strings.ToLower(name)); d <= maxDist && (best < 0 || d < best) {
					best = d
				}
			}
			if best >= 0 {
				found = append(found, match{sub, best})
			}
			walk(sub)
		}
	}
	walk(root)
	sort.SliceStable(found, func(i, j int) bool {
		if found[i].dist != found[j].dist {
			return found[i].dist < found[j].dist
		}
		return found[i].cmd.CommandPath() < found[j].cmd.CommandPath()
	})
	// An exact name or alias is what the user meant; near misses are noise then.
	if len(found) > 0 && found[0].dist == 0 {
		exact := 0
		for exact < len(found) && found[exact].dist == 0 {
			exact++
		}
		found = found[:exact]
	}
	if len(found) > maxNestedSuggestions {
		found = found[:maxNestedSuggestions]
	}
	out := make([]*cobra.Command, len(found))
	for i, f := range found {
		out[i] = f.cmd
	}
	return out
}

// levenshtein is the edit distance between a and b (cobra's is unexported).
func levenshtein(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	prev := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur := make([]int, len(rb)+1)
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(rb)]
}
