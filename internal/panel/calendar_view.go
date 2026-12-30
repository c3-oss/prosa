package panel

import (
	"fmt"
	"html/template"
	"math"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/c3-oss/prosa/internal/i18n"
)

const (
	calTilePx   = 23.0 // the shortest block, one line of text
	calLinePx   = 17.0
	calPadPx    = 12.0
	calTitleGap = 5.0
	calOpenMax  = 2
)

// calPopover lists the sessions behind a block.
type calPopover struct {
	ID, Name, Land, Range, Note string
	ProjectURL                  string
	Rows                        []sessionLine
}

type calLine struct{ Land, Name, Value string }

// calTile is a block as drawn. URL is set when it holds one session, Pop when
// it opens a list.
type calTile struct {
	Name, Land           string
	URL, Pop             string
	Length, Note, Aria   string
	Place                string // how Aria begins
	Titles               []sessionLine
	Clamp                int
	Lines                []calLine // a group's projects
	Style                template.CSS
	Short, Narrow, Group bool
	Wrap                 bool // the name breaks into two lines
	Before, Next         bool
}

// calEntry is a block as a line of the agenda.
type calEntry struct {
	Clock, Name, Land, URL string
	Length, Count, Pop     string
	Titles                 []sessionLine
	More                   int
	at                     time.Time
}

type calColumn struct {
	Weekday, Num, URL string
	Today, Weekend    bool
	Hours, Sessions   string
	Label             string
	Tiles             []calTile
	Entries           []calEntry
	Now               template.CSS
}

type calMark struct {
	Label string
	Style template.CSS
}

type calBar struct {
	Title, Length, URL, Land, Aria string
	Place                          string // how Aria begins
	Plain                          bool
	Before, Next                   bool
	Style                          template.CSS
}

// calGrid is the day and week view.
type calGrid struct {
	Columns  []calColumn
	Marks    []calMark
	Quiet    []calMark
	Bars     []calBar
	Bare     bool // nothing to draw on the hours
	Open     int
	OpenList string
	Style    template.CSS
	Day      bool
	Pops     []calPopover
}

type calDate struct {
	Num, URL, Title string
	Today, Weekend  bool
	Outside, Future bool
	Sessions, Hours string
	Short           string // Hours for a narrow cell
	Rows            []calLine
	Rest            int
	Land            string
	Level           int
}

type calMonthView struct {
	Weekdays []string
	Initials []string
	Weeks    [][]calDate
	Name     string
	Hours    string
	URL      string
	Future   bool
}

// calDrawing holds what every view needs to draw the work of a period.
type calDrawing struct {
	l      *i18n.Locale
	period calPeriod
	work   *calWork
	fam    *families
	links  calLinks
	carry  url.Values
	pops   []calPopover
}

func calRange(l *i18n.Locale, a, b time.Time) string {
	from, to := clock(l, a), clock(l, b)
	if from == to && b.Sub(a) < time.Hour {
		return from
	}
	return l.T("{from} to {to} // two times of a day", "from", from, "to", to)
}

// windowSince is the shortest window that reaches back to t.
func windowSince(t, now time.Time) string {
	switch age := now.Sub(t); {
	case age < 7*24*time.Hour:
		return "7d"
	case age < 30*24*time.Hour:
		return "30d"
	case age < 365*24*time.Hour:
		return "365d"
	}
	return "all"
}

func (d *calDrawing) sessionURL(f *fact) string {
	q := url.Values{"last": {windowSince(f.Start, d.period.Now)}, "place": {f.Place.Slug}}
	if f.S.GetFiguresOnly() {
		return withQuery("/sessions", q, "who", d.carry.Get("who"))
	}
	return withQuery("/sessions", q, "session", f.ID, "who", d.carry.Get("who"))
}

func (d *calDrawing) projectURL(pl *place) string {
	return withQuery(placeURL(pl.Slug), d.carry, "last", windowSince(d.period.Start, d.period.Now))
}

