package panel

import (
	"cmp"
	"html/template"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/boards"
	"github.com/c3-oss/prosa/internal/i18n"
	"github.com/c3-oss/prosa/internal/panel/render"
	"github.com/c3-oss/prosa/internal/runs"
)

func boardURL(id string) string { return "/boards/" + url.PathEscape(id) }

func cardURL(board string, number int32) string {
	return boardURL(board) + "/" + strconv.Itoa(int(number))
}

func columnName(l *i18n.Locale, col string) string {
	switch col {
	case boards.Backlog:
		return l.T("Backlog // a column of a board")
	case boards.Todo:
		return l.T("To do // a column of a board")
	case boards.Doing:
		return l.T("In progress // a column of a board")
	case boards.Blocked:
		return l.T("Blocked // a column of a board")
	}
	return l.T("Done // a column of a board")
}

// boardLine is a board in a list, and the head of its own page.
type boardLine struct {
	*prosav1.Board
	URL, Land         string
	Where, WhereFull  string // the folder and the machine
	PlaceURL          string
	Open              int32 // cards that are not done
	Working, NeedsYou string
	Bars              []boardBar
}

type boardBar struct {
	Column, Name string
	Count        int32
}

type boardLines struct {
	lang     *i18n.Locale
	fam      *families
	machines map[string]*prosav1.Machine
}

func boardPlace(b *prosav1.Board) place {
	if at := firstNonEmpty(b.Remote, b.Folder); at != "" {
		return placeOf(at)
	}
	return place{Region: regionUnscoped, Name: b.Name, Slug: b.Id, Site: b.Id}
}

func (p *Panel) newBoardLines(r *http.Request, machines []*prosav1.Machine, list []*prosav1.Board) boardLines {
	out := boardLines{lang: langOf(r), machines: map[string]*prosav1.Machine{}}
	for _, m := range machines {
		out.machines[m.DeviceId] = m
	}
	regions := make([]string, 0, len(list))
	for _, b := range list {
		regions = append(regions, boardPlace(b).Region)
	}
	out.fam = p.familiesFor(r, regions)
	return out
}

func (b boardLines) of(board *prosav1.Board) boardLine {
	l, here := b.lang, boardPlace(board)
	out := boardLine{Board: board, URL: boardURL(board.Id), Land: b.fam.land(here)}
	if board.Remote != "" || board.Folder != "" {
		out.PlaceURL = placeURL(here.Slug)
	}
	if board.Folder != "" {
		out.Where, out.WhereFull = path.Base(board.Folder), board.Folder
		if m := b.machines[board.DeviceId]; m != nil {
			out.Where = l.T("{folder} on {machine} // where agents work", "folder", out.Where, "machine", m.Name)
		}
	}
	for i, n := range board.Counts {
		out.Bars = append(out.Bars, boardBar{Column: boards.Columns[i], Name: columnName(l, boards.Columns[i]), Count: n})
		if boards.Columns[i] != boards.Done {
			out.Open += n
		}
	}
	if board.Working > 0 {
		out.Working = l.N(board.Working, "{n} card in work|{n} cards in work")
	}
	if board.NeedsYou > 0 {
		out.NeedsYou = l.N(board.NeedsYou, "{n} needs you|{n} need you // cards")
	}
	return out
}

// boardColumn is a column with what stands in it.
type boardColumn struct {
	Id, Name string
	Count    int
	Cards    []cardLine
	Rest     int  // cards that are not shown
	New      bool // people write new cards here
	Empty    string
}

// cardLine is a card in a column or a list.
type cardLine struct {
	*prosav1.Card
	URL, Ref   string
	Wait       string // what it waits for, in a word or two
	Why        string // and in full
	Doing      string // what an agent does now
	Cost       string
	Find       string
	Open       bool // beside the board
	Land       string
	BoardURL   string
	Mine       bool // it was made by a person
	Asks       []runAsk
	ColumnName string
}

