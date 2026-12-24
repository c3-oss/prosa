package panel

import (
	"html/template"
	"io/fs"
	"regexp"
	"strings"
	"sync"

	"github.com/c3-oss/prosa/internal/i18n"
	"github.com/c3-oss/prosa/internal/panel/assets"
	"github.com/c3-oss/prosa/internal/panel/templates"
)

// colorRole is a color by what it is for. On lists the grounds it is read on.
type colorRole struct {
	Token template.CSS
	Use   string
	On    []template.CSS
	Least string // the contrast it has to reach there
}

var grounds = []template.CSS{"--bg", "--bg-elev-1", "--bg-elev-2"}

var colorRoles = []colorRole{
	{Token: "--bg", Use: "The ground of a page"},
	{Token: "--bg-elev-1", Use: "Sheets, fields, menus"},
	{Token: "--bg-elev-2", Use: "A step inside a sheet, and controls on it"},
	{Token: "--divider", Use: "Edges of what floats, and hairlines"},
	{Token: "--text-1", Use: "Titles, names and numbers", On: grounds, Least: "4.5"},
	{Token: "--text-2", Use: "Everything beside them", On: grounds, Least: "4.5"},
	{Token: "--text-3", Use: "Ornament and what cannot be used now. Never a text somebody needs"},
	{Token: "--accent", Use: "The primary button, focus, what is on", On: []template.CSS{"--bg", "--bg-elev-1"}, Least: "3"},
	{Token: "--on-accent", Use: "Words on the accent", On: []template.CSS{"--accent"}, Least: "4.5"},
	{Token: "--btn", Use: "A control, set by the surface under it"},
	{Token: "--btn-hover", Use: "The same, pointed at"},
	{Token: "--hover", Use: "A row or a quiet control that is pointed at"},
	{Token: "--half", Use: "Between the page and a sheet"},
	{Token: "--accent-soft", Use: "The ground of a tag"},
	{Token: "--link", Use: "Links in text", On: grounds, Least: "4.5"},
	{Token: "--good", Use: "It worked, or a change for the better, as words", On: grounds, Least: "4.5"},
	{Token: "--bad", Use: "It failed, or cannot be undone, as words", On: grounds, Least: "4.5"},
	{Token: "--ok", Use: "The same as a mark"},
	{Token: "--warn", Use: "Look at this, as a mark"},
	{Token: "--danger", Use: "The same as a mark or a bar"},
}

var typeSizes = [][2]template.CSS{
	{"--text-2xl", "The name of a project on its page"},
	{"--text-xl", "Titles of pages and figures"},
	{"--text-lg", "Titles of sections"},
	{"--text-md", "Titles in a list, and empty pages"},
	{"--text-base", "Reading"},
	{"--text-sm", "Controls, tables and notes"},
	{"--text-xs", "Tags, captions and scales"},
}

var (
	spaces  = []template.CSS{"--space-1", "--space-2", "--space-3", "--space-4", "--space-5", "--space-6", "--space-7", "--space-8"}
	corners = [][2]template.CSS{{"--radius", "Controls"}, {"--radius-box", "Sheets and menus"}, {"--radius-small", "Tags, rows and small marks"}, {"--radius-face", "Avatars of people"}, {"--radius-tile", "Areas of the map"}, {"--bubble-radius", "Bubbles of a transcript"}}
)

// iconNames are the small drawings of icons.html.
var iconNames = sync.OnceValue(func() (out []string) {
	text, _ := fs.ReadFile(templates.FS, "icons.html")
	for _, m := range regexp.MustCompile(`{{define "(i-[a-z]+)"}}`).FindAllStringSubmatch(string(text), -1) {
		out = append(out, m[1])
	}
	return out
})

// tokenNames are the tokens that some theme sets.
func tokenNames() (out []string) {
	text, _ := fs.ReadFile(assets.FS, "css/tokens.css")
	seen := map[string]bool{}
	for _, m := range regexp.MustCompile(`(?m)^\s+(--[\w-]+):`).FindAllStringSubmatch(string(text), -1) {
		if !seen[m[1]] {
			seen[m[1]] = true
			out = append(out, m[1])
		}
	}
	return out
}

// terms are what the panel calls things, read from its messages.
var terms = []string{
	"Session", "Subagent", "Project", "Region", "Device", "Profile", "Agent", "Model", "Spend", "Tokens", "Transcript", "Time window", "Insights", "Settings",
}

type term struct{ Words []string }

func glossary() any {
	var rows []term
	for _, word := range terms {
		row := term{}
		for _, l := range i18n.All {
			row.Words = append(row.Words, l.T(word))
		}
		rows = append(rows, row)
	}
	return data{"Langs": i18n.All, "Rows": rows}
}

