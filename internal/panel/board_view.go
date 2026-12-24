package panel

import (
	"cmp"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/boards"
	"github.com/c3-oss/prosa/internal/i18n"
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

// boardLine is a board by its name, in the color of its project.
type boardLine struct {
	*prosav1.Board
	URL, Land string
	Current   bool
}

func boardPlace(b *prosav1.Board) place {
	if at := firstNonEmpty(b.Remote, b.Folder); at != "" {
		return placeOf(at)
	}
	return place{Region: regionUnscoped, Name: b.Name, Slug: b.Id, Site: b.Id}
}

func (p *Panel) boardLines(r *http.Request, list []*prosav1.Board, current string) []boardLine {
	regions := make([]string, 0, len(list))
	for _, b := range list {
		regions = append(regions, boardPlace(b).Region)
	}
	fam := p.familiesFor(r, regions)
	out := make([]boardLine, 0, len(list))
	for _, b := range list {
		out = append(out, boardLine{Board: b, URL: boardURL(b.Id), Land: fam.land(boardPlace(b)), Current: b.Id == current})
	}
	return out
}

// boardHead is what stands over the columns.
type boardHead struct {
	boardLine
	CSRF   string
	Others []boardLine // every board, this one too
	Crew   []crewFace
	More   int // agents without room here
	Menu   rowMenu
}

// crewFace is an agent over its board. It shows only its cards, or goes on a card.
type crewFace struct {
	faceLine
	Busy bool
	Says string // its name and what it does
}

const shownCrew = 8

func newBoardHead(l *i18n.Locale, csrf string, lines []boardLine, resp *prosav1.GetBoardResponse, crew []*prosav1.Agent, m *prosav1.Machine) boardHead {
	b := resp.Board
	head := boardHead{CSRF: csrf, Others: lines}
	for _, one := range lines {
		if one.Current {
			head.boardLine = one
		}
	}
	here, busy := map[string]int{}, map[string]bool{}
	for _, c := range resp.Cards {
		for _, a := range c.Agents {
			here[a.AgentId]++
			busy[a.AgentId] = busy[a.AgentId] || a.State == runs.Running && awayName(m) == ""
		}
	}
	crew = slices.DeleteFunc(slices.Clone(crew), func(a *prosav1.Agent) bool { return a.Removed })
	slices.SortStableFunc(crew, func(a, b *prosav1.Agent) int {
		return cmp.Or(min(here[b.Id], 1)-min(here[a.Id], 1), l.Compare(a.Name, b.Name))
	})
	head.More = max(0, len(crew)-shownCrew)
	for _, a := range crew[:min(len(crew), shownCrew)] {
		f := crewFace{faceLine: faceLine{ID: a.Id, Name: a.Name, Face: faceOf(a.Face, a.RunsOn)}, Busy: busy[a.Id], Says: a.Name}
		if f.Busy {
			f.Says = l.T("{agent} is working", "agent", a.Name)
		}
		head.Crew = append(head.Crew, f)
	}
	head.Menu = rowMenu{Name: b.Name, CSRF: csrf, Items: []menuItem{
		{Label: l.T("Find a card"), URL: "#board-find"},
		{Label: l.T("Board settings"), URL: head.URL + "/settings", Dialog: true},
	}}
	if b.Remote != "" || b.Folder != "" {
		head.Menu.Items = append(head.Menu.Items, menuItem{Label: l.T("Open the project"), URL: placeURL(boardPlace(b).Slug)})
	}
	head.Menu.Items = append(head.Menu.Items, menuItem{
		Label: l.T("Delete board"), Post: head.URL + "/delete", Danger: true, Stay: true,
		Confirm: l.T("Delete the board {name}? Its cards go with it. The project stays as it is.", "name", b.Name),
	})
	return head
}

// boardColumn is a column with what stands in it.
type boardColumn struct {
	ID, Name string
	Count    int
	Cards    []cardLine
	Rest     int  // cards that are not shown
	New      bool // people write new cards here
	Writing  bool // the field for one is open
}

// faceLine is an agent with its face.
type faceLine struct {
	ID, Name string
	Face     template.HTML
}

// cardLine is a card in a column.
type cardLine struct {
	*prosav1.Card
	URL, CSRF  string
	Go         string // what waits for the person, as a thing to do: "Answer Mason"
	Bad        bool
	Now, Since string // "Mason is working", "4 min"
	Faces      faces
	Who, Find  string // the agents on it, for the filter and the search
	Start      string // who starts and what that may cost, when somebody can
	Finished   bool
	Away       bool // its machine is
}

func newCardLine(l *i18n.Locale, csrf string, c *prosav1.Card, b *prosav1.Board, m *prosav1.Machine) cardLine {
	out := cardLine{Card: c, URL: cardURL(c.BoardId, c.Number), CSRF: csrf, Finished: c.Column == boards.Done}
	out.Go, out.Bad = cardGo(l, c)
	who, find := make([]string, 0, len(c.Agents)), []string{c.Title, strconv.Itoa(int(c.Number))}
	for _, a := range c.Agents {
		who, find = append(who, a.AgentId), append(find, a.Name)
	}
	out.Who, out.Find = strings.Join(who, " "), strings.Join(find, " ")
	if len(c.Agents) > 0 {
		out.Faces = newFaces(l.T("Assignees"), cardFaces(c.Agents), 3)
	}
	if out.Go == "" {
		out.Now, out.Since = cardNow(l, c)
		if away := awayName(m); away != "" && out.Now != "" {
			out.Now, out.Since, out.Away = cardAway(l, c, away), "", true
		}
	}
	if s := newStart(l, c, b); s.Can && !s.Again && out.Go == "" && !out.Finished {
		out.Start = s.Names + ". " + s.Cost
	}
	return out
}

func cardFaces(agents []*prosav1.CardAgent) []face {
	out := make([]face, 0, len(agents))
	for _, a := range agents {
		out = append(out, face{Name: a.Name, Drawn: faceOf(a.Face, a.RunsOn)})
	}
	return out
}

// cardGo is what a card waits for, as the thing that the person does about it.
func cardGo(l *i18n.Locale, c *prosav1.Card) (words string, bad bool) {
	switch c.WaitsFor {
	case boards.WaitsQuestion:
		for _, a := range c.Agents {
			if a.State == runs.Waiting && a.Question.GetKind() == runs.Permission && a.Question.GetTool() == "Bash" {
				return l.T("Allow a command"), false
			}
		}
		return l.T("Answer {agent}", "agent", c.WaitsAgent), false
	case boards.WaitsStuck:
		return l.T("Help {agent}", "agent", c.WaitsAgent), false
	case boards.WaitsFailed:
		return l.T("See what failed"), true
	case boards.WaitsLimit:
		return l.T("Raise the limit"), false
	case boards.WaitsChanges:
		return l.N(c.FilesChanged, "Review {n} file|Review {n} files"), false
	}
	return "", false
}

// cardNow says who works on a card, and since when.
func cardNow(l *i18n.Locale, c *prosav1.Card) (words, since string) {
	var at, next []string
	var began time.Time
	for _, a := range c.Agents {
		switch a.State {
		case runs.Running:
			if at = append(at, a.Name); a.Since != nil && (began.IsZero() || a.Since.AsTime().Before(began)) {
				began = a.Since.AsTime()
			}
		case runs.Queued:
			next = append(next, a.Name)
		}
	}
	if len(at) > 0 {
		words = l.N(len(at), "{agents} is working|{agents} are working", "agents", l.List(at))
		if !began.IsZero() {
			since = l.Length(max(nowFn().Sub(began), time.Minute))
		}
		return words, since
	}
	if len(next) > 0 {
		return l.N(len(next), "{agents} starts soon|{agents} start soon", "agents", l.List(next)), ""
	}
	return "", ""
}

// awayName is the name of a machine that is not there, or empty.
func awayName(m *prosav1.Machine) string {
	if m == nil || m.Online {
		return ""
	}
	return m.Name
}

// cardAway says what a card with an agent on a machine that is away waits for.
func cardAway(l *i18n.Locale, c *prosav1.Card, away string) string {
	var next []string
	for _, a := range c.Agents {
		if a.State == runs.Running {
			return l.T("{machine} is away", "machine", away)
		}
		if a.State == runs.Queued {
			next = append(next, a.Name)
		}
	}
	return l.N(len(next), "{agents} waits for {machine}, which is away|{agents} wait for {machine}, which is away", "agents", l.List(next), "machine", away)
}

// cardStart is who goes to work when somebody presses Start.
type cardStart struct {
	Can, Again  bool
	Names, Cost string // "Mason, then Rook", "Up to $2.00"
	Why         string // nobody can start, and why
	Fix         *menuItem
}

func newStart(l *i18n.Locale, c *prosav1.Card, b *prosav1.Board) cardStart {
	list, again := boards.Next(c)
	names := make([]string, 0, len(list))
	for _, a := range list {
		names, again = append(names, a.Name), again || a.RunId != ""
	}
	out := cardStart{Again: again}
	left := c.Limits.GetMaxUsd() - c.SpentUsd
	switch {
	case len(names) == 0:
		out.Names = l.T("Nobody is assigned")
	case atWorkOn(c):
		out.Why, _ = cardNow(l, c)
		if out.Why == "" {
			out.Why = l.T("{agent} waits for you", "agent", c.WaitsAgent)
		}
	case c.Settling != "":
		out.Why = l.T("The changes are being put away")
	case b.GetFolder() == "":
		out.Why, out.Fix = l.T("This board has no folder to work in"), &menuItem{Label: l.T("Choose one // a folder"), URL: boardURL(c.BoardId) + "/settings", Dialog: true}
	case left < 0.01 || c.Turns >= c.Limits.GetMaxTurns():
		out.Why, out.Fix = l.T("This card is at its limit"), &menuItem{Label: l.T("Change limits"), URL: cardURL(c.BoardId, c.Number) + "/limits", Dialog: true}
	default:
		out.Can, out.Names, out.Cost = true, names[0], l.T("Up to {amount} // that agents may spend", "amount", l.USD(left))
		for _, next := range names[1:] {
			out.Names = l.T("{one}, then {next} // the order in which agents work", "one", out.Names, "next", next)
		}
	}
	return out
}

// atWorkOn reports whether an agent works on the card, waits for an answer or is
// about to start.
func atWorkOn(c *prosav1.Card) bool {
	return slices.ContainsFunc(c.Agents, func(a *prosav1.CardAgent) bool {
		return a.State == runs.Running || a.State == runs.Queued || a.State == runs.Waiting
	})
}

func boardColumns(l *i18n.Locale, csrf string, resp *prosav1.GetBoardResponse, m *prosav1.Machine) []boardColumn {
	out := make([]boardColumn, 0, len(boards.Columns))
	for i, id := range boards.Columns {
		col := boardColumn{ID: id, Name: columnName(l, id), New: id == boards.Backlog || id == boards.Todo, Writing: id == boards.Todo && len(resp.Cards) == 0}
		for _, c := range resp.Cards {
			if c.Column == id {
				col.Cards = append(col.Cards, newCardLine(l, csrf, c, resp.Board, m))
			}
		}
		if i < len(resp.Board.Counts) {
			col.Count = int(resp.Board.Counts[i])
		}
		col.Rest = max(0, col.Count-len(col.Cards))
		out = append(out, col)
	}
	return out
}

// firstColumn is what a phone shows first, which has room for one column.
func firstColumn(cols []boardColumn) string {
	for _, id := range []string{boards.Blocked, boards.Doing, boards.Todo, boards.Backlog, boards.Done} {
		if i := slices.IndexFunc(cols, func(c boardColumn) bool { return c.ID == id }); i >= 0 && len(cols[i].Cards) > 0 {
			return id
		}
	}
	return boards.Todo
}

// assignees is the list of agents that opens from a card, with Start below it.
func assignees(l *i18n.Locale, csrf string, c *prosav1.Card, b *prosav1.Board, crew []*prosav1.Agent) chooser {
	at := cardURL(c.BoardId, c.Number)
	out := chooser{
		Name: "agent", Label: l.T("Assign agents"), Post: at + "/assign", CSRF: csrf, Many: true,
		None: l.T("You have no agents yet."), More: &menuItem{Label: l.T("New agent"), URL: "/agents/new"},
	}
	turn := map[string]int{}
	for i, a := range c.Agents {
		turn[a.AgentId] = i + 1
	}
	options := agentOptions(l, crew, turn)
	if len(options) == 0 {
		return out
	}
	out.Groups = []chooserGroup{{Options: options}}
	s := newStart(l, c, b)
	out.Foot = &chooserFoot{Post: at + "/start", Action: l.T("Start // agents on a card"), Text: s.Names, Note: s.Cost, Off: !s.Can}
	if s.Can && s.Again {
		out.Foot.Action = l.T("Start again // agents on a card")
	}
	if s.Why != "" {
		out.Foot.Action, out.Foot.Text, out.Foot.Note, out.Foot.Fix = "", s.Why, "", s.Fix
	}
	return out
}

// agentOptions are the agents to choose from. turn is the place of those who are chosen.
func agentOptions(l *i18n.Locale, crew []*prosav1.Agent, turn map[string]int) []chooserOption {
	crew = slices.DeleteFunc(slices.Clone(crew), func(a *prosav1.Agent) bool { return a.Removed && turn[a.Id] == 0 })
	// Those on it come first, and each place holds while the list is open.
	slices.SortStableFunc(crew, func(a, b *prosav1.Agent) int {
		return cmp.Or(cmp.Compare(min(turn[b.Id], 1), min(turn[a.Id], 1)), l.Compare(a.Name, b.Name))
	})
	out := make([]chooserOption, 0, len(crew))
	for _, a := range crew {
		o := chooserOption{Value: a.Id, Label: a.Name, Note: a.About, Face: faceOf(a.Face, a.RunsOn), Turn: turn[a.Id]}
		if a.Working > 0 {
			o.Tag = l.T("Busy // an agent, on another card or waiting for you")
		}
		out = append(out, o)
	}
	return out
}