func (d *calDrawing) rows(items []*calItem, withPlace bool) []sessionLine {
	out := make([]sessionLine, 0, len(items))
	for _, it := range items {
		line := newSessionLine(d.l, it.fact, d.sessionURL(it.fact))
		if withPlace {
			at := line.When
			line = line.inPlace(d.l, it.Place.label(d.l), d.fam.land(*it.Place))
			line.When = at
		}
		out = append(out, line)
	}
	return out
}

func (d *calDrawing) popover(p calPopover) string {
	p.ID = fmt.Sprintf("cal-list-%d", len(d.pops)+1)
	d.pops = append(d.pops, p)
	return p.ID
}

// short leaves subagents out unless they worked alone.
func (h headcount) short(l *i18n.Locale) string {
	if h.own == 0 {
		return l.N(h.subagents, "{n} subagent|{n} subagents")
	}
	return l.N(h.own, "{n} session|{n} sessions")
}

func (h headcount) label(l *i18n.Locale) string {
	if h.own == 0 || h.subagents == 0 {
		return h.short(l)
	}
	return h.short(l) + ", " + l.N(h.subagents, "{n} subagent|{n} subagents")
}

// startedLabel counts a day's sessions. A day with work may have started none.
func startedLabel(l *i18n.Locale, items []*calItem, day time.Time, segs []*calSegment) string {
	if len(items) > 0 {
		return l.N(len(items), "{n} session|{n} sessions")
	}
	for _, s := range segs {
		for _, it := range s.Items {
			if !it.apart() && it.Start.Before(day) && it.End.After(day) {
				return l.T("overnight // a session that ran through the night")
			}
		}
	}
	return l.T("subagents only")
}

func (d *calDrawing) segmentPopover(s *calSegment) string {
	l := d.l
	return d.popover(calPopover{
		Name: s.Place.label(l), Land: d.fam.land(*s.Place), Range: calRange(l, s.Start, s.End),
		Note: s.Count.label(l) + ", " + l.Length(s.End.Sub(s.Start)), ProjectURL: d.projectURL(s.Place), Rows: d.rows(s.Items, false),
	})
}

func calFacts(items []*calItem) []*fact {
	out := make([]*fact, 0, len(items))
	for _, it := range items {
		out = append(out, it.fact)
	}
	return out
}

// grid draws a day or a week.
func (d *calDrawing) grid() *calGrid {
	p, l := d.period, d.l
	day := p.View == calDay
	limit, hourPx, least, most := 2, 620.0, 46.0, 74.0
	if day {
		limit, hourPx, least, most = 3, 660.0, 52.0, 96.0
	}
	segs := d.work.segments(p.Start, p.End)
	var all []*calSegment
	for _, s := range segs {
		all = append(all, s...)
	}
	now := -1.0
	if p.Current() {
		now = clockHours(p.Now)
	}
	axis := newCalAxis(all, now)
	hourPx = math.Round(min(most, max(least, hourPx/max(1, axis.rows()))))
	g := &calGrid{Day: day, Bare: len(all) == 0 && now < 0, Style: template.CSS(fmt.Sprintf("--hour:%.0fpx;--rows:%.3f;--days:%d", hourPx, axis.rows(), len(p.Days())))}

	skip := map[int]bool{}
	for _, q := range axis.quiet {
		for h := q[0] + 1; h < q[1]; h++ {
			skip[h] = true
		}
		g.Quiet = append(g.Quiet, calMark{
			Label: l.T("Nothing from {from} to {to}", "from", l.HourOf(q[0]), "to", l.HourOf(q[1])),
			Style: template.CSS(fmt.Sprintf("--t:%.3f;--h:%.3f", axis.at[q[0]], quietRow)),
		})
	}
	for h := axis.First; h < axis.Last; h++ {
		if !skip[h] {
			g.Marks = append(g.Marks, calMark{l.HourOf(h), template.CSS(fmt.Sprintf("--t:%.3f", axis.at[h]))})
		}
	}

	for _, date := range p.Days() {
		next := nextDay(date)
		list := segs[date.Format(time.DateOnly)]
		c := calColumn{
			Weekday: l.Dates.ShortDays[date.Weekday()], Num: strconv.Itoa(date.Day()), URL: d.links.day(date), Label: i18n.Upper(l.Format(date, l.Dates.FullDay)),
			Today: date.Equal(p.Today), Weekend: isWeekend(date),
		}
		started := d.work.startedIn(date, next)
		if len(started) > 0 || len(list) > 0 {
			c.Sessions = startedLabel(l, started, date, list)
		}
		if len(list) > 0 {
			c.Hours = calHours(l, d.work.hoursIn(date, next))
		}
		if c.Today {
			c.Now = template.CSS(fmt.Sprintf("--t:%.3f", axis.row(now)))
		}
		pops := map[*calSegment]string{}
		for _, s := range list {
			if len(s.Items) > 1 {
				pops[s] = d.segmentPopover(s)
			}
		}
		c.Entries = d.entries(date, list, started, pops)
		axis.place(list, calTilePx/hourPx)
		for _, spot := range layoutLanes(list, limit, (calPadPx+2*calLinePx)/hourPx) {
			c.Tiles = append(c.Tiles, d.tile(spot, hourPx, !day, pops))
		}
		g.Columns = append(g.Columns, c)
	}
	d.bars(g)
	g.Pops = d.pops
	return g
}

