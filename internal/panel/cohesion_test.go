package panel

import (
	"io/fs"
	"maps"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/c3-oss/prosa/internal/panel/assets"
	"github.com/c3-oss/prosa/internal/panel/templates"
)

// controlClasses are the shared looks a control may have.
var controlClasses = []string{"btn", "link-btn", "tab", "input", "top-link"}

// ownControls have a look of their own on purpose. docs/panel/components.md
// says why.
var ownControls = regexp.MustCompile(`class="(bubble-meta|bubble-more|legend-pick|tool-group-summary|tool-entry-summary|thinking-summary|blk|answer|cal-|menu-|pick-|board-face|crew-sum)`)

func readAll(t *testing.T, fsys fs.FS, pattern string) map[string]string {
	t.Helper()
	names, err := fs.Glob(fsys, pattern)
	require.NoError(t, err)
	require.NotEmpty(t, names, pattern)
	out := map[string]string{}
	for _, name := range names {
		b, err := fs.ReadFile(fsys, name)
		require.NoError(t, err)
		out[path.Base(name)] = string(b)
	}
	return out
}

func TestEveryControlUsesASharedLook(t *testing.T) {
	t.Parallel()
	control := regexp.MustCompile(`(?s)<(button|summary|select|textarea|input)\b[^>]*>`)
	class := regexp.MustCompile(`class="([^"{]*)`)
	var odd []string
	inherits := regexp.MustCompile(`type="(hidden|checkbox|radio|date|file)"`)
	for name, html := range readAll(t, templates.FS, "*.html") {
		for _, at := range control.FindAllStringIndex(html, -1) {
			tag := html[at[0]:at[1]]
			if inherits.MatchString(tag) || ownControls.MatchString(tag) {
				continue
			}
			before := html[:at[0]]
			if parent := before[strings.LastIndex(before, "<"):]; strings.HasPrefix(tag, "<summary") && (strings.HasPrefix(parent, `<details class="menu`) || strings.HasPrefix(parent, `<details class="extra-`)) {
				continue // the menu and the bubble style their summary
			}
			if open := strings.LastIndex(before, `<div class="pop nav-more-pop"`); open >= 0 && !strings.Contains(before[open:], "</details>") {
				continue // .nav-more-pop styles its rows
			}
			m := class.FindStringSubmatch(tag)
			if m == nil || !slices.ContainsFunc(strings.Fields(m[1]), func(c string) bool { return slices.Contains(controlClasses, c) }) {
				odd = append(odd, name+": "+tag)
			}
		}
	}
	require.Empty(t, odd, "give these controls a shared look")
}

// A field that the browser draws looks like the browser, in every theme. The parts
// of the gallery stand in for these: dropdown, day picker, number, text field.
// docs/panel/design-system.md lists what is still the browser's, and why.
var browserDrawn = regexp.MustCompile(`<datalist|<select\b[^>]*\b(multiple|size)\b|<(progress|meter)\b|type="(date|time|datetime-local|month|week|file|color|range)"`)

// fileButton is the part for a file field: a button around the real one.
var fileButton = regexp.MustCompile(`<label class="btn[^>]*><input class="sr-only" type="file"`)

// chooserList is the list of a chooser, which select.js draws.
var chooserList = regexp.MustCompile(`data-find\{\{if \.Many\}\} multiple`)

func TestTheSiteDrawsItsOwnFields(t *testing.T) {
	t.Parallel()
	for name, html := range readAll(t, templates.FS, "*.html") {
		require.Empty(t, browserDrawn.FindString(chooserList.ReplaceAllString(fileButton.ReplaceAllString(html, ""), "")), name)
	}
	asks := regexp.MustCompile(`(^|[^\w.])(window\.)?(confirm|alert|prompt)\(`)
	for name, js := range readAll(t, assets.FS, "*.js") {
		if !strings.HasSuffix(name, ".min.js") {
			require.Empty(t, asks.FindString(js), "%s: ask with data-confirm or window.ask", name)
		}
	}
}

// A literal color is right in one theme and wrong in eleven. Shadows and the
// ground behind a dialog are black in all of them.
func TestColorsComeFromTokens(t *testing.T) {
	t.Parallel()
	comment := regexp.MustCompile(`(?s)/\*.*?\*/|url\([^)]*\)|rgb\(0 0 0 / [\d.]+\)|mask-image:[^;]*;`)
	literal := regexp.MustCompile(`#[0-9a-fA-F]{3,8}\b|\b(rgb|rgba|hsl|hsla|oklch|oklab|lab)\(\s*[\d.]|:\s*(white|black|red|green|blue|gr[ae]y)\b`)
	for name, css := range readAll(t, assets.FS, "css/*.css") {
		if name != "tokens.css" {
			require.Empty(t, literal.FindString(comment.ReplaceAllString(css, "")), "%s: use a color of tokens.css", name)
		}
	}
}

func TestStylesHaveNoDeadClasses(t *testing.T) {
	t.Parallel()
	var used, shown strings.Builder // on a screen, and in the gallery
	for _, files := range []map[string]string{
		readAll(t, templates.FS, "*.html"), readAll(t, assets.FS, "*.js"), readAll(t, os.DirFS("."), "*.go"), readAll(t, os.DirFS("render"), "*.go"),
	} {
		for name, text := range files {
			switch {
			case strings.HasSuffix(name, "_test.go"):
			case strings.HasPrefix(name, "gallery"):
				shown.WriteString(text)
			default:
				used.WriteString(text)
			}
		}
	}
	split := func(text string) map[string]bool {
		words := map[string]bool{}
		for _, w := range regexp.MustCompile(`[\w-]+`).FindAllString(text, -1) {
			words[w] = true
		}
		return words
	}
	words, waiting := split(used.String()), map[string]bool{}
	for _, group := range gallery() {
		for _, p := range group.Parts {
			if p.Proposal { // its screens are on their way
				for _, e := range p.Examples {
					maps.Copy(waiting, split(e.Markup))
				}
			}
		}
	}
	comment := regexp.MustCompile(`(?s)/\*.*?\*/|url\([^)]*\)`)
	selector := regexp.MustCompile(`\.(-?[a-zA-Z][\w-]*)`)
	generated := regexp.MustCompile(`^[fts]\d$`)
	prefixes := regexp.MustCompile(`[\w-]+-\{\{`).FindAllString(used.String(), -1)
	var dead []string
	for name, css := range readAll(t, assets.FS, "css/*.css") {
		for _, m := range selector.FindAllStringSubmatch(comment.ReplaceAllString(css, ""), -1) {
			built := slices.ContainsFunc(prefixes, func(p string) bool { return strings.HasPrefix(m[1], strings.TrimSuffix(p, "{{")) })
			if name == "gallery.css" && strings.Contains(shown.String(), m[1]) || waiting[m[1]] {
				continue
			}
			if !words[m[1]] && !built && !generated.MatchString(m[1]) {
				dead = append(dead, name+" ."+m[1])
			}
		}
	}
	slices.Sort(dead)
	require.Empty(t, slices.Compact(dead), "nothing uses these classes")
}
