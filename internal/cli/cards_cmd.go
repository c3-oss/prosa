package cli

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"

	"connectrpc.com/connect"
	"github.com/charmbracelet/lipgloss"
	"github.com/spf13/cobra"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/boards"
	"github.com/c3-oss/prosa/internal/cli/render"
	"github.com/c3-oss/prosa/internal/cli/rpc"
	"github.com/c3-oss/prosa/internal/runs"
)

func newCardsCmd() *cobra.Command {
	var needs bool
	cmd := &cobra.Command{
		Use:   "cards [board]",
		Short: "See the cards of a project, and assign them to agents",
		Long: "Shows the board of the project that you are in, or the one that you name. A card is\n" +
			"\"bird-radio/12\", or only \"12\" when you are in that project.\n\n" +
			"  prosa cards add \"Show the opening hours\"    a new card\n" +
			"  prosa cards show 12                         read one\n" +
			"  prosa cards assign 12 Rook Wren --start     let Rook do it, and Wren after that\n" +
			"  prosa cards diff 12                         see what they changed\n" +
			"  prosa cards keep 12                         bring that into the project\n\n" +
			"Agents only start with \"assign … --start\", or when you ask one with \"comment … --ask\".",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			r, err := openBoards()
			if err != nil {
				return err
			}
			ctx := rpc.ContextOrBackground(cmd.Context())
			if needs {
				res, err := r.boards.ListCards(ctx, connect.NewRequest(&prosav1.ListCardsRequest{NeedsYou: true, Limit: -1}))
				if err != nil {
					return said(err)
				}
				return writeCards(os.Stdout, nil, res.Msg.Cards)
			}
			b, err := r.board(ctx, strings.Join(args, ""))
			if err != nil {
				return err
			}
			get := &prosav1.GetBoardRequest{Id: b.Id}
			if g.JSON || !IsInteractive() { // a program cannot see that some are left out
				get.DoneLimit = math.MaxInt32
			}
			res, err := r.boards.GetBoard(ctx, connect.NewRequest(get))
			if err != nil {
				return said(err)
			}
			return writeCards(os.Stdout, res.Msg.Board, res.Msg.Cards)
		},
	}
	cmd.Flags().BoolVar(&needs, "needs-you", false, "the cards of all boards that wait for you")
	cmd.AddCommand(
		newCardsAddCmd(), newCardsShowCmd(), newCardsEditCmd(), newCardsMoveCmd(), newCardsCommentCmd(), newCardsAssignCmd(), newCardsDiffCmd(),
		newCardsControlCmd("stop", "Stop the agents of a card"),
		newCardsControlCmd("keep", "Bring what a card changed into the project"),
		newCardsControlCmd("branch", "Leave what a card changed on its branch"),
		newCardsControlCmd("discard", "Throw away what a card changed"),
		newCardsControlCmd("remove", "Remove a card"),
	)
	return cmd
}

