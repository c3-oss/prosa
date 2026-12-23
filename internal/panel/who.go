package panel

import (
	"cmp"
	"net/http"
	"net/url"
	"slices"
	"strings"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
)

// whoMenu chooses whose sessions a page is about. Each choice is a link, because
// a page is about one of them.
type whoMenu struct {
	Summary string
	Active  bool
	Search  bool
	Groups  []whoGroup
	Note    string // says what cannot be seen of the choice
}

type whoGroup struct {
	Label   string
	Choices []choice
}

// names are the people of a page about others, by ID. A page about the viewer
// alone needs none.
func (v *viewer) names() map[string]string {
	if v.Who == "" {
		return nil
	}
	out := map[string]string{v.Person.Id: "You"}
	for _, p := range v.People {
		out[p.Id] = p.Name
	}
	return out
}

// whose is the page's choice in words, "" for themselves.
func (v *viewer) whose() string {
	if v.Who == whoEveryone {
		return "Everyone"
	}
	for _, t := range v.Teams {
		if t.Id == v.Who {
			return t.Name
		}
	}
	if p := v.person(v.Who); p != nil && v.Who != "" {
		return p.Name
	}
	return ""
}

// teamNames are the teams of a person that the viewer knows of.
func teamNames(p *prosav1.Person, teams []*prosav1.Team) string {
	var out []string
	for _, t := range teams {
		for _, id := range p.TeamIds {
			if id == t.Id {
				out = append(out, t.Name)
			}
		}
	}
	return strings.Join(out, ", ")
}

// newWhoMenu is nil for someone who sees nobody else.
func newWhoMenu(r *http.Request, action string, q url.Values) *whoMenu {
	v := viewerFrom(r.Context())
	if len(v.People) == 0 {
		return nil
	}
	q = stripQuery(q, "session", "page")
	pick := func(who, label, note string) choice {
		return choice{Label: label, Note: note, URL: withQuery(action, q, "who", who), Current: v.Who == who}
	}
	m := &whoMenu{Summary: "You", Active: v.Who != "", Search: len(v.People) > 10}
	if m.Active {
		if m.Summary = v.whose(); m.Summary == "" {
			m.Summary = "Nobody you see"
		}
	}
	m.Groups = []whoGroup{{Choices: []choice{pick("", "You", ""), pick(whoEveryone, "Everyone you see", "")}}}
	if len(v.Teams) > 0 {
		teams := whoGroup{Label: "Teams"}
		for _, t := range v.Teams {
			teams.Choices = append(teams.Choices, pick(t.Id, t.Name, ""))
		}
		m.Groups = append(m.Groups, teams)
	}
	people, left := whoGroup{Label: "People"}, whoGroup{Label: "No longer here"}
	for _, p := range v.People {
		note := ""
		if p.Level == seeFigures {
			note = "figures"
		}
		if p.LeftAt != nil {
			left.Choices = append(left.Choices, pick(p.Id, p.Name, note))
		} else {
			people.Choices = append(people.Choices, pick(p.Id, p.Name, note))
		}
	}
	for _, g := range []whoGroup{people, left} {
		if len(g.Choices) > 0 {
			m.Groups = append(m.Groups, g)
		}
	}
	m.Note = v.unseen()
	if left := leftOut(q); left != "" && v.figuresOnly() > 0 {
		m.Note += " " + left
	}
	return m
}

// leftOut says why figures are missing from what a filter leaves: they do not say
// what it asks for.
func leftOut(q url.Values) string {
	if strings.TrimSpace(q.Get("q")) != "" {
		return "A search does not look there."
	}
	var asked []string
	for _, f := range []struct{ name, params string }{{"profile", "profile"}, {"device", "device device_name device_id"}, {"kind", "kind"}} {
		if slices.ContainsFunc(strings.Fields(f.params), q.Has) {
			asked = append(asked, f.name)
		}
	}
	if len(asked) == 0 {
		return ""
	}
	return "Figures do not say the " + naming(asked, 3) + ", so this filter leaves them out."
}

// figuresOnly counts those the page is about of whom the viewer sees no more than
// figures.
func (v *viewer) figuresOnly() int {
	ids, _ := v.about(v.Who)
	n := 0
	for _, p := range v.People {
		if (v.Who == whoEveryone || slices.Contains(ids, p.Id)) && p.Level == seeFigures {
			n++
		}
	}
	return n
}

// unread is how many of the sessions show only figures. What is read from what
// was said is not known of them.
func unread(facts []*fact) int {
	n := 0
	for _, f := range facts {
		if f.S.GetFiguresOnly() {
			n++
		}
	}
	return n
}

// notShown stands where a page would say that there is nothing, when that is not
// known. It is "" when it is. what is in the plural, like "tool calls".
func notShown(facts []*fact, what string) string {
	switch hidden := unread(facts); {
	case hidden == 0:
		return ""
	case hidden == len(facts):
		return "The figures you see here do not say anything about " + what + "."
	}
	return "No " + what + " in the sessions you can read."
}

// ofRead says that a list is not of all sessions here.
func ofRead(facts []*fact) string {
	if hidden := unread(facts); hidden == 0 || hidden == len(facts) {
		return ""
	}
	return ", in the sessions you can read"
}

// unseen says what a page about others leaves out.
func (v *viewer) unseen() string {
	if v.Who == "" {
		return ""
	}
	ids, known := v.about(v.Who)
	if !known {
		return "You do not see anyone here."
	}
	figures := v.figuresOnly()
	switch {
	case figures == 0:
		return ""
	case len(ids) == 1:
		return "You see " + possessive(v.whose()) + " figures: when, for how long, project, tokens and spend. What was said stays with them."
	}
	return "You see only the figures of " + pluralizeInt(figures, "person", "people") + " here. What was said stays with them."
}

func possessive(name string) string {
	if strings.HasSuffix(name, "s") {
		return name + "’"
	}
	return name + "’s"
}

// who is the choice of a page, "" without a viewer.
func (v *viewer) who() string {
	if v == nil {
		return ""
	}
	return v.Who
}

// tell turns a sentence written to the viewer into one about the choice of the
// page: "your sessions" become those of someone.
func (v *viewer) tell(text string) string {
	if v.who() == "" {
		return text
	}
	name := cmp.Or(v.whose(), "nobody")
	if v.Who == whoEveryone {
		name = "everyone"
	}
	return strings.NewReplacer(
		"Your ", possessive(strings.ToUpper(name[:1])+name[1:])+" ", "your ", possessive(name)+" ",
		" you worked", " "+name+" worked", "started by you", "started by a person",
	).Replace(text)
}

func (v *viewer) tellNotes(figures []figure) []figure {
	for i := range figures {
		figures[i].Note = v.tell(figures[i].Note)
	}
	return figures
}

func (s *insightsScope) tell(parts []textPart) []textPart {
	for i := range parts {
		parts[i].Text = s.viewer.tell(parts[i].Text)
	}
	return parts
}
