package panel

import (
	"math"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/c3-oss/prosa/internal/panel/charts"
)

const (
	mapWidth  = 1384.0
	mapHeight = 600.0

	// mapScale compresses areas so one dominant project leaves room for the
	// others. The map states it, and ?scale=true draws true areas.
	mapScale = 0.6

	mapTileShare   = 0.0034 // smaller places join the region's tail tile
	mapRegionShare = 0.016  // smaller regions are drawn as one tile each
	regionGap      = 7.0
	regionStrip    = 24.0
	smallRegions   = "Smaller regions"
)

// placeSum is one place with everything that happened there.
type placeSum struct {
	place
	tally
}

type regionSum struct {
	Name   string
	Places []*placeSum
	tally
}

type mapTile struct {
	X, Y, W, H  float64 // percent of the map
	Name, Title string
	Lines       []string
	Size        float64 // type size at the map's nominal width
	Value       string
	Share       string
	URL         string
	Land        string
	Tail        bool
	Here        bool
	Band        int
}

type mapRegion struct {
	X, Y, W, H float64
	Name       string
	Value      string
	Share      string
	URL        string
	Land       string
	Strip      bool
	Band       int // height in pixels when the map is stacked on a phone
	Tiles      []mapTile
}

type mapView struct {
	Regions []mapRegion
	Region  string // zoomed region, or empty
	Width   float64
	Height  float64
	True    bool
}

func sumPlaces(facts []*fact, measure string) ([]*placeSum, []*regionSum) {
	return selection{Facts: facts}.places(measure)
}

// places folds the selection into places and regions, each sorted by the
// measure. A place where work only went on is listed by hours alone.
func (s selection) places(measure string) ([]*placeSum, []*regionSum) {
	places := map[string]*placeSum{}
	regions := map[string]*regionSum{}
	at := func(f *fact) (*placeSum, *regionSum) {
		ps := places[f.Place.Slug]
		if ps == nil {
			ps = &placeSum{place: *f.Place, tally: tally{until: s.Until}}
			places[f.Place.Slug] = ps
		}
		rs := regions[f.Place.Region]
		if rs == nil {
			rs = &regionSum{Name: f.Place.Region, tally: tally{until: s.Until}}
			regions[f.Place.Region] = rs
		}
		return ps, rs
	}
	for _, f := range s.Facts {
		ps, rs := at(f)
		ps.add(f)
		rs.add(f)
	}
	for _, f := range s.Running {
		if measure != measureHours && places[f.Place.Slug] == nil {
			continue
		}
		ps, rs := at(f)
		ps.run(f)
		rs.run(f)
	}
	outP := make([]*placeSum, 0, len(places))
	for _, ps := range places {
		outP = append(outP, ps)
	}
	sort.Slice(outP, func(i, j int) bool {
		return moreOf(&outP[i].tally, &outP[j].tally, measure, outP[i].Slug < outP[j].Slug)
	})
	for _, ps := range outP {
		rs := regions[ps.Region]
		rs.Places = append(rs.Places, ps)
	}
	outR := make([]*regionSum, 0, len(regions))
	for _, rs := range regions {
		outR = append(outR, rs)
	}
	sort.Slice(outR, func(i, j int) bool {
		return moreOf(&outR[i].tally, &outR[j].tally, measure, outR[i].Name < outR[j].Name)
	})
	return outP, outR
}

func moreOf(a, b *tally, measure string, tie bool) bool {
	if x, y := a.amount(measure), b.amount(measure); x != y {
		return x > y
	}
	if a.Sessions != b.Sessions {
		return a.Sessions > b.Sessions
	}
	return tie
}

type mapOptions struct {
	Measure   string
	Zoom      string
	True      bool
	Families  *families
	Total     float64
	Here      place
	PlaceURL  func(slug string) string
	RegionURL func(name string) string
}

func (o mapOptions) weight(v float64) float64 {
	if v <= 0 {
		return 0
	}
	if o.True {
		return v
	}
	return math.Pow(v, mapScale)
}

func (o mapOptions) share(v float64) string {
	if o.Measure == measureHours {
		return ""
	}
	return formatShare(v, o.Total)
}

type mapCell struct {
	weight float64
	tile   mapTile
}

