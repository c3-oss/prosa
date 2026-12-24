package panel

import (
	"net/http"
	"net/url"
	"slices"
	"strings"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/i18n"
)

// ownName stands for the viewer among the names that the panel remembers, which
// are for every language.
var ownName = i18n.Msg("You // whose sessions")

func whoseName(l *i18n.Locale, name string) string {
	if name == ownName {
		return l.T(ownName)
	}
	return name
}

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
	out := map[string]string{v.Person.Id: ownName}
	for _, p := range v.People {
		out[p.Id] = p.Name
	}
	return out
}

// whose is the page's choice in words, "" for themselves.
func (v *viewer) whose(l *i18n.Locale) string {
	if v.Who == whoEveryone {
		return l.T("Everyone")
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
	l, v := langOf(r), viewerFrom(r.Context())
	if len(v.People) == 0 {
		return nil
	}
	q = stripQuery(q, "session", "page")
	pick := func(who, label, note string) choice {
		return choice{Label: label, Note: note, URL: withQuery(action, q, "who", who), Current: v.Who == who}
	}
	m := &whoMenu{Summary: l.T(ownName), Active: v.Who != "", Search: len(v.People) > 10}
	if m.Active {
		if m.Summary = v.whose(l); m.Summary == "" {
			m.Summary = l.T("Nobody you see")
		}
	}
	m.Groups = []whoGroup{{Choices: []choice{pick("", l.T(ownName), ""), pick(whoEveryone, l.T("Everyone you see"), "")}}}
	if len(v.Teams) > 0 {
		teams := whoGroup{Label: l.T("Teams")}
		for _, t := range slices.SortedFunc(slices.Values(v.Teams), func(a, b *prosav1.Team) int { return l.Compare(a.Name, b.Name) }) {
			teams.Choices = append(teams.Choices, pick(t.Id, t.Name, ""))
		}
		m.Groups = append(m.Groups, teams)
	}
	people, left := whoGroup{Label: l.T("People")}, whoGroup{Label: l.T("No longer here")}
	for _, p := range byName(l, v.People) {
		note := ""
		if p.Level == seeFigures {
			note = l.T("Usage only")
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
	m.Note = v.unseen(l)
	if left := leftOut(l, q); left != "" && v.figuresOnly() > 0 {
		m.Note += " " + left
	}
	return m
}

func byName(l *i18n.Locale, people []*prosav1.Person) []*prosav1.Person {
	return slices.SortedStableFunc(slices.Values(people), func(a, b *prosav1.Person) int { return l.Compare(a.Name, b.Name) })
}

// leftOut says why figures are missing from what a filter leaves: they do not say
// what it asks for.
func leftOut(l *i18n.Locale, q url.Values) string {
	if strings.TrimSpace(q.Get("q")) != "" {
		return l.T("A search does not look there.")
	}
	var asked []string
	for _, f := range []struct{ says, params string }{
		{i18n.Msg("Sessions of which you see only the usage do not say the profile, so this filter leaves them out."), "profile"},
		{i18n.Msg("Sessions of which you see only the usage do not say the device, so this filter leaves them out."), "device device_name device_id"},
		{i18n.Msg("Sessions of which you see only the usage do not say the kind, so this filter leaves them out."), "kind"},
	} {
		if slices.ContainsFunc(strings.Fields(f.params), q.Has) {
			asked = append(asked, f.says)
		}
	}
	switch len(asked) {
	case 0:
		return ""
	case 1:
		return l.T(asked[0])
	}
	return l.T("Sessions of which you see only the usage do not say what these filters ask for, so the filters leave them out.")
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

// partly is a text for a page about sessions of which some show only figures, and
// one for when all of them do or none does.
type partly struct{ whole, part string }

// Why a list is empty, when nobody can know if it is: there are only figures, or
// some of the sessions can be read.
var (
	noToolCalls = partly{i18n.Msg("The usage you see here does not say which tools were used."), i18n.Msg("No tool calls in the sessions you can read.")}
	noKinds     = partly{i18n.Msg("The usage you see here does not say which sessions were special."), i18n.Msg("No special sessions among those you can read.")}
	noErrors    = partly{i18n.Msg("The usage you see here does not say if an error was mentioned."), i18n.Msg("Nothing flagged in the sessions you can read.")}
)

// What a list shows, of all sessions or of those that can be read.
var (
	mostUsed     = partly{i18n.Msg("Most used, by calls"), i18n.Msg("Most used by calls, in the sessions you can read")}
	specialKinds = partly{i18n.Msg("Sessions that ran as a goal, workflow, loop or orchestrator"), i18n.Msg("Sessions you can read that ran as a goal, workflow, loop or orchestrator")}
	flaggedNote  = partly{i18n.Msg("Flagged sessions, and their share of the model's sessions"), i18n.Msg("Flagged sessions, and their share of the model's sessions that you can read")}
)

// notShown stands where a page would say that there is nothing, when that is not
// known. It is "" when it is.
func notShown(l *i18n.Locale, facts []*fact, why partly) string {
	switch hidden := unread(facts); {
	case hidden == 0:
		return ""
	case hidden == len(facts):
		return l.T(why.whole)
	}
	return l.T(why.part)
}

// readOnly names a list, and says when it is not of all sessions here.
func readOnly(l *i18n.Locale, facts []*fact, what partly) string {
	if hidden := unread(facts); hidden == 0 || hidden == len(facts) {
		return l.T(what.whole)
	}
	return l.T(what.part)
}

// unseen says what a page about others leaves out.
func (v *viewer) unseen(l *i18n.Locale) string {
	if v.Who == "" {
		return ""
	}
	ids, known := v.about(v.Who)
	if !known {
		return l.T("You do not see anyone here.")
	}
	figures := v.figuresOnly()
	switch {
	case figures == 0:
		return ""
	case len(ids) == 1:
		return l.T("You see only the usage of {name}: when, for how long, project, tokens and spend. What was said stays with them.", "name", v.whose(l))
	}
	return l.N(figures, "You see only the usage of {n} person here. What was said stays with them.|You see only the usage of {n} people here. What was said stays with them.")
}

// who is the choice of a page, "" without a viewer.
func (v *viewer) who() string {
	if v == nil {
		return ""
	}
	return v.Who
}

// voice is the language that a page speaks of its sessions in. Those of others
// are not "your sessions".
func (v *viewer) voice(l *i18n.Locale) *i18n.Locale {
	if v.who() == "" {
		return l
	}
	return l.Swapping(ofOthers)
}

// ofOthers has the sentences to the viewer about their own work, and how a page
// about others says each.
var ofOthers = map[string]string{
	"{when} you worked outside of any project // when: Yesterday, or: In the last 7 days": i18n.Msg("{when} the work was outside of any project // when: Yesterday, or: In the last 7 days"),
	"{when} you worked mostly on {projects} // when: Yesterday, or: In the last 7 days":   i18n.Msg("{when} the work was mostly on {projects} // when: Yesterday, or: In the last 7 days"),
	"{when} you worked on {projects} // when: Yesterday, or: In the last 7 days":          i18n.Msg("{when} the work was on {projects} // when: Yesterday, or: In the last 7 days"),

	"{when}, {share} of your sessions were in {first}, then {rest}": i18n.Msg("{when}, {share} of the sessions were in {first}, then {rest}"),
	"{when}, {share} of your tokens were in {first}, then {rest}":   i18n.Msg("{when}, {share} of the tokens were in {first}, then {rest}"),
	"{when}, {share} of your spend was in {first}, then {rest}":     i18n.Msg("{when}, {share} of the spend was in {first}, then {rest}"),
	"{region} holds {share} of your sessions, in {projects}":        i18n.Msg("{region} holds {share} of the sessions, in {projects}"),
	"{region} holds {share} of your tokens, in {projects}":          i18n.Msg("{region} holds {share} of the tokens, in {projects}"),
	"{region} holds {share} of your spend, in {projects}":           i18n.Msg("{region} holds {share} of the spend, in {projects}"),

	"all started by you // sessions":                                              i18n.Msg("all started by a person // sessions"),
	"{n} started by you, {subagents}|{n} started by you, {subagents} // sessions": i18n.Msg("{n} started by a person, {subagents}|{n} started by a person, {subagents} // sessions"),
	"Your busiest project of {n}":                                                 i18n.Msg("The busiest project of {n}"),

	"All of your sessions // before: start between 2 PM and 6 PM":             i18n.Msg("All of the sessions // before: start between 2 PM and 6 PM"),
	"Nearly all of your sessions // before: start between 2 PM and 6 PM":      i18n.Msg("Nearly all of the sessions // before: start between 2 PM and 6 PM"),
	"Most of your sessions // before: start between 2 PM and 6 PM":            i18n.Msg("Most of the sessions // before: start between 2 PM and 6 PM"),
	"More than half of your sessions // before: start between 2 PM and 6 PM":  i18n.Msg("More than half of the sessions // before: start between 2 PM and 6 PM"),
	"About half of your sessions // before: start between 2 PM and 6 PM":      i18n.Msg("About half of the sessions // before: start between 2 PM and 6 PM"),
	"Nearly half of your sessions // before: start between 2 PM and 6 PM":     i18n.Msg("Nearly half of the sessions // before: start between 2 PM and 6 PM"),
	"About a third of your sessions // before: start between 2 PM and 6 PM":   i18n.Msg("About a third of the sessions // before: start between 2 PM and 6 PM"),
	"About a quarter of your sessions // before: start between 2 PM and 6 PM": i18n.Msg("About a quarter of the sessions // before: start between 2 PM and 6 PM"),
	"{share} of your sessions // before: start between 2 PM and 6 PM":         i18n.Msg("{share} of the sessions // before: start between 2 PM and 6 PM"),

	"*{first}* and *{second}* each ran *{share}* of your sessions.":              i18n.Msg("*{first}* and *{second}* each ran *{share}* of the sessions."),
	"*{first}* ran *{share}* of your sessions, ahead of *{second}* with {next}.": i18n.Msg("*{first}* ran *{share}* of the sessions, ahead of *{second}* with {next}."),
	"*{name}* ran *{share}* of your sessions and took *{spend}* of the spend.":   i18n.Msg("*{name}* ran *{share}* of the sessions and took *{spend}* of the spend."),
	"*{name}* ran *{share}* of your sessions.":                                   i18n.Msg("*{name}* ran *{share}* of the sessions."),
	"*{first}* ran *{share}* of your sessions and *{second}* {next}.":            i18n.Msg("*{first}* ran *{share}* of the sessions and *{second}* {next}."),

	"Subagents used *{share} of your tokens* in {n} session.|Subagents used *{share} of your tokens* in {n} sessions.":                                                                                      i18n.Msg("Subagents used *{share} of the tokens* in {n} session.|Subagents used *{share} of the tokens* in {n} sessions."),
	"Subagents used *{share} of your tokens* in {n} session, up from {before} {when}.|Subagents used *{share} of your tokens* in {n} sessions, up from {before} {when}. // when: in the 30 days before":     i18n.Msg("Subagents used *{share} of the tokens* in {n} session, up from {before} {when}.|Subagents used *{share} of the tokens* in {n} sessions, up from {before} {when}. // when: in the 30 days before"),
	"Subagents used *{share} of your tokens* in {n} session, down from {before} {when}.|Subagents used *{share} of your tokens* in {n} sessions, down from {before} {when}. // when: in the 30 days before": i18n.Msg("Subagents used *{share} of the tokens* in {n} session, down from {before} {when}.|Subagents used *{share} of the tokens* in {n} sessions, down from {before} {when}. // when: in the 30 days before"),

	"*{share} of your sessions* mention an error, {n} in all.": i18n.Msg("*{share} of the sessions* mention an error, {n} in all."),
}
