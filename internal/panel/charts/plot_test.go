package charts

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/c3-oss/prosa/internal/i18n"
)

func TestNiceTop(t *testing.T) {
	for _, tc := range []struct {
		peak  float64
		whole bool
	}{{1, true}, {3, true}, {7, true}, {99, false}, {1079, true}, {0.004, false}, {6.8e9, false}} {
		top, step := niceTop(tc.peak, tc.whole)
		if top < tc.peak || top <= 0 || step <= 0 {
			t.Fatalf("niceTop(%v) = %v, %v", tc.peak, top, step)
		}
		if n := top / step; n > 7 || n != float64(int(n+0.5)) {
			t.Fatalf("niceTop(%v) gives %v ticks", tc.peak, n)
		}
		if tc.whole && step != float64(int(step)) {
			t.Fatalf("niceTop(%v) splits whole counts by %v", tc.peak, step)
		}
	}
}

func TestTicksAreToldApart(t *testing.T) {
	for _, tc := range []struct {
		spec Spec
		peak float64
		want string
	}{
		{Spec{Unit: Dollars}, 0.04, "$0 $0.01 $0.02 $0.03 $0.04"},
		{Spec{Unit: Dollars}, 0.0038, "$0 $0.001 $0.002 $0.003 $0.004"},
		{Spec{Unit: Dollars}, 7, "$0 $2.50 $5.00 $7.50"},
		{Spec{Unit: Dollars}, 1.4, "$0 $0.50 $1.00 $1.50"},
		{Spec{Unit: Hours}, 0.75, "0h 1h"},
		{Spec{Unit: Tokens}, 4_600_000, "0 1M 2M 3M 4M 5M"},
	} {
		tc.spec.Lang, tc.spec.Labels, tc.spec.Datasets = i18n.English, []string{"a"}, []Dataset{{Name: "x", Values: []float64{tc.peak}}}
		var got []string
		for _, tick := range tc.spec.Plot().YTicks {
			got = append(got, tick.Label)
		}
		if strings.Join(got, " ") != tc.want {
			t.Errorf("ticks up to %v: %q, want %q", tc.peak, got, tc.want)
		}
	}
	for peak := 0.001; peak < 1e10; peak *= 1.37 {
		seen := map[string]bool{}
		for _, tick := range (Spec{Lang: i18n.English, Unit: Dollars, Labels: []string{"a"}, Datasets: []Dataset{{Values: []float64{peak}}}}).Plot().YTicks {
			if seen[tick.Label] {
				t.Errorf("two ticks up to %v read %q", peak, tick.Label)
			}
			seen[tick.Label] = true
		}
	}
}

func TestPlotStacksAndTotals(t *testing.T) {
	p := Spec{
		Labels:   []string{"May 1", "May 2"},
		Datasets: []Dataset{{Name: "a", Values: []float64{3, 5}}, {Name: "b", Values: []float64{1, 0}}},
		Stacked:  true,
		Lang:     i18n.English,
	}.Plot()
	if len(p.Series) != 2 || len(p.Rows) != 2 || p.Rows[0].Label != "May 1" {
		t.Fatalf("unexpected plot: %+v", p)
	}
	data := string(p.Data)
	for _, want := range []string{`"titles":["May 1: 4 sessions","May 2: 5 sessions"]`, `"values":["3","5"]`} {
		if !strings.Contains(data, want) {
			t.Fatalf("data island misses %s: %s", want, data)
		}
	}
}

// The layer in the middle is empty where the one below it moves the most.
func TestSoftPathsStayWithTheValues(t *testing.T) {
	s := Spec{Lang: i18n.English, Stacked: true, Labels: make([]string, 6), Datasets: []Dataset{
		{Name: "a", Values: []float64{0, 9, 1, 0, 0, 4}}, {Name: "b", Values: []float64{5, 0, 0, 0, 3, 3}},
	}}
	p := s.Plot()
	for _, one := range p.Series {
		if hard := one.Path(false); strings.Contains(hard, "C") {
			t.Fatalf("a straight path bends: %s", hard)
		}
		if !strings.Contains(one.Path(true), "C") {
			t.Fatal("a soft path has no curve")
		}
	}
	at := func(e edge, i int, u float64) float64 {
		h := u * u
		c := h * u
		return e.at[i]*(2*c-3*h+1) + e.slope[i]*(c-2*h+u) + e.at[i+1]*(3*h-2*c) + e.slope[i+1]*(c-h)
	}
	between := func(name string, v []float64, got func(i int, u float64) float64) {
		for i := range len(v) - 1 {
			for u := 0.0; u <= 1; u += 0.05 {
				if y := got(i, u); y < min(v[i], v[i+1])-1e-9 || y > max(v[i], v[i+1])+1e-9 {
					t.Fatalf("%s is %.3f between %v and %v", name, y, v[i], v[i+1])
				}
			}
		}
	}
	for _, values := range [][][]float64{
		{{0, 9, 1, 0, 0, 4}, {5, 0, 0, 0, 3, 3}},
		{{0, 100, 50, 0}, {0, 0, 50, 0}}, // the total is flat while the layers trade places
		{{1, 1e6, 0, 3}, {0, 0, 0, 0}, {7, 1e-3, 1e6, 2}},
	} {
		s := Spec{Lang: i18n.English, Stacked: true, Labels: make([]string, len(values[0]))}
		for _, v := range values {
			s.Datasets = append(s.Datasets, Dataset{Values: v})
		}
		for k, one := range s.Plot().Series {
			between("an edge", one.upper.at, func(i int, u float64) float64 { return at(one.upper, i, u) })
			between("a layer", values[k], func(i int, u float64) float64 { return at(one.upper, i, u) - at(one.lower, i, u) })
		}
	}
}

