package charts

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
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
		{Spec{ValuePrefix: "$"}, 0.04, "$0 $0.01 $0.02 $0.03 $0.04"},
		{Spec{ValuePrefix: "$"}, 0.0038, "$0 $0.001 $0.002 $0.003 $0.004"},
		{Spec{ValuePrefix: "$"}, 7, "$0 $2.50 $5.00 $7.50"},
		{Spec{ValuePrefix: "$"}, 1.4, "$0 $0.50 $1.00 $1.50"},
		{Spec{ValueSuffix: "h"}, 0.75, "0h 1h"},
		{Spec{ValueSuffix: " tokens"}, 4_600_000, "0 1m 2m 3m 4m 5m"},
	} {
		tc.spec.Labels, tc.spec.Datasets = []string{"a"}, []Dataset{{Name: "x", Values: []float64{tc.peak}}}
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
		for _, tick := range (Spec{ValuePrefix: "$", Labels: []string{"a"}, Datasets: []Dataset{{Values: []float64{peak}}}}).Plot().YTicks {
			if seen[tick.Label] {
				t.Errorf("two ticks up to %v read %q", peak, tick.Label)
			}
			seen[tick.Label] = true
		}
	}
}

func TestPlotStacksAndTotals(t *testing.T) {
	p := Spec{
		Labels:      []string{"05-01", "05-02"},
		Datasets:    []Dataset{{Name: "a", Values: []float64{3, 5}}, {Name: "b", Values: []float64{1, 0}}},
		Stacked:     true,
		ValueSuffix: " sessions",
	}.Plot()
	if len(p.Series) != 2 || len(p.Rows) != 2 || p.Rows[0].Label != "1 May" {
		t.Fatalf("unexpected plot: %+v", p)
	}
	data := string(p.Data)
	for _, want := range []string{`"unit":"sessions"`, `"totals":["4","5"]`, `"values":["3","5"]`} {
		if !strings.Contains(data, want) {
			t.Fatalf("data island misses %s: %s", want, data)
		}
	}
}

// The layer in the middle is empty where the one below it moves the most.
func TestSoftPathsStayWithTheValues(t *testing.T) {
	s := Spec{Stacked: true, Labels: make([]string, 6), Datasets: []Dataset{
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
		s := Spec{Stacked: true, Labels: make([]string, len(values[0]))}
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
		p := Spec{Labels: make([]string, len(values)), Datasets: []Dataset{{Values: values}}}.Plot()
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
	p := Spec{Type: "bar", Stacked: true, Labels: []string{"x", "y", "z"}, Datasets: []Dataset{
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

func TestPlotEscapesNames(t *testing.T) {
	p := Spec{Labels: []string{"x"}, Datasets: []Dataset{{Name: "</script><b>", Values: []float64{1}}}}.Plot()
	if strings.Contains(string(p.Data), "</script>") {
		t.Fatalf("markup leaked into the island: %s", p.Data)
	}
}

func TestPlotWithoutData(t *testing.T) {
	for _, s := range []Spec{{}, {Labels: []string{"a"}, Datasets: []Dataset{{Name: "x", Values: []float64{0}}}}} {
		if out := fmt.Sprintf("%+v", s.Plot()); strings.Contains(out, "NaN") || strings.Contains(out, "Inf") {
			t.Fatalf("empty spec drew broken numbers: %s", out)
		}
	}
}