func galleryBasics() []part {
	const group = "Basics"
	return []part{
		{
			ID: "colors", Name: "Colors", Also: "palette, contrast, tokens", Group: group,
			To:    "choose a color by its role",
			When:  "Always through a token, so that all twelve themes follow. Ask what the color says, not how it looks.",
			Not:   "A literal color in a style sheet. A test refuses it.",
			Write: "A container that paints a surface sets --btn, --btn-hover and --hover, and the controls on it only read them. Words use --link, --good and --bad. The accent, --ok and --danger are for areas and marks, because small text would be too pale in some themes.",
			Hears: "Nothing. Whatever a color says, a word or a shape says too.",
			Examples: []example{
				{Name: "By role", Note: "The contrast is measured here, in this browser and theme. Text needs 4.5, marks and edges 3.", Bare: true, Markup: `{{template "gal-colors" .}}`, Data: always(colorRoles)},
				{Name: "In charts", Note: "s1 to s8, in this order. An agent has the same one on every page.", Bare: true, Markup: `<div class="gal-tints">{{range .}}<i class="{{.}}" title="{{.}}"></i>{{end}}</div>`, Data: always([]string{"s1", "s2", "s3", "s4", "s5", "s6", "s7", "s8"})},
			},
		},
		{
			ID: "type", Name: "Type", Also: "font, typography, text size", Group: group,
			To:    "set a text",
			When:  "Seven sizes and three weights. Sharp is set in Overpass, Round in Nunito, and code, IDs and hashes in Overpass Mono.",
			Not:   "A size of its own. Titles are h1 to h3, whose size comes with them.",
			Write: "Weights come from --w-regular, --w-medium and --w-bold, because the two typefaces need other values for the same emphasis. Numbers that stand in a column have class n.",
			Hears: "The order of the headings, so none is left out for its size.",
			Examples: []example{
				{Name: "Sizes", Bare: true, Markup: `{{range .}}<p class="gal-type"><code>{{index . 0}}</code><span style="font-size: var({{index . 0}})">{{t "What was done here"}}</span><small>{{index . 1}}</small></p>{{end}}`, Data: always(typeSizes)},
				{Name: "Weights", Bare: true, Markup: `<p>{{t "What was done here"}}</p><p style="font-weight: var(--w-medium)">{{t "What was done here"}}</p><p style="font-weight: var(--w-bold)">{{t "What was done here"}}</p><p class="mono">0d4c7c1e-5b0f</p>`},
			},
		},
		{
			ID: "space", Name: "Space and corners", Also: "spacing, padding, radius, motion, animation", Group: group,
			To:    "place things and round them",
			When:  "Blocks of a page are 16 px apart and sections 32. Corners come from the shape. Something moves for 90 ms when it is pressed and for 160 when it opens.",
			Not:   "Motion that says nothing. prefers-reduced-motion turns all of it off.",
			Write: "Controls are --control tall: 34 px, and 40 on phones. Columns of a list take --w-clock, --w-length and the others, which fit the longest value of a language.",
			Hears: "Nothing.",
			Examples: []example{
				{Name: "Space", Bare: true, Markup: `{{range .}}<p class="gal-type"><code>{{.}}</code><i class="gal-space" style="width: var({{.}})"></i></p>{{end}}`, Data: always(spaces)},
				{Name: "Corners", Bare: true, Markup: `<div class="gal-corners">{{range .}}<div><i style="border-radius: var({{index . 0}})"></i><code>{{index . 0}}</code><small>{{index . 1}}</small></div>{{end}}</div>`, Data: always(corners)},
			},
		},
		{
			ID: "icons", Name: "Icons", Also: "svg, glyph", Group: group, Small: true,
			To:       "add a small drawing",
			When:     "Beside words, or alone in a button that everybody knows: close, back, forward.",
			Not:      "Decoration. An icon that needs an explanation is a word.",
			Write:    "They are templates that draw 12 by 12 in the color of the text: {{template \"i-check\"}}. A new one goes to icons.html with the same line, and shows up here.",
			Hears:    "Nothing. The button around it has an aria-label.",
			Examples: iconExamples(),
		},
		{
			ID: "words", Name: "Words", Also: "copywriting, tone, glossary, translation", Group: group,
			To:    "write a text of the panel",
			When:  "Plain, short and friendly. Say what happened and what to do. A button is a verb, an empty page says the next step.",
			Not:   "Jargon, exclamation marks, filler, or a sentence put together from pieces.",
			Write: "English is the key: {{t \"Save\"}}. Portuguese and Spanish stand in internal/i18n, and docs/panel/languages.md has the whole glossary and the tone. Leave room for words a third longer.",
			Hears: "The same words. The page says its language.",
			Examples: []example{
				{Name: "What things are called", Bare: true, Markup: `<div class="table-scroll"><table class="table"><thead><tr>{{range .Langs}}<th lang="{{.Tag}}">{{.Name}}</th>{{end}}</tr></thead><tbody>{{range .Rows}}<tr>{{range $i, $word := .Words}}<td lang="{{(index $.Langs $i).Tag}}">{{$word}}</td>{{end}}</tr>{{end}}</tbody></table></div>`, Data: func(*i18n.Locale) any { return glossary() }},
				{Name: "How it sounds", Bare: true, Markup: `<p>{{t "The panel did not answer. Check that it is running."}}</p><p>{{t "No tool calls recorded."}}</p><p>{{rich "Run ` + "`prosa login`" + ` on a machine to add it."}}</p>`},
			},
		},
	}
}

func iconExamples() []example {
	all := `<div class="btn-row">`
	for _, name := range iconNames() {
		all += `{{template "` + name + `"}}`
	}
	out := []example{{Name: "Side by side", Markup: all + `</div>`}}
	for _, name := range iconNames() {
		out = append(out, example{Name: strings.TrimPrefix(name, "i-"), Markup: `{{template "` + name + `"}}`})
	}
	return out
}
