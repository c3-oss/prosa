package charts

import (
	"fmt"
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
