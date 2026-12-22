package panel

import (
	"context"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
)

const (
	topicSummary    = ""
	topicTime       = "time"
	topicSpend      = "spend"
	topicModels     = "models"
	topicTools      = "tools"
	topicDelegation = "delegation"
	topicIssues     = "issues"
)

// insightTopics is the order of the tabs. A topic lives at /insights/<slug>.
var insightTopics = []struct{ Slug, Label string }{
	{topicSummary, "Summary"},
	{topicTime, "Time"},
	{topicSpend, "Spend and tokens"},
	{topicModels, "Models"},
	{topicTools, "Agents and tools"},
	{topicDelegation, "Delegation"},
	{topicIssues, "Issues"},
}

func insightsPath(slug string) string {
	return strings.TrimSuffix("/insights/"+slug, "/")
}

func topicLabel(slug string) (string, bool) {
	for _, t := range insightTopics {
		if t.Slug == slug {
			return t.Label, true
		}
	}
	return "", false
}

// insightsWindow is the period of a page, resolved once for every report.
type insightsWindow struct {
	last       string
	now        time.Time
	since      time.Time
	until      time.Time
	trendSince time.Time
	prevSince  time.Time // zero when there is nothing to compare with
	note       string    // set when charts cover less than the window
}

func newInsightsWindow(last string, now time.Time) (insightsWindow, error) {
	since, until, err := parseDashboardWindow(last, now)
	if err != nil {
		return insightsWindow{}, err
	}
	w := insightsWindow{last: last, now: now, since: since, until: until}
	w.trendSince, w.note = trendStart(last, since, now)
	if last != "all" {
		w.prevSince = since.Add(-until.Sub(since))
	}
	return w, nil
}

// trendStart keeps "all" at a year of daily buckets.
func trendStart(last string, since, now time.Time) (time.Time, string) {
	if c := now.AddDate(0, 0, -insightsTrendClampDays); last == "all" && c.After(since) {
		return c, "last 365 days"
	}
	return since, ""
}

// insightsReports holds the figures only the server has. Everything else is
// added up from the session index.
type insightsReports struct {
	tools, kinds                          *prosav1.GetReportResponse
	errors, errorsByModel, prevErrors     *prosav1.GetReportResponse
	usageByModel, usageByDay, usageByHour *prosav1.GetReportResponse
	durations, durationStats              *prosav1.GetReportResponse
	subagents, subagentParents            *prosav1.GetReportResponse
}

// specs lists the reports the topics need, each one once.
func (out *insightsReports) specs(c filterChoice, w insightsWindow, topics ...string) []reportSpec {
	ask := func(report string, from, to time.Time) *prosav1.GetReportRequest {
		return dashboardReportRequest(report, from, to, c.Agents, c.Projects, c.Devices, c.Profiles)
	}
	need := func(in ...string) bool {
		return slices.ContainsFunc(in, func(t string) bool { return slices.Contains(topics, t) })
	}
	var specs []reportSpec
	add := func(wanted bool, name, report string, from, to time.Time, dst **prosav1.GetReportResponse) {
		if wanted {
			specs = append(specs, reportSpec{name, ask(report, from, to), dst})
		}
	}
	window := func(report string, dst **prosav1.GetReportResponse, in ...string) {
		add(need(in...), report, report, w.since, w.until, dst)
	}
	window("durations", &out.durations, topicTime)
	window("duration_stats", &out.durationStats, topicTime)
	window("usage_by_model", &out.usageByModel, topicModels)
	window("usage_by_hour", &out.usageByHour, topicModels)
	add(need(topicModels), "usage_by_day", "usage_by_day", w.trendSince, w.until, &out.usageByDay)
	window("tools", &out.tools, topicSummary, topicTools)
	window("session_kinds", &out.kinds, topicTools)
	window("subagents", &out.subagents, topicDelegation)
	window("subagent_parents", &out.subagentParents, topicDelegation)
	window("errors", &out.errors, topicIssues)
	window("errors_by_model", &out.errorsByModel, topicSummary, topicIssues)
	add(need(topicIssues) && !w.prevSince.IsZero(), "errors_by_model_prev", "errors_by_model", w.prevSince, w.since, &out.prevErrors)
	return specs
}

// warmInsights loads the reports of every topic ahead of the click.
func (p *Panel) warmInsights(ctx context.Context, c filterChoice, last string) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	win, err := newInsightsWindow(last, nowFn().UTC())
	if err != nil {
		return
	}
	topics := make([]string, 0, len(insightTopics))
	for _, t := range insightTopics {
		topics = append(topics, t.Slug)
	}
	var out insightsReports
	if err := p.loadReports(ctx, out.specs(c, win, topics...)); err != nil {
		slog.Warn("insights warm-up failed", "err", err)
	}
}

