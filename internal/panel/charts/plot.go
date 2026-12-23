package charts

import (
	"encoding/json"
	"fmt"
	"html/template"
	"math"
	"strconv"
	"strings"
	"time"
)

// Plot is a Spec laid out for the server-rendered chart template. Shapes sit
// in a 1000 by 100 box that stretches to the chart's size; text is HTML.
type Plot struct {
	Height  int
	Columns bool
	Series  []PlotSeries
	YTicks  []Tick
	XTicks  []Tick
	Rows    []PlotRow // the same data as a table, one row per bucket
	Data    template.JS
	Empty   bool
}

type PlotSeries struct {
	Name  string
	Class string

	lower, upper edge
	columns      bool
	top          float64
	height       int
	ends         []float64 // where each column ends, with every layer
}

// edge is one side of an area: its height at each bucket, and how fast it
// changes there when drawn as a curve.
type edge struct{ at, slope []float64 }

type Tick struct {
	Label string
	At    float64 // percent
}

type PlotRow struct {
	Label  string
	Values []string
}

const (
	plotW = 1000.0
	plotH = 100.0
)

// Plot lays the spec out: stacked areas, or columns when Type is "bar" or
// there are too few points for an area.
func (s Spec) Plot() Plot {
	n := len(s.Labels)
	p := Plot{Height: s.Height, Columns: s.Type == "bar" && !s.RegionFill}
	if p.Height == 0 {
		p.Height = 220
	}
	if n < 3 {
		p.Columns = true
	}
	stack := make([]float64, n)
	var peak float64
	for _, d := range s.Datasets {
		for i, v := range d.Values {
			if i >= n {
				break
			}
			stack[i] += v
			if !s.Stacked {
				stack[i] = v
			}
			peak = math.Max(peak, stack[i])
		}
	}
	if n == 0 || peak <= 0 {
		p.Empty = true
		return p
	}
	top, step := niceTop(peak, s.ValueSuffix != "%" && s.ValuePrefix == "")
	if s.ValueSuffix == "%" && peak > 99.9 {
		top, step = 100, 25
	}
	for v := 0.0; v <= top+step/2; v += step {
		p.YTicks = append(p.YTicks, Tick{s.tick(v, step), round(v / top * 100)})
	}

	layers := make([][]float64, len(s.Datasets))
	for di, d := range s.Datasets {
		layers[di] = make([]float64, n)
		copy(layers[di], d.Values)
	}
	edges := edgesOf(layers, n, s.Stacked)
	base := edge{make([]float64, n), make([]float64, n)}
	for di, d := range s.Datasets {
		upper := edges[di]
		class := d.Class
		switch {
		case class != "":
		case len(s.Datasets) == 1:
			class = "s0"
		default:
			class = "s" + strconv.Itoa(di%8+1)
		}
		out := PlotSeries{Name: d.Name, Class: class, lower: base, upper: upper, columns: p.Columns, top: top, height: p.Height}
		if p.Columns {
			out.ends = upper.at
			if s.Stacked {
				out.ends = stack
			}
		}
		p.Series = append(p.Series, out)
		if s.Stacked {
			base = upper
		}
	}

	labels := make([]string, n)
	for i, l := range s.Labels {
		labels[i] = dayLabel(l)
	}
	every := max(1, int(math.Ceil(float64(n)/7)))
	for i := 0; i < n; i += every {
		p.XTicks = append(p.XTicks, Tick{labels[i], p.at(i, n)})
	}

	type series struct {
		Name   string   `json:"name"`
		Class  string   `json:"class"`
		Values []string `json:"values"`
	}
	data := struct {
		Labels  []string `json:"labels"`
		Columns bool     `json:"columns"`
		Unit    string   `json:"unit,omitempty"`
		Totals  []string `json:"totals,omitempty"`
		Series  []series `json:"series"`
	}{Labels: labels, Columns: p.Columns, Series: make([]series, len(s.Datasets))}
	if strings.HasPrefix(s.ValueSuffix, " ") {
		data.Unit = strings.TrimSpace(s.ValueSuffix)
		if s.Stacked && len(s.Datasets) > 1 {
			for _, v := range base.at {
				data.Totals = append(data.Totals, s.format(v, true))
			}
		}
	}
	p.Rows = make([]PlotRow, n)
	for i := range n {
		p.Rows[i].Label = labels[i]
	}
	for di, d := range s.Datasets {
		data.Series[di] = series{Name: d.Name, Class: p.Series[di].Class, Values: make([]string, n)}
		for i := range n {
			v := 0.0
			if i < len(d.Values) {
				v = d.Values[i]
			}
			text := s.format(v, false)
			data.Series[di].Values[i] = strings.TrimSuffix(text, " "+data.Unit)
			p.Rows[i].Values = append(p.Rows[i].Values, text)
		}
	}
	if b, err := json.Marshal(data); err == nil {
		p.Data = template.JS(b) //nolint:gosec // json.Marshal escapes <, > and &
	}
	return p
}

