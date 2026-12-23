package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
	"github.com/c3-oss/prosa/internal/cli/render"
	"github.com/c3-oss/prosa/internal/cli/rpc"
	"github.com/c3-oss/prosa/internal/projectid"
	"github.com/c3-oss/prosa/internal/runs"
)

type runFlags struct {
	on, in, model, effort, freedom string
	limit                          float64
	limitSet                       bool
	inPlace, later, detach         bool
	goOn, with                     string
}

func newRunCmd() *cobra.Command {
	var f runFlags
	cmd := &cobra.Command{
		Use:   "run <what to do>",
		Short: "Start an agent and watch it work",
		Long: "Starts an agent on this machine, or on another one that takes runs, and shows the\n" +
			"conversation. Ctrl+C stops the watching and not the agent. The same run is on the Agents\n" +
			"page of the panel, so you can go on from your phone.\n\n" +
			"An agent only looks, until you give it more freedom:\n" +
			"  look   reads and answers, changes nothing\n" +
			"  edit   changes files. Claude Code asks before commands. Codex and Grok Build do not\n" +
			"         ask, and run them in their own sandbox\n" +
			"  full   never asks, where the machine allows it\n\n" +
			"In a git project, an agent that edits works in a copy, unless you say --in-place.\n" +
			"Anywhere else it works right in the folder.",
		Example: "  prosa run \"why does the login test fail?\"\n" +
			"  prosa run --freedom edit \"fix the login test\"\n" +
			"  prosa run --on workshop --in dungeon --agent codex \"explain the save format\"\n" +
			"  git diff | prosa run \"review this\" -",
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			prompt, err := promptFrom(args, os.Stdin)
			if err != nil {
				return err
			}
			f.limitSet = cmd.Flags().Changed("limit")
			return startRun(rpc.ContextOrBackground(cmd.Context()), f, prompt)
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&f.on, "on", "", "the machine to run on (this one, when it takes runs)")
	fl.StringVar(&f.in, "in", "", "the project or folder to work in (where you are now)")
	fl.StringVar(&f.model, "model", "", "the model, as the agent calls it")
	fl.StringVar(&f.effort, "effort", "", "how hard it thinks, as the agent calls it")
	fl.StringVar(&f.freedom, "freedom", runs.Look, "what it may do: look, edit or full")
	fl.Float64Var(&f.limit, "limit", 0, "stop when it has spent this many dollars")
	fl.BoolVar(&f.inPlace, "in-place", false, "work right in the project, without a copy")
	fl.BoolVar(&f.later, "later", false, "save it and start it another time")
	fl.BoolVarP(&f.detach, "detach", "d", false, "do not watch")
	fl.StringVar(&f.goOn, "continue", "", "go on in this `session`, on the machine where it is")
	fl.StringVar(&f.with, "with", "", "tell the agent what was said in this `session`")
	return cmd
}

// promptFrom joins what was typed. A "-" at its end stands for what comes
// through a pipe.
func promptFrom(args []string, in io.Reader) (string, error) {
	piped := len(args) > 0 && args[len(args)-1] == "-"
	if piped {
		args = args[:len(args)-1]
	}
	prompt := strings.TrimSpace(strings.Join(args, " "))
	if piped {
		body, err := io.ReadAll(io.LimitReader(in, 1<<20))
		if err != nil {
			return "", err
		}
		prompt = strings.TrimSpace(prompt + "\n\n" + strings.TrimSpace(string(body)))
	}
	if prompt == "" {
		return "", errors.New("say what the agent should do, like this: prosa run \"why does the login test fail?\"")
	}
	return prompt, nil
}

// remote is a connection to the server as this machine.
type remoteRuns struct {
	runs     prosav1connect.RunsServiceClient
	sessions prosav1connect.SessionsServiceClient
	device   string
}

