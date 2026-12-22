package panel

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/pkg/session"
)

// panelAgents is the hardcoded agent list the panel uses to populate
// the Sessions filter dropdown. Mirrors the slice used inline in
// handleAnalytics; declared here so we don't have to widen the
// analytics handler's signature just to share it.
var panelAgents = []string{"codex", "claude-code", "gemini", "antigravity", "hermes", "cursor", "grok-build", "opencode"}

// panelKinds is the special-session classification list the Sessions
// Kind filter exposes. Order matches the badge precedence the template
// renders. Mirrors internal/sessionkind's Kind* constants.
var panelKinds = []string{"goal", "workflow", "ralph-loop", "orchestrator"}

// sessionsPageLimitDefault is the default rows-per-page when no
// ?limit= is supplied.
const sessionsPageLimitDefault = 50

// sessionsAllowedLimits whitelists the per-page sizes the filter bar
// exposes. Anything outside the set falls back to the default so an
// unknown ?limit= can't pin pagination to a surprising value.
var sessionsAllowedLimits = []int{25, 50, 100, 200}

// resolveSessionsLimit clamps the requested ?limit= to one of the
// whitelisted values. Empty / invalid / out-of-set inputs return the
// default.
func resolveSessionsLimit(raw string) int {
	if raw == "" {
		return sessionsPageLimitDefault
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return sessionsPageLimitDefault
	}
	for _, v := range sessionsAllowedLimits {
		if v == n {
			return n
		}
	}
	return sessionsPageLimitDefault
}

// sessionRow is one line of the Sessions list, formatted for the template.
type sessionRow struct {
	Id              string
	Agent           string
	ProjectLabel    string
	Place           string
	Region          string
	Land            string
	Title           string
	Plain           bool
	FirstPrompt     string
	FirstPromptFull string
	TokensTotal     string
	TokensTotalFull string
	Cost            string
	CostTitle       string
	Device          string
	Duration        string
	Clock           string
	StartedAtFull   string
	StartedRel      string
	StartedDay      string
	DayCount        string // set on the first row of a day
	OpenURL         string
	Kinds           []string
	ChildCount      int64
	Current         bool
}

