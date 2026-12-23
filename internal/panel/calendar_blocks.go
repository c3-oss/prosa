package panel

import (
	"slices"
	"sort"
	"time"

	"github.com/c3-oss/prosa/internal/pricing"
	"github.com/c3-oss/prosa/pkg/session"
)

// calBlockGap is the longest pause that still counts as one stretch.
const calBlockGap = 30 * time.Minute

// calItem is a session the owner started, with its subagents folded in, or a
// subagent that worked away from it.
type calItem struct {
	*fact
	Apart     bool // a subagent
	Subagents int
	Tokens    int64
	Cost      session.CostSummary
}

func (it *calItem) length() time.Duration { return it.End.Sub(it.Start) }

// leftOpen reports a session that gets a line above the hours and adds none.
func (it *calItem) leftOpen() bool { return it.length() >= openCutoff }

// calBlock is one stretch of work on one project.
type calBlock struct {
	Place      *place
	Start, End time.Time
	Items      []*calItem
}

// startsAt reports a session of the block that starts at t.
func (b *calBlock) startsAt(t time.Time) bool {
	return slices.ContainsFunc(b.Items, func(it *calItem) bool { return it.Start.Equal(t) })
}

type calWork struct {
	Items   []*calItem // sessions the owner started, oldest first
	Blocks  []*calBlock
	Open    []*calItem
	running spans
	byPlace map[string]spans
	shared  map[string]map[string]float64 // hours by project and date, split where they overlap
}

// newCalWork arranges facts, newest first, into stretches per project. Nothing
// is drawn past until.
func newCalWork(facts []*fact, until time.Time) *calWork {
	byID := make(map[string]*fact, len(facts))
	for _, f := range facts {
		byID[f.ID] = f
	}
	w := &calWork{byPlace: map[string]spans{}}
	owner := map[string]*calItem{}
	for _, f := range slices.Backward(facts) {
		if f.Parent == "" {
			it := &calItem{fact: f, Tokens: f.Tokens, Cost: f.Cost}
			owner[f.ID] = it
			w.Items = append(w.Items, it)
		}
	}
	started := make(map[string]*calItem, len(facts)) // by session, the one that led to it
	for _, f := range facts {
		w.running.add(f, until)
		own := w.byPlace[f.Place.Slug]
		own.add(f, until)
		w.byPlace[f.Place.Slug] = own
		top := f
		for range 16 {
			parent := byID[top.Parent]
			if parent == nil {
				break
			}
			top = parent
		}
		it := owner[top.ID]
		started[f.ID] = it
		if it != nil && top != f {
			it.Subagents++
			it.Tokens += f.Tokens
			it.Cost = pricing.CombineCosts(it.Cost, f.Cost)
		}
	}
	w.shared = sharedHours(w.byPlace, time.DateOnly)
	last := map[string]*calBlock{}
	in := make(map[string]*calBlock, len(facts))
	for _, f := range slices.Backward(facts) {
		if f.End.Sub(f.Start) >= openCutoff {
			if f.Parent == "" {
				w.Open = append(w.Open, started[f.ID])
			}
			continue
		}
		end := f.End
		if !until.IsZero() && end.After(until) {
			end = until
		}
		if end.Before(f.Start) {
			end = f.Start
		}
		b := last[f.Place.Slug]
		if b == nil || f.Start.Sub(b.End) > calBlockGap {
			b = &calBlock{Place: f.Place, Start: f.Start, End: end}
			last[f.Place.Slug] = b
			w.Blocks = append(w.Blocks, b)
		}
		in[f.ID] = b
		if end.After(b.End) {
			b.End = end
		}
	}
	for _, f := range slices.Backward(facts) {
		b, it := in[f.ID], started[f.ID]
		switch {
		case b == nil:
		case f.Parent == "":
			b.Items = append(b.Items, it)
		case it == nil || in[it.ID] != b:
			b.Items = append(b.Items, &calItem{fact: f, Apart: true, Tokens: f.Tokens, Cost: f.Cost})
		}
	}
	return w
}

// openIn lists the sessions left open at some point of [from, to).
func (w *calWork) openIn(from, to time.Time) []*calItem {
	var out []*calItem
	for _, it := range w.Open {
		if it.Start.Before(to) && it.End.After(from) {
			out = append(out, it)
		}
	}
	return out
}

func (w *calWork) startedIn(from, to time.Time) []*calItem {
	lo := sort.Search(len(w.Items), func(i int) bool { return !w.Items[i].Start.Before(from) })
	hi := sort.Search(len(w.Items), func(i int) bool { return !w.Items[i].Start.Before(to) })
	return w.Items[lo:max(lo, hi)]
}

// hoursIn is the time with a session running in [from, to).
func (w *calWork) hoursIn(from, to time.Time) float64 { return w.running.within(from, to).Hours() }

