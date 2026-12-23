package panel

import (
	"cmp"
	"fmt"
	"html/template"
	"math"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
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
	Name, Land, Slug     string
	URL, Pop             string
	Length, Note, Aria   string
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
	Rows            []calLine
	Rest            int
	Land            string
	Level           int
}

type calMonthView struct {
	Weekdays []string
	Weeks    [][]calDate
	Name     string
	Hours    string
	URL      string
	Future   bool
}

type calShare struct {
	Name, Land, Slug, URL, Title string
	Value                        string
	Grow                         float64
}

// calDrawing holds what every view needs to draw the work of a period.
type calDrawing struct {
	period calPeriod
	work   *calWork
	fam    *families
	links  calLinks
	carry  url.Values
	pops   []calPopover
}

func calRange(a, b time.Time) string {
	from, to := clock(a), clock(b)
	if from == to && b.Sub(a) < time.Hour {
		return from
	}
	return from + " to " + to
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
	return "/sessions?" + url.Values{
		"last": {windowSince(f.Start, d.period.Now)}, "place": {f.Place.Slug}, "session": {f.ID},
	}.Encode()
}

func (d *calDrawing) projectURL(pl *place) string {
	return withQuery(placeURL(pl.Slug), d.carry, "last", windowSince(d.period.Start, d.period.Now))
}

