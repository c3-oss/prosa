package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"
	"golang.org/x/term"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/cli/render"
	"github.com/c3-oss/prosa/internal/runs"
	"github.com/c3-oss/prosa/internal/sessiontext"
)

const watchEvery = 600 * time.Millisecond

// arrives is how long the end of a conversation may take to reach the server
// after the agent is done.
var arrives = time.Minute

// typed is a line that a person wrote, and when.
type typed struct {
	text string
	at   time.Time
}

// watcher prints a run while it happens. The conversation goes to out, and
// what only matters now goes to status.
type watcher struct {
	r           *remoteRuns
	out, status io.Writer
	live        bool // status is a terminal, so a line can be written again
	lines       <-chan typed
	id          string
	asked       string    // the question on the screen
	askedAt     time.Time // when it came there
	next        int64     // the first turn that was not printed
	all         bool      // from the last thing that was asked
	message     int64     // only what comes after this message, or opening for the first one
	missing     bool      // the server has no such conversation
	cut         bool      // a part of what was said could not be printed
	shown       string
}

// opening stands for the message that a run begins with. Somebody else may have
// sent another one before the watching starts.
const opening = -1

func (r *remoteRuns) watch(ctx context.Context, id string, all bool, message int64) error {
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt)
	defer stop()
	w := &watcher{r: r, out: os.Stdout, status: os.Stderr, live: term.IsTerminal(int(os.Stderr.Fd())), id: id, next: -1, all: all, message: message}
	if g.JSON {
		w.out, w.status, w.live = io.Discard, io.Discard, false
	}
	if term.IsTerminal(int(os.Stdin.Fd())) && w.live {
		w.lines = readLines(os.Stdin)
	}
	run, err := w.follow(ctx)
	w.now("")
	if errors.Is(ctx.Err(), context.Canceled) && (run == nil || !runs.Ended(run.State)) {
		fmt.Fprintf(w.status, "\nThe agent goes on. Watch it again: prosa runs watch %s. Stop it: prosa runs stop %s\n", id, id)
		return nil
	}
	if g.JSON && run != nil {
		if err := printRunJSON(run); err != nil {
			return err
		}
	}
	if err != nil {
		return err
	}
	sayEnd(w.status, run)
	if run.State == runs.Failed || run.State == runs.Interrupted {
		return errors.New(orWords(run.Error, "the agent did not get to the end"))
	}
	sayHow(w.status, run)
	return nil
}

func readLines(in io.Reader) <-chan typed {
	lines := make(chan typed, 100) // read at once, so that at is right
	go func() {
		defer close(lines)
		s := bufio.NewScanner(in)
		for s.Scan() {
			lines <- typed{strings.TrimSpace(s.Text()), time.Now()}
		}
	}()
	return lines
}

func (w *watcher) follow(ctx context.Context) (*prosav1.Run, error) {
	var (
		run    *prosav1.Run
		misses int
		until  time.Time // the rest of the conversation has to be here
	)
	for {
		got, err := w.r.runs.GetRun(ctx, connect.NewRequest(&prosav1.GetRunRequest{Id: w.id, MarkSeen: true}))
		switch {
		case ctx.Err() != nil:
			return run, ctx.Err()
		case err != nil && connect.CodeOf(err) == connect.CodeUnavailable && run != nil && misses < 100:
			misses++
			w.now("The server does not answer, trying again")
		case err != nil:
			return run, said(err)
		default:
			misses = 0
			run = got.Msg.Run
			w.id = run.Id
			mine := w.mine(got.Msg.Messages)
			waits := mine != nil && mine.StartedAt == nil
			if waits && mine.Outcome != "" {
				return run, errors.New(orWords(mine.Error, "this was not sent"))
			}
			var unread error
			if !waits { // what is there was said before it
				unread = w.turns(ctx, run, got.Msg.Messages)
			}
			switch {
			case ctx.Err() != nil:
				return run, ctx.Err()
			case run.State == runs.Saved && mine != nil:
				return run, errors.New(orWords(run.Error, "this was saved for later, so it did not start"))
			case run.State == runs.Saved:
				return run, nil
			case !runs.Ended(run.State) || waits:
				w.stands(run)
			case unread == nil && !run.Unsent:
				if w.missing && run.State == runs.Done {
					return run, errors.New("the agent is done, but the server does not have the conversation")
				}
				if w.cut && run.State != runs.Failed && run.State != runs.Interrupted { // these say why themselves
					return run, fmt.Errorf("the agent is done, but not all that it said is shown here. See it with: prosa show %s --remote", run.SessionId)
				}
				return run, nil
			case until.IsZero():
				until = time.Now().Add(arrives)
				w.now("The agent is done. Waiting for the end of the conversation")
			case time.Now().After(until):
				return run, fmt.Errorf("the agent is done, but the end of the conversation did not reach the server yet. See it later with: prosa runs watch %s", run.Id)
			}
			if unread != nil {
				w.now("The conversation did not arrive, trying again")
			}
		}
		select {
		case <-ctx.Done():
			return run, ctx.Err()
		case <-time.After(watchEvery):
		case line, ok := <-w.lines:
			if !ok {
				w.lines = nil
				continue
			}
			// What was written before the question was there does not answer it.
			if run != nil && run.Question != nil && run.Question.Id == w.asked && line.text != "" && line.at.After(w.askedAt) {
				if _, err := w.r.answer(ctx, run, splitAnswers(line.text, run.Question.Choices)); err != nil {
					fmt.Fprintln(w.status, render.StyleWarning.Render("!"), err)
				}
			}
		}
	}
}

