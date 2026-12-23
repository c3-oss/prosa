package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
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

// watcher prints a run while it happens. The conversation goes to out, and
// what only matters now goes to status.
type watcher struct {
	r           *remoteRuns
	out, status io.Writer
	live        bool // status is a terminal, so a line can be written again
	lines       <-chan string
	id          string
	asked       string // the question on the screen
	next        int64  // the first turn that was not printed
	all         bool   // from the last thing that was asked
	shown       string
}

func (r *remoteRuns) watch(ctx context.Context, id string, all bool) error {
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt)
	defer stop()
	w := &watcher{r: r, out: os.Stdout, status: os.Stderr, live: term.IsTerminal(int(os.Stderr.Fd())), id: id, next: -1, all: all}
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
	if err != nil {
		return err
	}
	if g.JSON {
		return printRunJSON(run)
	}
	sayEnd(w.status, run)
	if run.State == runs.Failed || run.State == runs.Interrupted {
		return errors.New(orWords(run.Error, "the agent did not get to the end"))
	}
	sayHow(w.status, run)
	return nil
}

func readLines(in io.Reader) <-chan string {
	lines := make(chan string)
	go func() {
		defer close(lines)
		s := bufio.NewScanner(in)
		for s.Scan() {
			lines <- strings.TrimSpace(s.Text())
		}
	}()
	return lines
}

func (w *watcher) follow(ctx context.Context) (*prosav1.Run, error) {
	var (
		run    *prosav1.Run
		misses int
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
			if err := w.turns(ctx, run, got.Msg.Messages); err != nil && ctx.Err() == nil {
				w.now("The conversation did not arrive, trying again")
			}
			if runs.Ended(run.State) || run.State == runs.Saved {
				return run, nil
			}
			w.stands(run)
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
			if run != nil && run.Question != nil && run.Question.Id == w.asked && line != "" {
				if err := w.r.answer(ctx, run, splitAnswers(line, len(run.Question.Choices))); err != nil {
					fmt.Fprintln(w.status, render.StyleWarning.Render("!"), err)
				}
			}
		}
	}
}

// turns prints what was said since the last time.
func (w *watcher) turns(ctx context.Context, run *prosav1.Run, messages []*prosav1.RunMessage) error {
	if run.SessionId == "" {
		return nil
	}
	req := &prosav1.GetRequest{Id: run.SessionId, TurnOffset: max(w.next, 0), TurnLimit: 500}
	if w.next < 0 {
		req = &prosav1.GetRequest{Id: run.SessionId, TurnTail: true, TurnLimit: 500}
	}
	resp, err := w.r.sessions.Get(ctx, connect.NewRequest(req))
	if connect.CodeOf(err) == connect.CodeNotFound {
		return nil // it is new
	}
	if err != nil {
		return err
	}
	turns := resp.Msg.Turns
	if w.next < 0 {
		w.next = max(0, resp.Msg.TotalTurns-int64(len(turns)))
		skip := firstNew(turns, messages)
		turns, w.next = turns[skip:], w.next+int64(skip)
	}
	w.next += int64(len(turns))
	for _, t := range turns {
		w.turn(t)
	}
	return nil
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
		w.asked = q.Id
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
			fmt.Fprintf(s, "  Answer with: prosa runs answer %s <number or your words>\n", run.Id)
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
		fmt.Fprintf(s, "  Answer with: prosa runs answer %s yes|no\n", run.Id)
		return
	}
	always := ""
	if q.Rule != "" {
		always = ", always for " + q.Rule
	}
	fmt.Fprintf(s, "  yes%s, or no and why: ", always)
}

func splitAnswers(line string, questions int) []string {
	if questions < 2 {
		return []string{line}
	}
	out := strings.SplitN(line, ",", questions)
	for i := range out {
		out[i] = strings.TrimSpace(out[i])
	}
	return out
}

// answer turns what was typed into an answer.
func (r *remoteRuns) answer(ctx context.Context, run *prosav1.Run, words []string) error {
	_, err := r.runs.AnswerRun(ctx, connect.NewRequest(answerFrom(run, words)))
	if err != nil {
		return said(err)
	}
	return nil
}

func answerFrom(run *prosav1.Run, words []string) *prosav1.AnswerRunRequest {
	q := run.Question
	req := &prosav1.AnswerRunRequest{Id: run.Id, QuestionId: q.Id}
	if q.Kind == runs.Choice {
		req.Allow = true
		if len(q.Choices) == 1 {
			words = []string{strings.Join(words, " ")}
		}
		for i, w := range words {
			if n, err := strconv.Atoi(w); err == nil && i < len(q.Choices) && n >= 1 && n <= len(q.Choices[i].Options) {
				w = q.Choices[i].Options[n-1].Label
			}
			req.Answers = append(req.Answers, w)
		}
		return req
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
	return req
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
		fmt.Fprintf(w, "\nIt asks: %s\nAnswer: prosa runs answer %s yes|no\n", oneLine(run.Question.Title, 80), run.Id)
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