func isWeekend(t time.Time) bool { return t.Weekday() == time.Saturday || t.Weekday() == time.Sunday }

func (c calLinks) day(date time.Time) string {
	return withQuery("/", c.q, "view", calDay, "date", date.Format(time.DateOnly))
}

func (d *calDrawing) tile(spot calSpot, hourPx float64, tight bool, pops map[*calSegment]string) calTile {
	l := d.l
	top, bottom := spot.bounds()
	px := (bottom - top) * hourPx
	t := calTile{
		Style: template.CSS(fmt.Sprintf("--t:%.3f;--h:%.3f;--x:%.4f;--w:%.4f", top, bottom-top, spot.X, spot.W)),
		Short: px < calPadPx+2*calLinePx, Narrow: tight && spot.Lanes > 1 && spot.Span == 1,
	}
	if len(spot.Segs) > 1 {
		d.group(&t, spot, px)
		return t
	}

	s := spot.Segs[0]
	t.Name, t.Land = s.Place.label(l), d.fam.land(*s.Place)
	t.Before, t.Next = s.Before, s.Next
	t.Length = l.Length(s.End.Sub(s.Start))
	t.Note = s.Count.short(l)
	if len(s.Items) == 1 {
		t.URL, t.Note = d.sessionURL(s.Items[0].fact), clock(l, s.Start)
	} else {
		t.Pop = pops[s]
	}
	t.Place = t.Name
	t.Aria = fmt.Sprintf("%s, %s, %s, %s", t.Name, calRange(l, s.Start, s.End), s.Count.label(l), t.Length)

	room := px - calPadPx - 2*calLinePx
	if t.Narrow && len(t.Name) > 10 && room >= calLinePx && strings.ContainsAny(t.Name, "- ") {
		t.Wrap = true
		room -= calLinePx
	}
	if t.Narrow && !t.Short {
		t.Note = ""
	}
	lines := int((room - calTitleGap) / calLinePx)
	if lines < 1 {
		return t
	}
	t.Clamp = 2
	if t.Narrow {
		t.Clamp = 4
	}
	fit := int(room / (float64(t.Clamp)*calLinePx + calTitleGap))
	t.Titles, _ = largestWorks(calFacts(s.Items), min(10, max(1, fit)), l, d.sessionURL)
	t.Clamp = min(t.Clamp, lines)
	if len(t.Titles) == 1 {
		t.Clamp = min(lines, 8)
	}
	return t
}

