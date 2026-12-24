package cli

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/cli/render"
	"github.com/c3-oss/prosa/internal/cli/rpc"
	"github.com/c3-oss/prosa/internal/runner"
	"github.com/c3-oss/prosa/internal/runs"
)

func newRunnerCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "runner",
		Short: "Let prosa start agents on this machine",
		Long: "The runner lets you start and control the agents of this machine from the panel or from\n" +
			"another terminal. It is off until you turn it on, and it only works in folders you name.\n" +
			"It connects out to your prosa server and opens no port.\n\n" +
			"  prosa runner on ~/code      turn it on for the projects in ~/code\n" +
			"  prosa runner on --freedom edit\n" +
			"                              let agents change files there, and not only look\n" +
			"  prosa runner                see what this machine allows\n" +
			"  prosa runner log            see what was started, and by whom\n" +
			"  prosa runner off            turn it off",
		Args: cobra.NoArgs,
		RunE: runRunnerStatus,
	}
	cmd.AddCommand(newRunnerOnCmd(), newRunnerOffCmd(), newRunnerAllowCmd(), newRunnerDenyCmd(), newRunnerSkillsCmd(), newRunnerLogCmd(), newRunnerRunCmd())
	return cmd
}

type runnerFlags struct {
	freedom            string
	maxRunning         int
	runLimit, dayLimit float64
	fromDevices        bool
	agents             []string
}

func (f *runnerFlags) register(cmd *cobra.Command) {
	d := runner.DefaultConfig()
	cmd.Flags().StringVar(&f.freedom, "freedom", d.Freedom, "the most freedom a run may have here: look, edit or full")
	cmd.Flags().IntVar(&f.maxRunning, "max-running", d.MaxRunning, "how many agents may work at the same time")
	cmd.Flags().Float64Var(&f.runLimit, "run-limit", d.MaxCostRun, "the most dollars one start may spend (0 = no limit)")
	cmd.Flags().Float64Var(&f.dayLimit, "day-limit", d.MaxCostDay, "the most dollars this machine may spend in a day (0 = no limit)")
	cmd.Flags().BoolVar(&f.fromDevices, "from-devices", false, "also take runs that your other machines ask for, not only the panel")
	cmd.Flags().StringSliceVar(&f.agents, "agents", nil, "only allow these agents (claude, codex, grok)")
}

// apply changes only what was asked for, so that turning the runner on again
// keeps earlier choices.
func (f *runnerFlags) apply(cmd *cobra.Command, c *runner.Config) error {
	set := cmd.Flags().Changed
	if set("freedom") {
		if !runs.ValidFreedom(f.freedom) {
			return fmt.Errorf("--freedom is look, edit or full, not %q", f.freedom)
		}
		c.Freedom = f.freedom
	}
	if set("max-running") {
		if f.maxRunning < 1 {
			return errors.New("--max-running needs to be 1 or more")
		}
		c.MaxRunning = f.maxRunning
	}
	if f.runLimit < 0 || f.dayLimit < 0 {
		return errors.New("a limit is an amount of dollars, or 0 for none")
	}
	if set("run-limit") {
		c.MaxCostRun = f.runLimit
	}
	if set("day-limit") {
		c.MaxCostDay = f.dayLimit
	}
	if set("from-devices") {
		c.FromDevices = f.fromDevices
	}
	if set("agents") {
		c.Agents = nil
		for _, a := range f.agents {
			name := agentFromAlias(a)
			if err := validateAgentName(name); err != nil {
				return err
			}
			c.Agents = append(c.Agents, name)
		}
	}
	return nil
}

func addFolders(c *runner.Config, folders []string) error {
	for _, f := range folders {
		dir, err := runner.Folder(f)
		if err != nil {
			return err
		}
		if !slices.Contains(c.Folders, dir) {
			c.Folders = append(c.Folders, dir)
		}
	}
	return nil
}

