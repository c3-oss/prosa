package panel

import (
	"html/template"
	"time"

	"github.com/c3-oss/prosa/internal/i18n"
	"github.com/c3-oss/prosa/pkg/session"
)

// The views below are shared by every screen. Each is drawn by the template of
// the same role in templates/components.html.

// choice is one option of a row where a single one is on.
type choice struct {
	Value, Label, Title, URL string
	Land, Note               string
	Arrow                    string // "up" or "down" on a sorted column
	Keep                     string // the preference that choosing it saves
	Current                  bool
}

// figure is one number with its label. URL is set when choosing it redraws
// the page by that measure.
type figure struct {
	Label, Value, Title, Note string
	URL                       string
	Current                   bool
	Delta                     *kpiDelta
}

// newFigure builds a figure inside a template. A string after the value is
// its note, a *kpiDelta its change.
func newFigure(label, value string, rest ...any) figure {
	f := figure{Label: label, Value: value}
	for _, r := range rest {
		switch v := r.(type) {
		case string:
			f.Note = v
		case *kpiDelta:
			f.Delta = v
		}
	}
	return f
}

// Titled adds what shows on hover.
func (f figure) Titled(title string) figure {
	f.Title = title
	return f
}

// barRow is one line of a ranked list with a bar. Rate is a second figure.
type barRow struct {
	Name, Title, URL string
	Badge            template.HTML
	Value, Rate      string
	Count            int64
	Percent          float64
}

// legendRow names one series of a chart.
type legendRow struct {
	Name, Title, URL string
	Class            string
	Value            string
}

// formField is a field with its label. Problem is what the server has against its
// value, which stays as it was typed.
type formField struct {
	Name, Label, Hint  string
	Value, Placeholder string
	Problem            string
	Kind               string   // a type of <input>, or "long" for a <textarea>
	Choices            []choice // makes it a dropdown
	Optional           bool
	First              bool              // takes the focus
	Attrs              template.HTMLAttr // such as how long it may be
}

// thing is what a row of a table is about.
type thing struct {
	Face      template.HTML // an avatar or an icon
	Name, URL string
	Note      string // a second line
	Tag       string
	Off       bool // not in use anymore
}

// valueRow is a name, its value and what can be done with it.
type valueRow struct {
	Name        string
	Value       any // a text, or template.HTML
	Note        string
	Action, URL string
	Dialog      bool
}

// chooser finds one of many people, teams or agents by name. With Post it sends the
// choice at once, together with Fields. Without, it is a field of the form around it.
type chooser struct {
	Name, Label string
	Post, CSRF  string
	Fields      map[string]string
	OnlyFace    bool // for a card, where a name has no room
	Groups      []chooserGroup

	// Many is for several, in an order. A link with data-chooser opens it, and each
	// press is sent alone, with "on".
	Many bool
	None string // what it says without anybody to choose
	More *menuItem
	Foot *chooserFoot
}

// chooserFoot is what comes after choosing. Without an Action there is only the text,
// and Fix leads to what stands in the way.
type chooserFoot struct {
	Post, Action string
	Text, Note   string
	Off          bool
	Fix          *menuItem
}

// chooserGroup has its Label above its options, or none.
type chooserGroup struct {
	Label   string
	Options []chooserOption
}

type chooserOption struct {
	Value, Label, Note string
	Tag                string
	Face               template.HTML
	Current            bool
	Turn               int // its place among several, from 1
}

// rowMenu is what can be done with a thing, behind its "…".
type rowMenu struct {
	Name, CSRF string
	Items      []menuItem
}

// menuItem leads to URL, in a dialog where that is a form, or sends Fields to Post.
type menuItem struct {
	Label, URL string
	Dialog     bool
	Post       string
	Fields     map[string]string
	Confirm    string // the question before it
	Danger     bool
	Stay       bool // the page stays, and draws what changed
}

// blank is a page before the first thing is made.
type blank struct {
	Title, Text string
	Action, URL string
	Dialog      bool
}

// stage is one of the few steps that lead to something. URL goes back to one that
// is done.
type stage struct {
	Label, URL    string
	Number        int
	Done, Current bool
}

// newStages are named steps, with the one at that index open.
func newStages(at int, labels ...string) []stage {
	out := make([]stage, 0, len(labels))
	for i, label := range labels {
		out = append(out, stage{Label: label, Number: i + 1, Done: i < at, Current: i == at})
	}
	return out
}

// sideItem is one entry of a list beside the content.
type sideItem struct {
	Mark         template.HTML
	Name, Region string
	Land, URL    string
	Value, Share string
	Note         string // a second line
	Find         string
	Current      bool
}

// sessionLine is one session in any list. Place is set when the list mixes
// projects.
type sessionLine struct {
	ID, URL            string
	When, WhenFull     string
	Place, Land        string
	Title, Full        string
	Plain              bool
	Kinds              []string
	Subagents          int64
	Agent, Device      string
	Mark               template.HTML
	Length             string
	Tokens, TokensFull string
	Spend, SpendTitle  string
	With               string // says that both include the subagents
	Open               bool
	at                 time.Time
}

// newSessionLine is a session with its subagents: their number, and what they
// used.
func newSessionLine(l *i18n.Locale, f *fact, url string) sessionLine {
	title, plain := promptTitle(l, f.Prompt)
	s := sessionLine{
		ID: f.ID, URL: url, When: clock(l, f.Start), WhenFull: stampSeconds(l, f.Start), Title: title, Full: f.Prompt, Plain: plain,
		Kinds: f.Kinds, Subagents: f.Subs.Count, Agent: displayAgent(f.Agent), Mark: agentMark(f.Agent), Length: l.Length(f.End.Sub(f.Start)), at: f.Start,
	}
	tokens, cost := f.whole()
	s.use(l, tokens, cost)
	if f.Subs.Count > 0 {
		s.With = l.T(", with its subagents")
	}
	return s
}

// alone leaves out what the subagents used, for lists where they are rows too.
func (s sessionLine) alone(l *i18n.Locale, f *fact) sessionLine {
	s.With = ""
	s.use(l, f.Tokens, f.Cost)
	return s
}

func (s *sessionLine) use(l *i18n.Locale, tokens int64, cost session.CostSummary) {
	s.Tokens, s.TokensFull = l.Compact(tokens), l.N(tokens, "{n} token|{n} tokens")
	s.Spend, s.SpendTitle = "", costSummaryLabel(l, cost)
	if cost.USD != nil {
		s.Spend = spendLabel(l, cost)
	}
}

// inPlace names the session's project and dates it, for lists that mix
// projects and days.
func (s sessionLine) inPlace(l *i18n.Locale, name, land string) sessionLine {
	s.Place, s.Land = name, land
	if !s.at.IsZero() {
		s.When = dayTime(l, s.at)
	}
	return s
}

// measureDelta compares a measure with the span before it.
func measureDelta(l *i18n.Locale, measure string, now, before float64) *kpiDelta {
	tone := deltaNeutral
	if measure == measureSessions || measure == measureTokens {
		tone = deltaUpGood
	}
	return changeFrom(l, before, now, tone)
}

// changeFrom is the change since the span before. More than ten times as much
// says that the history starts there, so there is nothing to compare.
func changeFrom(l *i18n.Locale, before, now float64, tone deltaTone) *kpiDelta {
	if before > 0 && now > 10*before {
		return nil
	}
	return buildKPIDelta(l, now, before, tone)
}