// group draws the blocks that share a lane as one tile that lists them.
func (d *calDrawing) group(t *calTile, spot calSpot, px float64) {
	l := d.l
	var items []*calItem
	var count headcount
	start, end := spot.Segs[0].Start, spot.Segs[0].End
	for _, s := range spot.Segs {
		count.add(s.Count)
		items = append(items, s.Items...)
		if s.End.After(end) {
			end = s.End
		}
	}
	sortItems(items)
	ranked := d.work.rankPlaces(spot.Segs, nil, start, end)
	t.Group, t.Land = true, "f0 t1"
	t.Name = l.N(len(ranked), "{n} project|{n} projects")
	if len(ranked) == 1 {
		t.Name, t.Land = ranked[0].Place.label(l), d.fam.land(*ranked[0].Place)
	}
	t.Note = count.short(l)
	room := int((px - calPadPx - 2*calLinePx) / 19)
	if t.Short {
		room = 4
	}
	for i, ph := range ranked {
		if i == room {
			break
		}
		t.Lines = append(t.Lines, calLine{Land: d.fam.land(*ph.Place), Name: ph.Place.label(l)})
	}
	t.Pop = d.popover(calPopover{
		Name: t.Name, Land: "", Range: calRange(l, start, end), Note: count.label(l), Rows: d.rows(items, true),
	})
	t.Place = t.Name
	t.Aria = l.T("{projects} at once, {time}, {sessions}", "projects", t.Name, "time", calRange(l, start, end), "sessions", t.Note)
	if t.Short && t.Narrow && len(ranked) > 1 {
		t.Name = strconv.Itoa(len(ranked))
	}
}

func (d *calDrawing) entries(date time.Time, segs []*calSegment, started []*calItem, pops map[*calSegment]string) []calEntry {
	l := d.l
	var out []calEntry
	limit := 2
	if d.period.View == calDay {
		limit = 4
	}
	for _, s := range segs {
		e := calEntry{
			at: s.from(), Clock: clock(l, s.from()), Name: s.Place.label(l), Land: d.fam.land(*s.Place), URL: d.projectURL(s.Place),
			Length: l.Length(s.End.Sub(s.Start)), Count: s.Count.label(l), Pop: pops[s],
		}
		e.Titles, e.More = largestWorks(calFacts(s.Items), limit, l, d.sessionURL)
		if s.Before {
			e.Length = l.T("{length} from {start}", "length", e.Length, "start", l.Dates.ShortDays[localDay(s.Start).Weekday()]+" "+clock(l, s.Start))
		}
		if e.More == 0 {
			e.Pop = ""
		}
		out = append(out, e)
	}
	for _, it := range started {
		if !it.leftOpen() {
			continue
		}
		out = append(out, calEntry{
			at: it.Start, Clock: clock(l, it.Start), Name: it.Place.label(l), Land: d.fam.land(*it.Place), URL: d.projectURL(it.Place),
			Length: l.T("left open for {length}", "length", l.Length(it.length())), Titles: []sessionLine{newSessionLine(l, it.fact, d.sessionURL(it.fact))},
		})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].at.Before(out[j].at) })
	return out
}

// bars draws the sessions left open for half a day or more above the hours,
// those started on these days first. The list behind the gutter has them all.
func (d *calDrawing) bars(g *calGrid) {
	p, l := d.period, d.l
	open := d.work.openIn(p.Start, p.End)
	if len(open) == 0 {
		return
	}
	g.Open = len(open)
	rows := d.rows(open, true)
	for i, it := range open {
		rows[i].When = dayTime(l, it.Start)
	}
	g.OpenList = d.popover(calPopover{
		Name: l.T("Left open for 12 hours or more"), Note: l.T("These count as sessions, and their hours are left out."), Rows: rows,
	})

	sort.SliceStable(open, func(i, j int) bool { return !open[i].Start.Before(p.Start) && open[j].Start.Before(p.Start) })
	var taken [calOpenMax][]bool
	for i := range taken {
		taken[i] = make([]bool, len(g.Columns))
	}
	for _, it := range open {
		from, to := max(0, calDaysBetween(p.Start, it.Start)), min(len(g.Columns)-1, calDaysBetween(p.Start, it.End))
		row := 0
		for row < calOpenMax && slices.Contains(taken[row][from:to+1], true) {
			row++
		}
		if row == calOpenMax {
			continue
		}
		for i := from; i <= to; i++ {
			taken[row][i] = true
		}
		title, plain := it.title(l)
		length := l.Length(it.length())
		g.Bars = append(g.Bars, calBar{
			Title: title, Plain: plain, Length: length, URL: d.sessionURL(it.fact), Land: d.fam.land(*it.Place),
			Before: it.Start.Before(p.Start), Next: it.End.After(p.End),
			Place: it.Place.label(l),
			Aria:  l.T("{project}, left open for {length}: {title}", "project", it.Place.label(l), "length", length, "title", title),
			Style: template.CSS(fmt.Sprintf("grid-area:%d/%d/auto/span %d", row+1, from+2, to-from+1)),
		})
	}
}