func newRunnerOnCmd() *cobra.Command {
	var f runnerFlags
	cmd := &cobra.Command{
		Use:   "on [folder...]",
		Short: "Turn the runner on, and keep it on",
		Long: "Turns the runner on for the folders you name, and for the projects inside them. It stays\n" +
			"on after the machine starts again. Allowing a folder means that you trust what is in it.\n" +
			"Agents only look there, until you allow more with --freedom.",
		Example: "  prosa runner on ~/code\n  prosa runner on --freedom edit      agents may change files too\n  prosa runner on ~/code --day-limit 10",
		RunE: func(cmd *cobra.Command, args []string) error {
			if _, err := loggedIn(); err != nil {
				return err
			}
			c, err := runner.LoadConfig()
			if err != nil {
				return err
			}
			if err := addFolders(&c, args); err != nil {
				return err
			}
			if err := f.apply(cmd, &c); err != nil {
				return err
			}
			if len(c.Folders) == 0 {
				return errors.New("name the folder with your projects, like this: prosa runner on ~/code")
			}
			if err := c.Save(); err != nil {
				return err
			}
			binary, err := os.Executable()
			if err != nil {
				return err
			}
			if err := runner.Install(rpc.ContextOrBackground(cmd.Context()), binary); err != nil {
				return err
			}
			return runRunnerStatus(cmd, nil)
		},
	}
	f.register(cmd)
	return cmd
}

func newRunnerOffCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "off",
		Short: "Turn the runner off",
		Long:  "Turns the runner off and stops its agents. What they said is saved, and what you allowed is remembered.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			was, err := runner.Uninstall(rpc.ContextOrBackground(cmd.Context()))
			if err != nil {
				return err
			}
			dir, err := runner.Dir()
			if err != nil {
				return err
			}
			_, on := runner.ReadStatus(dir)
			for range 650 { // it ends its agents first
				if !on || !was {
					break
				}
				time.Sleep(100 * time.Millisecond)
				_, on = runner.ReadStatus(dir)
			}
			if on {
				return errors.New("a runner is still on, and agents can start. It was started by hand, so stop it where you started it")
			}
			if g.JSON {
				return runRunnerStatus(cmd, nil)
			}
			fmt.Fprintln(os.Stdout, "The runner is off. Prosa cannot start agents on this machine.")
			return nil
		},
	}
}

func newRunnerAllowCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "allow <folder>...",
		Short: "Open one more folder",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := runner.LoadConfig()
			if err != nil {
				return err
			}
			if err := addFolders(&c, args); err != nil {
				return err
			}
			if err := c.Save(); err != nil {
				return err
			}
			if g.JSON {
				return runRunnerStatus(cmd, nil)
			}
			fmt.Fprintln(os.Stdout, "Agents may work in:")
			for _, f := range c.Folders {
				fmt.Fprintln(os.Stdout, "  "+render.AbbreviateHome(f))
			}
			return nil
		},
	}
}

func newRunnerDenyCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "deny <folder>...",
		Short: "Close a folder again",
		Long:  "Closes a folder that you opened. An agent that works in it stops, and what it said is saved.",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := runner.LoadConfig()
			if err != nil {
				return err
			}
			left, err := closeFolders(&c, args)
			if err != nil {
				return err
			}
			if err := c.Save(); err != nil {
				return err
			}
			if g.JSON {
				if err := runRunnerStatus(cmd, nil); err != nil {
					return err
				}
			} else if left == "" {
				fmt.Fprintln(os.Stdout, "Closed. An agent that works there is stopped, and what it said is saved.")
			}
			if left != "" {
				return errors.New(left)
			}
			return nil
		},
	}
}