// handleSessions renders the Sessions list with its project index: search,
// filters, sorting and paging. The query string carries all of it, so every
// view can be bookmarked.
func (p *Panel) handleSessions(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()

	lastRaw, defaultLast := p.resolvePageWindow(r, windowPageSessions)
	now := nowFn().UTC()
	since, until, err := parseDashboardWindow(lastRaw, now)
	if err != nil {
		http.Error(w, "bad last= "+err.Error(), http.StatusBadRequest)
		return
	}

	choice := pickFilters(q)
	kindsSel := pickMulti(q, "kind")
	placeSel := strings.Trim(q.Get("place"), "/ ")
	sortBy, sortDirRaw := q.Get("sort"), q.Get("dir")
	activeSort, activeDir := resolveSessionsSort(sortBy, sortDirRaw)
	queryStr := strings.TrimSpace(q.Get("q"))
	// Grouped lists hold parents and counts. A search may match a child.
	groupSubagents := lastValueOrDefault(q["group_subagents"], "on") != "off" && queryStr == ""

	page, _ := strconv.Atoi(q.Get("page"))
	if page < 1 {
		page = 1
	}
	pageLimit := resolveSessionsLimit(q.Get("limit"))

	// Every filter goes to the server so narrowing happens before paging.
	baseReq := &prosav1.ListRequest{
		Since: timestamppb.New(since), Until: timestamppb.New(until),
		Agents: choice.Agents, ProjectMatches: choice.Projects, DeviceNames: choice.Devices,
		Profiles: choice.Profiles, Kinds: kindsSel, Query: queryStr, TopLevelOnly: groupSubagents,
	}

	deviceNames, deviceLookup := p.deviceLookup(r)
	ff := factFilter{
		Agents: choice.Agents, Projects: choice.Projects, Devices: choice.Devices, Profiles: choice.Profiles,
		Kinds: kindsSel, Since: since, Until: until, TopLevel: groupSubagents, DeviceNames: deviceLookup,
	}

	var (
		sessions  []*prosav1.Session
		total     int64
		pageCount int
		matches   []*prosav1.Session // every search match, when a search runs
	)
	switch {
	case placeSel != "":
		matches, err = p.placeSessions(r.Context(), baseReq, ff, placeSel)
		if err == nil {
			p.sortSessions(matches, activeSort, activeDir, groupSubagents)
			total = int64(len(matches))
			sessions, page, pageCount = pageOf(matches, page, pageLimit)
		}
	case sortBy == "cost" && queryStr == "":
		sessions, total, pageCount, err = p.listSessionsSortedByCost(r.Context(), baseReq, page, pageLimit, activeDir)
	default:
		req := cloneListRequest(baseReq)
		req.Limit = int32(pageLimit)
		req.Offset = int32((page - 1) * pageLimit)
		req.SortBy = sortBy
		if sortBy == "cost" {
			req.SortBy = ""
		}
		req.SortDir = sortDirRaw
		resp, listErr := p.clients.Sessions.List(r.Context(), connect.NewRequest(req))
		if listErr != nil {
			err = listErr
		} else {
			sessions = resp.Msg.Sessions
			total = resp.Msg.TotalCount
			pageCount = max(1, int((total+int64(pageLimit)-1)/int64(pageLimit)))
		}
	}
	if err != nil {
		slog.Error("sessions.list failed", "err", err)
		http.Error(w, "list failed: "+err.Error(), http.StatusBadGateway)
		return
	}
	page = min(page, pageCount)

	// The project index and the option lists degrade to empty on failure.
	all, err := p.index.Facts(r.Context(), since)
	if err != nil {
		slog.Warn("sessions index failed", "err", err)
	}
	window := factFilter{Since: since, Until: until}.apply(all)
	scoped := ff.apply(all)
	if queryStr != "" {
		scoped, err = p.searchFacts(r.Context(), baseReq)
		if err != nil {
			slog.Warn("sessions search index failed", "err", err)
		}
	}
	places, regions := sumPlaces(scoped, measureSessions)
	names := make([]string, 0, len(regions))
	for _, rs := range regions {
		names = append(names, rs.Name)
	}
	fam := p.familiesFor(r, names)

	var dayCounts map[string]int
	if activeSort == "started_at" {
		dayCounts = map[string]int{}
		for _, f := range scoped {
			if placeSel == "" || f.Place.Holds(placeSel) {
				dayCounts[dayBucket(f.Start)]++
			}
		}
	}
	rows := make([]sessionRow, 0, len(sessions))
	lastDay := ""
	for _, s := range sessions {
		row := buildSessionRow(s, r.URL, deviceLookup)
		row.Land = fam.land(placeOf(firstNonEmpty(s.ProjectRemote, s.ProjectMarker, s.ProjectPath)))
		row.Current = s.Id == q.Get("session")
		if dayCounts == nil {
			row.Clock = s.GetStartedAt().AsTime().In(time.Local).Format("Jan 2")
			row.StartedDay = ""
		} else if row.StartedDay != lastDay {
			lastDay = row.StartedDay
			row.DayCount = pluralizeInt(dayCounts[lastDay], "session", "sessions")
		}
		rows = append(rows, row)
	}

	// BaseQuery keeps the filter set so links can swap page, sort or place.
	base := stripQuery(q, "page", "sort", "dir", "session")
	prevURL, nextURL := "", ""
	if page > 1 {
		prevURL = "?" + appendKey(stripQuery(q, "page", "session"), "page", strconv.Itoa(page-1))
	}
	if page < pageCount {
		nextURL = "?" + appendKey(stripQuery(q, "page", "session"), "page", strconv.Itoa(page+1))
	}

	active := buildSessionsActiveFilters(q, queryStr, lastRaw, defaultLast, choice.Agents, choice.Projects, choice.Devices, choice.Profiles, kindsSel)
	if placeSel != "" {
		active = append(active, activeFilter{Label: "In", Value: placeSel, RemoveURL: withQuery("/sessions", q, "place", "", "page", "", "session", "")})
	}
	menus := p.menus(r, choice, busiestProjects(window), deviceNames, distinct(window, func(f *fact) string { return f.Profile }))
	menus = append(menus, newFilterMenu("kind", "Kind", "All kinds", "", panelKinds, kindsSel, func(v string) filterOption {
		return filterOption{Label: kindShortLabel(v), Hint: v}
	}))

	placeLink := func(slug string) string {
		if slug == placeSel {
			slug = ""
		}
		return withQuery("/sessions", stripQuery(q, "page", "session"), "place", slug, "last", lastRaw)
	}
	opts := mapOptions{
		Measure: measureSessions, Families: fam, Total: float64(len(scoped)), PlaceURL: placeLink,
		RegionURL: func(string) string { return "" },
	}
	if placeSel != "" {
		if here, _, ok := p.index.find(placeSel); ok {
			opts.Here = here
		}
	}
	index := buildIndex(places, opts)
	for i, ps := range places {
		index[i].Current = ps.Slug == placeSel
	}

	data := map[string]any{
		"Title":          "Sessions",
		"Nav":            "sessions",
		"CSRF":           p.csrfFromRequest(r),
		"Filters":        newPageFilters(r, "/sessions", lastRaw, active, defaultLast, menus...),
		"SearchFields":   searchFields(q, lastRaw),
		"Q":              queryStr,
		"Sort":           activeSort,
		"Dir":            activeDir,
		"Sessions":       rows,
		"Page":           page,
		"PageCount":      pageCount,
		"TotalCount":     total,
		"PrevURL":        prevURL,
		"NextURL":        nextURL,
		"SortURLs":       buildSessionsSortURLs(base, activeSort, activeDir),
		"Sorts":          sessionSorts,
		"GroupSubagents": groupSubagents,
		"PageLimit":      pageLimit,
		"PageSizes":      pageSizeLinks(q, pageLimit),
		"Index":          index,
		"Map":            buildMap(regions, opts),
		"Place":          placeSel,
		"PlaceURL":       withQuery(placeURL(placeSel), url.Values{"last": {lastRaw}}),
		"AllPlacesURL":   withQuery("/sessions", stripQuery(q, "page", "session"), "place", ""),
		"Window":         windowTitle(lastRaw),
	}

	// ?session=<id> renders the opened session in the same response the HTMX
	// swap would fetch, so a shared link lands on it.
	if sid := q.Get("session"); sid != "" {
		sp, err := p.loadSidePanel(r.Context(), sid, q)
		if err != nil {
			slog.Warn("side panel load failed", "id", sid, "err", err)
		} else {
			p.locate(r, &sp)
			data["SidePanel"] = sp
			data["Title"] = sp.Title
		}
	}
	p.render(w, r, "sessions", data)
}