// mine is the message that this watching is about, if it is about one.
func (w *watcher) mine(messages []*prosav1.RunMessage) *prosav1.RunMessage {
	if w.message == opening && len(messages) > 0 {
		w.message = messages[0].Id
	}
	for _, m := range messages {
		if w.message > 0 && m.Id == w.message {
			return m
		}
	}
	return nil
}

// place finds where the printing starts, when that is known. It gives false
// while the agent does not have the message yet.
func (w *watcher) place(run *prosav1.Run, messages []*prosav1.RunMessage) bool {
	m := w.mine(messages)
	if m == nil && w.message == 0 { // the last one that the agent got
		for _, one := range slices.Backward(messages) {
			if one.StartedAt != nil && (one.Outcome == "" || one.TurnsBefore == nil || *one.TurnsBefore >= 0) {
				m = one
				break
			}
		}
		if m == nil && len(messages) > 0 {
			return false
		}
	}
	switch {
	case m == nil:
	case m.TurnsBefore != nil && *m.TurnsBefore >= 0:
		w.next = *m.TurnsBefore
	case m.TurnsBefore != nil:
		return false
	case m.Outcome == "" && run.State == runs.Queued: // the machine took it a moment ago and said nothing yet
		return false
	}
	return true
}

// turns prints all that was said since the last time.
func (w *watcher) turns(ctx context.Context, run *prosav1.Run, messages []*prosav1.RunMessage) error {
	const page = 500
	if run.SessionId == "" || w.next < 0 && !w.place(run, messages) {
		return nil
	}
	for {
		req := &prosav1.GetRequest{Id: run.SessionId, TurnOffset: max(w.next, 0), TurnLimit: page}
		if w.next < 0 {
			req = &prosav1.GetRequest{Id: run.SessionId, TurnTail: true, TurnLimit: page}
		}
		resp, err := w.r.sessions.Get(ctx, connect.NewRequest(req))
		if w.missing = connect.CodeOf(err) == connect.CodeNotFound; w.missing {
			return nil // it is new
		}
		if err != nil {
			return err
		}
		turns := resp.Msg.Turns
		if w.next < 0 { // the machine does not say where, so the words and the time have to do
			skip, sure := 0, false
			if mine := w.mine(messages); mine == nil {
				skip = firstNew(turns, messages)
			} else if skip = turnOf(turns, mine); skip >= 0 {
				sure = true
			} else {
				if !runs.Ended(run.State) || run.Unsent {
					return nil // the message itself is not here yet
				}
				skip = firstNew(turns, []*prosav1.RunMessage{mine})
			}
			w.next = max(0, resp.Msg.TotalTurns-int64(len(turns))) + int64(skip)
			w.cut = w.next > 0 && skip == 0 && !sure
			turns = turns[skip:]
		}
		w.next += int64(len(turns))
		for _, t := range turns {
			w.turn(t)
		}
		if len(turns) == 0 || w.next >= resp.Msg.TotalTurns {
			// An agent may have shortened its own file.
			w.cut = w.cut || w.next > resp.Msg.TotalTurns && runs.Ended(run.State) && !run.Unsent
			return nil
		}
	}
}

// turnOf finds a message in the conversation by its words, or gives -1. The
// clocks of the machine and the server may differ a little.
func turnOf(turns []*prosav1.Turn, m *prosav1.RunMessage) int {
	words := func(s string) string {
		r := []rune(strings.Join(strings.Fields(s), " "))
		return string(r[:min(len(r), 300)])
	}
	since := m.StartedAt.AsTime().Add(-time.Minute)
	for i := len(turns) - 1; i >= 0; i-- {
		t := turns[i]
		if t.Role == "user" && t.Kind != "tool_result" && (t.Ts == nil || t.Ts.AsTime().After(since)) &&
			strings.Contains(strings.Join(strings.Fields(t.Content), " "), words(m.Body)) {
			return i
		}
	}
	return -1
}

