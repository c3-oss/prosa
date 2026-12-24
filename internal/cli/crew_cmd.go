package cli

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
	"github.com/c3-oss/prosa/internal/cli/render"
	"github.com/c3-oss/prosa/internal/cli/rpc"
	"github.com/c3-oss/prosa/internal/runs"
)

func newCrewCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "crew",
		Short: "See and make the agents that work on cards",
		Long: "Your crew are the agents that you made: a name, what each one runs on, the most it may do,\n" +
			"what it is told, and its skills. They work on cards.\n\n" +
			"  prosa crew                                            everybody\n" +
			"  prosa crew new Rook --agent claude --freedom edit     a new one\n" +
			"  prosa crew show Rook                                  what it is told\n" +
			"  prosa cards assign 12 Rook --start                    let it work",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			crew, err := openCrew()
			if err != nil {
				return err
			}
			res, err := crew.ListAgents(rpc.ContextOrBackground(cmd.Context()), connect.NewRequest(&prosav1.ListAgentsRequest{}))
			if err != nil {
				return said(err)
			}
			return listCrew(os.Stdout, res.Msg.Agents)
		},
	}
	cmd.AddCommand(newCrewShowCmd(), newCrewNewCmd(), newCrewEditCmd(), newCrewRemoveCmd())
	return cmd
}

func listCrew(w io.Writer, list []*prosav1.Agent) error {
	if g.JSON {
		for _, a := range list {
			if err := printRunJSON(a); err != nil {
				return err
			}
		}
		return nil
	}
	if len(list) == 0 && IsInteractive() {
		fmt.Fprintln(w, "You have no agents yet. Make one: prosa crew new Rook --agent claude --freedom edit")
		return nil
	}
	rows := make([][]render.TableCell, 0, len(list))
	for _, a := range list {
		about, spent := a.About, fmt.Sprintf("%.2f", a.CostUsd)
		if IsInteractive() {
			spent = dollars(a.CostUsd)
			about = oneLine(about, max(20, TerminalWidth()-64))
		}
		rows = append(rows, []render.TableCell{
			{Text: a.Name, Style: render.StyleAgent},
			render.Cell(runsOn(a)), render.Cell(a.Freedom), render.Cell(fmt.Sprint(a.Working)),
			render.Cell(spent),
			{Text: inLine(about), Style: render.StyleMuted},
		})
	}
	return render.Table(w, []render.TableColumn{
		{Header: "name"}, {Header: "runs on"}, {Header: "may"}, {Header: "working", Right: true}, {Header: "spent", Right: true}, {Header: "what it is for"},
	}, rows, IsInteractive())
}

func runsOn(a *prosav1.Agent) string { return strings.TrimSpace(a.RunsOn + " " + a.Model) }

func getAgent(ctx context.Context, crew prosav1connect.AgentsServiceClient, name string, version int32) (*prosav1.GetAgentResponse, error) {
	res, err := crew.GetAgent(ctx, connect.NewRequest(&prosav1.GetAgentRequest{Id: name, Version: version}))
	if err != nil {
		return nil, said(err)
	}
	return res.Msg, nil
}

func newCrewShowCmd() *cobra.Command {
	var version int32
	cmd := &cobra.Command{
		Use:   "show <name>",
		Short: "See an agent, with what it is told",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			crew, err := openCrew()
			if err != nil {
				return err
			}
			got, err := getAgent(rpc.ContextOrBackground(cmd.Context()), crew, args[0], version)
			if err != nil {
				return err
			}
			if g.JSON {
				return printRunJSON(got.Agent)
			}
			writeAgent(os.Stdout, got)
			return nil
		},
	}
	cmd.Flags().Int32Var(&version, "version", 0, "how it was in an earlier version")
	return cmd
}

func writeAgent(w io.Writer, got *prosav1.GetAgentResponse) {
	a := got.Agent
	fmt.Fprintln(w, render.StyleHeader.Render(a.Name))
	tab := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	line := func(label, value string) {
		if value != "" {
			fmt.Fprintf(tab, "  %s\t%s\n", label, visible(inLine(value)))
		}
	}
	line("for", a.About)
	line("runs on", strings.TrimSpace(runsOn(a)+" "+a.Effort))
	line("profile", a.Profile)
	line("may", a.Freedom+", "+freedomOf(a.Freedom, a.RunsOn))
	line("skills", strings.Join(a.Skills, ", "))
	if a.Runs > 0 {
		line("so far", fmt.Sprintf("%s, %s", plural(int(a.Runs), "conversation", "conversations"), dollars(a.CostUsd)))
	}
	line("version", fmt.Sprintf("%d of %d, saved by %s, %s, %s", a.Version, len(got.Versions), a.MadeBy, a.MadeVia, a.CreatedAt.AsTime().Local().Format("Jan 02 15:04")))
	_ = tab.Flush()
	if a.Prompt != "" {
		fmt.Fprintf(w, "\n%s\n", visible(strings.TrimSpace(a.Prompt)))
	}
}

type crewFlags struct {
	name, model, effort, freedom, about, promptFile, face string
	skills                                                []string
	noSkills                                              bool
}

func (f *crewFlags) register(cmd *cobra.Command) {
	fl := cmd.Flags()
	fl.StringVar(&f.model, "model", "", "the model, as the agent calls it")
	fl.StringVar(&f.effort, "effort", "", "how hard it thinks, as the agent calls it")
	fl.StringVar(&f.freedom, "freedom", runs.Look, "the most it may do: look, edit or full")
	fl.StringVar(&f.about, "about", "", "what it is for, in one line that other agents read too")
	fl.StringVar(&f.promptFile, "prompt-file", "", "a file with what it is told, or - to read it from a pipe")
	fl.StringSliceVar(&f.skills, "skill", nil, "a skill that it has. Can be given more than once")
	fl.StringVar(&f.face, "face", "", "its drawing and color in the panel, such as fox/3")
}

