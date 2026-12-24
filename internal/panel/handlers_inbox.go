package panel

import (
	"context"
	"html/template"
	"net/http"
	"slices"
	"time"

	"connectrpc.com/connect"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/i18n"
	"github.com/c3-oss/prosa/internal/runs"
)

// need is one thing that waits for the person.
type need struct {
	Kind           string // "ask", "review" or "" for anything else
	Face           template.HTML
	Agents         string // who waits
	Count          int    // how many of them
	On, URL, Land  string // what it is about
	When, WhenFull string
	Title, Text    string
	Lines          *lineCount
	Ask            *runAsk
	Quote          template.HTML // what an agent said
	Say            *askable      // who gets the answer that is written here
	Acts           []needAct
	Go             string // the button that leads to URL
	CSRF           string
	Bad            bool

	at time.Time
}

// needAct is a button that settles it.
type needAct struct {
	Label, URL, Name, Value string
	Title                   string // what it may cost
	Main                    bool
}

// lineCount is how many lines came and went.
type lineCount struct{ Added, Removed int32 }

const (
	needsAnswer = "ask"
	needsReview = "review"
)

func (p *Panel) handleInbox(w http.ResponseWriter, r *http.Request) {
	l := langOf(r)
	needs, err := p.needs(r)
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	p.render(w, r, "inbox", map[string]any{
		"Title": l.T("Needs you"), "Nav": "inbox", "CSRF": p.csrfFromRequest(r), "Needs": needs,
		"Blank": blank{Title: l.T("Nothing needs you"), Text: l.T("When an agent asks something or has changes to show, it is here."), Action: l.T("See the runs"), URL: "/agents/runs"},
	})
}

// needs are the questions and the changes that wait, the oldest first.
func (p *Panel) needs(r *http.Request) ([]need, error) {
	l, ctx := langOf(r), r.Context()
	resp, err := p.clients.Runs.ListRuns(ctx, connect.NewRequest(&prosav1.ListRunsRequest{NeedsYou: true, Limit: 200}))
	if err != nil {
		return nil, err
	}
	cards, err := p.waitingCards(ctx, 200)
	if err != nil {
		return nil, err
	}
	list, err := p.boards(ctx)
	if err != nil {
		return nil, err
	}
	machines, err := p.machines(ctx)
	if err != nil {
		return nil, err
	}
	lines := p.newRunLines(r, machines, resp.Msg.Runs)
	out := make([]need, 0, len(resp.Msg.Runs)+len(cards))
	for _, run := range resp.Msg.Runs {
		if run.Card == "" { // the card says it for all of its runs
			out = append(out, lines.need(lines.of(run)))
		}
	}
	lands := map[string]string{}
	for _, b := range p.boardLines(r, list, "") {
		lands[b.Id] = b.Land
	}
	for _, c := range cards {
		if n := cardNeed(l, p.csrfFromRequest(r), c); n != nil {
			n.Land = lands[c.BoardId]
			out = append(out, *n)
		}
	}
	slices.SortStableFunc(out, func(a, b need) int { return a.at.Compare(b.at) })
	return out, nil
}

// need is what a run waits for, as the inbox shows it.
func (l runLines) need(run runLine) need {
	in := l.lang
	n := need{
		Face: avatar("agent", run.Agent), Agents: run.AgentName, Count: 1, On: run.Title, URL: run.URL, Land: run.Land,
		CSRF: l.csrf, When: run.When, WhenFull: run.WhenFull, at: run.UpdatedAt.AsTime(),
	}
	if run.Ask != nil {
		n.Kind, n.Ask, n.Title = needsAnswer, run.Ask, run.Ask.Heading()
		return n
	}
	n.Kind, n.Title, n.Lines = needsReview, filesChanged(in, run.FilesChanged), &lineCount{run.LinesAdded, run.LinesRemoved}
	switch {
	case !run.Settling():
		n.Go, n.URL = in.T("Review the changes"), run.URL+"#changes"
	case run.Away:
		n.Text = in.T("{activity}. This waits for {machine}, which is away.", "activity", run.Activity, "machine", run.Machine)
	default:
		n.Text = run.Activity + "."
	}
	return n
}

func filesChanged(l *i18n.Locale, n int32) string {
	return l.N(n, "{n} file changed|{n} files changed")
}

// handleNeedsYou is the number in the bar.
func (p *Panel) handleNeedsYou(w http.ResponseWriter, r *http.Request) {
	p.render(w, r, "bar_note", p.barNote(r))
}

func (p *Panel) needsYou(ctx context.Context) int {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	n := 0
	if resp, err := p.clients.Runs.ListRuns(ctx, connect.NewRequest(&prosav1.ListRunsRequest{NeedsYou: true, Limit: 200})); err == nil {
		for _, run := range resp.Msg.Runs {
			if run.Card == "" {
				n++
			}
		}
	}
	if cards, err := p.waitingCards(ctx, 200); err == nil {
		n += len(cards)
	}
	return min(n, 99)
}

// Heading is what an agent asks, when it asks one thing.
func (a runAsk) Heading() string {
	switch {
	case !a.IsChoice():
		return a.Title
	case len(a.Choices) == 1:
		return a.Choices[0].Question
	}
	return ""
}

// IsQuick is set when one press answers it.
func (a runAsk) IsQuick() bool {
	return a.Kind == runs.Choice && len(a.Choices) == 1 && !a.Choices[0].Multiple && len(a.Choices[0].Options) > 0
}