func newCardLine(l *i18n.Locale, csrf string, c *prosav1.Card) cardLine {
	out := cardLine{
		Card: c, URL: cardURL(c.BoardId, c.Number), Ref: boards.Ref(c.BoardId, c.Number), BoardURL: boardURL(c.BoardId),
		Cost: runCost(l, c.CostUsd), Mine: c.MadeBy.GetKind() != "agent", ColumnName: columnName(l, c.Column),
	}
	out.Wait, out.Why = cardWait(l, c)
	find := []string{c.Title, strconv.Itoa(int(c.Number))}
	for _, a := range c.Agents {
		find = append(find, a.Name)
		if a.State == runs.Running && out.Doing == "" {
			out.Doing = firstNonEmpty(activities.or(l, a.Activity), l.T("Working // a run"))
		}
		if a.State == runs.Waiting && a.Question != nil {
			out.Asks = append(out.Asks, runAsk{RunQuestion: questionIn(l, a.Question), RunID: a.RunId, CSRF: csrf, Agent: a.Name})
		}
	}
	out.Find = strings.Join(find, " ")
	return out
}

// cardWait says what a card waits for: in a word, and in a sentence.
func cardWait(l *i18n.Locale, c *prosav1.Card) (word, why string) {
	switch c.WaitsFor {
	case boards.WaitsQuestion:
		why = asks.or(l, c.WaitsText)
		if c.WaitsAgent != "" && why != "" {
			why = l.T("{agent} asks: {question}", "agent", c.WaitsAgent, "question", why)
		}
		return l.T("Asks you // a card"), why
	case boards.WaitsStuck:
		return l.T("Stuck // a card"), c.WaitsText
	case boards.WaitsFailed:
		return l.T("Failed // a card"), problems.or(l, c.WaitsText)
	case boards.WaitsLimit:
		switch {
		case c.Limits.GetMaxUsd() > 0 && c.SpentUsd >= c.Limits.MaxUsd*0.95:
			why = l.T("The money of this card is used up.")
		case c.Turns >= c.Limits.GetMaxTurns():
			why = l.T("The turns of this card are used up.")
		default: // several agents share what is left, and a machine has a limit too
			why = l.T("It stopped at the money that it had for this turn. Some is left on the card.")
		}
		return l.T("At its limit // a card"), why
	case boards.WaitsChanges:
		return l.T("To review // the changes of a run"), problems.or(l, c.WaitsText)
	}
	return "", ""
}

func boardColumns(l *i18n.Locale, csrf string, resp *prosav1.GetBoardResponse, open int32) []boardColumn {
	out := make([]boardColumn, 0, len(boards.Columns))
	for i, id := range boards.Columns {
		col := boardColumn{Id: id, Name: columnName(l, id), New: id == boards.Backlog || id == boards.Todo}
		for _, c := range resp.Cards {
			if c.Column == id {
				line := newCardLine(l, csrf, c)
				line.Open = c.Number == open
				col.Cards = append(col.Cards, line)
			}
		}
		if i < len(resp.Board.Counts) {
			col.Count = int(resp.Board.Counts[i])
		}
		col.Rest = max(0, col.Count-len(col.Cards))
		switch id {
		case boards.Doing:
			col.Empty = l.T("Cards come here by themselves while an agent works on them.")
		case boards.Blocked:
			col.Empty = l.T("What waits for you comes here.")
		case boards.Done:
			col.Empty = l.T("Nothing is done yet.")
		}
		out = append(out, col)
	}
	return out
}

// firstColumn is what a phone shows first, which has room for one column.
func firstColumn(cols []boardColumn) string {
	for _, id := range []string{boards.Blocked, boards.Doing, boards.Todo, boards.Backlog, boards.Done} {
		if i := slices.IndexFunc(cols, func(c boardColumn) bool { return c.Id == id }); i >= 0 && len(cols[i].Cards) > 0 {
			return id
		}
	}
	return boards.Backlog
}

// --- a card ----------------------------------------------------------------------