// placeIn is hoursIn for one project.
func (w *calWork) placeIn(slug string, from, to time.Time) float64 {
	return w.byPlace[slug].within(from, to).Hours()
}

// shareIn is the project's part of hoursIn, over whole days.
func (w *calWork) shareIn(slug string, from, to time.Time) (hours float64) {
	first, end := from.Format(time.DateOnly), to.Format(time.DateOnly)
	for date, h := range w.shared[slug] {
		if date >= first && date < end {
			hours += h
		}
	}
	return hours
}

// calSegment is the part of a block that falls on one day.
type calSegment struct {
	*calBlock
	Day          time.Time
	From, To     float64 // hours since midnight
	Before, Next bool    // continues from the day before, or into the next
	Started      []*calItem
	top, bottom  float64 // where it is drawn, in rows
}

// segments cuts the blocks into local days, keyed by date.
func (w *calWork) segments(from, to time.Time) map[string][]*calSegment {
	out := map[string][]*calSegment{}
	for _, b := range w.Blocks {
		if !b.Start.Before(to) || b.End.Before(from) {
			continue
		}
		for day := localDay(b.Start); day.Before(to); day = nextDay(day) {
			next := nextDay(day)
			if day.After(b.Start) && !b.End.After(day) && !b.startsAt(day) {
				break
			}
			if day.Before(from) {
				continue
			}
			s := &calSegment{calBlock: b, Day: day, From: clockHours(day), To: 24, Before: b.Start.Before(day), Next: b.End.After(next)}
			if !s.Before {
				s.From = clockHours(b.Start)
			}
			if !s.Next && b.End.Before(next) {
				s.To = clockHours(b.End)
			}
			for _, it := range b.Items {
				if !it.Apart && !it.Start.Before(day) && it.Start.Before(next) {
					s.Started = append(s.Started, it)
				}
			}
			key := day.Format(time.DateOnly)
			out[key] = append(out[key], s)
		}
	}
	return out
}

func clockHours(t time.Time) float64 {
	t = t.In(time.Local)
	return float64(t.Hour()) + float64(t.Minute())/60 + float64(t.Second())/3600
}

// placeHours is a project's share of a day or a period.
type placeHours struct {
	Place    *place
	Hours    float64
	Sessions int
	Drawn    bool // has a block, so not only sessions left open
}

func (ph *placeHours) label() string {
	if !ph.Drawn {
		return "open"
	}
	return calHours(ph.Hours)
}

// rankPlaces lists the projects of segments in [from, to) and of the sessions
// left open, most hours first.
func (w *calWork) rankPlaces(segs []*calSegment, open []*calItem, from, to time.Time) []*placeHours {
	by := map[string]*placeHours{}
	var out []*placeHours
	at := func(pl *place) *placeHours {
		ph := by[pl.Slug]
		if ph == nil {
			ph = &placeHours{Place: pl, Hours: w.placeIn(pl.Slug, from, to)}
			by[pl.Slug] = ph
			out = append(out, ph)
		}
		return ph
	}
	for _, s := range segs {
		ph := at(s.Place)
		ph.Drawn = true
		ph.Sessions += len(s.Started)
	}
	for _, it := range open {
		at(it.Place).Sessions++
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Hours != out[j].Hours {
			return out[i].Hours > out[j].Hours
		}
		return out[i].Sessions > out[j].Sessions
	})
	return out
}

// calAxis maps the hours of a day to rows. Hours without work before the first
// and after the last block are left out, and a quiet stretch in between takes
// half a row.
type calAxis struct {
	at    [25]float64
	quiet [][2]int
	First int
	Last  int
}

const quietRow = 0.5

func newCalAxis(segs []*calSegment, now float64) calAxis {
	var busy [24]bool
	mark := func(from, to float64) {
		for h := int(from); h < 24 && (float64(h) < to || h == int(from)); h++ {
			busy[h] = true
		}
	}
	for _, s := range segs {
		mark(min(s.From, 23.99), s.To)
	}
	if now >= 0 {
		mark(now, now)
	}
	a := calAxis{First: slices.Index(busy[:], true)}
	if a.First < 0 {
		a.First, a.Last = 9, 18
	} else {
		for h := range 24 {
			if busy[h] {
				a.Last = h + 1
			}
		}
	}
	for h := a.First; h < a.Last; {
		run := h
		for run < a.Last && !busy[run] {
			run++
		}
		if n := run - h; n >= 2 && slices.Contains(busy[:], true) {
			a.quiet = append(a.quiet, [2]int{h, run})
			for i := h; i < run; i++ {
				a.at[i+1] = a.at[i] + quietRow/float64(n)
			}
			h = run
			continue
		}
		a.at[h+1] = a.at[h] + 1
		h++
	}
	for h := a.Last; h < 24; h++ {
		a.at[h+1] = a.at[a.Last]
	}
	return a
}

func (a calAxis) rows() float64 { return a.at[24] }

