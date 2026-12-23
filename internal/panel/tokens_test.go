package panel

import (
	"math"
	"regexp"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/c3-oss/prosa/internal/panel/assets"
)

var (
	cssRule  = regexp.MustCompile(`([^{}]+)\{([^{}]*)\}`)
	cssColor = regexp.MustCompile(`--([\w-]+):\s*(#[0-9a-fA-F]{6})`)
	cssMix   = regexp.MustCompile(`--([\w-]+):\s*color-mix\(in oklab, var\(--([\w-]+)\) (\d+)%, var\(--text-1\)\)`)
)

// Text has to stay readable on every surface of every theme.
func TestThemesKeepTextReadable(t *testing.T) {
	t.Parallel()
	css, err := assets.FS.ReadFile("css/tokens.css")
	require.NoError(t, err)
	src := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(string(css), "")

	type mix struct {
		from  string
		share float64
	}
	shared := map[string]mix{}
	themes := 0
	for _, rule := range cssRule.FindAllStringSubmatch(src, -1) {
		mixes := map[string]mix{}
		for k, v := range shared {
			mixes[k] = v
		}
		for _, m := range cssMix.FindAllStringSubmatch(rule[2], -1) {
			share, _ := strconv.ParseFloat(m[3], 64)
			mixes[m[1]] = mix{m[2], share / 100}
		}
		colors := map[string]oklab{}
		for _, m := range cssColor.FindAllStringSubmatch(rule[2], -1) {
			colors[m[1]] = parseOklab(t, m[2])
		}
		if _, ok := colors["bg"]; !ok {
			if len(themesIn(rule[1])) == 0 {
				shared = mixes
			}
			continue
		}
		themes++
		check := func(text string, c oklab, surface string) {
			if got := contrast(c, colors[surface]); got < 4.5 {
				t.Errorf("%s: %s on %s is %.2f:1", themesIn(rule[1]), text, surface, got)
			}
		}
		check("on-accent", colors["on-accent"], "accent")
		for _, surface := range []string{"bg", "bg-elev-1", "bg-elev-2"} {
			check("text-1", colors["text-1"], surface)
			check("text-2", colors["text-2"], surface)
			for _, name := range []string{"link", "good", "bad"} {
				require.Contains(t, mixes, name)
				check(name, colors[mixes[name].from].mix(colors["text-1"], mixes[name].share), surface)
			}
		}
	}
	require.GreaterOrEqual(t, themes, len(Themes)-1)
}

func themesIn(selector string) []string {
	var out []string
	for _, m := range regexp.MustCompile(`data-theme="([\w-]+)"`).FindAllStringSubmatch(selector, -1) {
		out = append(out, m[1])
	}
	return out
}

type oklab [3]float64

func parseOklab(t *testing.T, hex string) oklab {
	t.Helper()
	n, err := strconv.ParseUint(hex[1:], 16, 32)
	require.NoError(t, err)
	lin := func(v uint64) float64 {
		c := float64(v&0xff) / 255
		if c <= 0.04045 {
			return c / 12.92
		}
		return math.Pow((c+0.055)/1.055, 2.4)
	}
	r, g, b := lin(n>>16), lin(n>>8), lin(n)
	l := math.Cbrt(0.4122214708*r + 0.5363325363*g + 0.0514459929*b)
	m := math.Cbrt(0.2119034982*r + 0.6806995451*g + 0.1073969566*b)
	s := math.Cbrt(0.0883024619*r + 0.2817188376*g + 0.6299787005*b)
	return oklab{
		0.2104542553*l + 0.7936177850*m - 0.0040720468*s,
		1.9779984951*l - 2.4285922050*m + 0.4505937099*s,
		0.0259040371*l + 0.7827717662*m - 0.8086757660*s,
	}
}

func (c oklab) mix(with oklab, share float64) oklab {
	for i := range c {
		c[i] = c[i]*share + with[i]*(1-share)
	}
	return c
}

func (c oklab) luminance() float64 {
	cube := func(v float64) float64 { return v * v * v }
	l := cube(c[0] + 0.3963377774*c[1] + 0.2158037573*c[2])
	m := cube(c[0] - 0.1055613458*c[1] - 0.0638541728*c[2])
	s := cube(c[0] - 0.0894841775*c[1] - 1.2914855480*c[2])
	clamp := func(v float64) float64 { return min(1, max(0, v)) }
	return 0.2126*clamp(4.0767416621*l-3.3077115913*m+0.2309699292*s) +
		0.7152*clamp(-1.2684380046*l+2.6097574011*m-0.3413193965*s) +
		0.0722*clamp(-0.0041960863*l-0.7034186147*m+1.7076147010*s)
}

func contrast(a, b oklab) float64 {
	x, y := a.luminance(), b.luminance()
	return (max(x, y) + 0.05) / (min(x, y) + 0.05)
}