// insightsScope is what every topic is built from: the sessions the filters
// keep, newest first, and the reports the topic asked for.
type insightsScope struct {
	insightsWindow
	reports insightsReports
	facts   []*fact
	prev    []*fact // the window before, empty on "all"
	year    []*fact // the trailing 53 weeks, for the time topic only
	total   *tally
	before  *tally
	fam     *families
	index   *sessionIndex
	carry   func(path string, set ...string) string // path with this page's window and filters
}

// handleInsights renders the summary at /insights and one topic at
// /insights/<slug>.
func (p *Panel) handleInsights(w http.ResponseWriter, r *http.Request) {
	slug := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/insights"), "/")
	label, ok := topicLabel(slug)
	if !ok {
		http.NotFound(w, r)
		return
	}
	q := r.URL.Query()
	last, defaultLast := p.resolvePageWindow(r, windowPageInsights)
	win, err := newInsightsWindow(last, nowFn().UTC())
	if err != nil {
		http.Error(w, "bad last= "+err.Error(), http.StatusBadRequest)
		return
	}

	loadFrom := win.since
	if !win.prevSince.IsZero() {
		loadFrom = win.prevSince
	}
	yearSince := heatmapStart(win.now)
	if slug == topicTime && yearSince.Before(loadFrom) {
		loadFrom = yearSince
	}
	choice := pickFilters(q)
	s := &insightsScope{insightsWindow: win, index: p.index}
	all, err := p.index.Facts(r.Context(), loadFrom)
	if err == nil {
		err = p.loadReports(r.Context(), s.reports.specs(choice, win, slug))
	}
	if err != nil {
		slog.Error("insights failed", "topic", slug, "err", err)
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}

	deviceNames, lookup := p.deviceLookup(r)
	pick := func(since, until time.Time) []*fact {
		return factFilter{
			Agents: choice.Agents, Projects: choice.Projects, Devices: choice.Devices, Profiles: choice.Profiles,
			Since: since, Until: until, DeviceNames: lookup,
		}.apply(all)
	}
	s.facts = pick(win.since, win.until)
	if !win.prevSince.IsZero() {
		s.prev = pick(win.prevSince, win.since)
	}
	if slug == topicTime {
		s.year = pick(yearSince, win.until)
	}
	s.total, s.before = sumFacts(s.facts), sumFacts(s.prev)

	window := factFilter{Since: win.since, Until: win.until}.apply(all)
	projects := busiestProjects(window)
	menus := p.menus(r, choice, projects, deviceNames, distinct(window, func(f *fact) string { return f.Profile }))
	s.fam = p.familiesFor(r, nil)
	links := stripQuery(q, "page", "session")
	s.carry = func(path string, set ...string) string { return withQuery(path, links, set...) }

	path := insightsPath(slug)
	active := buildDashboardActiveFilters(q, path, last, defaultLast, choice.Agents, choice.Projects, choice.Devices, choice.Profiles)
	tabs := make([]windowLink, 0, len(insightTopics))
	for _, t := range insightTopics {
		tabs = append(tabs, windowLink{Value: t.Slug, Label: t.Label, URL: s.carry(insightsPath(t.Slug)), Current: t.Slug == slug})
	}
	data := map[string]any{
		"Title":   "Insights",
		"Nav":     "insights",
		"CSRF":    p.csrfFromRequest(r),
		"Filters": newPageFilters(r, path, last, active, defaultLast, menus...),
		"Tabs":    tabs,
		"Topic":   slug,
		"Empty":   len(s.facts) == 0,
	}
	if slug != topicSummary {
		data["Title"] = label
	}
	if len(s.facts) > 0 || slug == topicTime {
		data["View"] = s.view(slug)
	}
	p.render(w, r, "insights", data)
	if p.reports != nil && slug == topicSummary {
		go p.warmInsights(context.WithoutCancel(r.Context()), choice, last)
	}
}

func (s *insightsScope) view(slug string) any {
	switch slug {
	case topicTime:
		return s.timeTopic()
	case topicSpend:
		return s.spendTopic()
	case topicModels:
		return s.modelsTopic()
	case topicTools:
		return s.toolsTopic()
	case topicDelegation:
		return s.delegationTopic()
	case topicIssues:
		return s.issuesTopic()
	}
	return s.summary()
}