type sortOption struct{ Key, Label string }

var sessionSorts = []sortOption{
	{"started_at", "Time"},
	{"project", "Project"},
	{"agent", "Agent"},
	{"device", "Device"},
	{"total_tokens", "Tokens"},
	{"cost", "Cost"},
}

// searchFields repeats the current filters in the search form.
func searchFields(q url.Values, last string) []hiddenField {
	out := []hiddenField{{"last", last}}
	for _, key := range []string{"agent", "project", "device", "profile", "kind", "place", "limit"} {
		for _, v := range pickMulti(q, key) {
			out = append(out, hiddenField{key, v})
		}
	}
	return out
}

type pageSizeLink struct {
	Size    int
	URL     string
	Current bool
}

func pageSizeLinks(q url.Values, current int) []pageSizeLink {
	out := make([]pageSizeLink, 0, len(sessionsAllowedLimits))
	for _, n := range sessionsAllowedLimits {
		out = append(out, pageSizeLink{n, withQuery("/sessions", stripQuery(q, "page", "session"), "limit", strconv.Itoa(n)), n == current})
	}
	return out
}

// placeSessions lists what matches the filters inside one place. The server
// matches projects by substring only, so the exact cut happens here.
func (p *Panel) placeSessions(ctx context.Context, base *prosav1.ListRequest, ff factFilter, slug string) ([]*prosav1.Session, error) {
	var facts []*fact
	var err error
	if base.Query != "" {
		facts, err = p.searchFacts(ctx, base)
	} else {
		facts, err = p.index.Facts(ctx, ff.Since)
		facts = ff.apply(facts)
	}
	if err != nil {
		return nil, err
	}
	var out []*prosav1.Session
	for _, f := range facts {
		if f.Place.Holds(slug) {
			out = append(out, f.S)
		}
	}
	return out, nil
}

