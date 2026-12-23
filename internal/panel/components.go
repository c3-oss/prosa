package panel

import (
	"html/template"
	"time"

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
	Percent          float64
}

// legendRow names one series of a chart.
type legendRow struct {
	Name, Title, URL string
	Class            string
	Value            string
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
	Person             string // on pages about others
	Hidden             bool   // only its figures show
	Agent, Device      string
	Mark               template.HTML
	Length             string
	Tokens, TokensFull string
	Spend, SpendTitle  string
	With               string // says that both include the subagents
	Open               bool
	at                 time.Time
}

// title is the first prompt, where the viewer may read it.
func (f *fact) title() (title string, plain bool) {
	if f.S.GetFiguresOnly() {
		return "Figures only", false
	}
	return promptTitle(f.Prompt)
}

// newSessionLine is a session with its subagents: their number, and what they
// used.
func newSessionLine(f *fact, url string) sessionLine {
	title, plain := f.title()
	l := sessionLine{
		ID: f.ID, URL: url, When: clock(f.Start), WhenFull: stampSeconds(f.Start), Title: title, Full: f.Prompt, Plain: plain,
		Kinds: f.Kinds, Subagents: f.Subs.Count, Agent: displayAgent(f.Agent), Mark: agentMark(f.Agent), Length: formatLength(f.End.Sub(f.Start)), at: f.Start,
		Person: f.Who,
	}
	if f.S.GetFiguresOnly() {
		l.URL, l.Hidden = "", true
	}
	l.use(f.whole())
	if f.Subs.Count > 0 {
		l.With = ", with its subagents"
	}
	return l
}

// alone leaves out what the subagents used, for lists where they are rows too.
func (l sessionLine) alone(f *fact) sessionLine {
	l.With = ""
	l.use(f.Tokens, f.Cost)
	return l
}

func (l *sessionLine) use(tokens int64, cost session.CostSummary) {
	l.Tokens, l.TokensFull = formatTokensCompact(tokens), formatPanelInt(tokens)
	l.Spend, l.SpendTitle = spendLabel(cost), costSummaryLabel(cost)
}

// inPlace names the session's project and dates it, for lists that mix
// projects and days.
func (l sessionLine) inPlace(name, land string) sessionLine {
	l.Place, l.Land = name, land
	if !l.at.IsZero() {
		l.When = dayTime(l.at)
	}
	return l
}

// measureDelta compares a measure with the span before it.
func measureDelta(measure string, now, before float64) *kpiDelta {
	tone := deltaNeutral
	if measure == measureSessions || measure == measureTokens {
		tone = deltaUpGood
	}
	return changeFrom(before, now, tone)
}

// changeFrom is the change since the span before. More than ten times as much
// says that the history starts there, so there is nothing to compare.
func changeFrom(before, now float64, tone deltaTone) *kpiDelta {
	if before > 0 && now > 10*before {
		return nil
	}
	return buildKPIDelta(now, before, tone)
}