func calDaysBetween(from, to time.Time) int {
	return int(math.Floor(localDay(to).Sub(localDay(from)).Hours()/24 + 0.5))
}

// date draws one cell of the month and year views.
func (d *calDrawing) date(day time.Time, segs []*calSegment, limit int) calDate {
	l, next := d.l, nextDay(day)
	started := d.work.startedIn(day, next)
	c := calDate{
		Num: strconv.Itoa(day.Day()), Today: day.Equal(d.period.Today), Weekend: isWeekend(day), Future: day.After(d.period.Today),
	}
	if c.Future {
		return c
	}
	c.URL, c.Title = d.links.day(day), i18n.Upper(l.Format(day, l.Dates.FullDay))
	if len(started) == 0 && len(segs) == 0 {
		c.Title += ": " + l.T("nothing")
		return c
	}
	hours := d.work.hoursIn(day, next)
	c.Sessions = startedLabel(l, started, day, segs)
	if len(segs) > 0 {
		c.Hours, c.Short = calHours(l, hours), calShort(l, hours)
	}
	var open []*calItem
	for _, it := range started {
		if it.leftOpen() {
			open = append(open, it)
		}
	}
	ranked := d.work.rankPlaces(segs, open, day, next)
	if len(ranked) > 0 {
		c.Land = d.fam.land(*ranked[0].Place)
	}
	c.Level = 1
	for i, from := range calLevels {
		if hours >= from {
			c.Level = i + 2
		}
	}
	var names []string
	named := max(limit, 3)
	for i, ph := range ranked {
		if i < named || len(ranked) == named+1 {
			names = append(names, ph.Place.label(l)+" "+ph.label(l))
		}
		if i < limit || len(ranked) == limit+1 {
			c.Rows = append(c.Rows, calLine{d.fam.land(*ph.Place), ph.Place.label(l), ph.label(l)})
		}
	}
	c.Rest = len(ranked) - len(c.Rows)
	c.Title += ": " + c.Sessions
	if c.Hours != "" {
		c.Title += ", " + c.Hours
	}
	list := strings.Join(names, ", ")
	if more := len(ranked) - len(names); more > 0 {
		list = l.N(more, "{list} and {n} more|{list} and {n} more", "list", list)
	}
	c.Title += ". " + list
	return c
}

// calLevels are the hours from which a day of the year gets a fuller color.
var calLevels = []float64{1, 3, 6}

func (d *calDrawing) month(first time.Time, segs map[string][]*calSegment, limit int) calMonthView {
	l, end := d.l, dayOf(first.Year(), first.Month()+1, 1)
	v := calMonthView{
		Name: i18n.Upper(l.Dates.Months[first.Month()-1]), URL: d.links.at(calMonth, addDays(end, -1)),
		Future: first.After(d.period.Today),
	}
	for _, day := range l.Week() {
		v.Weekdays = append(v.Weekdays, l.Dates.ShortDays[day])
		v.Initials = append(v.Initials, l.Dates.Initials[day])
	}
	day := addDays(first, -l.Into(first.Weekday()))
	for day.Before(end) {
		week := make([]calDate, 0, 7)
		for column := range 7 {
			if l.Into(day.Weekday()) != column { // the date that comes here was skipped
				week = append(week, calDate{Outside: true})
				continue
			}
			if day.Before(first) || !day.Before(end) {
				week = append(week, calDate{Num: strconv.Itoa(day.Day()), Outside: true})
			} else {
				date := d.date(day, segs[day.Format(time.DateOnly)], limit)
				if date.Hours != "" && v.Hours == "" {
					v.Hours = calHours(l, d.work.hoursIn(first, end))
				}
				week = append(week, date)
			}
			day = nextDay(day)
		}
		v.Weeks = append(v.Weeks, week)
	}
	return v
}