// searchFacts returns the matches of a full-text search, up to one batch.
func (p *Panel) searchFacts(ctx context.Context, base *prosav1.ListRequest) ([]*fact, error) {
	req := cloneListRequest(base)
	req.Limit = sessionsListBatch
	resp, err := p.clients.Sessions.List(ctx, connect.NewRequest(req))
	if err != nil {
		return nil, err
	}
	places := map[string]*place{}
	out := make([]*fact, 0, len(resp.Msg.Sessions))
	for _, s := range resp.Msg.Sessions {
		out = append(out, newFact(s, places))
	}
	return out, nil
}

func (p *Panel) sortSessions(in []*prosav1.Session, by, dir string, grouped bool) {
	var totals map[string]float64
	if by == "cost" {
		totals = p.index.groupedCosts(in, grouped)
	}
	sort.SliceStable(in, func(i, j int) bool {
		a, b := in[i], in[j]
		if dir == "asc" {
			a, b = b, a
		}
		switch by {
		case "total_tokens":
			return a.GetUsage().GetTotalTokens() > b.GetUsage().GetTotalTokens()
		case "agent":
			return a.Agent > b.Agent
		case "project":
			return a.ProjectPath > b.ProjectPath
		case "device":
			return a.DeviceId > b.DeviceId
		case "cost":
			return totals[a.Id] > totals[b.Id]
		}
		return sessionStartedAt(a).After(sessionStartedAt(b))
	})
}

func pageOf(in []*prosav1.Session, page, limit int) (out []*prosav1.Session, current, count int) {
	count = max(1, (len(in)+limit-1)/limit)
	current = min(page, count)
	start := (current - 1) * limit
	return in[start:min(start+limit, len(in))], current, count
}

// activeFilter is one removable chip of the filter row. RemoveURL drops just
// this filter and returns to the first page.
type activeFilter struct {
	Label     string
	Value     string
	RemoveURL string
}

// buildSessionsActiveFilters renders the current filter state as a
// slice of chips. Window stays visible only when the user picked
// something other than the resolved default. Multi-select dimensions
// (agent, project, device) emit one chip per selected value so a click
// removes exactly that value rather than the whole dimension.
func buildSessionsActiveFilters(q url.Values, queryStr, last, defaultLast string, agents, projects, devices, profilesSel, kindsSel []string) []activeFilter {
	var out []activeFilter
	mk := func(label, value string, removeQuery url.Values) activeFilter {
		// Page resets on any filter change so the user lands at row 1
		// of the narrower result set.
		removeQuery.Del("page")
		removeQuery.Del("session")
		removeURL := "/sessions"
		if encoded := removeQuery.Encode(); encoded != "" {
			removeURL += "?" + encoded
		}
		return activeFilter{Label: label, Value: value, RemoveURL: removeURL}
	}
	if queryStr != "" {
		next := cloneValues(q)
		next.Del("q")
		out = append(out, mk("Search", queryStr, next))
	}
	if last != "" && last != defaultLast {
		next := cloneValues(q)
		next.Set("last", "")
		out = append(out, mk("Window", last, next))
	}
	for _, a := range agents {
		next := cloneValues(q)
		removeFromMulti(next, "agent", a)
		out = append(out, mk("Agent", a, next))
	}
	for _, p := range projects {
		next := cloneValues(q)
		removeFromMulti(next, "project", p)
		out = append(out, mk("Project", p, next))
	}
	for _, d := range devices {
		next := cloneValues(q)
		removeFromMulti(next, "device", d)
		out = append(out, mk("Device", d, next))
	}
	for _, pr := range profilesSel {
		next := cloneValues(q)
		removeFromMulti(next, "profile", pr)
		out = append(out, mk("Profile", pr, next))
	}
	for _, k := range kindsSel {
		next := cloneValues(q)
		removeFromMulti(next, "kind", k)
		out = append(out, mk("Kind", k, next))
	}
	return out
}