func openRuns() (*remoteRuns, error) {
	a, err := loggedIn()
	if err != nil {
		return nil, err
	}
	return &remoteRuns{runs: rpc.Runs(a.Server, a.Token), sessions: rpc.Sessions(a.Server, a.Token), device: a.DeviceID}, nil
}

// said takes the words of the server out of their wrapping.
func said(err error) error {
	var ce *connect.Error
	if !errors.As(err, &ce) {
		return err
	}
	switch ce.Code() {
	case connect.CodeUnavailable:
		return fmt.Errorf("the prosa server does not answer: %s", ce.Message())
	case connect.CodeUnimplemented:
		return errors.New("this prosa server is too old to start agents. Update it first")
	}
	return errors.New(ce.Message())
}

func startRun(ctx context.Context, f runFlags, prompt string) error {
	if f.limit < 0 || f.limitSet && f.limit == 0 {
		return errors.New("--limit is an amount of dollars, such as 2.50")
	}
	r, err := openRuns()
	if err != nil {
		return err
	}
	resp, err := r.runs.ListMachines(ctx, connect.NewRequest(&prosav1.ListMachinesRequest{}))
	if err != nil {
		return said(err)
	}
	req := &prosav1.CreateRunRequest{
		Prompt: prompt, Agent: g.Agent, Profile: g.Profile, Model: f.model, Effort: f.effort, Freedom: f.freedom, LimitUsd: f.limit,
		InPlace: f.inPlace, SaveOnly: f.later, ResumeSessionId: f.goOn, ContextSessionId: f.with, RequestId: rand.Text(),
	}
	if f.goOn != "" {
		if f.on != "" || f.in != "" || g.Agent != "" || g.Profile != "" {
			return errors.New("--continue goes on where the session is, with its agent and profile. Use --with to take what was said somewhere else")
		}
		got, err := r.sessions.Get(ctx, connect.NewRequest(&prosav1.GetRequest{Id: f.goOn, TurnLimit: 1}))
		if err != nil {
			return said(err)
		}
		s := got.Msg.Session
		req.DeviceId, req.Folder, req.Agent, req.Profile = s.DeviceId, s.ProjectPath, s.Agent, ""
	} else {
		m, err := pickMachine(resp.Msg.Machines, f.on, r.device)
		if err != nil {
			return err
		}
		cwd, err := os.Getwd()
		if err != nil {
			return err
		}
		if req.Folder, err = pickFolder(m, f.in, cwd, m.DeviceId == r.device); err != nil {
			return err
		}
		req.DeviceId = m.DeviceId
		if req.Agent == "" {
			req.Agent = firstReady(m)
		}
	}
	made, err := r.runs.CreateRun(ctx, connect.NewRequest(req))
	if connect.CodeOf(err) == connect.CodeAlreadyExists {
		return fmt.Errorf("%w. To start a new conversation that knows this one, use --with", said(err))
	}
	if err != nil {
		return said(err)
	}
	run := made.Msg.Run
	switch {
	case g.JSON && (f.later || f.detach):
		return printRunJSON(run)
	case f.later:
		fmt.Fprintf(os.Stdout, "Saved. Start it with: prosa runs start %s\n", run.Id)
		return nil
	case f.detach:
		fmt.Fprintf(os.Stdout, "Started %s. Watch it with: prosa runs watch %s\n", run.Id, run.Id)
		return nil
	}
	return r.watch(ctx, run.Id, false, opening)
}

func pickMachine(machines []*prosav1.Machine, want, here string) (*prosav1.Machine, error) {
	if len(machines) == 0 {
		return nil, errors.New("no machine takes runs yet. Turn it on here with: prosa runner on ~/code")
	}
	var found []*prosav1.Machine
	names := make([]string, 0, len(machines))
	for _, m := range machines {
		names = append(names, m.Name)
		if want == "" && m.DeviceId == here || want != "" && (strings.EqualFold(m.Name, want) || strings.HasPrefix(m.DeviceId, want)) {
			found = append(found, m)
		}
	}
	switch {
	case len(found) == 1:
		return found[0], nil
	case len(found) > 1:
		return nil, fmt.Errorf("more than one machine is called %s. Use its ID, from: prosa runs machines", want)
	case want == "":
		return nil, fmt.Errorf("this machine takes no runs. Turn it on with: prosa runner on ~/code, or choose another with --on: %s", strings.Join(names, ", "))
	}
	return nil, fmt.Errorf("no machine called %s takes runs. There is: %s", want, strings.Join(names, ", "))
}

