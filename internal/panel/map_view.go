package panel

import (
	"math"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/c3-oss/prosa/internal/i18n"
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
	l         *i18n.Locale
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
	return o.l.Share(v, o.Total)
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
	small := &land{mapRegion: mapRegion{Name: o.l.T("Smaller regions")}}
	for _, rs := range regions {
		amount := rs.amount(o.Measure)
		lot := &land{mapRegion: mapRegion{
			Name: regionName(o.l, rs.Name), Value: formatAmount(o.l, o.Measure, amount), Share: o.share(amount),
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
			lot.cells = append(lot.cells, mapCell{w, o.placeTile(ps, v)})
			lot.weight += w
		}
		if tailCount > 0 {
			w := max(o.weight(tail), all*mapTileShare)
			t := o.tailTile(rs, tailCount, tail)
			t.Here = tailHere
			lot.cells = append(lot.cells, mapCell{w, t})
			lot.weight += w
		}
		if o.Zoom == "" && lot.weight < all*mapRegionShare && len(regions) > 3 {
			if lot.weight == 0 {
				continue
			}
			w := max(o.weight(amount), all*mapTileShare)
			small.cells = append(small.cells, mapCell{w, mapTile{
				Name: lot.Name, Value: lot.Value, Share: lot.Share, URL: lot.URL, Land: lot.Land,
				Title: tileTitle(o.l, lot.Name, "", amountWords(o.l, o.Measure, amount), lot.Share), Here: rs.Name == o.Here.Region,
			}})
			small.weight += w
			continue
		}
		lands = append(lands, lot)
	}
	if small.weight > 0 {
		lands = append(lands, small)
	}
	sort.SliceStable(lands, func(i, j int) bool { return lands[i].weight > lands[j].weight })

	weights := make([]float64, len(lands))
	for i, lot := range lands {
		weights[i] = lot.weight
	}
	outer := box{-regionGap / 2, -regionGap / 2, mapWidth + regionGap, mapHeight + regionGap}
	for i, b := range squarify(weights, outer) {
		lot := lands[i]
		b = b.inset(regionGap / 2)
		inner := b
		title := lot.Name + "  " + lot.Value
		if o.Zoom == "" && textWidth(lot.Name, 14) < b.W-8 && b.H > 74 {
			lot.Strip = true
			inner.Y += regionStrip
			inner.H -= regionStrip
			if textWidth(title, 14) > b.W-8 {
				lot.Value = ""
			}
		}
		slices.SortStableFunc(lot.cells, func(a, c mapCell) int {
			if a.weight > c.weight {
				return -1
			}
			if a.weight < c.weight {
				return 1
			}
			return 0
		})
		tw := make([]float64, len(lot.cells))
		for j, c := range lot.cells {
			tw[j] = c.weight
		}
		for j, tb := range squarify(tw, inner) {
			t := lot.cells[j].tile
			t.label(tb)
			t.X, t.Y, t.W, t.H = percent(tb)
			t.Band = bandHeight(tb, bandRoom, 50)
			lot.Tiles = append(lot.Tiles, t)
		}
		lot.X, lot.Y, lot.W, lot.H = percent(b)
		lot.Band = bandHeight(b, bandRoom, 66)
		view.Regions = append(view.Regions, lot.mapRegion)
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
	name, share := ps.label(o.l), o.share(v)
	return mapTile{
		Name: name, Value: formatAmount(o.l, o.Measure, v), Share: share, URL: o.PlaceURL(ps.Slug), Land: o.Families.land(ps.place),
		Title: tileTitle(o.l, name, regionName(o.l, ps.Region), amountWords(o.l, o.Measure, v), share), Here: ps.Slug == o.Here.Slug,
	}
}

func (o mapOptions) tailTile(rs *regionSum, n int, v float64) mapTile {
	target := o.RegionURL(rs.Name)
	if o.Zoom != "" {
		target = "#list"
	}
	share := o.share(v)
	return mapTile{
		Name: o.l.N(n, "{n} smaller|{n} smaller // projects"), Value: formatAmount(o.l, o.Measure, v), Share: share, URL: target, Land: o.Families.region(rs.Name), Tail: true,
		Title: tileTitle(o.l, o.l.N(n, "{n} smaller project|{n} smaller projects"), regionName(o.l, rs.Name), amountWords(o.l, o.Measure, v), share),
	}
}

func tileTitle(l *i18n.Locale, name, region, amount, share string) string {
	if region != "" && region != name {
		name = l.T("{project} in {region}", "project", name, "region", region)
	}
	if share != "" {
		amount = l.T("{amount}, {share} of the total", "amount", amount, "share", share)
	}
	return name + ": " + amount
}

// amountWords is formatAmount with the name of what it counts, where the
// format does not say.
func amountWords(l *i18n.Locale, measure string, v float64) string {
	switch measure {
	case measureSessions:
		return l.N(int64(math.Round(v)), "{n} session|{n} sessions")
	case measureTokens:
		return l.N(l.CompactNum(int64(math.Round(v))), "{n} token|{n} tokens")
	}
	return formatAmount(l, measure, v)
}

func buildIndex(places []*placeSum, o mapOptions) []sideItem {
	out := make([]sideItem, 0, len(places))
	for _, ps := range places {
		v := ps.amount(o.Measure)
		name, region := ps.label(o.l), regionName(o.l, ps.Region)
		if region == name {
			region = ""
		}
		out = append(out, sideItem{
			Name: name, Region: region, Land: o.Families.land(ps.place), URL: o.PlaceURL(ps.Slug),
			Value: formatAmount(o.l, o.Measure, v), Share: o.share(v), Find: strings.ToLower(regionName(o.l, ps.Region) + " " + name),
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
	tl := newTimeline(o.l, facts, since, until)
	out := tl.trend()
	out.Chart.Stacked, out.Chart.Height = true, 190
	out.Chart.Unit = measureUnits[o.Measure]

	byRegion := map[string][]*fact{}
	for _, f := range facts {
		byRegion[f.Place.Region] = append(byRegion[f.Place.Region], f)
	}
	amounts := tl.split(byRegion, o.Measure)
	if o.Measure == measureHours && len(byRegion) > 1 {
		out.Note = commas(out.Note, o.l.T("time when several ran at once is split between them"))
	}
	add := func(name, land, href string, amounts map[string]float64) {
		values := tl.fill(amounts)
		out.Chart.Datasets = append(out.Chart.Datasets, charts.Dataset{Name: name, Values: values, Class: land})
		out.Legend = append(out.Legend, legendRow{Name: name, Class: land, Value: formatAmount(o.l, o.Measure, sum(values)), URL: href})
	}
	other := map[string]float64{}
	for i, rs := range regions {
		if i < trendRegions {
			add(regionName(o.l, rs.Name), o.Families.region(rs.Name), o.RegionURL(rs.Name), amounts[rs.Name])
			continue
		}
		for at, v := range amounts[rs.Name] {
			other[at] += v
		}
	}
	if n := len(regions) - trendRegions; n > 0 {
		add(o.l.N(n, "{n} other region|{n} other regions"), "f0 t0", "", other)
	}
	return out
}

var mapLabels = map[string]string{
	measureSessions: i18n.Msg("Map of projects by sessions"),
	measureHours:    i18n.Msg("Map of projects by hours"),
	measureTokens:   i18n.Msg("Map of projects by tokens"),
	measureSpend:    i18n.Msg("Map of projects by spend"),
}

var measureUnits = map[string]charts.Unit{
	measureSessions: charts.Sessions, measureTokens: charts.Tokens, measureHours: charts.Hours, measureSpend: charts.Dollars,
}

const hourKey = "2006-01-02 15 -0700"

// timeline is a trend's axis: hours, days or weeks, by the window's length.
type timeline struct {
	l      *i18n.Locale
	labels []string
	index  map[string]int // bucket by local day, or by local hour
	key    string         // time layout of the index
	until  time.Time      // hours stop here
	step   string
	note   string
}

func newTimeline(l *i18n.Locale, facts []*fact, since, until time.Time) timeline {
	if until.Sub(since) <= 24*time.Hour {
		tl := timeline{l: l, index: map[string]int{}, key: hourKey, until: until, step: "hour"}
		for t := since.In(time.Local); !t.After(until); t = nextHour(t) {
			tl.index[t.Format(hourKey)] = len(tl.labels)
			tl.labels = append(tl.labels, wall(l, t, l.Dates.Hour))
		}
		return tl
	}
	days, note := trendDays(l, facts, since, until)
	tl := timeline{l: l, key: time.DateOnly, until: until, step: "day", note: note}
	if len(days) > weeklyBucketCutoverDays {
		tl.step = "week"
	}
	tl.labels, tl.index = bucketDays(l, days)
	return tl
}

func (tl timeline) trend() regionTrend {
	shape := "line"
	if tl.step == "hour" {
		shape = "bar"
	}
	return regionTrend{
		Chart:  charts.Spec{Type: shape, Lang: tl.l, Labels: tl.labels},
		Bucket: tl.per(), Step: tl.l.T(tl.words()[1]), Note: tl.note,
	}
}

func (tl timeline) per() string { return tl.l.T(tl.words()[0]) }

func (tl timeline) words() [2]string {
	switch tl.step {
	case "hour":
		return [2]string{i18n.Msg("per hour"), i18n.Msg("hour by hour")}
	case "week":
		return [2]string{i18n.Msg("per week"), i18n.Msg("week by week")}
	}
	return [2]string{i18n.Msg("per day"), i18n.Msg("day by day")}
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
			out[name][bucket(f.Start, tl.key)] += t.amount(measure)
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
func trendDays(l *i18n.Locale, facts []*fact, since, until time.Time) ([]string, string) {
	note := ""
	if limit := until.AddDate(0, 0, -insightsTrendClampDays); since.Before(limit) {
		since = limit
		note = l.T("last 365 days")
	}
	if len(facts) > 0 {
		if first := facts[len(facts)-1].Start; first.After(since) && until.Sub(since) > 90*24*time.Hour {
			since, note = first, ""
		}
	}
	var out []string
	for day := localDay(since); !day.After(until); day = nextDay(day) {
		out = append(out, day.Format(time.DateOnly))
	}
	return out, note
}

// bucketDays groups days into chart buckets: days, or weeks on long windows.
func bucketDays(l *i18n.Locale, days []string) (labels []string, index map[string]int) {
	weekly := len(days) > weeklyBucketCutoverDays
	index = make(map[string]int, len(days))
	last := ""
	for _, day := range days {
		at, err := time.Parse(time.DateOnly, day)
		if err != nil {
			continue
		}
		if weekly {
			at = at.AddDate(0, 0, -l.Into(at.Weekday()))
		}
		if first := at.Format(time.DateOnly); first != last {
			labels = append(labels, l.Format(at, l.Dates.Day))
			last = first
		}
		index[day] = len(labels) - 1
	}
	return labels, index
}

func countBy(l *i18n.Locale, facts []*fact, limit int, key func(*fact) string, row func(key string) barRow) (rows []barRow, distinct int) {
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
		r.Value = l.Int(counts[k])
		r.Percent = math.Round(float64(counts[k])/float64(counts[keys[0]])*1000) / 10
		rows = append(rows, r)
	}
	return rows, len(keys)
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