func buildMap(regions []*regionSum, o mapOptions) mapView {
	view := mapView{Width: mapWidth, Height: mapHeight, Region: o.Zoom, True: o.True}
	type land struct {
		mapRegion
		cells  []mapCell
		weight float64
	}
	var all float64
	for _, rs := range regions {
		for _, ps := range rs.Places {
			all += o.weight(ps.amount(o.Measure))
		}
	}
	if all == 0 {
		return view
	}

	var lands []*land
	small := &land{mapRegion: mapRegion{Name: smallRegions}}
	for _, rs := range regions {
		amount := rs.amount(o.Measure)
		l := &land{mapRegion: mapRegion{
			Name: rs.Name, Value: formatAmount(o.Measure, amount), Share: o.share(amount),
			URL: o.RegionURL(rs.Name), Land: o.Families.region(rs.Name),
		}}
		var tail float64
		var tailCount int
		var tailHere bool
		for _, ps := range rs.Places {
			v := ps.amount(o.Measure)
			w := o.weight(v)
			if w == 0 {
				continue
			}
			if w < all*mapTileShare {
				tail += v
				tailCount++
				tailHere = tailHere || ps.Slug == o.Here.Slug
				continue
			}
			l.cells = append(l.cells, mapCell{w, o.placeTile(ps, v)})
			l.weight += w
		}
		if tailCount > 0 {
			w := max(o.weight(tail), all*mapTileShare)
			t := o.tailTile(rs, tailCount, tail)
			t.Here = tailHere
			l.cells = append(l.cells, mapCell{w, t})
			l.weight += w
		}
		if o.Zoom == "" && l.weight < all*mapRegionShare && len(regions) > 3 {
			if l.weight == 0 {
				continue
			}
			w := max(o.weight(amount), all*mapTileShare)
			small.cells = append(small.cells, mapCell{w, mapTile{
				Name: rs.Name, Value: l.Value, Share: l.Share, URL: l.URL, Land: l.Land,
				Title: tileTitle(rs.Name, "", l.Value, l.Share, o.Measure), Here: rs.Name == o.Here.Region,
			}})
			small.weight += w
			continue
		}
		lands = append(lands, l)
	}
	if small.weight > 0 {
		lands = append(lands, small)
	}
	sort.SliceStable(lands, func(i, j int) bool { return lands[i].weight > lands[j].weight })

	weights := make([]float64, len(lands))
	for i, l := range lands {
		weights[i] = l.weight
	}
	outer := box{-regionGap / 2, -regionGap / 2, mapWidth + regionGap, mapHeight + regionGap}
	for i, b := range squarify(weights, outer) {
		l := lands[i]
		b = b.inset(regionGap / 2)
		inner := b
		title := l.Name + "  " + l.Value
		if o.Zoom == "" && textWidth(l.Name, 14) < b.W-8 && b.H > 74 {
			l.Strip = true
			inner.Y += regionStrip
			inner.H -= regionStrip
			if textWidth(title, 14) > b.W-8 {
				l.Value = ""
			}
		}
		slices.SortStableFunc(l.cells, func(a, c mapCell) int {
			if a.weight > c.weight {
				return -1
			}
			if a.weight < c.weight {
				return 1
			}
			return 0
		})
		tw := make([]float64, len(l.cells))
		for j, c := range l.cells {
			tw[j] = c.weight
		}
		for j, tb := range squarify(tw, inner) {
			t := l.cells[j].tile
			t.label(tb)
			t.X, t.Y, t.W, t.H = percent(tb)
			t.Band = bandHeight(tb, bandRoom, 50)
			l.Tiles = append(l.Tiles, t)
		}
		l.X, l.Y, l.W, l.H = percent(b)
		l.Band = bandHeight(b, bandRoom, 66)
		view.Regions = append(view.Regions, l.mapRegion)
	}
	return view
}

// bandRoom is the height the phone's stacked bands share before the smallest
// ones are raised to a tappable size.
const (
	bandRoom = 540.0
	bandMax  = 260
)

func bandHeight(b box, room float64, least int) int {
	return min(bandMax, max(least, int(b.W*b.H/(mapWidth*mapHeight)*room)))
}

func percent(b box) (x, y, w, h float64) {
	r := func(v, of float64) float64 { return math.Round(v/of*1e5) / 1e3 }
	return r(b.X, mapWidth), r(b.Y, mapHeight), r(b.W, mapWidth), r(b.H, mapHeight)
}

// label sizes the tile's name by its area, then drops the figure, then the
// name, when they do not fit whole.
func (t *mapTile) label(b box) {
	w, h := b.W-16, b.H-13
	limit := math.Sqrt(b.W*b.H) / 5.4
	figure := 17.0
	if limit > 36 {
		figure = 25
	}
	if lines, size, ok := fitLabel(t.Name, w, h-figure, limit); ok && textWidth(t.Value, 13) <= w {
		t.Lines, t.Size = lines, size
		return
	}
	t.Value = ""
	if lines, size, ok := fitLabel(t.Name, w, h+3, max(limit, labelMin)); ok {
		t.Lines, t.Size = lines, size
	}
}

func (o mapOptions) placeTile(ps *placeSum, v float64) mapTile {
	value, share := formatAmount(o.Measure, v), o.share(v)
	return mapTile{
		Name: ps.Name, Value: value, Share: share, URL: o.PlaceURL(ps.Slug), Land: o.Families.land(ps.place),
		Title: tileTitle(ps.Name, ps.Region, value, share, o.Measure), Here: ps.Slug == o.Here.Slug,
	}
}

