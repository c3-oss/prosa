package panel

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/c3-oss/prosa/internal/panel/assets"
)

// Text has to stay readable on every surface of every theme, with the colors
// the style sheets give it.
func TestThemesKeepTextReadable(t *testing.T) {
	t.Parallel()
	css := readRules(t, "tokens", "base", "controls", "components", "map", "calendar", "projects", "session", "transcript")
	var lands []map[string]string
	for f := range 9 {
		for tone := range 8 {
			lands = append(lands, css.vars("", fmt.Sprintf(".f%d", f), fmt.Sprintf(".t%d", tone), ":is(.t0, .t1, .t2, .t3, .t4, .t5, .t6, .t7)"))
		}
	}
	const scheme = "@media (prefers-color-scheme: light)"
	themes := [][2]string{{"system", scheme}}
	for _, theme := range Themes {
		themes = append(themes, [2]string{theme.ID, ""})
	}
	for _, theme := range themes {
		vars := css.vars(theme[1], ":root", "[data-theme]", `[data-theme="`+theme[0]+`"]`)
		require.Contains(t, vars, "bg", theme)
		worst := map[string]float64{}
		check := func(name, text, ground string, land map[string]string, under ...string) {
			at := scope{t, vars, land}
			back := at.eval(ground)
			for _, surface := range under {
				back = back.over(at.eval(surface))
			}
			if got := contrast(at.eval(text).over(back).oklab, back.oklab); worst[name] == 0 || got < worst[name] {
				worst[name] = got
			}
		}
		for _, surface := range []string{"var(--bg)", "var(--bg-elev-1)", "var(--bg-elev-2)"} {
			for _, text := range []string{"var(--text-1)", "var(--text-2)", "var(--link)", "var(--good)", "var(--bad)"} {
				check(text+" on "+surface, text, surface, nil)
			}
			for _, tag := range []string{".tag", ".tag.is-on", ".tag.is-bad"} {
				check(tag, css.get(tag, "color"), css.get(tag, "background"), nil, surface)
			}
		}
		for _, on := range [][2]string{{".notice", ".notice"}, {".notice.is-bad", ".notice.is-bad"}, {".btn-primary", ".btn-primary"}, {".btn-primary", ".btn-primary:hover"}} {
			check(on[0]+" on "+on[1], css.get(on[0], "color"), css.get(on[1], "background"), nil)
		}
		check(".sp-facts .tag", css.textColor(".sp-facts", ".tag"), css.get(".sp-facts .tag", "background"), nil)
		for _, land := range lands {
			for _, on := range [][2]string{
				{".plate", ".plate"},
				{".plate", "a.plate:hover"},
				{".tile", ".tile"},
				{".tile", ".tile:hover"},
				{".tile", ".tile.is-tail"},
				{".blk", ".blk"},
				{".blk", ".blk:hover"},
				{".blk", ".blk.is-group"},
				{".blk", ".blk.is-group:hover"},
				{".blk .is-tool", ".blk"},
				{".blk .is-tool", ".blk:hover"},
				{".spawn", ".spawn"},
				{".tip", ".tip.is-land"},
			} {
				check(on[0]+" on "+on[1], css.get(on[0], "color"), css.get(on[1], "background"), land)
			}
			for _, inside := range []string{".band-name", ".band-value", ".band-value small", ".band-places"} {
				color := css.textColor(".band", inside)
				if outer, element, nested := strings.Cut(inside, " "); nested {
					color = css.textColor(outer, element)
					if color == "" {
						color = css.textColor(".band", outer)
					}
				}
				for _, on := range []string{".band", ".band.is-tail", ".band-tiles i"} {
					check(inside+" on "+on, color, css.get(on, "background"), land)
				}
			}
		}
		for i := range 8 {
			check(".avatar", css.get(".avatar", "color"), css.get(".avatar", "background"), css.vars("", fmt.Sprintf(".s%d", i+1)))
		}
		for name, got := range worst {
			if got < 4.5 {
				t.Errorf("%v: %s is %.2f:1", theme, name, got)
			}
		}
	}
}

// rules are the declarations of style sheets, in order.
type rules []struct{ media, selector, property, value string }

func readRules(t *testing.T, names ...string) rules {
	t.Helper()
	var out rules
	for _, name := range names {
		css, err := assets.FS.ReadFile("css/" + name + ".css")
		require.NoError(t, err)
		src := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(string(css), "")
		media, selector := "", ""
		for _, part := range regexp.MustCompile(`[^{};]*[{};]`).FindAllString(src, -1) {
			text, end := strings.Join(strings.Fields(part[:len(part)-1]), " "), part[len(part)-1]
			switch {
			case end == '{' && strings.HasPrefix(text, "@"):
				media = text
			case end == '{':
				selector = text
			case end == '}' && selector == "":
				media = ""
			default:
				if property, value, ok := strings.Cut(text, ":"); ok {
					for _, one := range splitCSS(selector) {
						out = append(out, struct{ media, selector, property, value string }{media, one, property, strings.TrimSpace(value)})
					}
				}
				if end == '}' {
					selector = ""
				}
			}
		}
	}
	return out
}

// vars are the custom properties an element gets from the selectors.
func (r rules) vars(media string, selectors ...string) map[string]string {
	out := map[string]string{}
	for _, d := range r {
		if name, ok := strings.CutPrefix(d.property, "--"); ok && slices.Contains(selectors, d.selector) && (d.media == "" || d.media == media) {
			out[name] = d.value
		}
	}
	return out
}

// get is what the last rule for a selector says. Rules for narrow screens
// count when there is no other.
func (r rules) get(selector, property string) string {
	value, narrow := "", ""
	for _, d := range r {
		switch {
		case d.selector != selector || d.property != property:
		case d.media == "":
			value = strings.TrimSuffix(d.value, " padding-box")
		default:
			narrow = d.value
		}
	}
	if value == "" {
		return narrow
	}
	return value
}

