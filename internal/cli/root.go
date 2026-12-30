// Package cli wires up the prosa CLI: cobra command tree, persistent
// flags, and the dispatcher for sub-commands. Rendering lives in
// internal/cli/render; long-running progress in internal/cli/spinner.
package cli

import (
	"errors"
	"fmt"
	"os"
	"slices"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
	"github.com/spf13/cobra"

	"github.com/c3-oss/prosa/internal/buildinfo"
	"github.com/c3-oss/prosa/internal/cli/render"
	"github.com/c3-oss/prosa/pkg/session"
)

// globalFlags is the persistent flag set inherited by every sub-command.
// --remote is persistent so `prosa --remote analytics usage` works; cobra
// rejects a local flag placed before its subcommand.
type globalFlags struct {
	Last    string
	Since   string
	Between string
	Project string
	Device  string
	Agent   string
	Profile string
	All     bool
	JSON    bool
	NoColor bool
	Limit   int
	Remote  bool

	// Timeline and search only.
	Branch      string
	PullRequest string
	T3          bool
}

var g globalFlags

func newRootCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "prosa",
		Short: "Unified history of AI agent sessions",
		Long: "prosa answers \"what did I work on?\" across AI coding agents.\n" +
			"Run it bare to print the session timeline for the current project\n" +
			"(last 7 days); every listing accepts the same window and scope flags.\n\n" +
			"Scripts and AI agents: `prosa help agents` says how to find and read sessions.",
		Example: `  prosa                          this project, the last 7 days
  prosa --all --last 30d         every project, the last 30 days
  prosa search sqlite index      find a session by what was said in it
  prosa show <id>                read it
  prosa show <id> --text         read it in a pipe, as plain text`,
		Args:                       rootArgs,
		SuggestionsMinimumDistance: 2,
		RunE:                       runNu,
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			if err := validateGlobals(cmd); err != nil {
				return err
			}
			applyGlobalFlags()
			return nil
		},
		SilenceUsage:  true,
		SilenceErrors: true,
		Version:       buildinfo.String(),
	}
	pf := cmd.PersistentFlags()
	pf.StringVar(&g.Last, "last", "7d", "rolling window length (e.g. 7d, 30d, 12h)")
	pf.StringVar(&g.Since, "since", "", "lower-bound date in UTC (YYYY-MM-DD)")
	pf.StringVar(&g.Between, "between", "", "closed UTC date range (YYYY-MM-DD..YYYY-MM-DD)")
	pf.StringVar(&g.Project, "project", "", "filter by project name, path or git remote (substring match)")
	pf.StringVar(&g.Device, "device", "", "filter by device name or id")
	pf.StringVar(&g.Agent, "agent", "", "filter by agent ("+registeredAgentHelp()+")")
	pf.StringVar(&g.Profile, "profile", "", "filter by profile name")
	pf.BoolVar(&g.All, "all", false, "show every project, ignoring the current-project auto-filter")
	pf.BoolVar(&g.JSON, "json", false, "print one JSON object per line instead of formatted output")
	pf.BoolVar(&g.NoColor, "no-color", false, "disable color output")
	addRefFlags(cmd)
	// Root-local so other subcommands don't advertise it; search treats it as
	// a fallback when --limit appears before the subcommand.
	cmd.Flags().IntVar(&g.Limit, "limit", 0, "cap timeline sessions returned (0 = no limit)")
	pf.BoolVar(&g.Remote, "remote", false, "query the prosa server instead of the local store")

	cmd.AddGroup(
		&cobra.Group{ID: groupStart, Title: "Getting started:"},
		&cobra.Group{ID: groupExplore, Title: "Explore your history:"},
		&cobra.Group{ID: groupSync, Title: "Import & sync:"},
		&cobra.Group{ID: groupServer, Title: "Remote server:"},
	)
	addGrouped(cmd, groupStart, newSetupCmd())
	addGrouped(cmd, groupExplore, newSearchCmd(), newShowCmd(), newAnalyticsCmd())
	addGrouped(cmd, groupSync, newSyncCmd(), newScheduleCmd(), newProfilesCmd(), newPruneCmd())
	addGrouped(cmd, groupServer, newLoginCmd(), newLogoutCmd(), newDevicesCmd())
	configureCompletionCmd(cmd)
	cmd.AddCommand(newAgentsTopic())
	cmd.SetFlagErrorFunc(func(cmd *cobra.Command, err error) error {
		return fmt.Errorf("%w; `%s --help` lists the flags", err, cmd.CommandPath())
	})
	styleHelp(cmd)
	return cmd
}