type cardPage struct {
	Full bool // whoever is asked works without asking
	cardLine
	CSRF     string
	Board    boardLine
	Text     template.HTML
	Made     []cardLine // by agents, from here
	RootURL  string     // the card whose limits it uses
	RootRef  string
	Seats    []seatLine
	AtWork   bool
	CanStop  bool
	Give     *giveForm
	Spent    string
	Columns  []option
	Files    []changeView
	Changed  string
	Settled  string
	CanKeep  bool
	Trouble  string // why the last decision did not work
	Talk     []noteLine
	Askable  []option
	AsksNow  bool // one of them is chosen already
	MadeWhen string
	MadeFull string
}

// seatLine is an agent on a card and how it stands there.
type seatLine struct {
	*prosav1.CardAgent
	URL      string // its conversation
	Status   runStatus
	Now      string
	Pulse    bool
	Cost     string
	Turns    string
	Error    string
	CrewURL  string
	Question *runAsk
}

func newSeatLine(l *i18n.Locale, csrf string, c *prosav1.Card, a *prosav1.CardAgent) seatLine {
	out := seatLine{CardAgent: a, Cost: runCost(l, a.CostUsd), Error: problems.or(l, a.Error), CrewURL: "/agents/crew/" + url.PathEscape(a.AgentId)}
	if a.RunId != "" {
		out.URL = "/agents/runs/" + a.RunId
		out.Status = statusOf(l, &prosav1.Run{State: a.State})
	}
	if a.Turns > 0 {
		out.Turns = l.N(a.Turns, "{n} turn|{n} turns")
	}
	switch {
	case a.State == runs.Running:
		out.Pulse, out.Now = true, firstNonEmpty(activities.or(l, a.Activity), l.T("Working // a run"))
	case a.State == runs.Queued:
		out.Now = l.T("Starts in a moment")
	case a.State == runs.Waiting:
		out.Now = l.T("Waits for your answer")
	case a.Waits:
		out.Now = l.T("Starts when the others are done")
	case a.State == runs.Failed || a.State == runs.Interrupted:
		out.Now = firstNonEmpty(out.Error, l.T("It did not get to the end."))
	case a.State == runs.Stopped:
		out.Now = l.T("Stopped // a run")
	case a.State == runs.Done:
		out.Now = l.T("Done // a run")
	case a.Starts == boards.StartsAsked:
		out.Now = l.T("Starts when somebody asks it")
	default:
		out.Now = l.T("Has not started")
	}
	return out
}

// noteLine is something that happened to a card: a comment, or a line.
type noteLine struct {
	*prosav1.CardNote
	Body           template.HTML
	Line           template.HTML
	Why            string
	When, WhenFull string
	RunURL, Who    string
	Asked          string
	Bad            bool
}

func newNoteLines(l *i18n.Locale, notes []*prosav1.CardNote) []noteLine {
	out := make([]noteLine, 0, len(notes))
	for i, n := range notes {
		// Starting with other limits is one thing to a reader. So is a card that
		// went back and forth by itself.
		if i+1 < len(notes) && n.Kind == "limits" && notes[i+1].Kind == "started" {
			continue
		}
		if byItself(n) && len(out) > 0 && byItself(out[len(out)-1].CardNote) {
			n = proto.CloneOf(n)
			n.From = out[len(out)-1].From
			out = out[:len(out)-1]
			if n.From == n.To {
				continue
			}
		}
		at := n.CreatedAt.AsTime()
		line := noteLine{CardNote: n, Who: authorName(n.By), When: dayTime(l, at), WhenFull: stampSeconds(l, at)}
		if n.By.GetRunId() != "" {
			line.RunURL = "/agents/runs/" + n.By.RunId
		}
		if n.Kind == "comment" {
			if line.Body = render.PlainText(n.Body); n.By.GetKind() == "agent" {
				line.Body = render.Markdown(n.Body)
			}
			line.Asked = l.List(n.Names)
			out = append(out, line)
			continue
		}
		line.Line, line.Why, line.Bad = noteWords(l, n)
		if line.Line != "" {
			out = append(out, line)
		}
	}
	return out
}

