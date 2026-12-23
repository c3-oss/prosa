package panel

import (
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
)

// filterMenu is one dropdown of the filter row. Its button names the current
// choice, so a filtered page says what it shows without opening anything.
type filterMenu struct {
	Param   string
	Label   string
	Summary string
	Short   string // for a narrow page, while nothing is chosen
	Active  bool
	Search  bool
	Empty   string
	Options []filterOption
}

type filterOption struct {
	Value   string
	Label   string
	Hint    string
	Land    string
	Checked bool
}

type hiddenField struct{ Name, Value string }

// pageFilters is the filter state of one page, ready for the template.
type pageFilters struct {
	Action  string
	Window  string
	Windows []choice
	Menus   []filterMenu
	Hidden  []hiddenField
	Active  []activeFilter
	Clear   string
	Who     *whoMenu // nil when there is nobody else
}

var windowTitles = map[string]string{
	"12h": "Last 12 hours", "7d": "Last 7 days", "30d": "Last 30 days", "365d": "Last year", "all": "All time",
}

func windowTitle(last string) string {
	if t := windowTitles[last]; t != "" {
		return t
	}
	return "Last " + last
}

// filterParams are the parts of an address that the filter menus set.
var filterParams = []string{"agent", "project", "profile", "device", "device_name", "device_id"}

func newPageFilters(r *http.Request, action, last string, active []activeFilter, defaultLast string, menus ...filterMenu) pageFilters {
	q := stripQuery(r.URL.Query(), "page", "session", "day", "year")
	pf := pageFilters{Action: action, Window: windowTitle(last), Who: newWhoMenu(r, action, q)}
	for _, m := range menus {
		if len(m.Options) > 1 || m.Active { // one option filters nothing
			pf.Menus = append(pf.Menus, m)
		}
	}
	for _, a := range active {
		if a.Label != "Window" { // the window row shows it already
			pf.Active = append(pf.Active, a)
		}
	}
	for _, o := range windowOptions {
		pf.Windows = append(pf.Windows, choice{
			Value: o.Value, Label: o.Label, Title: windowTitle(o.Value), Current: o.Value == last,
			URL: withQuery(action, q, "last", o.Value),
		})
	}
	owned := map[string]bool{"last": true}
	for _, m := range menus {
		owned[m.Param] = true
	}
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	pf.Hidden = append(pf.Hidden, hiddenField{"last", last})
	for _, k := range keys {
		if owned[k] {
			continue
		}
		for _, v := range q[k] {
			pf.Hidden = append(pf.Hidden, hiddenField{k, v})
		}
	}
	for i, a := range pf.Active {
		for _, m := range menus {
			for _, o := range m.Options {
				if o.Checked && o.Value == a.Value && strings.EqualFold(m.Param, a.Label) {
					pf.Active[i].Value = o.Label
				}
			}
		}
	}
	if len(pf.Active) > 0 {
		pf.Clear = clearFiltersTarget(action, last, defaultLast)
	}
	return pf
}

func newFilterMenu(param, label, all, empty string, options, selected []string, show func(string) filterOption) filterMenu {
	m := filterMenu{Param: param, Label: label, Summary: all, Short: label + "s", Empty: empty, Search: len(options) > 12}
	chosen := selectionSet(selected)
	for _, v := range options {
		o := filterOption{Label: v}
		if show != nil {
			o = show(v)
		}
		o.Value, o.Checked = v, chosen[v]
		m.Options = append(m.Options, o)
	}
	sort.SliceStable(m.Options, func(i, j int) bool { return m.Options[i].Checked && !m.Options[j].Checked })
	if len(selected) > 0 {
		m.Active = true
		first := filterOption{Label: selected[0]}
		if show != nil {
			first = show(selected[0])
		}
		m.Summary = first.Label
		if len(selected) > 1 {
			m.Summary += " and " + pluralizeInt(len(selected)-1, "more", "more")
		}
	}
	return m
}

type filterChoice struct {
	Agents, Projects, Devices, Profiles []string

	AnyAgent bool // offer every agent, because what ran is not known
}

func pickFilters(q url.Values) filterChoice {
	return filterChoice{
		Agents: pickMulti(q, "agent"), Projects: pickMulti(q, "project"),
		Devices: pickDeviceNames(q), Profiles: pickMulti(q, "profile"),
	}
}

// menus builds the four dropdowns the pages share. facts are the sessions of
// the window before any filter.
func (p *Panel) menus(r *http.Request, c filterChoice, facts []*fact, devices deviceNames) []filterMenu {
	machines, projects := devices.ids(c.Devices), busiestProjects(facts)
	agents := distinct(facts, func(f *fact) string { return f.Agent })
	profiles := distinct(facts, func(f *fact) string { return f.Profile })
	ran := slices.DeleteFunc(slices.Clone(panelAgents), func(a string) bool {
		return !slices.Contains(agents, a) && !slices.Contains(c.Agents, a)
	})
	if c.AnyAgent {
		ran = panelAgents
	}
	return []filterMenu{
		newFilterMenu("agent", "Agent", "All agents", "", ran, c.Agents, func(v string) filterOption {
			return filterOption{Label: displayAgent(v)}
		}),
		newFilterMenu("project", "Project", "All projects", "No projects in this window.", dashboardOptions(projects, c.Projects), c.Projects, p.projectOption(r, projects)),
		newFilterMenu("profile", "Profile", "All profiles", "No profiles in this window.", dashboardOptions(profiles, c.Profiles), c.Profiles, nil),
		newFilterMenu("device", "Device", "All devices", "No devices yet.", dashboardOptions(devices.all(), machines), machines, func(id string) filterOption {
			return filterOption{Label: devices.of(id), Hint: id}
		}),
	}
}

func (p *Panel) projectOption(r *http.Request, projects []string) func(string) filterOption {
	regions := make([]string, 0, len(projects))
	for _, raw := range projects {
		regions = append(regions, placeOf(raw).Region)
	}
	fam := p.familiesFor(r, regions)
	return func(raw string) filterOption {
		pl := placeOf(raw)
		return filterOption{Label: projectDisplayFromLabel(raw).Label, Hint: raw, Land: fam.land(pl)}
	}
}

// busiestProjects lists the projects of facts, most sessions first.
func busiestProjects(facts []*fact) []string {
	count := map[string]int{}
	for _, f := range facts {
		count[f.Raw]++
	}
	out := distinct(facts, func(f *fact) string { return f.Raw })
	sort.SliceStable(out, func(i, j int) bool { return count[out[i]] > count[out[j]] })
	return out
}

func distinct(facts []*fact, key func(*fact) string) []string {
	seen := map[string]bool{}
	var out []string
	for _, f := range facts {
		if v := strings.TrimSpace(key(f)); v != "" && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	sort.Strings(out)
	return out
}