// writeCards prints the columns of a board, or cards of many boards without one.
func writeCards(w io.Writer, b *prosav1.Board, list []*prosav1.Card) error {
	if g.JSON {
		for _, c := range list {
			if err := printRunJSON(c); err != nil {
				return err
			}
		}
		return nil
	}
	if !IsInteractive() {
		rows := make([][]render.TableCell, 0, len(list))
		for _, c := range list {
			rows = append(rows, []render.TableCell{
				render.Cell(cardRef(c)), render.Cell(c.Column), render.Cell(c.WaitsFor), render.Cell(agentsOf(c)),
				render.Cell(strconv.FormatFloat(c.SpentUsd, 'f', 2, 64)), render.Cell(inLine(c.Title)),
			})
		}
		return render.Table(w, []render.TableColumn{{Header: "card"}, {Header: "column"}, {Header: "waits_for"}, {Header: "agents"}, {Header: "spent_usd"}, {Header: "title"}}, rows, false)
	}
	if b == nil {
		if len(list) == 0 {
			fmt.Fprintln(w, "No card needs you.")
		}
		cardLines(w, list, true, TerminalWidth())
		return nil
	}
	fmt.Fprintln(w, render.StyleHeader.Render(b.Name)+render.StyleMuted.Render(" · "+b.Id))
	if len(list) == 0 {
		fmt.Fprintf(w, "\nNo cards yet. Add one: prosa cards add \"…\" --board %s\n", b.Id)
		return nil
	}
	for i, col := range boards.Columns {
		var here []*prosav1.Card
		for _, c := range list {
			if c.Column == col {
				here = append(here, c)
			}
		}
		if len(here) == 0 {
			continue
		}
		head := boards.ColumnName(col)
		if i < len(b.Counts) && int(b.Counts[i]) > len(here) {
			head += render.StyleMuted.Render(fmt.Sprintf(" · %d of %d", len(here), b.Counts[i]))
		}
		fmt.Fprintln(w, "\n"+render.StyleHeader.Render(head))
		cardLines(w, here, false, TerminalWidth())
	}
	return nil
}

// cardLines prints a card on each line: its name, its title, who is on it and
// what waits. The title gives way first.
func cardLines(w io.Writer, list []*prosav1.Card, whole bool, width int) {
	names, notes := make([]string, len(list)), make([]string, len(list))
	wide, tail := 0, 0
	for i, c := range list {
		if names[i] = strconv.Itoa(int(c.Number)); whole {
			names[i] = cardRef(c)
		}
		if notes[i] = oneLine(agentsOf(c), 24); c.WaitsFor != "" {
			notes[i] = strings.TrimSpace(notes[i] + "  " + waitsWords(c))
		}
		wide, tail = max(wide, lipgloss.Width(names[i])), max(tail, lipgloss.Width(notes[i]))
	}
	room := max(20, width-wide-tail-6)
	for i, c := range list {
		title := oneLine(c.Title, room)
		line := render.StyleRail.Render("│") + " " + render.StyleAccent.Render(names[i]) + strings.Repeat(" ", wide-lipgloss.Width(names[i])+2) + title
		if notes[i] != "" {
			style := render.StyleAgent
			if c.WaitsFor != "" {
				style = render.StyleActive
			}
			line += strings.Repeat(" ", max(0, room-lipgloss.Width(title))+2) + style.Render(notes[i])
		}
		fmt.Fprintln(w, line)
	}
}

func cardRef(c *prosav1.Card) string { return boards.Ref(c.BoardId, c.Number) }

func agentsOf(c *prosav1.Card) string {
	var out []string
	for _, a := range c.Agents {
		name := a.Name
		switch a.State {
		case runs.Queued:
			name += " (starts)"
		case runs.Running:
			name += " (working)"
		case runs.Waiting:
			name += " (asks)"
		}
		out = append(out, name)
	}
	return strings.Join(out, ", ")
}

func waitsWords(c *prosav1.Card) string {
	switch c.WaitsFor {
	case boards.WaitsQuestion:
		return "asks you something"
	case boards.WaitsStuck:
		return "stuck"
	case boards.WaitsFailed:
		return "failed"
	case boards.WaitsLimit:
		return "at its limit"
	case boards.WaitsChanges:
		return "changes to look at"
	}
	return c.WaitsFor
}

// ref reads the name of a card. A number alone is a card of the project that
// somebody stands in.
func (r *remoteBoards) ref(ctx context.Context, s string) (*prosav1.CardRef, error) {
	if board, number, ok := boards.ParseRef(s); ok {
		return &prosav1.CardRef{BoardId: strings.ToLower(board), Number: number}, nil
	}
	n, err := strconv.ParseInt(strings.TrimPrefix(s, "#"), 10, 32)
	if err != nil || n < 1 {
		return nil, fmt.Errorf("%q is not a card. A card is bird-radio/12, or 12 in the project itself", s)
	}
	b, err := r.board(ctx, "")
	if err != nil {
		return nil, err
	}
	return &prosav1.CardRef{BoardId: b.Id, Number: int32(n)}, nil
}