func (p Plot) at(i, n int) float64 {
	if p.Columns {
		return round((float64(i) + 0.5) / float64(n) * 100)
	}
	return round(float64(i) / float64(n-1) * 100)
}

// Path draws the series: with straight lines, or soft, with curves and round
// column tops. Both go through every value.
func (s PlotSeries) Path(soft bool) string {
	if s.columns {
		return s.columnPath(soft)
	}
	n := len(s.upper.at)
	var b strings.Builder
	line := func(e edge, from, to, step int) {
		for i := from; i != to; i += step {
			if soft && i != from && (e.slope[i] != 0 || e.slope[i-step] != 0 || e.at[i] != e.at[i-step]) {
				turn := float64(step) / 3
				fmt.Fprintf(&b, "C%s %s %s %s ", x(float64(i-step)+turn, n), s.y(e.at[i-step]+e.slope[i-step]*turn),
					x(float64(i)-turn, n), s.y(e.at[i]-e.slope[i]*turn))
			} else {
				b.WriteByte('L')
			}
			b.WriteString(x(float64(i), n) + " " + s.y(e.at[i]))
		}
	}
	line(s.upper, 0, n, 1)
	line(s.lower, n-1, -1, -1)
	return "M" + b.String()[1:] + "Z"
}

// softCorner is the radius of a column's top, in px of a chart 1000 px wide.
const softCorner = 6.0

func (s PlotSeries) columnPath(soft bool) string {
	slot := plotW / float64(len(s.upper.at))
	width := slot * 0.76
	var b strings.Builder
	for i, v := range s.upper.at {
		low := s.lower.at[i]
		if v-low <= 0 {
			continue
		}
		left := float64(i)*slot + (slot-width)/2
		right := left + width
		rx, ry := min(softCorner, width/2), min(softCorner/float64(s.height)*s.top, s.ends[i])
		bend := s.ends[i] - ry
		if !soft || v <= bend {
			fmt.Fprintf(&b, "M%s %sH%sV%sH%sZ", num(left), s.y(low), num(right), s.y(v), num(left))
			continue
		}
		// The corner belongs to the whole column, so a layer takes the part of
		// the arc that runs through it.
		inset := func(at float64) float64 {
			up := min(max(at-bend, 0)/ry, 1)
			return rx * (1 - math.Sqrt(1-up*up))
		}
		from, in, out := max(low, bend), inset(low), inset(v)
		arc := fmt.Sprintf("A%s %s 0 0 0 ", num(rx), num(ry/s.top*plotH))
		fmt.Fprintf(&b, "M%s %sH%sV%s%s%s %sH%s%s%s %sZ", num(left+in), s.y(low), num(right-in), s.y(from),
			arc, num(right-out), s.y(v), num(left+out), arc, num(left+in), s.y(from))
	}
	return b.String()
}

func (s PlotSeries) y(v float64) string { return num(plotH - v/s.top*plotH) }

func x(i float64, n int) string { return num(i / float64(n-1) * plotW) }

// slopes are the tangents of a curve that goes through every value and never
// beyond two neighbours: level at a peak, a dip and along a flat stretch.
func slopes(v []float64) []float64 {
	n := len(v)
	out := make([]float64, n)
	if n < 2 {
		return out
	}
	out[0], out[n-1] = v[1]-v[0], v[n-1]-v[n-2]
	for i := 1; i < n-1; i++ {
		if before, after := v[i]-v[i-1], v[i+1]-v[i]; before*after > 0 {
			out[i] = 2 * before * after / (before + after)
		}
	}
	return out
}

// room is how steep a curve may be at i and still stay between its values on
// both sides. It always holds level.
type room struct{ low, high float64 }

func roomAt(v []float64, i int) room {
	r := room{math.Inf(-1), math.Inf(1)}
	for _, j := range []int{i - 1, i} {
		if j >= 0 && j+1 < len(v) {
			step := 3 * (v[j+1] - v[j])
			r = r.and(room{min(step, 0), max(step, 0)})
		}
	}
	return r
}

func (r room) and(o room) room { return room{max(r.low, o.low), min(r.high, o.high)} }

func (r room) nearest(v float64) float64 { return min(max(v, r.low), r.high) }

