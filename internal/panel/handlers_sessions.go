package panel

import (
	"cmp"
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/sessionkind"
	"github.com/c3-oss/prosa/pkg/session"
)

// panelAgents is the hardcoded agent list the panel uses to populate
// the Sessions filter dropdown. Mirrors the slice used inline in
// handleAnalytics; declared here so we don't have to widen the
// analytics handler's signature just to share it.
var panelAgents = []string{"codex", "claude-code", "gemini", "antigravity", "hermes", "cursor", "grok-build", "opencode"}

// panelKinds is the special-session classification list the Sessions
// Kind filter exposes. Order matches the badge precedence the template
// renders.
var panelKinds = []string{"goal", "workflow", "ralph-loop", sessionkind.KindOrchestrator}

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

// feedRow is a session of the Sessions list, which is split by day.
type feedRow struct {
	sessionLine
	Day      string
	DayCount string // set on the first row of a day
}

// handleSessions renders the Sessions list with its project index: search,
// filters, sorting and paging. The query string carries all of it, so every
// view can be bookmarked.
func (p *Panel) handleSessions(w http.ResponseWriter, r *http.Request) {
	lastRaw, defaultLast := p.resolvePageWindow(r, windowPageSessions)
	now := nowFn().UTC()
	since, until, err := parseDashboardWindow(lastRaw, now)
	if err != nil {
		http.Error(w, "bad last= "+err.Error(), http.StatusBadRequest)
		return
	}

	asked := pickDeviceNames(r.URL.Query())
	r, devices := p.withDevices(r)
	q := r.URL.Query()
	sel := pickFilters(q)
	// A session opened from here takes its links from the address of the page.
	if slices.ContainsFunc(asked, func(d string) bool { return !slices.Contains(sel.Devices, d) }) {
		http.Redirect(w, r, r.URL.RequestURI(), http.StatusFound)
		return
	}
	kindsSel := pickMulti(q, "kind")
	placeSel := strings.Trim(q.Get("place"), "/ ")
	queryStr := strings.TrimSpace(q.Get("q"))
	activeSort, activeDir := resolveSessionsSort(q.Get("sort"), q.Get("dir"), queryStr != "")
	// Grouped lists hold parents and counts. A search may match a child.
	groupSubagents := lastValueOrDefault(q["group_subagents"], "on") != "off" && queryStr == ""

	page, _ := strconv.Atoi(q.Get("page"))
	if page < 1 {
		page = 1
	}
	pageLimit := resolveSessionsLimit(q.Get("limit"))

	var held *sessionList
	var scoped, matches []*fact // the rows of every project, and those of the chosen one
	var hidden int              // subagents that a grouped list leaves out
	// The kind says which sessions are listed, not which of their subagents
	// count.
	wanted := func(f *fact) bool {
		return len(kindsSel) == 0 || slices.ContainsFunc(f.Kinds, func(k string) bool { return slices.Contains(kindsSel, k) })
	}
	whole := true // unless a push came between the pages of a search
	if queryStr != "" {
		scoped, whole, err = p.searchFacts(r.Context(), &prosav1.ListRequest{
			Since: timestamppb.New(since), Until: timestamppb.New(until),
			Agents: sel.Agents, ProjectMatches: sel.Projects, DeviceNames: sel.Devices,
			Profiles: sel.Profiles, Kinds: kindsSel, Query: queryStr,
		})
		if err != nil {
			slog.Error("sessions search failed", "err", err)
			http.Error(w, "list failed: "+err.Error(), http.StatusBadGateway)
			return
		}
		matches = factsIn(scoped, placeSel)
		if held, err = p.index.soon(r.Context(), since); err != nil {
			slog.Warn("filter menus go by an older list", "err", err)
		}
	} else if held, err = p.index.Read(r.Context(), since); err != nil {
		slog.Error("sessions index failed", "err", err)
		http.Error(w, "list failed: "+err.Error(), http.StatusBadGateway)
		return
	}
	window := factFilter{Since: since, Until: until}.apply(held.since(since))
	if queryStr == "" {
		filtered := factFilter{
			Agents: sel.Agents, Projects: sel.Projects, Devices: sel.Devices, Profiles: sel.Profiles, Since: since, Until: until,
		}.apply(window)
		rows := func(in []*fact) (out []*fact, subagents int) {
			for _, f := range in {
				switch {
				case !wanted(f):
				case groupSubagents && f.Parent != "":
					subagents++
				default:
					out = append(out, f)
				}
			}
			return out, subagents
		}
		scoped, _ = rows(filtered)
		matches, hidden = rows(foldSubagents(factsIn(filtered, placeSel), held.up))
	}
	if activeSort != sortRelevance {
		sortFacts(matches, activeSort, activeDir, devices, groupSubagents)
	}
	total := len(matches)
	listed, page, pageCount := pageOf(matches, page, pageLimit)
	places, regions := sumPlaces(scoped, measureSessions)
	names := make([]string, 0, len(regions))
	for _, rs := range regions {
		names = append(names, rs.Name)
	}
	fam := p.familiesFor(r, names)

	var dayCounts map[string]int
	if activeSort == "started_at" {
		dayCounts = map[string]int{}
		for _, f := range matches {
			dayCounts[dayBucket(f.Start)]++
		}
	}
	// A grouped list says how many subagents it leaves out, and lists them on
	// request.
	var subagents, subagentsURL, groupURL string
	if hidden > 0 {
		subagents = pluralizeInt(hidden, "subagent", "subagents")
		subagentsURL = withQuery("/sessions", stripQuery(q, "page", "session"), "group_subagents", "off")
	}
	if !groupSubagents && queryStr == "" {
		groupURL = withQuery("/sessions", stripQuery(q, "page", "session"), "group_subagents", "")
	}

	rows := make([]feedRow, 0, len(listed))
	lastDay := ""
	for _, f := range listed {
		row := buildFeedRow(f, r.URL, devices, groupSubagents)
		row.Land = fam.land(*f.Place)
		row.Open = f.ID == q.Get("session")
		if dayCounts == nil {
			row.When, row.Day = dayTime(row.at), ""
		} else if row.Day != lastDay {
			lastDay = row.Day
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

	active := buildSessionsActiveFilters(q, queryStr, lastRaw, defaultLast, sel.Agents, sel.Projects, sel.Devices, sel.Profiles, kindsSel)
	if placeSel != "" {
		active = append(active, activeFilter{Label: "In", Value: slugLabel(placeSel), RemoveURL: withQuery("/sessions", q, "place", "", "page", "", "session", "")})
	}
	menus := p.menus(r, sel, busiestProjects(window), devices, distinct(window, func(f *fact) string { return f.Profile }))
	menus = append(menus, newFilterMenu("kind", "Kind", "All kinds", "", panelKinds, kindsSel, func(v string) filterOption {
		return filterOption{Label: kindShortLabel(v), Hint: v}
	}))

	againURL := ""
	if !whole {
		againURL = withQuery("/sessions", q, "session", "")
	}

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
		if here, _, ok := held.find(placeSel); ok {
			opts.Here = here
		}
	}
	index := buildIndex(places, opts)
	for i, ps := range places {
		index[i].Current = ps.Slug == placeSel
	}

	data := map[string]any{
		"Title":        "Sessions",
		"Nav":          "sessions",
		"CSRF":         p.csrfFromRequest(r),
		"Filters":      newPageFilters(r, "/sessions", lastRaw, active, defaultLast, menus...),
		"SearchFields": searchFields(q, lastRaw),
		"Q":            queryStr,
		"Sessions":     rows,
		"Page":         page,
		"PageCount":    pageCount,
		"TotalCount":   total,
		"AgainURL":     againURL,
		"PrevURL":      prevURL,
		"NextURL":      nextURL,
		"Sorts":        sortChoices(base, activeSort, activeDir),
		"Subagents":    subagents,
		"SubagentsURL": subagentsURL,
		"GroupURL":     groupURL,
		"PageSizes":    pageSizeChoices(q, pageLimit),
		"ByDay":        dayCounts != nil,
		"Index":        index,
		"Map":          buildMap(regions, opts),
		"Place":        placeSel,
		"PlaceURL":     withQuery(placeURL(placeSel), placeQuery(q), "last", lastRaw),
		"AllPlacesURL": withQuery("/sessions", stripQuery(q, "page", "session"), "place", ""),
		"Window":       windowTitle(lastRaw),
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

var sessionSorts = []struct{ Key, Label string }{
	{"started_at", "Time"},
	{"project", "Project"},
	{"agent", "Agent"},
	{"device", "Device"},
	{"total_tokens", "Tokens"},
	{"cost", "Spend"},
}

// sortChoices links every sort. The current one names its direction and
// turns it around. A search is first sorted by relevance.
func sortChoices(base url.Values, active, dir string) []choice {
	var out []choice
	first := "started_at"
	if strings.TrimSpace(base.Get("q")) != "" {
		first = sortRelevance
		out = append(out, choice{Value: first, Label: "Relevance", Title: "Best matches first", URL: "?" + base.Encode(), Current: active == first})
	}
	for _, s := range sessionSorts {
		c := choice{Value: s.Key, Label: s.Label, URL: "?" + nextSortURL(base, s.Key, active, dir, first), Current: s.Key == active}
		if c.Current {
			c.Arrow, c.Title = "down", "Sorted high to low"
			if dir == "asc" {
				c.Arrow, c.Title = "up", "Sorted low to high"
			}
		}
		out = append(out, c)
	}
	return out
}

// searchFields repeats the current filters in the search form.
func searchFields(q url.Values, last string) []hiddenField {
	out := []hiddenField{{"last", last}}
	for _, key := range []string{"agent", "project", "device", "profile", "kind", "place", "limit", "group_subagents"} {
		for _, v := range pickMulti(q, key) {
			out = append(out, hiddenField{key, v})
		}
	}
	return out
}

func pageSizeChoices(q url.Values, current int) []choice {
	out := make([]choice, 0, len(sessionsAllowedLimits))
	for _, n := range sessionsAllowedLimits {
		out = append(out, choice{Label: strconv.Itoa(n), URL: withQuery("/sessions", stripQuery(q, "page", "session"), "limit", strconv.Itoa(n)), Current: n == current})
	}
	return out
}

// factsIn copies the sessions of one repository, or of one folder and the
// folders below it. The server matches projects by substring only. No slug is
// every place.
func factsIn(facts []*fact, slug string) []*fact {
	out := make([]*fact, 0, len(facts))
	for _, f := range facts {
		if slug == "" || f.Place.Holds(slug) {
			out = append(out, f)
		}
	}
	return out
}

// searchFacts returns every match of a full-text search, best first. A push can
// move a match between two pages, so it reads them again until they fit
// together. whole is false when the last try did not get there.
func (p *Panel) searchFacts(ctx context.Context, base *prosav1.ListRequest) (out []*fact, whole bool, err error) {
	for range indexLooks {
		if out, whole, err = p.searchOnce(ctx, base); err != nil || whole {
			break
		}
	}
	return out, whole, err
}

// searchOnce starts each page with the last match of the one before. Another in
// its place, one that comes twice or another total means that the matches moved.
func (p *Panel) searchOnce(ctx context.Context, base *prosav1.ListRequest) (out []*fact, whole bool, err error) {
	places, seen := map[string]*place{}, map[string]bool{}
	last, total := "", int64(0)
	whole = true
	for offset := 0; ; {
		req := proto.Clone(base).(*prosav1.ListRequest)
		req.Limit, req.Offset = sessionsListBatch, int32(offset)
		resp, err := p.clients.Sessions.List(ctx, connect.NewRequest(req))
		if err != nil {
			return nil, false, err
		}
		found := resp.Msg.Sessions
		if last != "" {
			whole = whole && resp.Msg.TotalCount == total
			if len(found) == 0 || found[0].Id != last {
				whole = false
			} else {
				found = found[1:]
			}
		}
		total = resp.Msg.TotalCount
		for _, s := range found {
			if seen[s.Id] {
				whole = false
				continue
			}
			seen[s.Id] = true
			out = append(out, newFact(s, places))
		}
		read := len(resp.Msg.Sessions)
		if read < sessionsListBatch || int64(offset+read) >= total {
			return out, whole, nil
		}
		last = resp.Msg.Sessions[read-1].Id
		offset += read - 1
	}
}

// placeQuery is the part of a feed's query that a project page understands.
func placeQuery(q url.Values) url.Values {
	out := url.Values{}
	for _, key := range []string{"last", "agent", "profile", "device"} {
		if v := q[key]; len(v) > 0 {
			out[key] = v
		}
	}
	return out
}

// sortFacts orders sessions by a column of the feed. Those without a value come
// last either way, and equal ones go from the newest to the oldest.
func sortFacts(in []*fact, by, dir string, devices deviceNames, grouped bool) {
	type key struct {
		known  bool
		number float64
		text   string
	}
	keys := make(map[*fact]key, len(in))
	for _, f := range in {
		tokens, cost := f.Tokens, f.Cost
		if grouped {
			tokens, cost = f.whole()
		}
		k := key{known: true}
		switch by {
		case "total_tokens":
			k.known, k.number = f.S.GetUsage() != nil || tokens > 0, float64(tokens)
		case "cost":
			if k.known = cost.USD != nil; k.known {
				k.number = *cost.USD
			}
		case "agent":
			k.text = strings.ToLower(displayAgent(f.Agent))
		case "project":
			k.known, k.text = f.Place.Region != regionUnscoped, strings.ToLower(f.Place.Name)+" "+f.Place.Slug
		case "device":
			k.text = strings.ToLower(devices.of(f.DeviceID))
		}
		keys[f] = k
	}
	slices.SortFunc(in, func(a, b *fact) int {
		x, y := keys[a], keys[b]
		if x.known != y.known {
			if x.known {
				return -1
			}
			return 1
		}
		order := cmp.Or(cmp.Compare(x.number, y.number), strings.Compare(x.text, y.text))
		if by == "started_at" {
			order = a.Start.Compare(b.Start)
		}
		if dir != "asc" {
			order = -order
		}
		return cmp.Or(order, b.Start.Compare(a.Start), strings.Compare(a.ID, b.ID))
	})
}

func pageOf[T any](in []T, page, limit int) (out []T, current, count int) {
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

func sessionStartedAt(s *prosav1.Session) time.Time {
	if s == nil || s.StartedAt == nil {
		return time.Time{}
	}
	return s.StartedAt.AsTime()
}

// buildFeedRow shapes one session for the list. Its URL keeps the current
// query and adds ?session=<id>.
func buildFeedRow(f *fact, current *url.URL, devices deviceNames, grouped bool) feedRow {
	line := newSessionLine(f, withQuery(current.Path, current.Query(), "session", f.ID))
	if !grouped {
		line = line.alone(f)
	}
	line.Place, line.Device = f.Place.Name, devices.of(f.DeviceID)
	line.WhenFull += ", " + relativeTime(f.Start)
	return feedRow{sessionLine: line, Day: dayBucket(f.Start)}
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