// pickFolder finds the project on the machine: by path here, elsewhere by
// name or because it is the same repository as this one.
func pickFolder(m *prosav1.Machine, want, cwd string, here bool) (string, error) {
	if here {
		dir := cwd
		if want != "" {
			dir = want
			if !filepath.IsAbs(dir) {
				dir = filepath.Join(cwd, dir)
			}
		}
		if _, err := os.Stat(dir); err == nil {
			if real, err := filepath.EvalSymlinks(dir); err == nil {
				dir = real
			}
			if !isOpen(m, dir) {
				return "", fmt.Errorf("agents may not work in %s. To open it: prosa runner allow %s", render.AbbreviateHome(dir), render.AbbreviateHome(dir))
			}
			return dir, nil
		}
	}
	if path.IsAbs(want) {
		return want, nil
	}
	var found, names []string
	remote := ""
	if want == "" {
		if id := projectid.Resolve(cwd); id.Remote != nil {
			remote = *id.Remote
		}
	}
	for _, f := range m.Folders {
		names = append(names, f.Name)
		if want != "" && (f.Name == want || strings.HasSuffix(f.Path, "/"+want)) || remote != "" && f.Remote == remote {
			found = append(found, f.Path)
		}
	}
	switch {
	case len(found) == 1:
		return found[0], nil
	case len(found) > 1:
		return "", fmt.Errorf("more than one folder on %s fits. Use its path: %s", m.Name, strings.Join(found, ", "))
	case want == "":
		return "", fmt.Errorf("say which project on %s with --in: %s", m.Name, strings.Join(names, ", "))
	}
	return "", fmt.Errorf("%s has no project called %s that agents may work in. There is: %s", m.Name, want, strings.Join(names, ", "))
}

func isOpen(m *prosav1.Machine, dir string) bool {
	for _, f := range m.Folders {
		if runs.Below(dir, f.Path) {
			return true
		}
	}
	return false
}

func firstReady(m *prosav1.Machine) string {
	for _, a := range m.Agents {
		if a.Problem == "" {
			return a.Name
		}
	}
	if len(m.Agents) > 0 {
		return m.Agents[0].Name // the server says what is wrong with it
	}
	return ""
}

// printRunJSON writes one line, with the names of the API.
func printRunJSON(m proto.Message) error {
	body, err := protojson.MarshalOptions{UseProtoNames: true, EmitDefaultValues: true}.Marshal(m)
	if err != nil {
		return err
	}
	var line bytes.Buffer
	if err := json.Compact(&line, body); err != nil {
		return err
	}
	line.WriteByte('\n')
	_, err = line.WriteTo(os.Stdout)
	return err
}

// --- prosa runs ------------------------------------------------------------------