func (r *remoteBoards) card(ctx context.Context, ref *prosav1.CardRef, changes bool) (*prosav1.GetCardResponse, error) {
	res, err := r.boards.GetCard(ctx, connect.NewRequest(&prosav1.GetCardRequest{Card: ref, WithChanges: changes}))
	if err != nil {
		return nil, said(err)
	}
	return res.Msg, nil
}

// onCard opens the server and finds a card, for the commands about one.
func onCard(do func(ctx context.Context, r *remoteBoards, ref *prosav1.CardRef, args []string) error) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		r, err := openBoards()
		if err != nil {
			return err
		}
		ctx := rpc.ContextOrBackground(cmd.Context())
		ref, err := r.ref(ctx, args[0])
		if err != nil {
			return err
		}
		return do(ctx, r, ref, args[1:])
	}
}

// textFrom is what a flag says, or what comes through a pipe with "-".
func textFrom(s string, in io.Reader) (string, error) {
	if s != "-" {
		return s, nil
	}
	body, err := io.ReadAll(io.LimitReader(in, 1<<20))
	return string(body), err
}

func parseColumn(s string) (string, error) {
	col := boards.ParseColumn(s)
	if col == "" {
		return "", fmt.Errorf("there is no column %q. The columns are %s", s, strings.Join(boards.Columns, ", "))
	}
	return col, nil
}

func newCardsAddCmd() *cobra.Command {
	var board, about, column string
	cmd := &cobra.Command{
		Use:     "add <title>",
		Short:   "Add a card",
		Example: "  prosa cards add \"Show the opening hours\"\n  prosa cards add \"Fix the login\" --column todo --description - < notes.md",
		Args:    cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			col, err := parseColumn(column)
			if err != nil {
				return err
			}
			body, err := textFrom(about, os.Stdin)
			if err != nil {
				return err
			}
			r, err := openBoards()
			if err != nil {
				return err
			}
			ctx := rpc.ContextOrBackground(cmd.Context())
			b, err := r.board(ctx, board)
			if err != nil {
				return err
			}
			res, err := r.boards.CreateCard(ctx, connect.NewRequest(&prosav1.CreateCardRequest{
				BoardId: b.Id, Title: strings.Join(args, " "), Body: body, Column: col, RequestId: rand.Text(),
			}))
			if err != nil {
				return said(err)
			}
			c := res.Msg.Card
			if g.JSON {
				return printRunJSON(c)
			}
			fmt.Fprintf(os.Stdout, "Added %s to %s. Nobody works on it yet.\nAssign it to an agent: prosa cards assign %s <agent> --start\n", cardRef(c), boards.ColumnName(c.Column), cardRef(c))
			return nil
		},
	}
	cmd.Flags().StringVar(&board, "board", "", "the board (the one of the project that you are in)")
	cmd.Flags().StringVar(&about, "description", "", "what has to be done, or - to read it from a pipe")
	cmd.Flags().StringVar(&column, "column", boards.Backlog, "backlog or todo")
	return cmd
}

func newCardsShowCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "show <card>",
		Short: "Read a card and what happened to it",
		Args:  cobra.ExactArgs(1),
		RunE: onCard(func(ctx context.Context, r *remoteBoards, ref *prosav1.CardRef, _ []string) error {
			got, err := r.card(ctx, ref, false)
			if err != nil {
				return err
			}
			if g.JSON {
				return printRunJSON(got)
			}
			writeCard(os.Stdout, got)
			return nil
		}),
	}
}