// textColor is the color of an element inside another.
func (r rules) textColor(parent, element string) string {
	color := r.get(parent+" "+element, "color")
	if color == "" {
		color = r.get(element, "color")
	}
	if color == "" || color == "inherit" {
		color = r.get(parent, "color")
	}
	return color
}

// splitCSS splits at the commas outside parentheses.
func splitCSS(s string) []string {
	var out []string
	depth, from := 0, 0
	for i, c := range s {
		switch c {
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth == 0 {
				out, from = append(out, strings.TrimSpace(s[from:i])), i+1
			}
		}
	}
	return append(out, strings.TrimSpace(s[from:]))
}

type paint struct {
	oklab
	alpha float64
}

// scope evaluates CSS colors with the variables of a theme and of a place.
type scope struct {
	t           *testing.T
	theme, land map[string]string
}

func (s scope) text(expr string) string {
	for strings.HasPrefix(expr, "var(--") {
		name := strings.TrimSuffix(strings.TrimPrefix(expr, "var(--"), ")")
		value, ok := s.land[name]
		if !ok {
			value, ok = s.theme[name]
		}
		require.True(s.t, ok, "no --%s", name)
		expr = value
	}
	return expr
}

func (s scope) eval(expr string) paint {
	s.t.Helper()
	expr = s.text(expr)
	if expr == "transparent" {
		return paint{}
	}
	if mix, ok := strings.CutPrefix(expr, "color-mix(in oklab, "); ok {
		sides := splitCSS(strings.TrimSuffix(mix, ")"))
		require.Len(s.t, sides, 2, expr)
		at := strings.LastIndex(sides[0], " ")
		share, err := strconv.ParseFloat(strings.TrimSuffix(s.text(sides[0][at+1:]), "%"), 64)
		require.NoError(s.t, err, expr)
		return s.eval(sides[0][:at]).mix(s.eval(sides[1]), share/100)
	}
	require.Regexp(s.t, `^#([0-9a-fA-F]{6}|[0-9a-fA-F]{8})$`, expr)
	out := paint{parseOklab(s.t, expr[:7]), 1}
	if len(expr) == 9 {
		alpha, err := strconv.ParseUint(expr[7:], 16, 8)
		require.NoError(s.t, err)
		out.alpha = float64(alpha) / 255
	}
	return out
}

func (p paint) mix(with paint, share float64) paint {
	out := paint{alpha: p.alpha*share + with.alpha*(1-share)}
	for i := range p.oklab {
		if out.alpha > 0 {
			out.oklab[i] = (p.oklab[i]*p.alpha*share + with.oklab[i]*with.alpha*(1-share)) / out.alpha
		}
	}
	return out
}

// over lays p on an opaque ground, the way a browser does.
func (p paint) over(ground paint) paint {
	if p.alpha == 1 {
		return p
	}
	top, under := p.linear(), ground.linear()
	for i := range top {
		c := gamma(top[i])*p.alpha + gamma(under[i])*(1-p.alpha)
		top[i] = ungamma(c)
	}
	return paint{fromLinear(top), 1}
}

type oklab [3]float64

func gamma(c float64) float64 {
	if c <= 0.0031308 {
		return c * 12.92
	}
	return 1.055*math.Pow(c, 1/2.4) - 0.055
}

func ungamma(c float64) float64 {
	if c <= 0.04045 {
		return c / 12.92
	}
	return math.Pow((c+0.055)/1.055, 2.4)
}

func parseOklab(t *testing.T, hex string) oklab {
	t.Helper()
	n, err := strconv.ParseUint(hex[1:], 16, 32)
	require.NoError(t, err)
	at := func(shift int) float64 { return ungamma(float64(n>>shift&0xff) / 255) }
	return fromLinear([3]float64{at(16), at(8), at(0)})
}

func fromLinear(c [3]float64) oklab {
	l := math.Cbrt(0.4122214708*c[0] + 0.5363325363*c[1] + 0.0514459929*c[2])
	m := math.Cbrt(0.2119034982*c[0] + 0.6806995451*c[1] + 0.1073969566*c[2])
	s := math.Cbrt(0.0883024619*c[0] + 0.2817188376*c[1] + 0.6299787005*c[2])
	return oklab{
		0.2104542553*l + 0.7936177850*m - 0.0040720468*s,
		1.9779984951*l - 2.4285922050*m + 0.4505937099*s,
		0.0259040371*l + 0.7827717662*m - 0.8086757660*s,
	}
}

func (c oklab) linear() [3]float64 {
	cube := func(v float64) float64 { return v * v * v }
	l := cube(c[0] + 0.3963377774*c[1] + 0.2158037573*c[2])
	m := cube(c[0] - 0.1055613458*c[1] - 0.0638541728*c[2])
	s := cube(c[0] - 0.0894841775*c[1] - 1.2914855480*c[2])
	clamp := func(v float64) float64 { return min(1, max(0, v)) }
	return [3]float64{
		clamp(4.0767416621*l - 3.3077115913*m + 0.2309699292*s),
		clamp(-1.2684380046*l + 2.6097574011*m - 0.3413193965*s),
		clamp(-0.0041960863*l - 0.7034186147*m + 1.7076147010*s),
	}
}

func contrast(a, b oklab) float64 {
	light := func(c oklab) float64 {
		rgb := c.linear()
		return 0.2126*rgb[0] + 0.7152*rgb[1] + 0.0722*rgb[2]
	}
	x, y := light(a), light(b)
	return (max(x, y) + 0.05) / (min(x, y) + 0.05)
}
