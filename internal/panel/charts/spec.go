// Package charts builds chart specs and lays them out for the
// server-rendered chart template.
package charts

// Spec is one chart. Type is "bar" or "line"; lines are drawn as areas.
type Spec struct {
	Type        string
	Labels      []string
	Datasets    []Dataset
	Stacked     bool   // bar: stack the datasets
	RegionFill  bool   // line: fill under the line (area look)
	ValuePrefix string // tooltip/axis prefix, e.g. "$"
	ValueSuffix string // tooltip/axis suffix, e.g. "%", " tokens"
	Height      int    // chart draw height in px
}

// Dataset is one series.
type Dataset struct {
	Name   string
	Values []float64
	Class  string // CSS classes that color the series
}

// HasData reports whether the spec carries at least one non-empty series.
func (s Spec) HasData() bool {
	for _, d := range s.Datasets {
		if len(d.Values) > 0 {
			return true
		}
	}
	return false
}