func writeCard(w io.Writer, got *prosav1.GetCardResponse) {
	c, ref := got.Card, cardRef(got.Card)
	fmt.Fprintln(w, render.StyleHeader.Render(visible(c.Title)))
	tab := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	line := func(label, value string) {
		if value != "" {
			fmt.Fprintf(tab, "  %s\t%s\n", label, visible(inLine(value)))
		}
	}
	line("card", ref+", "+boards.ColumnName(c.Column))
	if c.WaitsFor != "" {
		text := waitsWords(c)
		if c.WaitsText != "" {
			text += ": " + c.WaitsText
		}
		line("waits", text)
	}
	line("agents", agentsOf(c))
	if l := c.Limits; l != nil {
		line("may", l.Freedom+", up to "+limitWords(l))
	}
	if c.Turns > 0 {
		line("used", fmt.Sprintf("%s, %s", dollars(c.SpentUsd), plural(int(c.Turns), "turn", "turns")))
	}
	if c.FilesChanged > 0 {
		line("changed", fmt.Sprintf("%s, +%d -%d", plural(int(c.FilesChanged), "file", "files"), c.LinesAdded, c.LinesRemoved))
	}
	line("branch", c.Branch)
	line("problem", c.Problem)
	for _, m := range got.Made {
		line("made", cardRef(m)+" "+m.Title)
	}
	_ = tab.Flush()
	if body := strings.TrimSpace(c.Body); body != "" {
		fmt.Fprintf(w, "\n%s\n", visible(body))
	}
	if len(got.Notes) > 0 {
		fmt.Fprintln(w)
	}
	for _, n := range got.Notes {
		writeNote(w, n)
	}
	cardHow(w, c)
}