// closeFolders takes folders out of what is allowed. left says what is still
// open of them, because of another folder on the list.
func closeFolders(c *runner.Config, folders []string) (left string, err error) {
	var gone []string
	for _, a := range folders {
		dir := a
		if real, err := runner.Folder(a); err == nil {
			dir = real
		}
		at := slices.IndexFunc(c.Folders, func(f string) bool { return f == a || f == dir })
		if at < 0 {
			if i := slices.IndexFunc(c.Folders, func(f string) bool { return runs.Below(dir, f) }); i >= 0 {
				return "", fmt.Errorf("%s is open because %s is. Close that one: prosa runner deny %s", a, render.AbbreviateHome(c.Folders[i]), render.AbbreviateHome(c.Folders[i]))
			}
			return "", fmt.Errorf("%s is not open. See what is: prosa runner", a)
		}
		gone = append(gone, c.Folders[at])
		c.Folders = slices.Delete(c.Folders, at, at+1)
	}
	for _, dir := range gone {
		for _, f := range c.Folders {
			name, other := render.AbbreviateHome(dir), render.AbbreviateHome(f)
			switch {
			case runs.Below(dir, f):
				return fmt.Sprintf("agents may still work in %s, because %s is open. To close that too: prosa runner deny %s", name, other, other), nil
			case runs.Below(f, dir):
				return fmt.Sprintf("%s is closed, but agents may still work in %s. To close that too: prosa runner deny %s", name, other, other), nil
			}
		}
	}
	return "", nil
}

func newRunnerRunCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "run",
		Short: "Work here in this terminal until you stop it",
		Long:  "Runs the runner in this terminal. \"prosa runner on\" does the same in the background.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, stop := signal.NotifyContext(rpc.ContextOrBackground(cmd.Context()), os.Interrupt, syscall.SIGTERM)
			defer stop()
			a, err := loggedIn()
			if err != nil {
				return err
			}
			c, err := runner.LoadConfig()
			if err != nil {
				return err
			}
			if len(c.Folders) == 0 {
				return errors.New("no folder is open to agents yet. Open one: prosa runner allow ~/code")
			}
			log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
			imp, err := openRunImporter(ctx, log)
			if err != nil {
				return err
			}
			defer func() { _ = imp.Close() }()
			r, err := runner.New(runner.Options{Client: rpc.Runner(a.Server, a.Token), Server: rpc.NormalizeServerURL(a.Server), Import: imp.Import, Log: log})
			if err != nil {
				return err
			}
			fmt.Fprintf(os.Stderr, "The runner is on for %s. Press Ctrl+C to turn it off.\n", a.Server)
			return r.Run(ctx)
		},
	}
}

func newRunnerLogCmd() *cobra.Command {
	var most int
	cmd := &cobra.Command{
		Use:   "log",
		Short: "Show what was started here, and by whom",
		Long:  "Shows the record that this machine keeps for itself. The server cannot change it.",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			dir, err := runner.Dir()
			if err != nil {
				return err
			}
			entries, err := runner.ReadLog(dir, most)
			if err != nil {
				return err
			}
			if g.JSON {
				enc := json.NewEncoder(os.Stdout)
				for _, e := range entries {
					if err := enc.Encode(e); err != nil {
						return err
					}
				}
				return nil
			}
			if len(entries) == 0 {
				fmt.Fprintln(os.Stdout, "Nothing was started here yet.")
				return nil
			}
			w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
			for _, e := range entries {
				who := e.By
				if e.Via != "" {
					who += " (" + e.Via + ")"
				}
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", e.At.Local().Format("Jan 02 15:04"), cmp.Or(e.Run, e.Card), e.Event, who, oneLine(e.Text, 70))
			}
			return w.Flush()
		},
	}
	cmd.Flags().IntVar(&most, "limit", 50, "how many lines")
	return cmd
}

type runnerStatusJSON struct {
	On      bool                    `json:"on"`
	Stays   bool                    `json:"stays_on"`
	Problem string                  `json:"problem,omitempty"`
	Config  runner.Config           `json:"allows"`
	Agents  []*prosav1.MachineAgent `json:"agents"`
}