func (o mapOptions) tailTile(rs *regionSum, n int, v float64) mapTile {
	name := pluralize(int64(n), "smaller", "smaller")
	target := o.RegionURL(rs.Name)
	if o.Zoom != "" {
		target = "#list"
	}
	value, share := formatAmount(o.Measure, v), o.share(v)
	return mapTile{
		Name: name, Value: value, Share: share, URL: target, Land: o.Families.region(rs.Name), Tail: true,
		Title: tileTitle(pluralize(int64(n), "smaller project", "smaller projects"), rs.Name, value, share, o.Measure),
	}
}

func tileTitle(name, region, value, share, measure string) string {
	out := name
	if region != "" && region != name {
		out += " in " + region
	}
	out += ": " + withUnit(value, measure)
	if share != "" {
		out += ", " + share + " of the total"
	}
	return out
}

// withUnit names what a figure counts when its format does not say.
func withUnit(value, measure string) string {
	switch {
	case measure == measureSessions && value == "1":
		return "1 session"
	case measure == measureSessions, measure == measureTokens:
		return value + " " + measure
	}
	return value
}

func buildIndex(places []*placeSum, o mapOptions) []sideItem {
	out := make([]sideItem, 0, len(places))
	for _, ps := range places {
		v := ps.amount(o.Measure)
		region := ps.Region
		if region == ps.Name {
			region = ""
		}
		out = append(out, sideItem{
			Name: ps.Name, Region: region, Land: o.Families.land(ps.place), URL: o.PlaceURL(ps.Slug),
			Value: formatAmount(o.Measure, v), Share: o.share(v), Find: strings.ToLower(ps.Region + " " + ps.Name),
		})
	}
	return out
}

// regionTrend stacks the measure over time by region.
type regionTrend struct {
	Chart  charts.Spec
	Legend []legendRow
	Bucket string // "per day"
	Step   string // "day by day"
	Note   string
}

const trendRegions = 6

func buildRegionTrend(sel selection, regions []*regionSum, since, until time.Time, o mapOptions) regionTrend {
	facts := sel.Facts
	if o.Measure == measureHours {
		facts = sel.all()
	}
	tl := newTimeline(facts, since, until)
	out := tl.trend()
	out.Chart.Stacked, out.Chart.Height = true, 190
	switch o.Measure {
	case measureSessions, measureTokens:
		out.Chart.ValueSuffix = " " + o.Measure
	case measureHours:
		out.Chart.ValueSuffix = "h"
	case measureSpend:
		out.Chart.ValuePrefix = "$"
	}

	byRegion := map[string][]*fact{}
	for _, f := range facts {
		byRegion[f.Place.Region] = append(byRegion[f.Place.Region], f)
	}
	amounts := tl.split(byRegion, o.Measure)
	if o.Measure == measureHours && len(byRegion) > 1 {
		out.Note = commas(out.Note, "time when several ran at once is split between them")
	}
	add := func(name, land, href string, amounts map[string]float64) {
		values := tl.fill(amounts)
		out.Chart.Datasets = append(out.Chart.Datasets, charts.Dataset{Name: name, Values: values, Class: land})
		out.Legend = append(out.Legend, legendRow{Name: name, Class: land, Value: formatAmount(o.Measure, sum(values)), URL: href})
	}
	other := map[string]float64{}
	for i, rs := range regions {
		if i < trendRegions {
			add(rs.Name, o.Families.region(rs.Name), o.RegionURL(rs.Name), amounts[rs.Name])
			continue
		}
		for at, v := range amounts[rs.Name] {
			other[at] += v
		}
	}
	if n := len(regions) - trendRegions; n > 0 {
		add(pluralizeInt(n, "other region", "other regions"), "f0 t0", "", other)
	}
	return out
}

const hourKey = "2006-01-02 15 -0700"

// timeline is a trend's axis: hours, days or weeks, by the window's length.
type timeline struct {
	labels []string
	index  map[string]int // bucket by local day, or by local hour
	key    string         // time layout of the index
	until  time.Time      // hours stop here
	step   string
	note   string
}

func newTimeline(facts []*fact, since, until time.Time) timeline {
	if until.Sub(since) <= 24*time.Hour {
		tl := timeline{index: map[string]int{}, key: hourKey, until: until, step: "hour"}
		for t := since.In(time.Local); !t.After(until); t = nextHour(t) {
			tl.index[t.Format(hourKey)] = len(tl.labels)
			tl.labels = append(tl.labels, t.Format("15h"))
		}
		return tl
	}
	days, note := trendDays(facts, since, until)
	tl := timeline{key: time.DateOnly, until: until, step: "day", note: note}
	if len(days) > weeklyBucketCutoverDays {
		tl.step = "week"
	}
	tl.labels, tl.index = bucketDays(days)
	return tl
}