func limitWords(l *prosav1.CardLimits) string {
	return fmt.Sprintf("$%.2f and %s", l.MaxUsd, plural(int(l.MaxTurns), "turn", "turns"))
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// writeNote prints one thing that happened. A rail stands before every line
// that somebody wrote, so that no text can pass for one of these lines.
func writeNote(w io.Writer, n *prosav1.CardNote) {
	who, names := visible(inLine(n.By.GetName())), visible(strings.Join(n.Names, ", "))
	what := ""
	switch n.Kind {
	case "comment":
		if names != "" {
			what = "asks " + names
		}
	case "made":
		what = "made this card"
	case "moved":
		what = "moved it to " + boards.ColumnName(n.To)
	case "edited":
		what = "changed the text"
	case "limits":
		what = "changed the limits" + limitsNote(n.Body)
	case "started":
		what = "started " + names
	case "ended":
		what = map[string]string{runs.Failed: "failed", runs.Stopped: "was stopped", runs.Interrupted: "was cut off"}[n.To]
	case "stopped":
		what = "stopped the card"
	case "asked":
		what = visible(inLine(boards.Answered(n)))
	case "halted":
		what = "waits for you"
	case "settled":
		what = map[string]string{runs.OrderKeep: "merged the changes", runs.OrderBranch: "kept the changes on a branch", runs.OrderDiscard: "discarded the changes"}[n.To]
	default:
		what = n.Kind
	}
	style := render.StyleHeader
	if n.By.GetKind() == "agent" {
		style = render.StyleAgent
	}
	if what != "" {
		what = " " + what
	}
	fmt.Fprintf(w, "%s %s%s\n", render.StyleMuted.Render(n.CreatedAt.AsTime().Local().Format("Jan 02 15:04")), style.Render(who), what)
	body := strings.TrimSpace(n.Body)
	switch n.Kind {
	case "limits":
		body = ""
	case "asked":
		body = answerLines(n)
	}
	if body != "" {
		for text := range strings.Lines(visible(body)) {
			fmt.Fprintf(w, "%s %s\n", render.StyleRail.Render("│"), strings.TrimRight(text, "\n"))
		}
	}
}

// answerLines are the parts of a question, each with its answer below it, and what
// the person wrote.
func answerLines(n *prosav1.CardNote) string {
	var out []string
	for _, a := range boards.Answers(n) {
		if out = append(out, a.Question); a.Answer != "" {
			out = append(out, "→ "+a.Answer)
		}
	}
	if n.Body != "" {
		out = append(out, "→ "+n.Body)
	}
	return strings.Join(out, "\n")
}

// limitsNote puts "edit · $2.00 · 8" in words.
func limitsNote(body string) string {
	parts := strings.Split(visible(inLine(body)), " · ")
	if len(parts) != 3 {
		return ""
	}
	turns := parts[2] + " turns"
	if parts[2] == "1" {
		turns = "1 turn"
	}
	return fmt.Sprintf(" to %s, %s and %s", parts[0], parts[1], turns)
}

// cardHow says what a person can do now.
func cardHow(w io.Writer, c *prosav1.Card) {
	ref := cardRef(c)
	say := func(s string, args ...any) { fmt.Fprintf(w, "\n"+s+"\n", args...) }
	switch {
	case c.WaitsFor == boards.WaitsQuestion:
		for _, a := range c.Agents {
			if a.Question != nil {
				say("%s asks: %s", a.Name, visible(oneLine(a.Question.Title, 100)))
				how := writeQuestion(w, a.Question)
				fmt.Fprintf(w, "Answer it: prosa runs answer %s %s --question %s\n", a.RunId, how, a.Question.Id)
			}
		}
	case c.Settling != "":
		say("The machine is putting the changes away.")
	case c.Review == runs.ReviewOpen && !working(c):
		say("Look at the changes: prosa cards diff %s\nThen: prosa cards keep %s, or branch, or discard", ref, ref)
	case len(c.Agents) == 0:
		say("Assign it to an agent: prosa cards assign %s <agent> --start", ref)
	case c.WaitsFor != "":
		say("Go on with: prosa cards comment %s \"…\" --ask %s", ref, orWords(firstNamed(c.WaitsAgentId, c), c.Agents[0].Name))
	}
}

// writeQuestion prints all that an agent asks about, such as the whole command
// and not only what the agent calls it, and returns what one can answer.
func writeQuestion(w io.Writer, q *prosav1.RunQuestion) string {
	line := func(s string) {
		fmt.Fprintf(w, "%s %s\n", render.StyleRail.Render("│"), strings.TrimRight(s, "\n"))
	}
	if q.Kind != runs.Choice {
		for text := range strings.Lines(visible(q.Detail)) {
			line(text)
		}
		return "yes|no"
	}
	for _, c := range q.Choices {
		line(visible(inLine(c.Question)))
		for i, o := range c.Options {
			line(fmt.Sprintf("  %d  %s", i+1, visible(inLine(o.Label))))
		}
	}
	return `<number or "your words">`
}

func firstNamed(id string, c *prosav1.Card) string {
	for _, a := range c.Agents {
		if a.AgentId == id || a.Name == id {
			return a.Name
		}
	}
	return ""
}

func working(c *prosav1.Card) bool {
	return slices.ContainsFunc(c.Agents, func(a *prosav1.CardAgent) bool {
		return a.State == runs.Queued || a.State == runs.Running || a.State == runs.Waiting
	})
}

func newCardsEditCmd() *cobra.Command {
	var title, about string
	cmd := &cobra.Command{
		Use:     "edit <card>",
		Short:   "Change the title or the description of a card",
		Example: "  prosa cards edit 12 --title \"Show the opening hours\"\n  prosa cards edit 12 --description - < notes.md",
		Args:    cobra.ExactArgs(1),
	}
	cmd.RunE = onCard(func(ctx context.Context, r *remoteBoards, ref *prosav1.CardRef, _ []string) error {
		req := &prosav1.EditCardRequest{Card: ref}
		if cmd.Flags().Changed("title") {
			req.Title = &title
		}
		if cmd.Flags().Changed("description") {
			body, err := textFrom(about, os.Stdin)
			if err != nil {
				return err
			}
			req.Body = &body
		}
		if req.Title == nil && req.Body == nil {
			return errors.New("say what to change, with --title or --description. Limits belong to: prosa cards assign")
		}
		got, err := r.card(ctx, ref, false)
		if err != nil {
			return err
		}
		req.Version = got.Card.Version
		res, err := r.boards.EditCard(ctx, connect.NewRequest(req))
		if err != nil {
			return said(err)
		}
		return cardDone(res.Msg.Card, "Saved. Agents that are at work read it when they look at the card again.")
	})
	cmd.Flags().StringVar(&title, "title", "", "a new title")
	cmd.Flags().StringVar(&about, "description", "", "a new description, or - to read it from a pipe")
	return cmd
}

// cardDone ends a command about a card.
func cardDone(c *prosav1.Card, words string) error {
	if g.JSON {
		return printRunJSON(c)
	}
	fmt.Fprintln(os.Stdout, words)
	return nil
}

func newCardsMoveCmd() *cobra.Command {
	var (
		after  int32
		last   bool
		reason string
	)
	cmd := &cobra.Command{
		Use:     "move <card> <column>",
		Short:   "Move a card to another column. It starts and stops nothing",
		Example: "  prosa cards move 12 todo\n  prosa cards move 12 \"in progress\" --after 7",
		Args:    cobra.MinimumNArgs(2),
	}
	cmd.RunE = onCard(func(ctx context.Context, r *remoteBoards, ref *prosav1.CardRef, args []string) error {
		col, err := parseColumn(strings.Join(args, " "))
		if err != nil {
			return err
		}
		if last {
			after = -1
		}
		res, err := r.boards.MoveCard(ctx, connect.NewRequest(&prosav1.MoveCardRequest{Card: ref, Column: col, After: after, Reason: reason}))
		if err != nil {
			return said(err)
		}
		c := res.Msg.Card
		return cardDone(c, strings.TrimSpace(fmt.Sprintf("%s is in %s. %s", cardRef(c), boards.ColumnName(c.Column), res.Msg.Note)))
	})
	cmd.Flags().Int32Var(&after, "after", 0, "below this card, by its number (on top)")
	cmd.Flags().BoolVar(&last, "last", false, "at the end of the column")
	cmd.Flags().StringVar(&reason, "reason", "", "why, for everybody who reads the card")
	cmd.MarkFlagsMutuallyExclusive("after", "last")
	return cmd
}

func newCardsCommentCmd() *cobra.Command {
	var ask string
	cmd := &cobra.Command{
		Use:   "comment <card> <text>",
		Short: "Write on a card, and ask an agent to go on",
		Long: "Writes a comment. A comment alone wakes nobody, whatever names are in it. With --ask, the\n" +
			"agent starts and reads it, within the limits of the card.",
		Example: "  prosa cards comment 12 \"The hours are in hours.json\"\n  prosa cards comment 12 \"Please add a test\" --ask Rook",
		Args:    cobra.MinimumNArgs(2),
	}
	cmd.RunE = onCard(func(ctx context.Context, r *remoteBoards, ref *prosav1.CardRef, args []string) error {
		text, err := promptFrom(args, os.Stdin)
		if err != nil {
			return errors.New("write something first")
		}
		res, err := r.boards.CommentCard(ctx, connect.NewRequest(&prosav1.CommentCardRequest{Card: ref, Body: text, Ask: ask, RequestId: rand.Text()}))
		if err != nil {
			return said(err)
		}
		c := res.Msg.Card
		words := "Written on " + cardRef(c) + "."
		if ask != "" {
			words += fmt.Sprintf(" %s starts on it. %s", ask, atMost(c))
		}
		return cardDone(c, strings.TrimSpace(words+" "+res.Msg.Note))
	})
	cmd.Flags().StringVar(&ask, "ask", "", "start this agent with it")
	return cmd
}

// atMost says what a card may still spend.
func atMost(c *prosav1.Card) string {
	if c.Limits == nil {
		return ""
	}
	after := "After this, nobody may start on it again."
	if left := int(c.Limits.MaxTurns - c.Turns); left > 0 {
		after = fmt.Sprintf("After this, agents may start %s.", plural(left, "more time", "more times"))
	}
	return fmt.Sprintf("The card spends at most $%.2f more. %s", max(0, c.Limits.MaxUsd-c.SpentUsd), after)
}

type assignFlags struct {
	start, noAsking, asking bool
	usd                     float64
	turns                   int32
	freedom                 string
}

func newCardsAssignCmd() *cobra.Command {
	var f assignFlags
	cmd := &cobra.Command{
		Use:   "assign <card> [agent[:now|after|asked]]...",
		Short: "Say who works on a card, and start them",
		Long: "Puts agents on a card, in their order. Everybody who is not named leaves it. The first one\n" +
			"starts now and the others after it, unless you say something else behind the name:\n" +
			"  :now     starts at once\n" +
			"  :after   starts when the ones before it are done\n" +
			"  :asked   starts only when somebody asks it\n\n" +
			"Without --start nobody starts and nothing is spent. Without names, the same agents stay.",
		Example: "  prosa cards assign 12 Rook --start\n  prosa cards assign 12 Rook Wren:asked --limit 3 --start",
		Args:    cobra.MinimumNArgs(1),
	}
	cmd.RunE = onCard(func(ctx context.Context, r *remoteBoards, ref *prosav1.CardRef, args []string) error {
		got, err := r.card(ctx, ref, false)
		if err != nil {
			return err
		}
		req := &prosav1.GiveCardRequest{Card: ref, Start: f.start, RequestId: rand.Text(), Limits: f.limits(cmd, got.Card.Limits)}
		if req.Agents, err = seats(args); err != nil {
			return err
		}
		if len(args) == 0 {
			for _, a := range got.Card.Agents {
				req.Agents = append(req.Agents, &prosav1.CardSeat{Agent: a.AgentId, Starts: a.Starts})
			}
		}
		if len(req.Agents) == 0 {
			return errors.New("name an agent. The ones that you have: prosa crew")
		}
		res, err := r.boards.GiveCard(ctx, connect.NewRequest(req))
		if err != nil {
			return said(err)
		}
		c := res.Msg.Card
		if g.JSON {
			return printRunJSON(c)
		}
		writeSeats(os.Stdout, c)
		if !f.start {
			fmt.Fprintf(os.Stdout, "Nobody started, and nothing is spent. To start: prosa cards assign %s --start\n", cardRef(c))
			return nil
		}
		fmt.Fprintf(os.Stdout, "Started. %s\nSee how it goes: prosa cards show %s\n", atMost(c), cardRef(c))
		return nil
	})
	fl := cmd.Flags()
	fl.BoolVar(&f.start, "start", false, "start the ones that start now, which spends money")
	fl.Float64Var(&f.usd, "limit", 0, "the most dollars for all agents of the card together (2)")
	fl.Int32Var(&f.turns, "turns", 0, "how many times agents may start on it (8)")
	fl.StringVar(&f.freedom, "freedom", "", "the most that any of them may do: look, edit or full (edit)")
	fl.BoolVar(&f.asking, "asking", false, "agents may ask each other again")
	fl.BoolVar(&f.noAsking, "no-asking", false, "agents may not ask each other")
	cmd.MarkFlagsMutuallyExclusive("asking", "no-asking")
	return cmd
}

// limits changes only what was said. Nil leaves them as they are.
func (f assignFlags) limits(cmd *cobra.Command, had *prosav1.CardLimits) *prosav1.CardLimits {
	set := cmd.Flags().Changed
	names := []string{"limit", "turns", "freedom", "asking", "no-asking"}
	if !slices.ContainsFunc(names, set) {
		return nil
	}
	l := &prosav1.CardLimits{
		Freedom: had.GetFreedom(), MaxUsd: had.GetMaxUsd(), MaxTurns: had.GetMaxTurns(),
		MayAsk: (had.GetMayAsk() || f.asking) && !f.noAsking,
	}
	if set("limit") {
		l.MaxUsd = f.usd
	}
	if set("turns") {
		l.MaxTurns = f.turns
	}
	if set("freedom") {
		l.Freedom = f.freedom
	}
	return l
}

// seats reads "Rook Wren:asked". A name can have a colon in it.
func seats(args []string) ([]*prosav1.CardSeat, error) {
	out := make([]*prosav1.CardSeat, 0, len(args))
	for i, a := range args {
		s := &prosav1.CardSeat{Agent: a, Starts: boards.StartsAfter}
		if i == 0 {
			s.Starts = boards.StartsNow
		}
		if at := strings.LastIndexByte(a, ':'); at > 0 {
			when := strings.ToLower(a[at+1:])
			if !slices.Contains([]string{boards.StartsNow, boards.StartsAfter, boards.StartsAsked}, when) {
				return nil, fmt.Errorf("%q: after the name comes now, after or asked", a)
			}
			s.Agent, s.Starts = a[:at], when
		}
		out = append(out, s)
	}
	return out, nil
}

func writeSeats(w io.Writer, c *prosav1.Card) {
	when := map[string]string{boards.StartsNow: "now", boards.StartsAfter: "after the ones before", boards.StartsAsked: "when asked"}
	fmt.Fprintf(w, "On %s, up to %s:\n", cardRef(c), c.Limits.GetFreedom())
	tab := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for _, a := range c.Agents {
		fmt.Fprintf(tab, "  %s\t%s\n", a.Name, when[a.Starts])
	}
	_ = tab.Flush()
}

func newCardsDiffCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "diff <card>",
		Short: "Show what the agents of a card changed",
		Args:  cobra.ExactArgs(1),
		RunE: onCard(func(ctx context.Context, r *remoteBoards, ref *prosav1.CardRef, _ []string) error {
			got, err := r.card(ctx, ref, true)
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
				fmt.Fprintln(os.Stdout, "Nothing was changed on this card.")
				return nil
			}
			writeDiff(os.Stdout, got.Changes)
			if IsInteractive() {
				cardHow(os.Stderr, got.Card)
			}
			return nil
		}),
	}
}