func newRunsCmd() *cobra.Command {
	var most int32
	var needs bool
	cmd := &cobra.Command{
		Use:   "runs [id]",
		Short: "See and steer the agents that you started",
		Long: "Lists what runs, what waits and what is done, on all your machines.\n\n" +
			"  prosa runs                  the last runs\n" +
			"  prosa runs <id>             how one stands\n" +
			"  prosa runs watch <id>       follow one\n" +
			"  prosa runs answer <id> yes  answer what it asks\n" +
			"  prosa runs diff <id>        see what it changed\n" +
			"  prosa runs keep <id>        bring that into the project",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := rpc.ContextOrBackground(cmd.Context())
			r, err := openRuns()
			if err != nil {
				return err
			}
			if len(args) == 1 {
				return r.show(ctx, args[0])
			}
			if most < 1 || most > 1000 {
				return errors.New("--limit goes from 1 to 1000")
			}
			return r.list(ctx, &prosav1.ListRunsRequest{Limit: most, NeedsYou: needs})
		},
	}
	cmd.Flags().Int32Var(&most, "limit", 20, "how many runs")
	cmd.Flags().BoolVar(&needs, "needs-you", false, "only the runs that wait for you")
	cmd.AddCommand(
		newRunsWatchCmd(), newRunsReplyCmd(), newRunsAnswerCmd(), newRunsDiffCmd(), newRunsMachinesCmd(),
		newRunsControlCmd("start", "Start a run that you saved for later", "Started. Watch it with: prosa runs watch %s"),
		newRunsControlCmd("stop", "Stop an agent", "Stopping. What it said is saved."),
		newRunsControlCmd("keep", "Bring what a run changed into the project", ""),
		newRunsControlCmd("branch", "Leave what a run changed on its branch", ""),
		newRunsControlCmd("discard", "Throw away what a run changed", ""),
		newRunsControlCmd("delete", "Delete a run that never started", "Deleted."),
	)
	return cmd
}

func (r *remoteRuns) names(ctx context.Context) map[string]*prosav1.Machine {
	out := map[string]*prosav1.Machine{}
	resp, err := r.runs.ListMachines(ctx, connect.NewRequest(&prosav1.ListMachinesRequest{}))
	if err != nil {
		return out
	}
	for _, m := range resp.Msg.Machines {
		out[m.DeviceId] = m
	}
	return out
}

func (r *remoteRuns) list(ctx context.Context, req *prosav1.ListRunsRequest) error {
	resp, err := r.runs.ListRuns(ctx, connect.NewRequest(req))
	if err != nil {
		return said(err)
	}
	if g.JSON {
		for _, run := range resp.Msg.Runs {
			if err := printRunJSON(run); err != nil {
				return err
			}
		}
		return nil
	}
	if len(resp.Msg.Runs) == 0 {
		if req.NeedsYou {
			fmt.Fprintln(os.Stdout, "Nothing needs you.")
		} else {
			fmt.Fprintln(os.Stdout, "Nothing was started yet. Try: prosa run \"what is this project about?\"")
		}
		return nil
	}
	writeRuns(os.Stdout, resp.Msg.Runs, r.names(ctx), TerminalWidth(), time.Now())
	return nil
}

// writeRuns prints a run on each line. The agent and the machine come in when
// there is room for them.
func writeRuns(w io.Writer, list []*prosav1.Run, machines map[string]*prosav1.Machine, width int, now time.Time) {
	type cell struct {
		text  string
		style func(...string) string
	}
	rows := make([][]cell, 0, len(list))
	var wide []int
	for _, run := range list {
		row := []cell{{run.Id, render.StyleAccent.Render}, {runState(run), stateStyle(run)}, {projectOf(run), render.StyleProject.Render}}
		if width >= 110 {
			name := run.DeviceId
			if m := machines[run.DeviceId]; m != nil {
				name = m.Name
			}
			row = append(row, cell{run.Agent, render.StyleAgent.Render}, cell{name, render.StyleDevice.Render})
		}
		row = append(row, cell{ago(now.Sub(run.UpdatedAt.AsTime())), render.StyleMuted.Render})
		if wide == nil {
			wide = make([]int, len(row))
		}
		for i := range row {
			row[i].text = oneLine(row[i].text, 24)
			wide[i] = max(wide[i], len([]rune(row[i].text)))
		}
		rows = append(rows, row)
	}
	room := width
	for _, n := range wide {
		room -= n + 2
	}
	for i, row := range rows {
		var b strings.Builder
		for c, one := range row {
			b.WriteString(one.style(one.text) + strings.Repeat(" ", wide[c]-len([]rune(one.text))+2))
		}
		fmt.Fprintln(w, b.String()+oneLine(list[i].Title, max(room, 20)))
	}
}