func byItself(n *prosav1.CardNote) bool { return n.Kind == "moved" && n.By.GetKind() == "prosa" }

func authorName(by *prosav1.Author) string {
	if by.GetKind() != "person" {
		return by.GetName()
	}
	return personName(by.GetName())
}

// personName is short, because people are named by their address.
func personName(address string) string {
	name, _, _ := strings.Cut(address, "@")
	return name
}

func noteWords(l *i18n.Locale, n *prosav1.CardNote) (line template.HTML, why string, bad bool) {
	who, names := authorName(n.By), l.List(n.Names)
	switch n.Kind {
	case "made":
		return l.Rich("*{who}* made this card", "who", who), "", false
	case "moved":
		from, to := columnName(l, n.From), columnName(l, n.To)
		if n.By.GetKind() == "prosa" {
			return l.Rich("Went from {from} to {to} // a card, by itself", "from", from, "to", to), "", false
		}
		return l.Rich("*{who}* moved this from {from} to {to}", "who", who, "from", from, "to", to), n.Body, false
	case "edited":
		return l.Rich("*{who}* changed the text", "who", who), "", false
	case "started":
		return l.Rich("*{who}* gave this to {names}", "who", who, "names", names), "", false
	case "stopped":
		return l.Rich("*{who}* stopped the work", "who", who), "", false
	case "limits":
		return l.Rich("*{who}* changed the limits", "who", who), "", false
	case "ended":
		if n.To == runs.Stopped {
			return l.Rich("*{who}* stopped", "who", who), "", false
		}
		return l.Rich("*{who}* did not get to the end", "who", who), problems.or(l, n.Body), true
	case "settled":
		switch n.To {
		case runs.OrderKeep:
			return l.Rich("*{who}* kept the changes", "who", who), "", false
		case runs.OrderBranch:
			return l.Rich("*{who}* left the changes on a branch", "who", who), "", false
		}
		return l.Rich("*{who}* threw the changes away", "who", who), "", false
	case "halted":
		switch n.To {
		case boards.WaitsLimit:
			return template.HTML(template.HTMLEscapeString(l.T("The card is at its limit, so nobody else starts."))), "", true // #nosec G203 -- escaped
		case boards.WaitsFailed:
			return template.HTML(template.HTMLEscapeString(l.T("The work stopped here."))), "", true // #nosec G203 -- escaped
		}
	}
	return "", "", false
}

// giveForm says who works on a card, and within which limits.
type giveForm struct {
	Rows     []giveRow
	Freedoms []option
	MaxUSD   string
	MaxTurns int32
	MayAsk   bool
	MayStart bool
	NoFolder bool
	Shared   string // the card whose limits count
	Order    string // the agents of the card as they were, for those that share a step
	Open     bool
}

type giveRow struct {
	Agent   *prosav1.Agent
	Choices []option
}

// The order in which agents start, as a form says it.
var giveSteps = []string{i18n.Msg("First // the order in which agents start"), i18n.Msg("Second // the order in which agents start"), i18n.Msg("Third // the order in which agents start"), i18n.Msg("Fourth // the order in which agents start"), i18n.Msg("Fifth // the order in which agents start")}

var (
	inSharedCopy  = i18n.Msg("Changes files in a copy that all agents of this card share.")
	inCopyPerhaps = i18n.Msg("Changes files in a copy, or in the folder itself when it has no git.")
)