// removeFromMulti drops exactly one occurrence of value from the slice
// behind q[key]. Used by the active-filter chips so clicking × on
// "agent: codex" while "agent: claude" is also active drops just the
// codex chip.
func removeFromMulti(q url.Values, key, value string) {
	vals := q[key]
	kept := vals[:0]
	for _, v := range vals {
		if v != value {
			kept = append(kept, v)
		}
	}
	if len(kept) == 0 {
		q.Del(key)
	} else {
		q[key] = kept
	}
}

// lastValueOrDefault returns the last entry in vals, or the default
// when vals is empty. Used for hidden+checkbox form pairs where the
// checkbox's value should win when present.
func lastValueOrDefault(vals []string, def string) string {
	if len(vals) == 0 {
		return def
	}
	return vals[len(vals)-1]
}

// pickMulti returns every non-empty value for key, trimmed.
func pickMulti(q url.Values, key string) []string {
	vals := q[key]
	out := make([]string, 0, len(vals))
	for _, v := range vals {
		v = strings.TrimSpace(v)
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

// selectionSet folds a slice into the map[string]bool the template
// uses via `index $.XSelected .`.
func selectionSet(in []string) map[string]bool {
	out := make(map[string]bool, len(in))
	for _, v := range in {
		out[v] = true
	}
	return out
}

const sessionsListBatch = 1000

type costSortRow struct {
	session *prosav1.Session
	cost    float64
	ok      bool
}

// listSessionsSortedByCost loads every session matching the filter set
// (already narrowed server-side by base's filters), sorts by estimated
// cost in the given direction, then returns one page slice.
func (p *Panel) listSessionsSortedByCost(
	ctx context.Context,
	base *prosav1.ListRequest,
	page, pageLimit int,
	costDir string,
) ([]*prosav1.Session, int64, int, error) {
	var all []*prosav1.Session
	offset := int32(0)
	for {
		req := cloneListRequest(base)
		req.IncludeChildCosts = req.TopLevelOnly
		req.Limit = sessionsListBatch
		req.Offset = offset
		req.SortBy = ""
		resp, err := p.clients.Sessions.List(ctx, connect.NewRequest(req))
		if err != nil {
			return nil, 0, 0, err
		}
		batch := resp.Msg.Sessions
		all = append(all, batch...)
		if len(batch) < sessionsListBatch {
			break
		}
		offset += sessionsListBatch
		if int64(offset) >= resp.Msg.TotalCount {
			break
		}
	}
	rows := make([]costSortRow, len(all))
	for i, s := range all {
		cost := sessionCostSummary(s).USD
		if base.GetTopLevelOnly() && s.GetGroupedCost() != nil {
			cost = s.GroupedCost.Usd
		}
		rows[i].session = s
		if cost != nil {
			rows[i].cost, rows[i].ok = *cost, true
		}
	}
	costDesc := costDir != "asc"
	sort.SliceStable(rows, func(i, j int) bool {
		ri, rj := rows[i], rows[j]
		if ri.ok != rj.ok {
			return ri.ok
		}
		if ri.cost != rj.cost {
			if costDesc {
				return ri.cost > rj.cost
			}
			return ri.cost < rj.cost
		}
		ti := sessionStartedAt(ri.session)
		tj := sessionStartedAt(rj.session)
		if ti.Equal(tj) {
			return ri.session.Id < rj.session.Id
		}
		if costDesc {
			return ti.After(tj)
		}
		return ti.Before(tj)
	})
	total := int64(len(rows))
	pageCount := int((total + int64(pageLimit) - 1) / int64(pageLimit))
	if pageCount < 1 {
		pageCount = 1
	}
	if page > pageCount {
		page = pageCount
	}
	start := (page - 1) * pageLimit
	end := start + pageLimit
	if start > len(rows) {
		start = len(rows)
	}
	if end > len(rows) {
		end = len(rows)
	}
	out := make([]*prosav1.Session, 0, end-start)
	for _, r := range rows[start:end] {
		out = append(out, r.session)
	}
	return out, total, pageCount, nil
}

func sessionStartedAt(s *prosav1.Session) time.Time {
	if s == nil || s.StartedAt == nil {
		return time.Time{}
	}
	return s.StartedAt.AsTime()
}

// buildSessionRow shapes one session for the list. OpenURL keeps the current
// query and adds ?session=<id>. Devices show their friendly name when known.
func buildSessionRow(s *prosav1.Session, current *url.URL, deviceLookup map[string]string) sessionRow {
	if s == nil {
		return sessionRow{}
	}
	usage := tokenUsageFromProto(s.Usage)
	cost := sessionCostSummary(s)
	costTitle := "this session"
	if s.GetGroupedCost() != nil {
		cost = session.CostSummary{USD: s.GroupedCost.Usd, Status: s.GroupedCost.Status}
		costTitle = "with its subagents"
	}
	pl := placeOf(firstNonEmpty(s.ProjectRemote, s.ProjectMarker, s.ProjectPath))
	title, plain := promptTitle(s.FirstPrompt)
	row := sessionRow{
		Id: s.Id, Agent: s.Agent, ProjectLabel: projectDisplayFromSession(s).Label,
		Place: pl.Name, Region: pl.Region, Title: title, Plain: plain,
		FirstPrompt: s.FirstPrompt, FirstPromptFull: s.FirstPrompt,
		TokensTotal: formatTokensCompact(usage.TotalTokens), TokensTotalFull: formatPanelInt(usage.TotalTokens),
		Cost: costSummaryLabel(cost), CostTitle: costTitle, ChildCount: s.ChildCount,
		Device:  firstNonEmpty(deviceLookup[s.DeviceId], s.DeviceId),
		Kinds:   append([]string(nil), s.Kinds...),
		OpenURL: withQuery(current.Path, current.Query(), "session", s.Id),
	}
	if s.StartedAt != nil {
		t := s.StartedAt.AsTime().In(time.Local)
		row.Clock = t.Format("15:04")
		row.StartedAtFull = t.Format("2006-01-02 15:04:05")
		row.StartedRel = relativeTime(t)
		row.StartedDay = dayBucket(t)
		if s.LastActivityAt != nil {
			row.Duration = humanDuration(s.LastActivityAt.AsTime().Sub(s.StartedAt.AsTime()))
		}
	}
	return row
}

// dayBucket labels a start time as the feed's day header: "Today",
// "Yesterday", or a dated weekday (the year is shown only when it differs
// from the current one). Buckets are computed in local time against nowFn so
// the grouping matches the relative timestamps in each row.
func dayBucket(t time.Time) string {
	now := nowFn().In(time.Local)
	y, m, d := now.Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, time.Local)
	ty, tm, td := t.In(time.Local).Date()
	day := time.Date(ty, tm, td, 0, 0, 0, 0, time.Local)
	switch days := int(today.Sub(day).Hours()) / 24; {
	case days == 0:
		return "Today"
	case days == 1:
		return "Yesterday"
	case ty == y:
		return t.In(time.Local).Format("Mon, Jan 2")
	default:
		return t.In(time.Local).Format("Mon, Jan 2, 2006")
	}
}

// loadDeviceLookup returns the dropdown-ready sorted list of device
// friendly names together with a Map[deviceID]→friendlyName lookup so
// row rendering can show the human label instead of the raw UUID. A
// single Devices.List RPC covers both surfaces.
func (p *Panel) loadDeviceLookup(ctx context.Context) ([]string, map[string]string, error) {
	resp, err := p.clients.Devices.List(ctx, connect.NewRequest(&prosav1.DevicesServiceListRequest{}))
	if err != nil {
		return nil, nil, err
	}
	names := make([]string, 0, len(resp.Msg.Devices))
	lookup := make(map[string]string, len(resp.Msg.Devices))
	for _, d := range resp.Msg.Devices {
		name := d.FriendlyName
		if name == "" {
			name = d.Id
		}
		names = append(names, name)
		lookup[d.Id] = name
	}
	sort.Strings(names)
	return names, lookup, nil
}

// tokenUsageFromProto reshapes the proto-side TokenUsage into the
// pkg/session.TokenUsage shape used by pricing. Returns a zero
// value when the proto pointer is nil so the cost path still runs and
// returns priced=false uniformly.
func tokenUsageFromProto(u *prosav1.TokenUsage) session.TokenUsage {
	if u == nil {
		return session.TokenUsage{}
	}
	return session.TokenUsage{
		TotalTokens:         u.TotalTokens,
		InputTokens:         u.InputTokens,
		OutputTokens:        u.OutputTokens,
		CachedTokens:        u.CachedTokens,
		CacheReadTokens:     u.CacheReadTokens,
		CacheCreationTokens: u.CacheCreationTokens,
	}
}

// cloneValues returns an independent copy of the URL values map so
// callers can mutate it without bleeding into the caller's source.
func cloneValues(in url.Values) url.Values {
	out := make(url.Values, len(in))
	for k, vs := range in {
		cp := make([]string, len(vs))
		copy(cp, vs)
		out[k] = cp
	}
	return out
}

// stripQuery returns a copy of q with the named keys removed.
// Convenient when composing URLs that need to replace, not add, a
// param (e.g. paging swaps `page`, sorting swaps `sort`).
func stripQuery(q url.Values, keys ...string) url.Values {
	out := cloneValues(q)
	for _, k := range keys {
		out.Del(k)
	}
	return out
}

// appendKey encodes q and appends `key=val` to the end, dropping any
// existing copy of key first. The result is the raw querystring suffix
// (no leading `?`) so callers can compose `?` + appendKey(...).
func appendKey(q url.Values, key, val string) string {
	q.Del(key)
	q.Set(key, val)
	return q.Encode()
}

// cloneListRequest copies a ListRequest without copying the embedded
// proto mutex (go vet -copylocks).
func cloneListRequest(in *prosav1.ListRequest) *prosav1.ListRequest {
	if in == nil {
		return &prosav1.ListRequest{}
	}
	out := &prosav1.ListRequest{
		Since:             in.Since,
		Until:             in.Until,
		ProjectPath:       in.ProjectPath,
		ProjectMatch:      in.ProjectMatch,
		ProjectRemote:     in.ProjectRemote,
		ProjectMarker:     in.ProjectMarker,
		Agent:             in.Agent,
		DeviceName:        in.DeviceName,
		Profile:           in.Profile,
		Query:             in.Query,
		SortBy:            in.SortBy,
		SortDir:           in.SortDir,
		Limit:             in.Limit,
		Offset:            in.Offset,
		TopLevelOnly:      in.TopLevelOnly,
		IncludeChildCosts: in.IncludeChildCosts,
	}
	if len(in.DeviceNames) > 0 {
		out.DeviceNames = append([]string(nil), in.DeviceNames...)
	}
	if len(in.Agents) > 0 {
		out.Agents = append([]string(nil), in.Agents...)
	}
	if len(in.ProjectMatches) > 0 {
		out.ProjectMatches = append([]string(nil), in.ProjectMatches...)
	}
	if len(in.Profiles) > 0 {
		out.Profiles = append([]string(nil), in.Profiles...)
	}
	if len(in.Kinds) > 0 {
		out.Kinds = append([]string(nil), in.Kinds...)
	}
	return out
}