func newCardsControlCmd(action, short string) *cobra.Command {
	return &cobra.Command{
		Use:   action + " <card>",
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: onCard(func(ctx context.Context, r *remoteBoards, ref *prosav1.CardRef, _ []string) error {
			res, err := r.boards.ControlCard(ctx, connect.NewRequest(&prosav1.ControlCardRequest{Card: ref, Action: action}))
			if err != nil {
				return said(err)
			}
			c := res.Msg.Card
			switch action {
			case "remove":
				if !g.JSON {
					fmt.Fprintf(os.Stdout, "Removed %s.\n", boards.Ref(ref.BoardId, ref.Number))
				}
				return nil
			case "stop":
				return cardDone(c, "Stopping. What they said and changed is still there.")
			}
			// The machine does this, and may find that it cannot.
			for try := 0; c.Settling != "" && try < 50; try++ {
				if err := pause(ctx); err != nil {
					return err
				}
				got, err := r.card(ctx, ref, false)
				if err != nil {
					return err
				}
				c = got.Card
			}
			if c.Settling == "" && c.Review == runs.ReviewOpen {
				if g.JSON {
					if err := printRunJSON(c); err != nil {
						return err
					}
				}
				return errors.New(orWords(c.Problem, "this did not work. Try it again"))
			}
			words := "The machine is away. It does this when it is back."
			switch c.Review {
			case runs.ReviewKept:
				words = "Kept. The changes are in the project."
			case runs.ReviewBranched:
				words = fmt.Sprintf("The changes are on the branch %s.", c.Branch)
			case runs.ReviewDiscarded:
				words = "Thrown away."
			}
			return cardDone(c, words)
		}),
	}
}