func newGiveForm(l *i18n.Locale, c *prosav1.Card, b *prosav1.Board, m *prosav1.Machine, crew []*prosav1.Agent) *giveForm {
	f := &giveForm{
		MaxUSD: strconv.FormatFloat(c.Limits.GetMaxUsd(), 'f', -1, 64), MaxTurns: c.Limits.GetMaxTurns(),
		MayAsk: c.Limits.GetMayAsk(), MayStart: c.Limits.GetMayStart(), NoFolder: b.Folder == "", Open: len(c.Agents) == 0,
	}
	if c.Root > 0 {
		f.Shared = boards.Ref(c.BoardId, c.Root)
	}
	step, at := map[string]string{}, 0 // nobody comes after nobody
	if slices.ContainsFunc(c.Agents, func(a *prosav1.CardAgent) bool { return a.Starts == boards.StartsNow }) {
		at = 1
	}
	for _, a := range c.Agents {
		f.Order += a.AgentId + " "
		switch a.Starts {
		case boards.StartsNow:
			step[a.AgentId] = "1"
		case boards.StartsAfter:
			at = min(at+1, len(giveSteps))
			step[a.AgentId] = strconv.Itoa(at)
		default:
			step[a.AgentId] = boards.StartsAsked
		}
	}
	crew = slices.Clone(crew)
	slices.SortStableFunc(crew, func(a, b *prosav1.Agent) int {
		on := func(a *prosav1.Agent) int { return cmp.Compare(len(step[a.Id]), 0) }
		return cmp.Or(on(b)-on(a), l.Compare(a.Name, b.Name))
	})
	steps := min(len(crew), len(giveSteps))
	for _, a := range crew {
		if a.Removed && step[a.Id] == "" {
			continue
		}
		row := giveRow{Agent: a, Choices: []option{{Label: l.T("Not on it // an agent, on a card"), Selected: step[a.Id] == ""}}}
		for n := 1; n <= steps; n++ {
			v := strconv.Itoa(n)
			row.Choices = append(row.Choices, option{Value: v, Label: l.T(giveSteps[n-1]), Selected: step[a.Id] == v})
		}
		row.Choices = append(row.Choices, option{Value: boards.StartsAsked, Label: l.T("When asked // an agent starts"), Selected: step[a.Id] == boards.StartsAsked})
		f.Rows = append(f.Rows, row)
	}
	want := c.Limits.GetFreedom() // Full is only there while the work that it was chosen for goes on
	edit := inSharedCopy
	if m != nil {
		switch in := folderWith(m, b.Folder); {
		case in == nil || in.Git:
		case in.Path == b.Folder:
			edit = inProject
		default:
			edit = inCopyPerhaps
		}
	}
	f.Freedoms = []option{
		{Value: runs.Look, Label: freedomName(l, runs.Look), Note: l.T("Reads and answers. Changes nothing.")},
		{Value: runs.Edit, Label: freedomName(l, runs.Edit), Note: l.T(edit)},
		{Value: runs.Full, Label: freedomName(l, runs.Full), Note: l.T("Does anything there without asking.")},
	}
	for i := range f.Freedoms {
		o := &f.Freedoms[i]
		if m != nil && !runs.Within(o.Value, m.MaxFreedom) {
			o.Disabled, o.Note = true, l.T("Not allowed on {machine}.", "machine", m.Name)
			if want == o.Value {
				want = runs.Look
			}
		}
	}
	for i := range f.Freedoms {
		f.Freedoms[i].Selected = f.Freedoms[i].Value == want
	}
	return f
}

// seatsOf reads who is on a card from the form: those of the first step start
// together, and the others one after another, in the order of their steps. Those
// that share a step stay in the order they had.
func seatsOf(form url.Values) []*prosav1.CardSeat {
	type seat struct {
		id   string
		step int
	}
	var list []seat
	for name, v := range form {
		id, ok := strings.CutPrefix(name, "seat-")
		if !ok || v[0] == "" {
			continue
		}
		n, err := strconv.Atoi(v[0])
		if err != nil {
			n = len(giveSteps) + 1
		}
		list = append(list, seat{id, n})
	}
	was := strings.Fields(form.Get("order"))
	place := func(s seat) int {
		if i := slices.Index(was, s.id); i >= 0 {
			return i
		}
		return len(was)
	}
	slices.SortFunc(list, func(a, b seat) int { return cmp.Or(a.step-b.step, place(a)-place(b), strings.Compare(a.id, b.id)) })
	out := make([]*prosav1.CardSeat, 0, len(list))
	for _, s := range list {
		starts := boards.StartsAfter
		switch {
		case s.step > len(giveSteps):
			starts = boards.StartsAsked
		case s.step == list[0].step:
			starts = boards.StartsNow
		}
		out = append(out, &prosav1.CardSeat{Agent: s.id, Starts: starts})
	}
	return out
}

