package panel

import (
	"math"

	"github.com/c3-oss/prosa/internal/i18n"
)

// reliefSteps is how many tints a relief has above zero.
const reliefSteps = 6

// relief is a non-linear scale for counts: each step starts at a round number
// about the same factor above the last, so one huge day leaves the rest
// readable.
type relief []int64

func newRelief(peak int64) relief {
	if peak <= 0 {
		return nil
	}
	var out relief
	for i := range reliefSteps {
		n := roundStep(math.Pow(float64(peak), float64(i)/reliefSteps))
		if len(out) == 0 || n > out[len(out)-1] {
			out = append(out, n)
		}
	}
	return out
}

func roundStep(v float64) int64 {
	pow := math.Pow(10, math.Floor(math.Log10(v)))
	best := pow
	for _, m := range []float64{1, 1.5, 2, 3, 5, 7, 10} {
		if math.Abs(math.Log(m*pow/v)) < math.Abs(math.Log(best/v)) {
			best = m * pow
		}
	}
	return max(1, int64(math.Round(best)))
}

// level is 0 for nothing, else the tint from 1 to reliefSteps. Short scales
// spread over the full range so the peak always gets the last tint.
func (s relief) level(n int64) int {
	step := 0
	for i, from := range s {
		if n >= from {
			step = i + 1
		}
	}
	if step == 0 || len(s) == 1 {
		return step * reliefSteps
	}
	return 1 + (step-1)*(reliefSteps-1)/(len(s)-1)
}

type reliefKey struct {
	Level int
	From  string
}

func (s relief) Legend(l *i18n.Locale) []reliefKey {
	out := make([]reliefKey, 0, len(s))
	for _, from := range s {
		out = append(out, reliefKey{s.level(from), l.Int(from)})
	}
	return out
}
