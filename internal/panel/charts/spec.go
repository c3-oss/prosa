// Package charts builds chart specs and lays them out for the
// server-rendered chart template.
package charts

import "github.com/c3-oss/prosa/internal/i18n"

// Unit is what the values of a chart count.
type Unit int

const (
	Sessions Unit = iota
	Tokens
	Hours
	Dollars
	Percent
	Bytes
	Kilobytes
	Megabytes
	Gigabytes
)

var sizeNames = map[Unit]string{Bytes: " B", Kilobytes: " KB", Megabytes: " MB", Gigabytes: " GB"}

// Spec is one chart. Type is "bar" or "line"; lines are drawn as areas.
type Spec struct {
	Type       string
	Lang       *i18n.Locale
	Labels     []string
	Datasets   []Dataset
	Unit       Unit
	Stacked    bool // bar: stack the datasets
	RegionFill bool // line: fill under the line (area look)
	Height     int  // chart draw height in px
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
