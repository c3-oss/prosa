package panel

import (
	"crypto/rand"
	"fmt"
	"html/template"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/boards"
	"github.com/c3-oss/prosa/internal/i18n"
	"github.com/c3-oss/prosa/internal/panel/render"
	"github.com/c3-oss/prosa/internal/runs"
)

// cardPage is a card that somebody opened.
type cardPage struct {
	cardLine
	Ref     string
	Board   boardLine
	Text    template.HTML
	Menu    rowMenu
	Columns []option
	Need    *need
	Changes *changesView
	// Reviewing is while the changes wait for a decision. They come first then.
	Reviewing bool
	Seats     []seatLine
	Start     cardStart
	AtWork    bool
	NoMachine string // what it means now that the machine is away
	CanStop   bool
	Spent     string
	Share     int // of the limit, in percent
	Turns     string
	Access    string
	Full      bool
	Made      []namedLink // cards that agents made from here
	Talk      []noteLine
	Ask       *askable  // whom a comment most likely is for
	Others    []askable // and who else could get it
}

type askable struct {
	faceLine
	Main  bool   // it waits for exactly this
	Costs string // what asking it does
	UpTo  string // what it may cost
}

func newCardPage(l *i18n.Locale, csrf string, resp *prosav1.GetCardResponse, crew []*prosav1.Agent, m *prosav1.Machine, me string) *cardPage {
	c := resp.Card
	out := &cardPage{
		cardLine: newCardLine(l, csrf, c, resp.Board, m), Ref: boards.Ref(c.BoardId, c.Number), Text: render.Markdown(c.Body), Start: newStart(l, c, resp.Board),
		AtWork: atWorkOn(c), Talk: newNoteLines(l, resp.Notes, me), Full: c.Limits.GetFreedom() == runs.Full, Access: freedomName(l, c.Limits.GetFreedom()),
	}
	out.Menu = rowMenu{Name: c.Title, CSRF: csrf, Items: []menuItem{{
		Label: l.T("Delete card"), Post: out.URL + "/remove", Danger: true, Stay: true, Confirm: l.T("Delete this card? Its conversation goes with it."),
	}}}
	for _, one := range resp.Made {
		out.Made = append(out.Made, namedLink{one.Title, cardURL(one.BoardId, one.Number)})
	}
	for i, a := range c.Agents {
		out.Seats = append(out.Seats, newSeatLine(l, csrf, c, i, awayName(m)))
		out.CanStop = out.CanStop || out.AtWork || a.Waits
	}
	for _, id := range boards.Columns {
		out.Columns = append(out.Columns, option{Value: id, Label: columnName(l, id), Selected: id == c.Column})
	}
	if away := awayName(m); away != "" {
		if slices.ContainsFunc(c.Agents, func(a *prosav1.CardAgent) bool { return a.State == runs.Running }) {
			out.NoMachine = l.T("{machine} is away. The agent may still be working there, and this page catches up when it is back.", "machine", away)
		} else if out.CanStop || out.Start.Can {
			out.NoMachine = l.T("{machine} is away. The agents of this card start when it is back.", "machine", away)
		}
	}
	limit := c.Limits.GetMaxUsd()
	out.Spent = l.T("{spent} of {limit} // what the agents of a card used", "spent", firstNonEmpty(runCost(l, c.SpentUsd), l.USD(0)), "limit", l.USD(limit))
	out.Turns = l.T("{n} of {most} // turns of a card", "n", c.Turns, "most", c.Limits.GetMaxTurns())
	if limit > 0 {
		out.Share = int(math.Min(100, math.Ceil(c.SpentUsd/limit*100)))
	}
	if n := cardNeed(l, csrf, c); n != nil && n.Kind != needsReview {
		n.On, n.Land, n.Say = "", "", nil // the field at the foot of the card answers
		out.Need = n
	}
	out.Changes = cardChanges(l, csrf, resp, m)
	out.Reviewing = out.Changes != nil && out.Changes.Can
	out.whom(l, crew)
	return out
}