// edgesOf draws the upper edge of each layer. Stacked, both the edges and the
// thickness of every layer stay between their values, so the total has no peak
// of its own and layers never cross. The outline on top is served first.
func edgesOf(layers [][]float64, n int, stacked bool) []edge {
	edges := make([]edge, len(layers))
	below := make([]float64, n)
	for k, v := range layers {
		at := v
		if stacked {
			at = make([]float64, n)
			for i := range at {
				at[i] = below[i] + v[i]
			}
			below = at
		}
		edges[k] = edge{at, slopes(at)}
	}
	if !stacked {
		return edges
	}
	reach, own := make([]room, len(layers)), make([]room, len(layers))
	for i := range n {
		var under room // the ground is level
		for k, v := range layers {
			own[k] = roomAt(v, i)
			reach[k] = roomAt(edges[k].at, i).and(room{under.low + own[k].low, under.high + own[k].high})
			under = reach[k]
		}
		for k := len(layers) - 1; k >= 0; k-- {
			free := reach[k]
			if k+1 < len(layers) {
				above := edges[k+1].slope[i]
				free = free.and(room{above - own[k+1].high, above - own[k+1].low})
			}
			edges[k].slope[i] = free.nearest(edges[k].slope[i])
		}
	}
	return edges
}

// niceTop picks the lowest axis top that three to five round steps reach.
// Counts keep whole steps.
func niceTop(peak float64, whole bool) (top, step float64) {
	if whole && peak <= 3 {
		return math.Ceil(peak), 1
	}
	pow := math.Pow(10, math.Floor(math.Log10(peak))-1)
	top = math.Inf(1)
	for _, m := range []float64{1.5, 2, 2.5, 3, 4, 5, 10, 15, 20, 25, 30, 40, 50} {
		s := m * pow
		n := math.Ceil(peak/s - 1e-9)
		if n < 3 || n > 5 || (whole && s != math.Trunc(s)) {
			continue
		}
		if t := n * s; t < top-1e-9 || (t < top+1e-9 && s > step) {
			top, step = t, s
		}
	}
	return top, step
}

// tick writes a step of the scale with the digits that tell it from the next.
func (s Spec) tick(v, step float64) string {
	unit := 1.0
	switch {
	case v >= 1e9:
		unit = 1e9
	case v >= 1e6:
		unit = 1e6
	case v >= 1e4:
		unit = 1e3
	}
	digits, scaled := 0, step/unit
	for digits < 6 && math.Abs(scaled-math.Round(scaled)) > 1e-6 {
		digits++
		scaled *= 10
	}
	switch {
	case v == 0 || digits == 0:
		return s.format(v, true)
	case s.ValuePrefix == "$" && unit == 1:
		digits = max(digits, 2)
	}
	suffix := s.ValueSuffix
	if strings.HasPrefix(suffix, " ") {
		suffix = ""
	}
	return s.ValuePrefix + strconv.FormatFloat(v/unit, 'f', digits, 64) + map[float64]string{1e9: "b", 1e6: "m", 1e3: "k"}[unit] + suffix
}

func (s Spec) format(v float64, tick bool) string {
	abs := math.Abs(v)
	suffix := s.ValueSuffix
	if tick && strings.HasPrefix(suffix, " ") {
		suffix = ""
	}
	switch {
	case abs >= 1e9:
		return s.ValuePrefix + trim(v/1e9, 1) + "b" + suffix
	case abs >= 1e6:
		return s.ValuePrefix + trim(v/1e6, 1) + "m" + suffix
	case abs >= 1e4:
		return s.ValuePrefix + trim(v/1e3, 1) + "k" + suffix
	case abs >= 1e3 && tick:
		return s.ValuePrefix + group(v) + suffix
	case s.ValuePrefix != "" && !tick:
		return s.ValuePrefix + strconv.FormatFloat(v, 'f', 2, 64) + suffix
	case abs >= 10 || v == math.Trunc(v):
		return s.ValuePrefix + group(v) + suffix
	}
	return s.ValuePrefix + trim(v, 1) + suffix
}

// group writes a number under 10,000 with its thousands separator.
func group(v float64) string {
	s := strconv.FormatFloat(v, 'f', 0, 64)
	if len(s) == 4 {
		return s[:1] + "," + s[1:]
	}
	return s
}

func trim(v float64, digits int) string {
	return strings.TrimSuffix(strconv.FormatFloat(v, 'f', digits, 64), ".0")
}

// dayLabel turns a "12-07" bucket into "7 Dec" and leaves the rest alone.
func dayLabel(s string) string {
	if t, err := time.Parse("01-02", s); err == nil {
		return t.Format("2 Jan")
	}
	return s
}

func num(v float64) string {
	return strconv.FormatFloat(round(v), 'f', -1, 64)
}

func round(v float64) float64 { return math.Round(v*100) / 100 }