func runRunnerStatus(cmd *cobra.Command, _ []string) error {
	ctx := rpc.ContextOrBackground(cmd.Context())
	c, err := runner.LoadConfig()
	if err != nil {
		return err
	}
	dir, err := runner.Dir()
	if err != nil {
		return err
	}
	var installed bool
	if path, err := runner.ServicePath(); err == nil {
		_, err = os.Stat(path)
		installed = err == nil
	}
	st, on := runner.ReadStatus(dir)
	for range 20 { // it was turned on a moment ago
		if on || !installed {
			break
		}
		time.Sleep(100 * time.Millisecond)
		st, on = runner.ReadStatus(dir)
	}
	agents := runner.FindAgents(ctx, c, st, on)
	if g.JSON {
		return json.NewEncoder(os.Stdout).Encode(runnerStatusJSON{On: on, Stays: installed, Problem: st.Problem, Config: c, Agents: agents})
	}
	printRunner(os.Stdout, c, st, on, agents)
	return nil
}

func printRunner(w io.Writer, c runner.Config, st runner.Status, on bool, agents []*prosav1.MachineAgent) {
	ok, off := render.StyleSuccess.Render("✓"), render.StyleMuted.Render("·")
	if !on {
		fmt.Fprintf(w, "%s The runner is off. Prosa cannot start agents on this machine.\n", off)
		if len(c.Folders) == 0 {
			fmt.Fprintln(w, "\nTurn it on for the folder with your projects:\n  prosa runner on ~/code")
			return
		}
	} else if st.Problem != "" {
		fmt.Fprintf(w, "%s The runner is on, but: %s\n", render.StyleWarning.Render("!"), st.Problem)
	} else {
		fmt.Fprintf(w, "%s The runner is on. Start something under Agents in the panel, or here: prosa run \"…\"\n", ok)
	}
	fmt.Fprintln(w, "\nAgents")
	if len(agents) == 0 {
		fmt.Fprintln(w, "  None found. Install Claude Code, Codex or Grok Build.")
		if on {
			fmt.Fprintln(w, "  If one works in this terminal, the runner looks somewhere else. Turn it on again from here: prosa runner on")
		}
	}
	for _, a := range agents {
		if a.Problem != "" {
			fmt.Fprintf(w, "  %s %s\n", render.StyleWarning.Render("!"), a.Problem)
			continue
		}
		fmt.Fprintf(w, "  %s %s %s\n", ok, a.Name, render.StyleMuted.Render(a.Version))
	}
	fmt.Fprintln(w, "\nFolders")
	for _, f := range c.Folders {
		fmt.Fprintln(w, "  "+render.AbbreviateHome(f))
	}
	fmt.Fprintln(w, "\nLimits")
	fmt.Fprintf(w, "  freedom   up to %s, %s\n", c.Freedom, freedomOf(c.Freedom, ""))
	if c.Freedom == runs.Look {
		fmt.Fprintln(w, "            To let agents change files here: prosa runner on --freedom edit")
	}
	fmt.Fprintf(w, "  at once   %d\n", c.MaxRunning)
	fmt.Fprintf(w, "  spending  %s a start, %s a day\n", dollarsOrNone(c.MaxCostRun), dollarsOrNone(c.MaxCostDay))
	from := "the panel and this machine"
	if c.FromDevices {
		from = "the panel and all your machines"
	}
	fmt.Fprintf(w, "  from      %s\n", from)
}

// freedomOf says what a freedom means for an agent, or for all when none is named.
func freedomOf(freedom, agent string) string {
	switch {
	case freedom == runs.Look:
		return "reads and answers, changes nothing"
	case freedom == runs.Full:
		return "never asks"
	case agent == "":
		return "changes files. Claude Code asks before commands, others run them in their sandbox"
	case agent == "claude-code":
		return "changes files, asks before commands"
	}
	return "changes files, runs commands in its sandbox without asking"
}

func dollarsOrNone(v float64) string {
	if v <= 0 {
		return "no limit"
	}
	return fmt.Sprintf("$%.2f", v)
}

func oneLine(s string, most int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > most {
		return string(r[:most-1]) + "…"
	}
	return s
}

// agentFromAlias takes the short names that people type.
func agentFromAlias(name string) string {
	switch strings.ToLower(name) {
	case "claude":
		return "claude-code"
	case "grok":
		return "grok-build"
	}
	return name
}