// firstNew finds the last thing that was asked in a conversation that is
// longer than this run needs.
func firstNew(turns []*prosav1.Turn, messages []*prosav1.RunMessage) int {
	var since time.Time
	for _, m := range messages {
		if m.StartedAt != nil {
			since = m.StartedAt.AsTime()
		}
	}
	for i, t := range turns {
		if t.Ts != nil && !t.Ts.AsTime().Before(since.Add(-2*time.Second)) {
			return i
		}
	}
	if since.IsZero() {
		return 0
	}
	return len(turns)
}

func (w *watcher) turn(t *prosav1.Turn) {
	text := strings.TrimSpace(sessiontext.SanitizeForDisplay(t.Content))
	switch {
	case t.Role == "user" && t.Kind != "tool_result":
		if body := strings.TrimSpace(sessiontext.ParseUserMessage(t.Content).Body); w.all && body != "" {
			w.say(render.StyleHeader.Render("You: ") + body + "\n")
		}
	case t.ToolName != "" || t.Kind == "tool_result":
		w.say(render.StyleMuted.Render("› "+orWords(t.ToolName, "tool")+"  ") + render.StyleMuted.Render(oneLine(text, max(TerminalWidth()-20, 30))))
	case t.Role == "assistant" && t.Kind != "thinking" && text != "":
		w.say(text + "\n")
	}
}

func (w *watcher) say(s string) {
	w.now("")
	fmt.Fprintln(w.out, s)
}

// now shows one line that the next one replaces.
func (w *watcher) now(s string) {
	if s == w.shown {
		return
	}
	if w.live {
		fmt.Fprint(w.status, "\r\033[K")
		if s != "" {
			fmt.Fprint(w.status, render.StyleMuted.Render("· "+oneLine(s, max(TerminalWidth()-4, 20))))
		}
	} else if s != "" && w.shown == "" {
		fmt.Fprintln(w.status, "· "+s)
	}
	if w.live || s != "" {
		w.shown = s
	}
}

func (w *watcher) stands(run *prosav1.Run) {
	q := run.Question
	switch {
	case q != nil && w.asked != q.Id:
		w.asked, w.askedAt = q.Id, time.Now()
		w.now("")
		w.ask(run)
	case q != nil:
	case run.State == runs.Queued:
		w.now("Waiting for its turn")
	default:
		if w.asked != "" {
			w.asked = ""
		}
		w.now(orWords(run.Activity, "Working"))
	}
}

func (w *watcher) ask(run *prosav1.Run) {
	q, s := run.Question, w.status
	mark := render.StyleActive.Render("?")
	if q.Kind == runs.Choice {
		for _, c := range q.Choices {
			fmt.Fprintf(s, "%s %s\n", mark, c.Question)
			for i, o := range c.Options {
				fmt.Fprintf(s, "  %d  %s %s\n", i+1, o.Label, render.StyleMuted.Render(oneLine(o.Description, 70)))
			}
		}
		if w.lines == nil {
			fmt.Fprintf(s, "  Answer with: prosa runs answer %s <number or your words> --question %s\n", run.Id, q.Id)
		} else if len(q.Choices) > 1 && between(q.Choices) == ";" {
			fmt.Fprint(s, "  Your answers, with a semicolon between them, such as \"1,2; 1\": ")
		} else if len(q.Choices) > 1 {
			fmt.Fprint(s, "  Your answers, with a comma between them: ")
		} else {
			fmt.Fprint(s, "  A number, or your own words: ")
		}
		return
	}
	fmt.Fprintf(s, "%s %s\n", mark, q.Title)
	for line := range strings.Lines(q.Detail) {
		fmt.Fprintln(s, "    "+sessiontext.SanitizeForDisplay(strings.TrimRight(line, "\n")))
	}
	if w.lines == nil {
		fmt.Fprintf(s, "  Answer with: prosa runs answer %s yes|no --question %s\n", run.Id, q.Id)
		return
	}
	always := ""
	if q.Rule != "" {
		always = ", always for " + q.Rule
	}
	fmt.Fprintf(s, "  yes%s, or no and why: ", always)
}

// between is what goes between the answers to several questions. Where one of them
// takes many options, commas are for those.
func between(questions []*prosav1.RunChoice) string {
	if slices.ContainsFunc(questions, func(c *prosav1.RunChoice) bool { return c.Multiple }) {
		return ";"
	}
	return ","
}

func splitAnswers(line string, questions []*prosav1.RunChoice) []string {
	if len(questions) < 2 {
		return []string{line}
	}
	out := strings.SplitN(line, between(questions), len(questions))
	for i := range out {
		out[i] = strings.TrimSpace(out[i])
	}
	return out
}