func TestFewPointsAreColumns(t *testing.T) {
	for _, values := range [][]float64{{4}, {4, 1}} {
		p := Spec{Lang: i18n.English, Labels: make([]string, len(values)), Datasets: []Dataset{{Values: values}}}.Plot()
		if !p.Columns {
			t.Fatalf("%v is an area", values)
		}
		for _, soft := range []bool{false, true} {
			path := p.Series[0].Path(soft)
			if strings.Count(path, "M") != len(values) || strings.Contains(path, "NaN") || strings.Contains(path, "Inf") {
				t.Fatalf("%v, soft %v: %q", values, soft, path)
			}
		}
	}
}

func TestSoftColumnsRoundOnlyTheTop(t *testing.T) {
	// The first column ends in a thick layer, the second in one thinner than
	// the corner, the third in the lower layer.
	p := Spec{Lang: i18n.English, Type: "bar", Stacked: true, Labels: []string{"x", "y", "z"}, Datasets: []Dataset{
		{Name: "a", Values: []float64{50, 99.9, 80}}, {Name: "b", Values: []float64{50, 0.1, 0}},
	}}.Plot()
	for i, want := range []string{"0 2 2", "2 2 0"} {
		var arcs []string
		for _, col := range strings.SplitAfter(strings.TrimSuffix(p.Series[i].Path(true), "Z"), "Z") {
			arcs = append(arcs, strconv.Itoa(strings.Count(col, "A")))
		}
		if i == 1 {
			arcs = append(arcs, "0")
		}
		if got := strings.Join(arcs, " "); got != want {
			t.Fatalf("series %d has %s round corners, want %s: %s", i, got, want, p.Series[i].Path(true))
		}
		if strings.Contains(p.Series[i].Path(false), "A") {
			t.Fatal("a straight column bends")
		}
	}
}

func TestTheScaleKnowsItsLongestLabel(t *testing.T) {
	t.Parallel()
	for lang, want := range map[*i18n.Locale]int{i18n.English: len("$30"), i18n.Find("pt-BR"): len("US$ 30")} {
		p := Spec{Lang: lang, Unit: Dollars, Labels: []string{"a", "b"}, Datasets: []Dataset{{Values: []float64{4, 27}}}}.Plot()
		if p.Letters != want {
			t.Errorf("%s: %d letters, want %d in %v", lang.Tag, p.Letters, want, p.YTicks)
		}
	}
}

func TestALittleIsNotNothing(t *testing.T) {
	t.Parallel()
	for unit, want := range map[Unit][2]string{
		Dollars: {"<$0.01", "$0.00"}, Hours: {"<0.1h", "0h"}, Percent: {"<0.1%", "0%"},
	} {
		s := Spec{Lang: i18n.English, Unit: unit}
		if got := [2]string{s.format(0.0038, false), s.format(0, false)}; got != want {
			t.Errorf("unit %v: got %q, want %q", unit, got, want)
		}
	}
}

// The tooltip of a stacked chart leaves out the layers that read as its zero.
func TestTheTooltipKeepsALittle(t *testing.T) {
	t.Parallel()
	p := Spec{Lang: i18n.English, Unit: Hours, Stacked: true, Labels: []string{"Mon", "Tue"}, Datasets: []Dataset{
		{Name: "a", Values: []float64{0.02, 0}}, {Name: "b", Values: []float64{3, 2}}, {Name: "c", Values: []float64{0, 1}},
	}}.Plot()
	var data struct {
		Zero   string
		Series []struct{ Values []string }
	}
	if err := json.Unmarshal([]byte(p.Data), &data); err != nil {
		t.Fatal(err)
	}
	if data.Zero != "0h" || data.Series[0].Values[0] != "<0.1h" || data.Series[0].Values[1] != data.Zero {
		t.Errorf("zero is %q and the little layer reads %q", data.Zero, data.Series[0].Values)
	}
}

func TestPlotEscapesNames(t *testing.T) {
	p := Spec{Lang: i18n.English, Labels: []string{"x"}, Datasets: []Dataset{{Name: "</script><b>", Values: []float64{1}}}}.Plot()
	if strings.Contains(string(p.Data), "</script>") {
		t.Fatalf("markup leaked into the island: %s", p.Data)
	}
}

func TestPlotWithoutData(t *testing.T) {
	for _, s := range []Spec{{}, {Lang: i18n.English, Labels: []string{"a"}, Datasets: []Dataset{{Name: "x", Values: []float64{0}}}}} {
		if out := fmt.Sprintf("%+v", s.Plot()); strings.Contains(out, "NaN") || strings.Contains(out, "Inf") {
			t.Fatalf("empty spec drew broken numbers: %s", out)
		}
	}
}