func (tl timeline) trend() regionTrend {
	shape := "line"
	if tl.step == "hour" {
		shape = "bar"
	}
	return regionTrend{
		Chart:  charts.Spec{Type: shape, Labels: tl.labels},
		Bucket: "per " + tl.step, Step: tl.step + " by " + tl.step, Note: tl.note,
	}
}

func (tl timeline) values(facts []*fact, measure string) []float64 {
	return tl.fill(tl.split(map[string][]*fact{"": facts}, measure)[""])
}

// split divides a measure by group and by step, as the index names it. Hours
// that groups share are divided between them.
func (tl timeline) split(groups map[string][]*fact, measure string) map[string]map[string]float64 {
	if measure == measureHours {
		open := make(map[string]spans, len(groups))
		for name, facts := range groups {
			open[name] = spansOf(facts, tl.until)
		}
		return sharedHours(open, tl.key)
	}
	out := make(map[string]map[string]float64, len(groups))
	for name, facts := range groups {
		out[name] = map[string]float64{}
		for _, f := range facts {
			t := tally{Sessions: 1, Tokens: f.Tokens, Cost: f.Cost}
			out[name][f.Start.In(time.Local).Format(tl.key)] += t.amount(measure)
		}
	}
	return out
}

// fill lays amounts on the axis and leaves out what is off it, so a legend adds
// up what fill returns.
func (tl timeline) fill(amounts map[string]float64) []float64 {
	out := make([]float64, len(tl.labels))
	for at, v := range amounts {
		if i, ok := tl.index[at]; ok {
			out[i] += v
		}
	}
	return out
}

func sum(values []float64) (total float64) {
	for _, v := range values {
		total += v
	}
	return total
}

// trendDays lists the local days a trend covers. "All" starts at the first
// session, at most a year back.
func trendDays(facts []*fact, since, until time.Time) ([]string, string) {
	note := ""
	if limit := until.AddDate(0, 0, -insightsTrendClampDays); since.Before(limit) {
		since = limit
		note = "last 365 days"
	}
	if len(facts) > 0 {
		if first := facts[len(facts)-1].Start; first.After(since) && until.Sub(since) > 90*24*time.Hour {
			since, note = first, ""
		}
	}
	since, until = since.In(time.Local), until.In(time.Local)
	y, m, d := since.Date()
	var out []string
	for day := time.Date(y, m, d, 12, 0, 0, 0, time.Local); ; day = day.AddDate(0, 0, 1) {
		label := day.Format(time.DateOnly)
		if label > until.Format(time.DateOnly) {
			return out, note
		}
		out = append(out, label)
	}
}

// bucketDays groups days into chart buckets: days, or weeks on long windows.
func bucketDays(days []string) (labels []string, index map[string]int) {
	weekly := len(days) > weeklyBucketCutoverDays
	index = make(map[string]int, len(days))
	last := ""
	for _, day := range days {
		label := day[5:]
		if weekly {
			label = weekStartLabel(day)
		}
		if label != last {
			labels = append(labels, label)
			last = label
		}
		index[day] = len(labels) - 1
	}
	return labels, index
}

func countBy(facts []*fact, limit int, key func(*fact) string, row func(key string) barRow) (rows []barRow, distinct int) {
	counts := map[string]int64{}
	for _, f := range facts {
		if k := key(f); k != "" {
			counts[k]++
		}
	}
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if counts[keys[i]] == counts[keys[j]] {
			return keys[i] < keys[j]
		}
		return counts[keys[i]] > counts[keys[j]]
	})
	for i, k := range keys {
		if i == limit {
			break
		}
		r := row(k)
		r.Value = formatPanelInt(counts[k])
		r.Percent = math.Round(float64(counts[k])/float64(counts[keys[0]])*1000) / 10
		rows = append(rows, r)
	}
	return rows, len(keys)
}

func pluralizeInt(n int, one, many string) string {
	return pluralize(int64(n), one, many)
}

// withQuery returns path with q changed by set; empty values drop the key.
func withQuery(path string, q url.Values, set ...string) string {
	next := cloneValues(q)
	for i := 0; i+1 < len(set); i += 2 {
		if set[i+1] == "" {
			next.Del(set[i])
		} else {
			next.Set(set[i], set[i+1])
		}
	}
	if enc := next.Encode(); enc != "" {
		return path + "?" + enc
	}
	return path
}

func ordinal(n int) string {
	suffix := "th"
	if n%100 < 11 || n%100 > 13 {
		switch n % 10 {
		case 1:
			suffix = "st"
		case 2:
			suffix = "nd"
		case 3:
			suffix = "rd"
		}
	}
	return strconv.Itoa(n) + suffix
}