func ago(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	}
	return fmt.Sprintf("%dd ago", int(d.Hours()/24))
}

func projectOf(run *prosav1.Run) string {
	if run.ProjectRemote != "" {
		return strings.TrimSuffix(path.Base(run.ProjectRemote), ".git")
	}
	return path.Base(run.Folder)
}

// runState is how a run stands, in the words that the panel uses.
func runState(run *prosav1.Run) string {
	switch run.State {
	case runs.Queued:
		return "up next"
	case runs.Running:
		return "working"
	case runs.Waiting:
		return "needs you"
	case runs.Interrupted:
		return "cut off"
	}
	if run.State != runs.Saved && run.Review == runs.ReviewOpen {
		return "to review"
	}
	return run.State
}

func stateStyle(run *prosav1.Run) func(...string) string {
	switch {
	case runs.NeedsYou(run.State, run.Review):
		return render.StyleActive.Render
	case run.State == runs.Failed || run.State == runs.Interrupted:
		return render.StyleError.Render
	case run.State == runs.Running:
		return render.StyleSuccess.Render
	}
	return render.StyleMuted.Render
}

func (r *remoteRuns) get(ctx context.Context, id string, changes bool) (*prosav1.GetRunResponse, error) {
	resp, err := r.runs.GetRun(ctx, connect.NewRequest(&prosav1.GetRunRequest{Id: id, WithChanges: changes, MarkSeen: true}))
	if err != nil {
		return nil, said(err)
	}
	return resp.Msg, nil
}

func (r *remoteRuns) show(ctx context.Context, id string) error {
	got, err := r.get(ctx, id, false)
	if err != nil {
		return err
	}
	if g.JSON {
		return printRunJSON(got)
	}
	run := got.Run
	name := run.DeviceId
	if m := r.names(ctx)[run.DeviceId]; m != nil {
		name = m.Name
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(os.Stdout, render.StyleHeader.Render(run.Title))
	line := func(label, value string) {
		if value != "" {
			fmt.Fprintf(w, "  %s\t%s\n", label, value)
		}
	}
	line("run", run.Id+", "+runState(run))
	line("agent", strings.TrimSpace(run.Agent+" "+run.Model)+" on "+name)
	line("folder", run.Folder)
	line("may", run.Freedom+", "+freedomOf(run.Freedom, run.Agent))
	if run.CostUsd > 0 {
		line("spent", dollars(run.CostUsd))
	}
	line("session", run.SessionId)
	for _, m := range got.Messages {
		line("asked", m.CreatedAt.AsTime().Local().Format("Jan 02 15:04")+" by "+m.AskedBy+": "+oneLine(m.Body, 60))
	}
	if err := w.Flush(); err != nil {
		return err
	}
	sayHow(os.Stdout, run)
	return nil
}

func newRunsWatchCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "watch <id>",
		Short: "Follow a run until it is done",
		Long:  "Shows the conversation from the last thing that was asked. Ctrl+C stops the watching and not the agent.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			r, err := openRuns()
			if err != nil {
				return err
			}
			return r.watch(rpc.ContextOrBackground(cmd.Context()), args[0], true, 0)
		},
	}
}

