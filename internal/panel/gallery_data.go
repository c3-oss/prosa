package panel

import (
	"github.com/c3-oss/prosa/internal/i18n"
	"github.com/c3-oss/prosa/internal/panel/charts"
)

func galleryData() []part {
	const group = "Data and color"
	return []part{
		{
			ID: "chart", Name: "Chart", Also: "graph, plot, line, area", Group: group, Defines: []string{"chart", "legend", "legend-names", "legend-name"}, Scripted: []string{"tip", "tip-count"},
			To:    "show change over time",
			When:  "For one measure over hours, days or weeks, whole or split into up to about seven series.",
			Not:   "A ranking (bars), or a single number (figures).",
			Write: "A handler builds a charts.Spec and the template takes (list plot name id). Series are colored by s1 to s8, or by the classes of a region. The legend stands above it and picks a series out. legend-names is for a card that is a link as a whole.",
			Keys:  [][2]string{{"Left and Right", "move the line from point to point"}, {"Home and End", "the first and the last point"}, {"Esc", "closes the balloon"}},
			Hears: "The name of the chart, then each point with its values. “Show as table” has the same data as a table.",
			Examples: []example{
				{Name: "Several series", Markup: "<section class=\"sheet\">\n  {{template \"sheet-head\" (list (t \"Regions over time\") .Bucket)}}\n  {{template \"legend\" .Legend}}\n  {{template \"chart\" (list .Chart.Plot (t \"Work over time by region\") \"regions\")}}\n</section>", Data: month(func(w sampleWork) any { return w.trend() })},
				{Name: "One series", Markup: `{{template "chart" (list .Plot (t "Sessions over time") "one")}}`, Data: sampleChart(24)},
				{Name: "Few points", Note: "Fewer than three are always columns.", Markup: `{{template "chart" (list .Plot (t "Sessions over time") "few")}}`, Data: sampleChart(2)},
				{Name: "Empty", Markup: `{{template "chart" (list .Plot (t "Sessions over time") "none")}}`, Data: sampleChart(0)},
				{Name: "Names without swatches to press", Markup: `{{template "legend-names" .}}`, Data: month(func(w sampleWork) any { return w.trend().Legend })},
			},
		},
		{
			ID: "land", Name: "Colors of projects", Also: "swatch, plate, region", Group: group,
			To:    "say which project something belongs to",
			When:  "Wherever a project is named or drawn. A region has a family of tints and each project a tone in it, the same on every page.",
			Not:   "Anything that is not a project or a region. A kind or a state has a tag.",
			Write: "families.land(place) returns the classes, such as f3 t2. plate is a name on its color, swatch a small square before a name.",
			Hears: "The name. A color says nothing by itself.",
			Examples: []example{
				{Name: "Plates", Markup: `{{range .}}<a class="plate {{.Land}}" href="#">{{.Name}}</a> {{end}}`, Data: month(func(w sampleWork) any { return w.index() })},
				{Name: "Pointed at", Markup: `<a class="plate {{.Land}}" href="#">{{.Name}}</a>`, Data: month(func(w sampleWork) any { return w.index()[0] }), Pose: "hover"},
				{Name: "Swatches", Markup: `{{range .}}<span class="swatch {{.Land}}"></span> {{.Name}} {{end}}`, Data: month(func(w sampleWork) any { return w.index() })},
				{Name: "Every family and tone", Bare: true, Markup: `{{range .}}<p class="gal-lands">{{range .}}<span class="plate {{.}}">{{.}}</span> {{end}}</p>{{end}}`, Data: func(*i18n.Locale) any {
					var out [][]string
					for f := range familyCount + 1 {
						var row []string
						for t := range toneCount + 1 {
							row = append(row, "f"+string(rune('0'+f))+" t"+string(rune('0'+t)))
						}
						out = append(out, row)
					}
					return out
				}},
			},
		},
		{
			ID: "minimap", Name: "Small map", Also: "treemap", Group: group, Defines: []string{"minimap"},
			To:    "show where a project lies among the others",
			When:  "In the head of a project. The large map is the page of projects.",
			Not:   "Reading amounts, because it has no text.",
			Hears: "Each area with its name and amount.",
			Examples: []example{
				{Name: "At rest", Markup: `<div style="max-width: 300px">{{template "minimap" .}}</div>`, Data: month(func(w sampleWork) any { return w.minimap() })},
			},
		},
		{
			ID: "relief", Name: "Relief", Also: "heatmap, legend, calendar of the year", Group: group, Defines: []string{"relief-key"},
			To:    "show counts by day or by hour",
			When:  "For a grid of days or hours. Six tints above zero, each from a round number, so one huge day leaves the others readable.",
			Not:   "Naming a project (colors of projects).",
			Write: "newRelief(peak) makes the scale, level(n) the tint. The grid takes one Tab stop, and arrow keys move between its cells.",
			Keys:  [][2]string{{"Arrow keys", "move between cells"}, {"Home and End", "its ends"}},
			Hears: "The name of the grid, then each cell with its date and count.",
			Examples: []example{
				{Name: "The scale", Markup: `{{template "relief-key" (list (t "Sessions from // before a scale: 1, 3, 10") .)}}`, Data: func(l *i18n.Locale) any { return newRelief(120).Legend(l) }},
				{Name: "The tints", Bare: true, Markup: `<div class="gal-tints">{{range .}}<i class="relief level-{{.}}"></i>{{end}}</div>`, Data: always([]int{0, 1, 2, 3, 4, 5, 6})},
			},
		},
		{
			ID: "balloon", Name: "Balloon", Also: "tooltip, hint, title, popover", Group: group, Small: true, Scripted: []string{"is-balloon", "is-under", "is-land", "is-wide"},
			To:    "say what a color, a figure or an icon stands for",
			When:  "Where something has no words of its own, or its words are cut.",
			Not:   "Something people need to know in order to go on. Not everybody sees a balloon.",
			Write: "title is all it needs. data-tip with an aria-label opens it at once, and the text in data-tip is set in bold. tips.js draws it, so the browser never shows its own.",
			Keys:  [][2]string{{"Tab", "opens it on a block, an icon or anything with data-tip"}, {"Esc", "closes it"}},
			Hears: "The aria-label or the title. The balloon itself is not read twice.",
			Examples: []example{
				{Name: "On an icon", Markup: `<button class="btn btn-icon" type="button" aria-label="{{t "Open repository"}}" title="{{t "Open repository"}}">{{template "icon-github"}}</button>`},
				{Name: "On a color", Markup: `<div class="strip" style="width: 200px"><span class="{{.Land}}" data-tip="{{.Name}}" aria-label="{{.Name}} {{.Value}}"></span></div>`, Data: month(func(w sampleWork) any { return w.index()[0] })},
				{Name: "On a text", Markup: `<span title="{{t "Sessions left open for 12 hours or more"}}">{{t "Hours"}}</span>`},
			},
		},
		{
			ID: "agents", Name: "Agents", Also: "logo, brand, Claude Code, Codex", Group: group, Defines: []string{"agent-marks"},
			To:    "name an agent",
			When:  "The logo stands wherever the name of an agent stands.",
			Write: "agentMark in Go or in a template. The page carries the drawings once, in agent-marks. An agent without a logo gets its first letter.",
			Hears: "The name. The logo is hidden from it.",
			Examples: []example{
				{Name: "Every logo", Markup: `{{range .}}<p>{{agentMark .}} {{displayAgent .}}</p>{{end}}`, Data: always([]string{"claude-code", "codex", "gemini", "cursor", "opencode", "grok-build", "antigravity", "hermes"})},
				{Name: "The drawings, once per page", Bare: true, Markup: `{{template "agent-marks"}}<p class="note">{{t "Agents"}}</p>`},
			},
		},
		{
			ID: "gate", Name: "Sign-in map", Also: "login, background", Group: group, Defines: []string{"gate-map"},
			To:    "fill the ground of a page without a session",
			When:  "Behind the box of the pages for signing in and for a new device.",
			Not:   "Any page with work on it.",
			Hears: "Nothing. It is an ornament.",
			Examples: []example{
				{Name: "At rest", Held: true, Markup: `{{template "gate-map"}}`},
			},
		},
		{
			ID: "tools", Name: "Tools", Also: "tool calls, icons", Group: group, Defines: []string{"tool-icon"},
			To:    "say what a tool of an agent does",
			When:  "Before the name of a tool in a transcript. The eleven kinds are in tool_calls.go.",
			Write: "Dot is the kind of a render.ToolCall.",
			Hears: "Nothing. The name of the tool follows.",
			Examples: []example{
				{Name: "Every kind", Markup: `{{range .}}<p>{{template "tool-icon" .}} {{.}}</p>{{end}}`, Data: always([]string{"run", "read", "edit", "search", "web", "agent", "message", "wait", "ask", "plan", "other"})},
			},
		},
	}
}

func sampleChart(points int) func(*i18n.Locale) any {
	return func(l *i18n.Locale) any {
		spec := charts.Spec{Type: "line", Lang: l, RegionFill: true, Height: 180}
		one := charts.Dataset{Name: l.T("Sessions"), Class: "s1"}
		for i := range points {
			spec.Labels = append(spec.Labels, l.Int(int64(i+1)))
			one.Values = append(one.Values, float64(i*i*7%23+4))
		}
		if points > 0 {
			spec.Datasets = []charts.Dataset{one}
		}
		return spec
	}
}