func newCardPage(l *i18n.Locale, csrf string, resp *prosav1.GetCardResponse, crew []*prosav1.Agent, m *prosav1.Machine) *cardPage {
	c := resp.Card
	out := &cardPage{cardLine: newCardLine(l, csrf, c), Full: c.Limits.GetFreedom() == runs.Full, CSRF: csrf, Text: render.Markdown(c.Body), Talk: newNoteLines(l, resp.Notes)}
	made := c.CreatedAt.AsTime()
	out.MadeWhen, out.MadeFull = relativeTime(l, made), stampSeconds(l, made)
	if c.Root > 0 {
		out.RootURL, out.RootRef = cardURL(c.BoardId, c.Root), boards.Ref(c.BoardId, c.Root)
	}
	for _, one := range resp.Made {
		out.Made = append(out.Made, newCardLine(l, csrf, one))
	}
	for _, a := range c.Agents {
		s := newSeatLine(l, csrf, c, a)
		out.AtWork = out.AtWork || a.State == runs.Running || a.State == runs.Queued || a.State == runs.Waiting
		out.CanStop = out.CanStop || out.AtWork || a.Waits
		out.Seats = append(out.Seats, s)
	}
	for _, id := range boards.Columns {
		out.Columns = append(out.Columns, option{Value: id, Label: columnName(l, id), Selected: id == c.Column})
	}
	out.Give = newGiveForm(l, c, resp.Board, m, crew)
	if limit := c.Limits.GetMaxUsd(); limit > 0 {
		out.Spent = l.T("{spent} of {limit}, {n} of {most} turns // what the agents of a card used", "spent", firstNonEmpty(runCost(l, c.SpentUsd), l.USD(0)), "limit", l.USD(limit), "n", c.Turns, "most", c.Limits.MaxTurns)
	}
	for _, a := range crew {
		if !a.Removed {
			// An answer to the one that is stuck is meant for it.
			goesOn := c.WaitsAgent == a.Name && (c.WaitsFor == boards.WaitsStuck || c.WaitsFor == boards.WaitsFailed)
			out.AsksNow = out.AsksNow || goesOn
			out.Askable = append(out.Askable, option{Value: a.Id, Label: a.Name, Selected: goesOn})
		}
	}
	out.files(l, resp)
	return out
}

func (p *cardPage) files(l *i18n.Locale, resp *prosav1.GetCardResponse) {
	c := resp.Card
	p.Files = newChangeViews(l, resp.Changes, true)
	if c.FilesChanged > 0 {
		p.Changed = commas(l.N(c.FilesChanged, "{n} file|{n} files"), "+"+l.Int(int64(c.LinesAdded))+" −"+l.Int(int64(c.LinesRemoved)))
	}
	p.Trouble = problems.or(l, c.Problem)
	switch {
	case c.Settling == runs.OrderKeep:
		p.Settled = l.T("Bringing the changes into the project") + "."
	case c.Settling == runs.OrderBranch:
		p.Settled = l.T("Putting the changes on a branch") + "."
	case c.Settling == runs.OrderDiscard:
		p.Settled = l.T("Throwing the changes away") + "."
	case c.Review == runs.ReviewKept:
		p.Settled = l.T("Kept. These changes are in your project.")
	case c.Review == runs.ReviewBranched:
		p.Settled = l.T("On the branch {branch}, which waits in your project.", "branch", c.Branch)
	case c.Review == runs.ReviewDiscarded:
		p.Settled = l.T("Thrown away. Nothing of this is in your project.")
	case c.Review == runs.ReviewOpen && p.AtWork:
		p.Settled = l.T("The changes so far. You decide about them when everybody is done.")
	case c.Review == runs.ReviewOpen:
		p.CanKeep = true
	}
}