func newRunsReplyCmd() *cobra.Command {
	var freedom string
	var detach bool
	cmd := &cobra.Command{
		Use:     "reply <id> <what to do next>",
		Short:   "Ask for more in the same conversation",
		Example: "  prosa runs reply 7kd2 \"now add a test for it\"",
		Args:    cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := rpc.ContextOrBackground(cmd.Context())
			prompt, err := promptFrom(args[1:], os.Stdin)
			if err != nil {
				return err
			}
			r, err := openRuns()
			if err != nil {
				return err
			}
			resp, err := r.runs.ReplyToRun(ctx, connect.NewRequest(&prosav1.ReplyToRunRequest{Id: args[0], Body: prompt, Freedom: freedom, RequestId: rand.Text()}))
			if err != nil {
				return said(err)
			}
			if detach {
				if g.JSON {
					return printRunJSON(resp.Msg.Run)
				}
				fmt.Fprintf(os.Stdout, "Sent. Watch it with: prosa runs watch %s\n", resp.Msg.Run.Id)
				return nil
			}
			return r.watch(ctx, resp.Msg.Run.Id, false, resp.Msg.MessageId)
		},
	}
	cmd.Flags().StringVar(&freedom, "freedom", "", "what it may do: look, edit or full (as before, but full only when you say so)")
	cmd.Flags().BoolVarP(&detach, "detach", "d", false, "do not watch")
	return cmd
}

func newRunsAnswerCmd() *cobra.Command {
	var question string
	cmd := &cobra.Command{
		Use:   "answer <id> <yes|always|no|your words>",
		Short: "Answer what an agent asks",
		Long: "Answers the question that a run waits on.\n\n" +
			"For a permission, \"yes\" allows it once, \"always\" allows the same until the run ends, and\n" +
			"\"no\" refuses it. Anything else refuses it too and tells the agent why. For a choice, give\n" +
			"the number or the name of an option, or your own words. More questions take more answers.\n\n" +
			"With --question the answer is only for the question you saw, and not for one that came since.",
		Args: cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := rpc.ContextOrBackground(cmd.Context())
			r, err := openRuns()
			if err != nil {
				return err
			}
			got, err := r.get(ctx, args[0], false)
			if err != nil {
				return err
			}
			if got.Run.Question == nil {
				return errors.New("this run asks nothing right now")
			}
			if q := got.Run.Question; question != "" && question != q.Id {
				return fmt.Errorf("that question has been answered already. Now it asks: %s", oneLine(q.Title, 80))
			}
			run, err := r.answer(ctx, got.Run, args[1:])
			if err != nil {
				return err
			}
			if g.JSON {
				return printRunJSON(run)
			}
			fmt.Fprintf(os.Stdout, "Answered: %s\nWatch it with: prosa runs watch %s\n", oneLine(got.Run.Question.Title, 80), got.Run.Id)
			return nil
		},
	}
	cmd.Flags().StringVar(&question, "question", "", "only answer this `question`, by its ID")
	return cmd
}

func newRunsDiffCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "diff <id>",
		Short: "Show what a run changed",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			r, err := openRuns()
			if err != nil {
				return err
			}
			got, err := r.get(rpc.ContextOrBackground(cmd.Context()), args[0], true)
			if err != nil {
				return err
			}
			if g.JSON {
				for _, c := range got.Changes {
					if err := printRunJSON(c); err != nil {
						return err
					}
				}
				return nil
			}
			if len(got.Changes) == 0 {
				fmt.Fprintln(os.Stdout, "This run changed nothing.")
				return nil
			}
			writeDiff(os.Stdout, got.Changes)
			sayHow(os.Stderr, got.Run)
			return nil
		},
	}
}

func writeDiff(w io.Writer, changes []*prosav1.RunChange) {
	for _, c := range changes {
		from, to := "a/"+c.Path, "b/"+c.Path
		switch c.Kind {
		case "added":
			from = "/dev/null"
		case "removed":
			to = "/dev/null"
		case "renamed":
			from = "a/" + c.OldPath
		}
		fmt.Fprintf(w, "%s\n%s\n", render.StyleHeader.Render("--- "+from), render.StyleHeader.Render("+++ "+to))
		if c.LeftOut != "" {
			fmt.Fprintf(w, "(%s, not shown)\n", map[string]string{"binary": "not text", "large": "too long"}[c.LeftOut])
		}
		for line := range strings.Lines(c.Patch) {
			line = strings.TrimRight(line, "\n")
			switch {
			case strings.HasPrefix(line, "+"):
				line = render.StyleSuccess.Render(line)
			case strings.HasPrefix(line, "-"):
				line = render.StyleError.Render(line)
			case strings.HasPrefix(line, "@@"):
				line = render.StyleMuted.Render(line)
			}
			fmt.Fprintln(w, line)
		}
	}
}

func newRunsMachinesCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "machines",
		Short: "List the machines that take runs",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			r, err := openRuns()
			if err != nil {
				return err
			}
			resp, err := r.runs.ListMachines(rpc.ContextOrBackground(cmd.Context()), connect.NewRequest(&prosav1.ListMachinesRequest{}))
			if err != nil {
				return said(err)
			}
			if g.JSON {
				for _, m := range resp.Msg.Machines {
					if err := printRunJSON(m); err != nil {
						return err
					}
				}
				return nil
			}
			if len(resp.Msg.Machines) == 0 {
				fmt.Fprintln(os.Stdout, "No machine takes runs yet. Turn it on here with: prosa runner on ~/code")
				return nil
			}
			w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
			for _, m := range resp.Msg.Machines {
				state := "on"
				if !m.Online {
					state = "away since " + m.LastSeen.AsTime().Local().Format("Jan 02 15:04")
				}
				var agents []string
				for _, a := range m.Agents {
					if a.Problem == "" {
						agents = append(agents, a.Name)
					}
				}
				fmt.Fprintf(w, "%s\t%s\t%s\tup to %s\t%s\n", m.Name, m.DeviceId, state, m.MaxFreedom, strings.Join(agents, ", "))
			}
			return w.Flush()
		},
	}
}

func newRunsControlCmd(action, short, done string) *cobra.Command {
	return &cobra.Command{
		Use:   action + " <id>",
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := rpc.ContextOrBackground(cmd.Context())
			r, err := openRuns()
			if err != nil {
				return err
			}
			resp, err := r.runs.ControlRun(ctx, connect.NewRequest(&prosav1.ControlRunRequest{Id: args[0], Action: action}))
			if err != nil {
				return said(err)
			}
			run := resp.Msg.Run
			if done == "" { // the machine does this, and may find that it cannot
				if run, err = r.settled(ctx, run.Id); err != nil {
					return err
				}
			}
			var failed error
			if done == "" && run.Activity == "" && run.Review == runs.ReviewOpen {
				failed = errors.New(orWords(run.Error, "this did not work. Try it again"))
			}
			switch {
			case g.JSON:
				if run != nil {
					if err := printRunJSON(run); err != nil {
						return err
					}
				}
				return failed
			case failed != nil:
				return failed
			case strings.Contains(done, "%s"):
				fmt.Fprintf(os.Stdout, done+"\n", run.Id)
			case done != "":
				fmt.Fprintln(os.Stdout, done)
			case run.Review == runs.ReviewKept:
				fmt.Fprintf(os.Stdout, "Kept. The changes are in %s.\n", render.AbbreviateHome(run.Folder))
			case run.Review == runs.ReviewBranched:
				fmt.Fprintf(os.Stdout, "The changes are on the branch %s.\n", run.Branch)
			case run.Review == runs.ReviewDiscarded:
				fmt.Fprintln(os.Stdout, "Thrown away.")
			default:
				fmt.Fprintln(os.Stdout, "The machine is away. It does this when it is back.")
			}
			return nil
		},
	}
}

// settled waits a while for the machine to do what was decided.
func (r *remoteRuns) settled(ctx context.Context, id string) (*prosav1.Run, error) {
	for try := 0; ; try++ {
		got, err := r.get(ctx, id, false)
		if err != nil {
			return nil, err
		}
		if got.Run.Activity == "" || try >= 50 {
			return got.Run, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
}

func dollars(v float64) string {
	if v < 0.01 {
		return "<$0.01"
	}
	return fmt.Sprintf("$%.2f", v)
}