// rootArgs refuses a command that does not exist, and names the one that was meant.
func rootArgs(cmd *cobra.Command, args []string) error {
	if len(args) == 0 {
		return nil
	}
	name := args[0]
	hint := "`prosa --help` lists the commands"
	switch {
	case slices.Contains([]string{"list", "ls", "log", "timeline", "history", "recent"}, name):
		hint = "`prosa` without a command lists the sessions"
	case slices.Contains(validAnalyticsReports, name):
		hint = "did you mean `prosa analytics " + name + "`?"
	default:
		if found := cmd.SuggestionsFor(name); len(found) > 0 {
			hint = "did you mean `prosa " + found[0] + "`?"
		}
	}
	return fmt.Errorf("unknown command %q; %s", name, hint)
}

const (
	groupStart   = "start"
	groupExplore = "explore"
	groupSync    = "sync"
	groupServer  = "server"
)

func addRefFlags(cmd *cobra.Command) {
	cmd.Flags().BoolVar(&g.T3, "t3", false, "only sessions used by T3 Code on this device")
	cmd.Flags().StringVar(&g.Branch, "branch", "", "filter by recorded Git branch (exact name)")
	cmd.Flags().StringVar(&g.PullRequest, "pr", "", "filter by linked pull request (owner/repo#number)")
}

func addGrouped(root *cobra.Command, groupID string, cmds ...*cobra.Command) {
	for _, c := range cmds {
		c.GroupID = groupID
		root.AddCommand(c)
	}
}

func configureCompletionCmd(cmd *cobra.Command) {
	cmd.InitDefaultCompletionCmd()
	completion, _, err := cmd.Find([]string{"completion"})
	if err != nil || completion.Name() != "completion" {
		return
	}
	completion.ValidArgs = []string{"bash", "zsh", "fish", "powershell"}
	completion.Args = cobra.MatchAll(cobra.MaximumNArgs(1), cobra.OnlyValidArgs)
	completion.RunE = func(cmd *cobra.Command, _ []string) error {
		return cmd.Help()
	}
}

// validateGlobals rejects flag combinations that are contradictory (INTENT §5).
func validateGlobals(cmd *cobra.Command) error {
	if cmd.Flags().Changed("all") && cmd.Flags().Changed("project") {
		return errors.New("--all and --project are mutually exclusive")
	}
	if g.T3 && g.Remote {
		return errors.New("--t3 is only available for local history")
	}
	if cmd.Flags().Changed("branch") && !session.IsBranch(g.Branch) {
		return errors.New("--branch needs a Git branch name")
	}
	if cmd.Flags().Changed("pr") {
		g.PullRequest = session.PullRequestKey(g.PullRequest)
		if g.PullRequest == "" {
			return errors.New("--pr needs owner/repo#number")
		}
	}
	if err := validateAgentName(g.Agent); err != nil {
		return err
	}
	return nil
}

func applyGlobalFlags() {
	if g.NoColor {
		lipgloss.SetColorProfile(termenv.Ascii)
	}
}

// Execute is the entry point invoked by cmd/prosa/main.go. It returns the
// process exit code (0 on success, 1 on error).
func Execute() int {
	cmd := newRootCmd()
	if err := cmd.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, errorLabel(IsInteractive()), render.Visible(err.Error()))
		return 1
	}
	return 0
}

// Argument errors can occur before PersistentPreRunE applies --no-color.
func errorLabel(interactive bool) string {
	const label = "error:"
	if interactive && !g.NoColor {
		return render.StyleError.Bold(true).Render(label)
	}
	return label
}