// answer turns what was typed into an answer.
func (r *remoteRuns) answer(ctx context.Context, run *prosav1.Run, words []string) (*prosav1.Run, error) {
	req, err := answerFrom(run, words)
	if err != nil {
		return nil, err
	}
	resp, err := r.runs.AnswerRun(ctx, connect.NewRequest(req))
	if err != nil {
		return nil, said(err)
	}
	return resp.Msg.Run, nil
}

// picked turns numbers into the options that they stand for. Anything else is
// an answer in somebody's own words.
func picked(c *prosav1.RunChoice, said string) (string, error) {
	numbers := []string{said}
	if c.Multiple {
		numbers = strings.Split(said, ",")
	}
	var labels []string
	for _, s := range numbers {
		n, err := strconv.Atoi(strings.TrimSpace(s))
		if err != nil {
			return said, nil //nolint:nilerr // it is not a number, but words
		}
		if n < 1 || n > len(c.Options) {
			return "", fmt.Errorf("there is no option %d. Choose from 1 to %d, or use your own words", n, len(c.Options))
		}
		labels = append(labels, c.Options[n-1].Label)
	}
	return strings.Join(labels, ", "), nil
}

func answerFrom(run *prosav1.Run, words []string) (*prosav1.AnswerRunRequest, error) {
	q := run.Question
	req := &prosav1.AnswerRunRequest{Id: run.Id, QuestionId: q.Id}
	if q.Kind == runs.Choice {
		req.Allow = true
		if len(q.Choices) == 1 {
			words = []string{strings.Join(words, " ")}
		}
		if len(words) != len(q.Choices) {
			return nil, fmt.Errorf("the agent asks %d things. Give %d answers, each in quotes", len(q.Choices), len(q.Choices))
		}
		for i, w := range words {
			label, err := picked(q.Choices[i], w)
			if err != nil {
				return nil, err
			}
			req.Answers = append(req.Answers, label)
		}
		return req, nil
	}
	said := strings.Join(words, " ")
	switch strings.ToLower(said) {
	case "y", "yes":
		req.Allow = true
	case "a", "always":
		req.Allow, req.Always = true, true
	case "n", "no":
	default:
		req.Note = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(said, "no,"), "no "))
	}
	return req, nil
}

func sayEnd(w io.Writer, run *prosav1.Run) {
	parts := []string{runState(run)}
	if run.StartedAt != nil && run.FinishedAt != nil {
		if d := run.FinishedAt.AsTime().Sub(run.StartedAt.AsTime()); d > 0 {
			parts = append(parts, "in "+d.Round(time.Second).String())
		}
	}
	if run.CostUsd > 0 {
		parts = append(parts, "for "+dollars(run.CostUsd))
	}
	mark := render.StyleSuccess.Render("✓")
	if run.State != runs.Done {
		mark = render.StyleWarning.Render("!")
	}
	fmt.Fprintln(w, mark, strings.Join(parts, " "))
	if run.State == runs.Stopped && run.Error != "" {
		fmt.Fprintln(w, "  "+run.Error)
	}
}

// sayHow says what can be done with a run as it stands.
func sayHow(w io.Writer, run *prosav1.Run) {
	switch {
	case run.State == runs.Saved:
		fmt.Fprintf(w, "\nStart it: prosa runs start %s\n", run.Id)
	case run.Question != nil:
		answers := "yes|no"
		if run.Question.Kind == runs.Choice {
			answers = "<number or your words>"
		}
		fmt.Fprintf(w, "\nIt asks: %s\nAnswer: prosa runs answer %s %s --question %s\n", oneLine(run.Question.Title, 80), run.Id, answers, run.Question.Id)
	case runs.NeedsYou(run.State, run.Review):
		if run.Error != "" {
			fmt.Fprintln(w, "\n"+run.Error)
		}
		files := "1 file"
		if run.FilesChanged != 1 {
			files = fmt.Sprintf("%d files", run.FilesChanged)
		}
		fmt.Fprintf(w, "\nIt changed %s, +%d -%d, in a copy.\n", files, run.LinesAdded, run.LinesRemoved)
		fmt.Fprintf(w, "  See them:  prosa runs diff %s\n  Keep them: prosa runs keep %s\n  Or not:    prosa runs discard %s\n", run.Id, run.Id, run.Id)
	case runs.Ended(run.State):
		fmt.Fprintf(w, "  Ask for more: prosa runs reply %s \"…\"\n", run.Id)
	}
}

func orWords(s, other string) string {
	if s == "" {
		return other
	}
	return s
}