// apply changes what was said and leaves the rest.
func (f *crewFlags) apply(cmd *cobra.Command, a *prosav1.Agent) error {
	set := cmd.Flags().Changed
	for name, to := range map[string]struct{ from, into *string }{
		"name": {&f.name, &a.Name}, "model": {&f.model, &a.Model}, "effort": {&f.effort, &a.Effort}, "freedom": {&f.freedom, &a.Freedom},
		"about": {&f.about, &a.About}, "face": {&f.face, &a.Face}, "profile": {&g.Profile, &a.Profile},
	} {
		if set(name) {
			*to.into = *to.from
		}
	}
	if set("agent") {
		a.RunsOn = g.Agent
	}
	if set("skill") {
		a.Skills = f.skills
	}
	if f.noSkills {
		a.Skills = nil
	}
	if f.promptFile == "" {
		return nil
	}
	var (
		body []byte
		err  error
	)
	if f.promptFile == "-" {
		body, err = io.ReadAll(io.LimitReader(os.Stdin, 1<<20))
	} else {
		body, err = os.ReadFile(f.promptFile)
	}
	a.Prompt = string(body)
	return err
}

func newCrewNewCmd() *cobra.Command {
	var f crewFlags
	cmd := &cobra.Command{
		Use:   "new <name>",
		Short: "Make an agent",
		Example: "  prosa crew new Rook --agent claude --freedom edit --about \"Builds things\" --prompt-file rook.md\n" +
			"  prosa crew new Wren --agent codex --about \"Reads what others built\" --skill review",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if g.Agent == "" {
				return errors.New("say what it runs on, with --agent claude, codex or grok")
			}
			crew, err := openCrew()
			if err != nil {
				return err
			}
			a := &prosav1.Agent{Name: args[0], Freedom: runs.Look, Face: faceFor(args[0])}
			if err := f.apply(cmd, a); err != nil {
				return err
			}
			res, err := crew.SaveAgent(rpc.ContextOrBackground(cmd.Context()), connect.NewRequest(&prosav1.SaveAgentRequest{Agent: a, RequestId: rand.Text()}))
			if err != nil {
				return said(err)
			}
			if g.JSON {
				return printRunJSON(res.Msg.Agent)
			}
			fmt.Fprintf(os.Stdout, "Made %s. It may %s: %s.\nAssign it a card: prosa cards assign <card> %s --start\n", a.Name, a.Freedom, freedomOf(a.Freedom, a.RunsOn), a.Name)
			return nil
		},
	}
	f.register(cmd)
	return cmd
}

// faces are drawings that the panel has. It has eight colors for each.
var faces = []string{"owl", "fox", "cat", "bear", "frog", "rabbit", "penguin", "octopus", "whale", "robot", "bee", "hedgehog"}

// faceFor gives a new agent a face, the same for the same name.
func faceFor(name string) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(strings.ToLower(name)))
	n := int(h.Sum32() % uint32(len(faces)*8))
	return fmt.Sprintf("%s/%d", faces[n/8], n%8+1)
}

func newCrewEditCmd() *cobra.Command {
	var f crewFlags
	cmd := &cobra.Command{
		Use:   "edit <name>",
		Short: "Change an agent",
		Long: "Changes what you name and leaves the rest. That makes a new version of the agent. A\n" +
			"conversation that goes on keeps the version it began with, and the next start by you takes\n" +
			"the new one.",
		Example: "  prosa crew edit Rook --model opus\n  prosa crew edit Rook --skill release-notes --skill review",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			changed := false
			for _, name := range []string{"name", "agent", "profile", "model", "effort", "freedom", "about", "prompt-file", "skill", "no-skills", "face"} {
				changed = changed || cmd.Flags().Changed(name)
			}
			if !changed {
				return errors.New("say what to change. The flags are in: prosa crew edit --help")
			}
			crew, err := openCrew()
			if err != nil {
				return err
			}
			ctx := rpc.ContextOrBackground(cmd.Context())
			got, err := getAgent(ctx, crew, args[0], 0)
			if err != nil {
				return err
			}
			a := got.Agent
			if err := f.apply(cmd, a); err != nil {
				return err
			}
			res, err := crew.SaveAgent(ctx, connect.NewRequest(&prosav1.SaveAgentRequest{Agent: a}))
			if err != nil {
				return said(err)
			}
			if g.JSON {
				return printRunJSON(res.Msg.Agent)
			}
			fmt.Fprintf(os.Stdout, "Saved. This is version %d of %s.\n", res.Msg.Agent.Version, res.Msg.Agent.Name)
			return nil
		},
	}
	f.register(cmd)
	cmd.Flags().StringVar(&f.name, "name", "", "a new name")
	cmd.Flags().BoolVar(&f.noSkills, "no-skills", false, "take all skills away")
	cmd.MarkFlagsMutuallyExclusive("skill", "no-skills")
	return cmd
}

func newCrewRemoveCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "remove <name>",
		Short: "Remove an agent. What it did stays on its cards",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			crew, err := openCrew()
			if err != nil {
				return err
			}
			ctx := rpc.ContextOrBackground(cmd.Context())
			got, err := getAgent(ctx, crew, args[0], 0)
			if err != nil {
				return err
			}
			if _, err := crew.RemoveAgent(ctx, connect.NewRequest(&prosav1.RemoveAgentRequest{Id: got.Agent.Id})); err != nil {
				return said(err)
			}
			if !g.JSON {
				fmt.Fprintf(os.Stdout, "Removed %s.\n", got.Agent.Name)
			}
			return nil
		},
	}
}
