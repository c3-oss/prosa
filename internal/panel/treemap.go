package panel

import (
	"math"
	"strings"
)

type box struct{ X, Y, W, H float64 }

func (b box) inset(d float64) box {
	return box{b.X + d, b.Y + d, max(0, b.W-2*d), max(0, b.H-2*d)}
}

// squarify cuts b into one box per weight, in order, keeping the boxes as
// square as it can (Bruls, Huizing and van Wijk). Weights must be positive
// and sorted from large to small.
func squarify(weights []float64, b box) []box {
	out := make([]box, 0, len(weights))
	var total float64
	for _, w := range weights {
		total += w
	}
	if total <= 0 || b.W <= 0 || b.H <= 0 {
		return make([]box, len(weights))
	}
	scale := b.W * b.H / total
	rest := weights
	for len(rest) > 0 {
		side := math.Min(b.W, b.H)
		n, sum := 1, rest[0]*scale
		worst := worstRatio(rest[0]*scale, rest[0]*scale, sum, side)
		for n < len(rest) {
			next := sum + rest[n]*scale
			ratio := worstRatio(rest[0]*scale, rest[n]*scale, next, side)
			if ratio > worst {
				break
			}
			n, sum, worst = n+1, next, ratio
		}
		depth := sum / side
		at := 0.0
		for _, w := range rest[:n] {
			length := w * scale / depth
			if b.W >= b.H {
				out = append(out, box{b.X, b.Y + at, depth, length})
			} else {
				out = append(out, box{b.X + at, b.Y, length, depth})
			}
			at += length
		}
		if b.W >= b.H {
			b.X, b.W = b.X+depth, max(0, b.W-depth)
		} else {
			b.Y, b.H = b.Y+depth, max(0, b.H-depth)
		}
		rest = rest[n:]
	}
	return out
}

func worstRatio(largest, smallest, sum, side float64) float64 {
	s2 := side * side
	return math.Max(s2*largest/(sum*sum), sum*sum/(s2*smallest))
}

// overpassWidths holds the advance widths of ASCII 32..126 in Overpass
// SemiBold, in thousandths of the font size.
var overpassWidths = [...]int{
	245, 291, 429, 696, 598, 858, 699, 235, 363, 363, 546, 639, 241, 409, 237, 512,
	652, 391, 612, 600, 635, 614, 609, 532, 623, 609, 237, 237, 639, 639, 639, 512,
	826, 704, 679, 641, 701, 616, 570, 684, 714, 291, 554, 692, 564, 808, 715, 725,
	636, 725, 681, 609, 596, 704, 672, 845, 653, 669, 643, 387, 512, 387, 639, 494,
	547, 547, 572, 528, 572, 551, 352, 573, 582, 273, 273, 550, 281, 866, 582, 564,
	574, 573, 407, 485, 388, 582, 542, 737, 557, 555, 531, 380, 291, 380, 639,
}

func textWidth(s string, size float64) float64 {
	n := 0
	for _, r := range s {
		if r >= 32 && int(r-32) < len(overpassWidths) {
			n += overpassWidths[r-32]
		} else {
			n += 700
		}
	}
	return float64(n) * size / 1000
}

const (
	labelMin     = 12.0
	labelMax     = 68.0
	labelLeading = 1.06
)

// fitLabel finds the largest type size at which name fits in w by h without
// cutting a word, and the lines it breaks into. ok is false if none does.
func fitLabel(name string, w, h, limit float64) (lines []string, size float64, ok bool) {
	for size = math.Min(limit, labelMax); size >= labelMin; size-- {
		lines = breakLabel(name, w, size)
		if lines != nil && float64(len(lines))*size*labelLeading <= h {
			return lines, size, true
		}
	}
	return nil, 0, false
}

func breakLabel(name string, w, size float64) []string {
	var words []string
	start := 0
	for i, r := range name {
		if strings.ContainsRune("-_/. ", r) && i > start && i < len(name)-1 {
			words = append(words, name[start:i+1])
			start = i + 1
		}
	}
	// "operator-1" stays whole: a digit alone on a line reads as a count.
	if rest := name[start:]; len(rest) < 3 && len(words) > 0 {
		words[len(words)-1] += rest
	} else {
		words = append(words, rest)
	}
	lines := []string{""}
	for _, word := range words {
		last := &lines[len(lines)-1]
		switch {
		case textWidth(*last+word, size) <= w:
			*last += word
		case textWidth(word, size) <= w && *last != "":
			lines = append(lines, word)
		default:
			return nil
		}
	}
	return lines
}