func (d *calDrawing) rows(items []*calItem, withPlace bool) []sessionLine {
	out := make([]sessionLine, 0, len(items))
	for _, it := range items {
		line := newSessionLine(it.fact, d.sessionURL(it.fact))
		if withPlace {
			at := line.When
			line = line.inPlace(it.Place.Name, d.fam.land(*it.Place))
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

// countItems counts the sessions the owner started and all their subagents.
func countItems(items []*calItem) (own, subagents int) {
	for _, it := range items {
		subagents += int(it.Subs.Count)
		if it.apart() {
			subagents++
		} else {
			own++
		}
	}
	return own, subagents
}

func calSessions(items []*calItem) string {
	own, subagents := countItems(items)
	if own == 0 {
		return pluralizeInt(subagents, "subagent", "subagents")
	}
	return pluralizeInt(own, "session", "sessions")
}

// startedLabel counts a day's sessions. A day with work may have started none.
func startedLabel(items []*calItem, day time.Time, segs []*calSegment) string {
	if len(items) > 0 {
		return pluralizeInt(len(items), "session", "sessions")
	}
	for _, s := range segs {
		for _, it := range s.Items {
			if !it.apart() && it.Start.Before(day) && it.End.After(day) {
				return "overnight"
			}
		}
	}
	return "subagents only"
}

func calCount(items []*calItem) string {
	own, subagents := countItems(items)
	if own == 0 || subagents == 0 {
		return calSessions(items)
	}
	return calSessions(items) + ", " + pluralizeInt(subagents, "subagent", "subagents")
}

func (d *calDrawing) segmentPopover(s *calSegment) string {
	return d.popover(calPopover{
		Name: s.Place.Name, Land: d.fam.land(*s.Place), Range: calRange(s.Start, s.End),
		Note: calCount(s.Items) + ", " + formatLength(s.End.Sub(s.Start)), ProjectURL: d.projectURL(s.Place), Rows: d.rows(s.Items, false),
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
	p := d.period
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
			Label: fmt.Sprintf("Nothing from %02d:00 to %02d:00", q[0], q[1]%24),
			Style: template.CSS(fmt.Sprintf("--t:%.3f;--h:%.3f", axis.at[q[0]], quietRow)),
		})
	}
	for h := axis.First; h < axis.Last; h++ {
		if !skip[h] {
			g.Marks = append(g.Marks, calMark{fmt.Sprintf("%02d:00", h), template.CSS(fmt.Sprintf("--t:%.3f", axis.at[h]))})
		}
	}

	for _, date := range p.Days() {
		next := nextDay(date)
		list := segs[date.Format(time.DateOnly)]
		c := calColumn{
			Weekday: date.Format("Mon"), Num: date.Format("2"), URL: d.links.day(date), Label: date.Format("Monday, 2 January"),
			Today: date.Equal(p.Today), Weekend: isWeekend(date),
		}
		started := d.work.startedIn(date, next)
		if len(started) > 0 || len(list) > 0 {
			c.Sessions = startedLabel(started, date, list)
		}
		if len(list) > 0 {
			c.Hours = calHours(d.work.hoursIn(date, next))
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

func (l calLinks) day(date time.Time) string {
	return withQuery("/calendar", l.q, "view", calDay, "date", date.Format(time.DateOnly))
}

func (d *calDrawing) tile(spot calSpot, hourPx float64, tight bool, pops map[*calSegment]string) calTile {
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
	t.Name, t.Land, t.Slug = s.Place.Name, d.fam.land(*s.Place), s.Place.Slug
	t.Before, t.Next = s.Before, s.Next
	t.Length = formatLength(s.End.Sub(s.Start))
	t.Note = calSessions(s.Items)
	if len(s.Items) == 1 {
		t.URL, t.Note = d.sessionURL(s.Items[0].fact), clock(s.Start)
	} else {
		t.Pop = pops[s]
	}
	t.Aria = fmt.Sprintf("%s, %s, %s, %s", t.Name, calRange(s.Start, s.End), calCount(s.Items), t.Length)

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
	t.Titles, _ = largestWorks(calFacts(s.Items), min(10, max(1, fit)), d.sessionURL)
	t.Clamp = min(t.Clamp, lines)
	if len(t.Titles) == 1 {
		t.Clamp = min(lines, 8)
	}
	return t
}

// group draws the blocks that share a lane as one tile that lists them.
func (d *calDrawing) group(t *calTile, spot calSpot, px float64) {
	var items []*calItem
	start, end := spot.Segs[0].Start, spot.Segs[0].End
	seen := map[string]bool{}
	for _, s := range spot.Segs {
		if s.End.After(end) {
			end = s.End
		}
		for _, it := range s.Items {
			if !seen[it.ID] {
				seen[it.ID] = true
				items = append(items, it)
			}
		}
	}
	sortItems(items)
	ranked := d.work.rankPlaces(spot.Segs, nil, start, end)
	t.Group, t.Land = true, "f0 t1"
	t.Name = pluralizeInt(len(ranked), "project", "projects")
	if len(ranked) == 1 {
		t.Name, t.Land, t.Slug = ranked[0].Place.Name, d.fam.land(*ranked[0].Place), ranked[0].Place.Slug
	}
	t.Note = calSessions(items)
	room := int((px - calPadPx - 2*calLinePx) / 19)
	if t.Short {
		room = 4
	}
	for i, ph := range ranked {
		if i == room {
			break
		}
		t.Lines = append(t.Lines, calLine{Land: d.fam.land(*ph.Place), Name: ph.Place.Name})
	}
	t.Pop = d.popover(calPopover{
		Name: t.Name, Land: "", Range: calRange(start, end), Note: calCount(items), Rows: d.rows(items, true),
	})
	t.Aria = fmt.Sprintf("%s at once, %s, %s", t.Name, calRange(start, end), t.Note)
	if t.Short && t.Narrow && len(ranked) > 1 {
		t.Name = strconv.Itoa(len(ranked))
	}
}

func (d *calDrawing) entries(date time.Time, segs []*calSegment, started []*calItem, pops map[*calSegment]string) []calEntry {
	var out []calEntry
	limit := 2
	if d.period.View == calDay {
		limit = 4
	}
	for _, s := range segs {
		e := calEntry{
			at: s.from(), Clock: clock(s.from()), Name: s.Place.Name, Land: d.fam.land(*s.Place), URL: d.projectURL(s.Place),
			Length: formatLength(s.End.Sub(s.Start)), Count: calCount(s.Items), Pop: pops[s],
		}
		e.Titles, e.More = largestWorks(calFacts(s.Items), limit, d.sessionURL)
		if s.Before {
			e.Length += " from " + localDay(s.Start).Format("Mon ") + clock(s.Start)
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
			at: it.Start, Clock: clock(it.Start), Name: it.Place.Name, Land: d.fam.land(*it.Place), URL: d.projectURL(it.Place),
			Length: "left open for " + formatLength(it.length()), Titles: []sessionLine{newSessionLine(it.fact, d.sessionURL(it.fact))},
		})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].at.Before(out[j].at) })
	return out
}

// bars draws the sessions left open for half a day or more above the hours,
// those started on these days first. The list behind the gutter has them all.
func (d *calDrawing) bars(g *calGrid) {
	p := d.period
	open := d.work.openIn(p.Start, p.End)
	if len(open) == 0 {
		return
	}
	g.Open = len(open)
	rows := d.rows(open, true)
	for i, it := range open {
		rows[i].When = dayTime(it.Start)
	}
	g.OpenList = d.popover(calPopover{
		Name: "Left open for 12 hours or more", Note: "These count as sessions, and their hours are left out.", Rows: rows,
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
		title, plain := promptTitle(it.Prompt)
		length := formatLength(it.length())
		g.Bars = append(g.Bars, calBar{
			Title: title, Plain: plain, Length: length, URL: d.sessionURL(it.fact), Land: d.fam.land(*it.Place),
			Before: it.Start.Before(p.Start), Next: it.End.After(p.End),
			Aria:  fmt.Sprintf("%s, left open for %s: %s", it.Place.Name, length, title),
			Style: template.CSS(fmt.Sprintf("grid-area:%d/%d/auto/span %d", row+1, from+2, to-from+1)),
		})
	}
}

func calDaysBetween(from, to time.Time) int {
	return int(math.Floor(localDay(to).Sub(localDay(from)).Hours()/24 + 0.5))
}

// date draws one cell of the month and year views.
func (d *calDrawing) date(day time.Time, segs []*calSegment, limit int) calDate {
	next := nextDay(day)
	started := d.work.startedIn(day, next)
	c := calDate{
		Num: day.Format("2"), Today: day.Equal(d.period.Today), Weekend: isWeekend(day), Future: day.After(d.period.Today),
	}
	if c.Future {
		return c
	}
	c.URL, c.Title = d.links.day(day), day.Format("Mon, 2 January")
	if len(started) == 0 && len(segs) == 0 {
		c.Title += ": nothing"
		return c
	}
	hours := d.work.hoursIn(day, next)
	c.Sessions = startedLabel(started, day, segs)
	if len(segs) > 0 {
		c.Hours = calHours(hours)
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
	for i, ph := range ranked {
		if i < 3 {
			names = append(names, ph.Place.Name)
		}
		if i < limit || len(ranked) == limit+1 {
			c.Rows = append(c.Rows, calLine{d.fam.land(*ph.Place), ph.Place.Name, ph.label()})
		}
	}
	c.Rest = len(ranked) - len(c.Rows)
	c.Title += ": " + c.Sessions
	if c.Hours != "" {
		c.Title += ", " + c.Hours
	}
	c.Title += ". " + strings.Join(names, ", ")
	return c
}

// calLevels are the hours from which a day of the year gets a fuller color.
var calLevels = []float64{1, 3, 6}

var calWeekdays = []string{"Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"}

func (d *calDrawing) month(first time.Time, segs map[string][]*calSegment, limit int) calMonthView {
	end := dayOf(first.Year(), first.Month()+1, 1)
	v := calMonthView{
		Weekdays: calWeekdays, Name: first.Format("January"), URL: d.links.at(calMonth, addDays(end, -1)),
		Future: first.After(d.period.Today), Hours: calHours(d.work.hoursIn(first, end)),
	}
	day := addDays(first, -sinceMonday(first))
	for day.Before(end) {
		week := make([]calDate, 0, 7)
		for column := range 7 {
			if sinceMonday(day) != column { // the date that comes here was skipped
				week = append(week, calDate{Outside: true})
				continue
			}
			if day.Before(first) || !day.Before(end) {
				week = append(week, calDate{Num: day.Format("2"), Outside: true})
			} else {
				week = append(week, d.date(day, segs[day.Format(time.DateOnly)], limit))
			}
			day = nextDay(day)
		}
		v.Weeks = append(v.Weeks, week)
	}
	return v
}

const calShares = 7

// shares splits the hours of the period by project. Time that several share is
// divided between them.
func (d *calDrawing) shares(segs map[string][]*calSegment) []calShare {
	var all []*calSegment
	for _, s := range segs {
		all = append(all, s...)
	}
	from, to := d.period.Start, d.period.End
	hours := map[string]float64{}
	ranked := slices.DeleteFunc(d.work.rankPlaces(all, nil, from, to), func(ph *placeHours) bool {
		hours[ph.Place.Slug] = d.work.shareIn(ph.Place.Slug, from, to)
		return hours[ph.Place.Slug] <= 0
	})
	slices.SortStableFunc(ranked, func(a, b *placeHours) int { return cmp.Compare(hours[b.Place.Slug], hours[a.Place.Slug]) })
	whole := calHours(d.work.hoursIn(from, to))
	var out []calShare
	var rest float64
	for i, ph := range ranked {
		part := hours[ph.Place.Slug]
		if i >= calShares {
			rest += part
			continue
		}
		out = append(out, calShare{
			Name: ph.Place.Name, Land: d.fam.land(*ph.Place), Slug: ph.Place.Slug, URL: d.projectURL(ph.Place), Value: calHours(part),
			Title: ph.Place.Name + ": " + calHours(part) + " of " + whole + ", " + pluralizeInt(ph.Sessions, "session", "sessions"), Grow: math.Round(part*1000) / 1000,
		})
	}
	if n := len(ranked) - calShares; n > 0 {
		out = append(out, calShare{
			Name: pluralizeInt(n, "other", "others"), Land: "f0 t0", Value: calHours(rest), Grow: math.Round(rest*1000) / 1000,
			Title: pluralizeInt(n, "other project", "other projects") + ": " + calHours(rest) + " of " + whole,
		})
	}
	return out
}