// whom says who can be asked with a comment. The first is the one that got stuck, or
// else the one that spoke last.
func (p *cardPage) whom(l *i18n.Locale, crew []*prosav1.Agent) {
	c := p.Card
	left := c.Limits.GetMaxUsd() - c.SpentUsd
	if p.Start.Fix != nil || left < 0.01 {
		return // nobody can start
	}
	first := ""
	for _, a := range c.Agents {
		if first == "" && !p.AtWork {
			first = a.AgentId
		}
	}
	for _, n := range p.Talk {
		if n.Kind == "comment" && n.By.GetKind() == "agent" && !p.AtWork && slices.ContainsFunc(c.Agents, func(a *prosav1.CardAgent) bool { return a.AgentId == n.By.AgentId }) {
			first = n.By.AgentId
		}
	}
	stuck := ""
	if c.WaitsFor == boards.WaitsStuck || c.WaitsFor == boards.WaitsFailed {
		for _, a := range c.Agents {
			if boards.Waits(c, a) {
				first, stuck = a.AgentId, a.AgentId
			}
		}
	}
	for _, a := range crew {
		if a.Removed || c.WaitsFor == boards.WaitsQuestion && a.Id == c.WaitsAgentId {
			continue
		}
		one := askable{
			faceLine: faceLine{a.Id, a.Name, faceOf(a.Face, a.RunsOn)}, Main: a.Id == stuck && c.WaitsFor == boards.WaitsStuck,
			Costs: l.T("Sends the comment and starts {agent}, up to {amount}", "agent", a.Name, "amount", l.USD(left)),
		}
		if a.Id == first {
			p.Ask = &one
			continue
		}
		p.Others = append(p.Others, one)
	}
	on := func(id string) int {
		if slices.ContainsFunc(c.Agents, func(a *prosav1.CardAgent) bool { return a.AgentId == id }) {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(p.Others, func(a, b askable) int { return on(a.ID) - on(b.ID) })
}

// seatLine is an agent on a card and how it stands there.
type seatLine struct {
	faceLine
	URL  string
	Now  string
	Busy bool
	Bad  bool
	Menu rowMenu
}

func newSeatLine(l *i18n.Locale, csrf string, c *prosav1.Card, at int, away string) seatLine {
	a := c.Agents[at]
	out := seatLine{faceLine: faceLine{a.AgentId, a.Name, faceOf(a.Face, a.RunsOn)}, URL: agentURL(a.AgentId)}
	switch {
	case a.State == runs.Running:
		out.Busy, out.Now = away == "", firstNonEmpty(activities.or(l, a.Activity), l.T("Working // a run"))
	case a.State == runs.Queued && away != "":
		out.Now = l.T("Waits for {machine}", "machine", away)
	case a.State == runs.Queued:
		out.Now = l.T("Starts in a moment")
	case a.State == runs.Waiting:
		out.Now = l.T("Asks you // an agent")
	case a.Starts == boards.StartsAsked && a.RunId == "":
		out.Now = l.T("Only when asked // an agent starts")
	case a.Waits, a.RunId == "" && a.Starts == boards.StartsAfter && at > 0:
		out.Now = l.T("After {agent} // it starts when that one is done", "agent", c.Agents[at-1].Name)
	case a.State == runs.Failed || a.State == runs.Interrupted:
		out.Bad, out.Now = true, l.T("Failed // a run")
	case a.State == runs.Stopped:
		out.Now = l.T("Stopped // an agent on a card")
	case c.WaitsFor == boards.WaitsStuck && boards.Waits(c, a):
		out.Now = l.T("Needs help // an agent")
	case a.State == runs.Done:
		out.Now = l.T("Done // an agent on a card")
	default:
		out.Now = l.T("Not started // an agent on a card")
	}
	out.Menu = rowMenu{Name: a.Name, CSRF: csrf}
	if a.RunId != "" {
		out.Menu.Items = append(out.Menu.Items, menuItem{Label: l.T("See its work // of an agent"), URL: "/agents/runs/" + a.RunId})
	}
	set := func(label, starts string) {
		out.Menu.Items = append(out.Menu.Items, menuItem{
			Label: label, Post: cardURL(c.BoardId, c.Number) + "/assign", Stay: true, Fields: map[string]string{"agent": a.AgentId, "on": "yes", "starts": starts},
		})
	}
	switch {
	case a.Starts == boards.StartsAsked:
		set(l.T("Start in turn // an agent, after the others"), boards.StartsAfter)
	case at > 0 && a.Starts == boards.StartsAfter:
		set(l.T("Start together with {agent}", "agent", c.Agents[at-1].Name), boards.StartsNow)
	case at > 0:
		set(l.T("Start after {agent}", "agent", c.Agents[at-1].Name), boards.StartsAfter)
	}
	if a.Starts != boards.StartsAsked && len(c.Agents) > 1 {
		set(l.T("Start only when asked // an agent"), boards.StartsAsked)
	}
	if a.State != runs.Running && a.State != runs.Queued && a.State != runs.Waiting {
		out.Menu.Items = append(out.Menu.Items, menuItem{
			Label: l.T("Take off this card // an agent"), Post: cardURL(c.BoardId, c.Number) + "/assign", Stay: true, Fields: map[string]string{"agent": a.AgentId, "on": ""},
		})
	}
	return out
}

// cardNeed is what a card waits for, as the inbox shows it, or nil.
func cardNeed(l *i18n.Locale, csrf string, c *prosav1.Card) *need {
	if c.WaitsFor == "" {
		return nil
	}
	at := c.MovedAt.AsTime()
	n := &need{On: c.Title, URL: cardURL(c.BoardId, c.Number), CSRF: csrf, Agents: c.WaitsAgent, Count: 1}
	for _, a := range c.Agents {
		if !boards.Waits(c, a) {
			continue
		}
		n.Face = faceOf(a.Face, a.RunsOn)
		if a.Since != nil {
			at = a.Since.AsTime()
		}
		if a.State == runs.Waiting && a.Question != nil && n.Ask == nil {
			n.Ask = &runAsk{RunQuestion: questionIn(l, a.Question), RunID: a.RunId, CSRF: csrf, Agent: a.Name}
		}
	}
	upTo := l.T("Up to {amount} // that agents may spend", "amount", l.USD(max(c.Limits.GetMaxUsd()-c.SpentUsd, 0)))
	again := needAct{Label: l.T("Try again"), URL: n.URL + "/start", UpTo: upTo, Main: true}
	leave := needAct{Label: l.T("Leave it for now // a card: it goes to To do"), URL: n.URL + "/move", Name: "column", Value: boards.Todo}
	switch c.WaitsFor {
	case boards.WaitsQuestion:
		if n.Ask == nil {
			return nil
		}
		n.Kind, n.Title = needsAnswer, n.Ask.Heading()
	case boards.WaitsStuck:
		n.Kind, n.Title, n.Quote = needsAnswer, l.T("{agent} does not get any further", "agent", c.WaitsAgent), render.Markdown(c.WaitsText)
		n.Say = &askable{faceLine: faceLine{Name: c.WaitsAgent}, UpTo: upTo}
		for _, a := range c.Agents {
			if boards.Waits(c, a) {
				n.Say.ID = a.AgentId
			}
		}
		n.Acts = []needAct{leave}
	case boards.WaitsFailed:
		n.Bad, n.Title, n.Text = true, l.T("{agent} did not get to the end", "agent", c.WaitsAgent), problems.or(l, c.WaitsText)
		n.Acts = []needAct{again, leave}
	case boards.WaitsLimit:
		n.Title, n.Acts = limitNeed(l, c, n.URL)
		n.Acts = append(n.Acts, leave)
	case boards.WaitsChanges:
		var done, names []string
		for _, a := range c.Agents {
			if a.State == runs.Done || a.State == runs.Stopped {
				done, names = append(done, string(faceOf(a.Face, a.RunsOn))), append(names, a.Name)
				if a.Since != nil && a.Since.AsTime().After(time.Time{}) {
					at = a.Since.AsTime()
				}
			}
		}
		n.Kind, n.Face, n.Count, n.Agents = needsReview, template.HTML(strings.Join(done, "")), len(names), l.List(names) // #nosec G203 -- drawn by faceOf
		n.Title, n.Lines, n.Text = filesChanged(l, c.FilesChanged), &lineCount{c.LinesAdded, c.LinesRemoved}, problems.or(l, c.Problem)
		n.Go = l.T("Review the changes")
	}
	n.When, n.WhenFull, n.at = relativeTime(l, at), stampSeconds(l, at), at
	return n
}

// limitNeed says which limit a card has used up, and offers as much again as a new
// card gets.
func limitNeed(l *i18n.Locale, c *prosav1.Card, at string) (title string, acts []needAct) {
	usd, turns := c.Limits.GetMaxUsd(), c.Limits.GetMaxTurns()
	more := needAct{Label: l.T("Go on"), URL: at + "/start", Name: "limits", Main: true}
	switch {
	case c.SpentUsd >= usd*0.95:
		title, more.Label = l.T("The {amount} of this card are used up", "amount", l.USD(usd)), l.T("Allow {amount} more", "amount", l.USD(boards.DefaultUSD))
		usd += boards.DefaultUSD
		if c.Turns >= turns {
			turns += boards.DefaultTurns
		}
	case c.Turns >= turns:
		title, more.Label = l.N(int(turns), "The turn of this card is used up|The {n} turns of this card are used up"), l.T("Allow {n} more turns", "n", boards.DefaultTurns)
		turns += boards.DefaultTurns
	default: // several agents share what is left, and a machine has a limit too
		more.UpTo = l.T("Up to {amount} // that agents may spend", "amount", l.USD(max(usd-c.SpentUsd, 0)))
		title = l.T("{agent} used up what it had for this turn", "agent", c.WaitsAgent)
	}
	more.Value = strconv.FormatFloat(usd, 'f', 2, 64) + " " + strconv.Itoa(int(turns))
	return title, []needAct{more}
}

// changesView is what agents changed in a copy, with what can be decided about it.
type changesView struct {
	URL, CSRF        string
	Faces            template.HTML
	Agents           string // who is done
	Done             int
	When, WhenFull   string
	Title            string
	Lines            lineCount
	Files            []changeView
	Can              bool
	Onto, Where      string // the branch that they go into, and its project
	Branch           string
	Problem, Settled string
}

func cardChanges(l *i18n.Locale, csrf string, resp *prosav1.GetCardResponse, m *prosav1.Machine) *changesView {
	c := resp.Card
	if c.FilesChanged == 0 && len(resp.Changes) == 0 {
		return nil
	}
	out := &changesView{
		URL: cardURL(c.BoardId, c.Number), CSRF: csrf, Title: filesChanged(l, c.FilesChanged), Lines: lineCount{c.LinesAdded, c.LinesRemoved},
		Files: newChangeViews(l, resp.Changes, len(resp.Changes) > 1), Branch: c.Branch, Problem: problems.or(l, c.Problem), Where: boardPlace(resp.Board).label(l),
	}
	if n := cardNeed(l, csrf, c); n != nil && n.Kind == needsReview {
		out.Faces, out.Agents, out.Done, out.When, out.WhenFull = n.Face, n.Agents, n.Count, n.When, n.WhenFull
	}
	if m != nil {
		out.Onto = branchOf(m, resp.Board.Folder)
	}
	switch {
	case c.Settling == runs.OrderKeep:
		out.Settled = l.T("Bringing the changes into the project") + "."
	case c.Settling == runs.OrderBranch:
		out.Settled = l.T("Putting the changes on a branch") + "."
	case c.Settling == runs.OrderDiscard:
		out.Settled = l.T("Throwing the changes away") + "."
	case c.Review == runs.ReviewKept:
		out.Settled = l.T("Merged. These changes are in your project.")
	case c.Review == runs.ReviewBranched:
		out.Settled = l.T("On the branch {branch}, which waits in your project.", "branch", c.Branch)
	case c.Review == runs.ReviewDiscarded:
		out.Settled = l.T("Discarded. Nothing of this is in your project.")
	case c.Review == runs.ReviewOpen && atWorkOn(c):
		out.Settled = l.T("The changes so far. You decide about them when everybody is done.")
	case c.Review == runs.ReviewOpen:
		out.Can = true
	}
	return out
}

// noteLine is something that happened to a card: a comment, or a line.
type noteLine struct {
	*prosav1.CardNote
	Face           template.HTML
	Body           template.HTML
	Line           template.HTML
	Why            string
	When, WhenFull string
	RunURL, Who    string
	Asked          string
	Questions      []askedPart
	Bad            bool
}

// askedPart is one part of a question that somebody answered. Cut is its beginning,
// when it is long.
type askedPart struct {
	What              string // it asked for permission to do
	Text, Cut, Answer string
}

const askedRoom = 180 // characters

func newAskedParts(l *i18n.Locale, n *prosav1.CardNote) []askedPart {
	var out []askedPart
	if n.Question.GetKind() != runs.Choice {
		q := questionIn(l, n.Question)
		out = []askedPart{{What: q.GetTitle(), Text: q.GetDetail()}}
	} else {
		for _, a := range boards.Answers(n) {
			out = append(out, askedPart{Text: a.Question, Answer: a.Answer})
		}
		if len(out) == 1 { // the line says it
			out[0].Answer = ""
		}
	}
	for i := range out {
		out[i].Text = strings.TrimSpace(out[i].Text)
		if text := []rune(out[i].Text); len(text) > askedRoom {
			cut := strings.TrimSpace(string(text[:askedRoom-20]))
			if at := strings.LastIndexAny(cut, " \n"); at > askedRoom/2 {
				cut = cut[:at]
			}
			out[i].Cut = strings.TrimRight(cut, " \n.,;:") + "…"
		}
	}
	return out
}

func newNoteLines(l *i18n.Locale, notes []*prosav1.CardNote, me string) []noteLine {
	out := make([]noteLine, 0, len(notes))
	for i, n := range notes {
		// Starting with other limits is one thing to a reader. The status says already
		// where a card went by itself, and who failed is why it stopped.
		if i+1 < len(notes) && n.Kind == "limits" && notes[i+1].Kind == "started" || n.Kind == "moved" && n.By.GetKind() == "prosa" ||
			i > 0 && n.Kind == "halted" && n.To == boards.WaitsFailed && notes[i-1].Kind == "ended" {
			continue
		}
		at, mine := n.CreatedAt.AsTime(), n.By.GetKind() == "person" && n.By.Name == me
		line := noteLine{CardNote: n, Who: n.By.GetName(), When: dayTime(l, at), WhenFull: stampSeconds(l, at)}
		if n.By.GetRunId() != "" {
			line.RunURL = "/agents/runs/" + n.By.RunId
		}
		switch {
		case mine:
			line.Who = l.T("You // who wrote a message")
		case n.By.GetKind() == "agent":
			line.Face = faceOf(n.By.Face, n.By.RunsOn)
		case n.By.GetKind() == "person":
			line.Who, line.Face = personName(line.Who), avatar("person", line.Who)
		}
		if n.Kind == "comment" {
			if line.Body = render.PlainText(n.Body); n.By.GetKind() == "agent" {
				line.Body = render.Markdown(n.Body)
			}
			line.Asked = l.List(n.Names)
			out = append(out, line)
			continue
		}
		if n.Kind == "asked" {
			line.Questions = newAskedParts(l, n)
		}
		if line.Line, line.Why, line.Bad = noteWords(l, n, line.Who, mine); line.Line != "" {
			out = append(out, line)
		}
	}
	return out
}

// personName is short, because people are named by their address.
func personName(address string) string {
	name, _, _ := strings.Cut(address, "@")
	return name
}

// noteWords says what somebody did to a card. Mine is what the reader did.
func noteWords(l *i18n.Locale, n *prosav1.CardNote, who string, mine bool) (line template.HTML, why string, bad bool) {
	say := func(you, other string, args ...any) template.HTML {
		if mine {
			return l.Rich(you, args...)
		}
		return l.Rich(other, append(args, "who", who)...)
	}
	switch n.Kind {
	case "made":
		return say(i18n.Msg("You made this card"), i18n.Msg("*{who}* made this card")), "", false
	case "moved":
		return say(i18n.Msg("You moved this from {from} to {to}"), i18n.Msg("*{who}* moved this from {from} to {to}"), "from", columnName(l, n.From), "to", columnName(l, n.To)), n.Body, false
	case "edited":
		return say(i18n.Msg("You changed the text"), i18n.Msg("*{who}* changed the text")), "", false
	case "started":
		return say(i18n.Msg("You started {names} // agents on a card"), i18n.Msg("*{who}* started {names} // agents on a card"), "names", l.List(n.Names)), "", false
	case "asked":
		names := l.List(n.Names)
		switch {
		case n.Question.GetKind() != runs.Choice:
			return say(i18n.Msg("You did not allow {agent} this"), i18n.Msg("*{who}* did not allow {agent} this"), "agent", names), n.Body, false
		case len(n.Answers) == 0:
			return say(i18n.Msg("You let {agent} decide"), i18n.Msg("*{who}* let {agent} decide"), "agent", names), n.Body, false
		case len(n.Answers) == 1:
			return say(i18n.Msg("You answered {agent}: *{answer}*"), i18n.Msg("*{who}* answered {agent}: *{answer}*"), "agent", names, "answer", n.Answers[0]), n.Body, false
		}
		return say(i18n.Msg("You answered {agent}"), i18n.Msg("*{who}* answered {agent}"), "agent", names), n.Body, false
	case "stopped":
		return say(i18n.Msg("You stopped the work"), i18n.Msg("*{who}* stopped the work")), "", false
	case "limits":
		return say(i18n.Msg("You changed the limits"), i18n.Msg("*{who}* changed the limits")), "", false
	case "ended":
		if n.To == runs.Stopped {
			return l.Rich("*{who}* stopped", "who", who), "", false
		}
		return l.Rich("*{who}* did not get to the end", "who", who), problems.or(l, n.Body), true
	case "settled":
		switch n.To {
		case runs.OrderKeep:
			return say(i18n.Msg("You merged the changes"), i18n.Msg("*{who}* merged the changes")), "", false
		case runs.OrderBranch:
			return say(i18n.Msg("You kept the changes on a branch"), i18n.Msg("*{who}* kept the changes on a branch")), "", false
		}
		return say(i18n.Msg("You discarded the changes"), i18n.Msg("*{who}* discarded the changes")), "", false
	case "halted":
		switch n.To {
		case boards.WaitsLimit:
			return l.Rich("The limit of this card was reached"), "", true
		case boards.WaitsFailed:
			return l.Rich("The work stopped here"), problems.or(l, n.Body), true
		case boards.WaitsStuck:
			return l.Rich("*{who}* does not get any further", "who", who), n.Body, false
		}
	}
	return "", "", false
}

// --- the limits of a card ------------------------------------------------------------

var (
	inSharedCopy  = i18n.Msg("Changes files in a copy that all agents of this card share.")
	inCopyPerhaps = i18n.Msg("Changes files in a copy, or in the folder itself when it has no git.")
)

// limitsForm is what the agents of a card may do and spend, all together.
type limitsForm struct {
	URL, Back, CSRF, RequestID string
	Freedoms                   []option
	USD, Turns                 formField
	MayAsk                     bool
	Start                      bool // saving can start the card too
	Refused                    trouble
}

func newLimitsForm(l *i18n.Locale, csrf string, c *prosav1.Card, b *prosav1.Board, m *prosav1.Machine) limitsForm {
	at := cardURL(c.BoardId, c.Number)
	f := limitsForm{
		URL: at + "/limits", Back: at, CSRF: csrf, RequestID: rand.Text(), MayAsk: c.Limits.GetMayAsk(), Start: len(c.Agents) > 0 && !atWorkOn(c) && b.GetFolder() != "" && c.Settling == "",
		USD: formField{
			Name: "usd", Label: l.T("Stop at, in dollars"), Value: strconv.FormatFloat(c.Limits.GetMaxUsd(), 'f', 2, 64), Kind: "number",
			Attrs: `inputmode="decimal" min="0.01" max="1000" step="0.01" data-by="1"`,
		},
		Turns: formField{
			Name: "turns", Label: l.T("Turns, all together"), Value: strconv.Itoa(int(c.Limits.GetMaxTurns())), Kind: "number",
			Attrs: template.HTMLAttr(fmt.Sprintf(`inputmode="numeric" min="1" max="%d" step="1"`, boards.MaxTurns)), // #nosec G203 -- a number
		},
	}
	if c.SpentUsd > 0 {
		f.USD.Hint = l.T("{amount} spent so far", "amount", runCost(l, c.SpentUsd))
	}
	edit := inSharedCopy
	if m != nil {
		switch in := folderWith(m, b.GetFolder()); {
		case in == nil || in.Git:
		case in.Path == b.GetFolder():
			edit = inProject
		default:
			edit = inCopyPerhaps
		}
	}
	f.Freedoms = []option{
		{Value: runs.Look, Label: freedomName(l, runs.Look), Note: l.T("Reads and answers. Changes nothing.")},
		{Value: runs.Edit, Label: freedomName(l, runs.Edit), Note: l.T(edit)},
		{Value: runs.Full, Label: freedomName(l, runs.Full), Note: l.T("Does anything there without asking, until this work ends.")},
	}
	want := c.Limits.GetFreedom()
	if m != nil {
		onlyWhat(l, m, f.Freedoms)
		if !runs.Within(want, m.MaxFreedom) {
			want = runs.Look
		}
	}
	for i := range f.Freedoms {
		f.Freedoms[i].Selected = f.Freedoms[i].Value == want
	}
	return f
}

// limitsOf reads the form.
func limitsOf(l *i18n.Locale, form url.Values) (*prosav1.CardLimits, error) {
	usd, err := strconv.ParseFloat(strings.TrimPrefix(strings.TrimSpace(strings.ReplaceAll(form.Get("usd"), ",", ".")), "$"), 64)
	if err != nil || !(usd > 0) {
		return nil, badForm(l.T("The limit is an amount of dollars, such as {example}.", "example", l.Decimal(2.5, 2)))
	}
	turns, err := strconv.ParseInt(strings.TrimSpace(form.Get("turns")), 10, 32)
	if err != nil || turns < 1 || turns > boards.MaxTurns {
		return nil, badForm(l.T("The number of turns goes from 1 to {most}.", "most", boards.MaxTurns))
	}
	return &prosav1.CardLimits{Freedom: form.Get("freedom"), MaxUsd: usd, MaxTurns: int32(turns), MayAsk: form.Get("may_ask") != ""}, nil
}