func (a calAxis) row(hours float64) float64 {
	h := min(23, max(0, int(hours)))
	return a.at[h] + (hours-float64(h))*(a.at[h+1]-a.at[h])
}

// place sets where each segment is drawn. least is the height of the shortest
// one, so overlaps are judged as they will look.
func (a calAxis) place(segs []*calSegment, least float64) {
	for _, s := range segs {
		s.top = max(0, min(a.row(s.From), a.rows()-least))
		s.bottom = max(a.row(s.To), s.top+least)
	}
	sort.SliceStable(segs, func(i, j int) bool { return segs[i].top < segs[j].top })
}

// calSpot is where a segment, or a group of them, sits across the day.
type calSpot struct {
	Segs              []*calSegment
	Lane, Span, Lanes int
	X, W              float64 // shares of the day's width
}

func (s calSpot) bounds() (top, bottom float64) {
	top, bottom = s.Segs[0].top, s.Segs[0].bottom
	for _, seg := range s.Segs {
		top, bottom = min(top, seg.top), max(bottom, seg.bottom)
	}
	return top, bottom
}

// calWideLane is the first lane's share when only it holds blocks with text.
const calWideLane = 0.57

// layoutLanes puts a day's segments side by side in at most limit lanes. When
// a busy stretch needs more, the longest blocks keep a lane of their own and
// the others share the last one. Blocks of tall rows or more hold text.
func layoutLanes(segs []*calSegment, limit int, tall float64) []calSpot {
	var out []calSpot
	for start := 0; start < len(segs); {
		end, reach := start+1, segs[start].bottom
		for end < len(segs) && segs[end].top < reach-1e-9 {
			reach = max(reach, segs[end].bottom)
			end++
		}
		out = append(out, layoutCluster(segs[start:end], limit, tall)...)
		start = end
	}
	return out
}

func fitsLane(lane []calSpot, top, bottom float64) bool {
	for _, o := range lane {
		if t, b := o.bounds(); top < b-1e-9 && t < bottom-1e-9 {
			return false
		}
	}
	return true
}

func layoutCluster(segs []*calSegment, limit int, tall float64) []calSpot {
	lanes := fillLanes(segs, len(segs))
	if len(lanes) > limit {
		heavy := slices.Clone(segs)
		weight := func(s *calSegment) float64 { return s.bottom - s.top + 0.1*float64(len(s.Started)) }
		sort.SliceStable(heavy, func(i, j int) bool { return weight(heavy[i]) > weight(heavy[j]) })
		lanes = fillLanes(heavy, limit)
	}
	hasText := func(lane []calSpot) bool {
		return slices.ContainsFunc(lane, func(s calSpot) bool {
			top, bottom := s.bounds()
			return len(s.Segs) == 1 && bottom-top >= tall
		})
	}
	edges := make([]float64, len(lanes)+1)
	for i := range edges {
		edges[i] = float64(i) / float64(len(lanes))
	}
	if len(lanes) == 2 && hasText(lanes[0]) && !hasText(lanes[1]) {
		edges[1] = calWideLane
	}
	var out []calSpot
	for i, lane := range lanes {
		for _, s := range lane {
			top, bottom := s.bounds()
			s.Lane, s.Span, s.Lanes = i, 1, len(lanes)
			for i+s.Span < len(lanes) && fitsLane(lanes[i+s.Span], top, bottom) {
				s.Span++
			}
			s.X, s.W = edges[i], edges[i+s.Span]-edges[i]
			out = append(out, s)
		}
	}
	return out
}

// fillLanes gives each segment the first lane it fits. Those that fit none of
// the limit lanes join what they overlap in the last one.
func fillLanes(segs []*calSegment, limit int) [][]calSpot {
	var lanes [][]calSpot
next:
	for _, s := range segs {
		for i := range lanes {
			if fitsLane(lanes[i], s.top, s.bottom) {
				lanes[i] = append(lanes[i], calSpot{Segs: []*calSegment{s}})
				continue next
			}
		}
		if len(lanes) < limit {
			lanes = append(lanes, []calSpot{{Segs: []*calSegment{s}}})
			continue
		}
		merged := calSpot{Segs: []*calSegment{s}}
		last := &lanes[limit-1]
		for again := true; again; {
			again = false
			top, bottom := merged.bounds()
			*last = slices.DeleteFunc(*last, func(o calSpot) bool {
				if fitsLane([]calSpot{o}, top, bottom) {
					return false
				}
				merged.Segs = append(merged.Segs, o.Segs...)
				again = true
				return true
			})
		}
		*last = append(*last, merged)
	}
	for _, lane := range lanes {
		for _, s := range lane {
			sort.SliceStable(s.Segs, func(i, j int) bool { return s.Segs[i].Start.Before(s.Segs[j].Start) })
		}
	}
	return lanes
}

func sortItems(items []*calItem) {
	sort.SliceStable(items, func(i, j int) bool { return items[i].Start.Before(items[j].Start) })
}
