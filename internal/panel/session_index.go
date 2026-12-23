package panel

import (
	"context"
	"log/slog"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	"golang.org/x/sync/errgroup"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/pricing"
	"github.com/c3-oss/prosa/pkg/session"
)

const (
	indexFresh       = 30 * time.Second
	indexServeStale  = 5 * time.Minute
	indexTail        = 72 * time.Hour
	indexFullRefresh = 6 * time.Hour
	indexConcurrency = 4
)

// fact is the part of a session the map and the project pages add up.
type fact struct {
	S                                                   *prosav1.Session
	ID, Parent, Agent, Model, DeviceID, Profile, Prompt string
	Remote, Marker, Path                                string
	Raw                                                 string // the label the projects report uses
	Place                                               *place
	Kinds                                               []string
	Start, End                                          time.Time
	Tokens                                              int64
	Cost                                                session.CostSummary
	Subs                                                subagentSum
}

// subagentSum is what the subagents of a session add, at any depth.
type subagentSum struct {
	Count, Tokens int64
	Cost          session.CostSummary
}

// whole is what a session and its subagents used.
func (f *fact) whole() (tokens int64, cost session.CostSummary) {
	if f.Subs.Count == 0 {
		return f.Tokens, f.Cost
	}
	return f.Tokens + f.Subs.Tokens, pricing.CombineCosts(f.Cost, f.Subs.Cost)
}

// sessionIndex keeps the session list in memory so pages can group it by
// project, a cut the server reports do not offer for tokens, spend or hours.
type sessionIndex struct {
	list func(context.Context, *prosav1.ListRequest) (*prosav1.ListResponse, error)

	load    chan struct{} // holds one token: one loader at a time
	mu      sync.RWMutex
	filled  chan struct{} // closed when new facts are in, then replaced
	facts   []*fact       // newest first
	since   time.Time
	freshAt time.Time
	fullAt  time.Time
	busy    bool
}

func newSessionIndex(client interface {
	List(context.Context, *connect.Request[prosav1.ListRequest]) (*connect.Response[prosav1.ListResponse], error)
},
) *sessionIndex {
	return &sessionIndex{load: make(chan struct{}, 1), filled: make(chan struct{}), list: func(ctx context.Context, req *prosav1.ListRequest) (*prosav1.ListResponse, error) {
		resp, err := client.List(ctx, connect.NewRequest(req))
		if err != nil {
			return nil, err
		}
		return resp.Msg, nil
	}}
}

// Facts returns every session started at or after since, newest first.
func (x *sessionIndex) Facts(ctx context.Context, since time.Time) ([]*fact, error) {
	x.mu.RLock()
	covered := !x.freshAt.IsZero() && !since.Before(x.since)
	age := time.Since(x.freshAt)
	x.mu.RUnlock()

	switch {
	case !covered:
		if err := x.reload(ctx, since); err != nil {
			return nil, err
		}
	case age > indexServeStale:
		if err := x.refreshTail(ctx); err != nil {
			return nil, err
		}
		if x.fullDue() {
			x.refreshInBackground(ctx)
		}
	case age > indexFresh:
		x.refreshInBackground(ctx)
	}

	x.mu.RLock()
	defer x.mu.RUnlock()
	n, _ := slices.BinarySearchFunc(x.facts, since, func(f *fact, t time.Time) int {
		if f.Start.Before(t) {
			return 1
		}
		return -1
	})
	return x.facts[:n:n], nil
}

// covers reports whether everything since is already in memory.
func (x *sessionIndex) covers(since time.Time) bool {
	x.mu.RLock()
	defer x.mu.RUnlock()
	return !x.freshAt.IsZero() && !since.Before(x.since)
}

// regionRank sums the regions loaded so far, busiest first.
func (x *sessionIndex) regionRank() []*regionSum {
	x.mu.RLock()
	facts := x.facts
	x.mu.RUnlock()
	_, regions := sumPlaces(facts, measureSessions)
	return regions
}

func (x *sessionIndex) refreshInBackground(ctx context.Context) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.busy {
		return
	}
	x.busy = true
	full := time.Since(x.fullAt) > indexFullRefresh
	go func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
		defer cancel()
		var err error
		if full {
			err = x.reloadAll(ctx)
		} else {
			err = x.refreshTail(ctx)
		}
		if err != nil {
			slog.Warn("session index refresh failed", "err", err)
		}
		x.mu.Lock()
		x.busy = false
		x.mu.Unlock()
	}()
}

func (x *sessionIndex) acquire(ctx context.Context) error {
	select {
	case x.load <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (x *sessionIndex) release() { <-x.load }

// reload fills the index back to since. While another load runs, it returns as
// soon as what is in memory reaches that far.
func (x *sessionIndex) reload(ctx context.Context, since time.Time) error {
	for {
		x.mu.RLock()
		covered, filled := !x.freshAt.IsZero() && !since.Before(x.since), x.filled
		x.mu.RUnlock()
		if covered {
			return nil
		}
		select {
		case x.load <- struct{}{}:
			defer x.release()
			if x.covers(since) {
				return nil
			}
			return x.fill(ctx, since)
		case <-filled:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// reloadAll reads everything in memory again, as far back as it goes by then.
func (x *sessionIndex) reloadAll(ctx context.Context) error {
	if err := x.acquire(ctx); err != nil {
		return err
	}
	defer x.release()
	if !x.fullDue() {
		return nil
	}
	x.mu.RLock()
	since := x.since
	x.mu.RUnlock()
	return x.fill(ctx, since)
}

func (x *sessionIndex) fullDue() bool {
	x.mu.RLock()
	defer x.mu.RUnlock()
	return time.Since(x.fullAt) > indexFullRefresh
}

func (x *sessionIndex) fill(ctx context.Context, since time.Time) error {
	facts, err := x.fetch(ctx, since)
	if err != nil {
		return err
	}
	foldSubagents(facts)
	now := time.Now()
	x.mu.Lock()
	x.facts, x.since, x.freshAt, x.fullAt = facts, since, now, now
	close(x.filled)
	x.filled = make(chan struct{})
	x.mu.Unlock()
	return nil
}

// refreshTail re-reads the last days, where sessions still change.
func (x *sessionIndex) refreshTail(ctx context.Context) error {
	if err := x.acquire(ctx); err != nil {
		return err
	}
	defer x.release()
	x.mu.RLock()
	if time.Since(x.freshAt) < indexFresh { // done while this one waited
		x.mu.RUnlock()
		return nil
	}
	from := x.freshAt.Add(-indexTail)
	if from.Before(x.since) {
		from = x.since
	}
	old := x.facts
	x.mu.RUnlock()

	recent, err := x.fetch(ctx, from)
	if err != nil {
		return err
	}
	seen := make(map[string]bool, len(recent))
	for _, f := range recent {
		seen[f.ID] = true
	}
	merged := make([]*fact, 0, len(old)+16)
	merged = append(merged, recent...)
	for _, f := range old {
		if f.Start.Before(from) && !seen[f.ID] {
			merged = append(merged, f)
		}
	}
	foldSubagents(merged)
	x.mu.Lock()
	x.facts, x.freshAt = merged, time.Now()
	x.mu.Unlock()
	return nil
}

func (x *sessionIndex) fetch(ctx context.Context, since time.Time) ([]*fact, error) {
	until := nowFn().UTC().Add(time.Minute)
	page := func(ctx context.Context, offset int) (*prosav1.ListResponse, error) {
		return x.list(ctx, &prosav1.ListRequest{
			Since: timestamppb.New(since), Until: timestamppb.New(until),
			Limit: sessionsListBatch, Offset: int32(offset),
		})
	}
	first, err := page(ctx, 0)
	if err != nil {
		return nil, err
	}
	pages := make([]*prosav1.ListResponse, 1+max(0, int(first.TotalCount)-1)/sessionsListBatch)
	pages[0] = first
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(indexConcurrency)
	for i := 1; i < len(pages) && len(first.Sessions) == sessionsListBatch; i++ {
		g.Go(func() error {
			resp, err := page(gctx, i*sessionsListBatch)
			pages[i] = resp
			return err
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}

	places := map[string]*place{}
	seen := map[string]bool{}
	var out []*fact
	for _, resp := range pages {
		for _, s := range resp.GetSessions() {
			if seen[s.Id] {
				continue
			}
			seen[s.Id] = true
			out = append(out, newFact(s, places))
		}
	}
	slices.SortStableFunc(out, func(a, b *fact) int { return b.Start.Compare(a.Start) })
	return out, nil
}

func newFact(s *prosav1.Session, places map[string]*place) *fact {
	raw := firstNonEmpty(s.ProjectRemote, s.ProjectMarker, s.ProjectPath)
	pl := places[raw]
	if pl == nil {
		v := placeOf(raw)
		pl = &v
		places[raw] = pl
	}
	f := &fact{
		S: s, ID: s.Id, Parent: s.ParentSessionId, Agent: s.Agent, Model: s.Model,
		DeviceID: s.DeviceId, Profile: s.Profile, Prompt: s.FirstPrompt,
		Remote: s.ProjectRemote, Marker: s.ProjectMarker, Path: s.ProjectPath,
		Raw: raw, Place: pl, Kinds: s.Kinds, Start: sessionStartedAt(s),
		Tokens: s.GetUsage().GetTotalTokens(), Cost: sessionCostSummary(s),
	}
	f.End = f.Start
	// Some transcripts carry a clock that is decades ahead.
	if end := s.LastActivityAt.AsTime(); s.LastActivityAt != nil && end.After(f.Start) && end.Before(nowFn().Add(24*time.Hour)) {
		f.End = end
	}
	return f
}

// factFilter mirrors the filters the server applies to lists and reports.
type factFilter struct {
	Agents, Projects, Devices, Profiles, Kinds []string
	Since, Until                               time.Time
	TopLevel                                   bool
	DeviceNames                                deviceNames
}

func (ff factFilter) match(f *fact) bool {
	in := func(set []string, v string) bool { return len(set) == 0 || slices.Contains(set, v) }
	if f.Start.Before(ff.Since) || (!ff.Until.IsZero() && f.Start.After(ff.Until)) {
		return false
	}
	if ff.TopLevel && f.Parent != "" {
		return false
	}
	if !in(ff.Agents, f.Agent) || !in(ff.Profiles, f.Profile) {
		return false
	}
	if len(ff.Devices) > 0 && !slices.Contains(ff.Devices, f.DeviceID) && !slices.Contains(ff.Devices, ff.DeviceNames[f.DeviceID]) {
		return false
	}
	if len(ff.Kinds) > 0 && !slices.ContainsFunc(f.Kinds, func(k string) bool { return slices.Contains(ff.Kinds, k) }) {
		return false
	}
	return len(ff.Projects) == 0 || slices.ContainsFunc(ff.Projects, f.inProject)
}

// inProject applies the ?project= rule: a substring of any project field.
func (f *fact) inProject(match string) bool {
	return strings.Contains(f.Path, match) || strings.Contains(f.Remote, match) || strings.Contains(f.Marker, match)
}

func (ff factFilter) apply(facts []*fact) []*fact {
	out := make([]*fact, 0, len(facts))
	for _, f := range facts {
		if ff.match(f) {
			out = append(out, f)
		}
	}
	return out
}

// openCutoff separates work from sessions left open: one that lasts this long
// was waiting for most of it, so it adds no hours.
const openCutoff = 12 * time.Hour

// works reports a session whose length counts as hours.
func (f *fact) works() bool {
	d := f.End.Sub(f.Start)
	return d > 0 && d < openCutoff
}

type span struct{ from, to time.Time }

// spans is the time covered by sessions, as disjoint stretches from the latest
// to the earliest.
type spans []span

// add covers one more session, which must not start after those before it, up
// to the end of the window when there is one.
func (s *spans) add(f *fact, until time.Time) {
	if !f.works() {
		return
	}
	next, open := span{f.Start, f.End}, *s
	if !until.IsZero() && next.to.After(until) {
		next.to = until
	}
	if !next.to.After(next.from) {
		return
	}
	for len(open) > 0 && !open[len(open)-1].from.After(next.to) {
		if last := open[len(open)-1]; last.to.After(next.to) {
			next.to = last.to
		}
		open = open[:len(open)-1]
	}
	*s = append(open, next)
}

func (s spans) total() time.Duration {
	var d time.Duration
	for _, one := range s {
		d += one.to.Sub(one.from)
	}
	return d
}

// within is the time covered in [from, to).
func (s spans) within(from, to time.Time) time.Duration {
	var d time.Duration
	for i := sort.Search(len(s), func(i int) bool { return s[i].from.Before(to) }); i < len(s) && s[i].to.After(from); i++ {
		start, end := s[i].from, s[i].to
		if start.Before(from) {
			start = from
		}
		if end.After(to) {
			end = to
		}
		d += end.Sub(start)
	}
	return d
}

// tally adds sessions up. Add facts newest first, so that time shared by
// overlapping sessions counts once.
type tally struct {
	Sessions int64
	Tokens   int64
	Cost     session.CostSummary
	First    time.Time
	Last     time.Time
	open     spans
	until    time.Time // hours stop here
}

func (t *tally) add(f *fact) {
	t.Sessions++
	t.Tokens += f.Tokens
	if t.Sessions == 1 {
		t.Cost = f.Cost
	} else {
		t.Cost = pricing.CombineCosts(t.Cost, f.Cost)
	}
	t.First = f.Start
	t.run(f)
}

// run adds only the time of a session.
func (t *tally) run(f *fact) {
	if f.End.After(t.Last) {
		t.Last = f.End
	}
	t.open.add(f, t.until)
}

// Busy is the time with at least one session running.
func (t *tally) Busy() time.Duration { return t.open.total() }

func (t *tally) usd() float64 {
	if t.Cost.USD == nil {
		return 0
	}
	return *t.Cost.USD
}

// amount returns the chosen measure as a number that areas can be cut from.
func (t *tally) amount(measure string) float64 {
	switch measure {
	case measureTokens:
		return float64(t.Tokens)
	case measureSpend:
		return t.usd()
	case measureHours:
		return t.Busy().Hours()
	}
	return float64(t.Sessions)
}

const (
	measureSessions = "sessions"
	measureHours    = "hours"
	measureTokens   = "tokens"
	measureSpend    = "spend"
)

func validMeasure(m string) string {
	switch m {
	case measureHours, measureTokens, measureSpend:
		return m
	}
	return measureSessions
}

// formatAmount prints a measure at map and list size.
func formatAmount(measure string, v float64) string {
	switch measure {
	case measureTokens:
		return formatTokensCompact(int64(v))
	case measureSpend:
		return formatUSDShort(v)
	case measureHours:
		return formatHours(v)
	}
	return formatPanelInt(int64(v))
}

// spansOf is the time covered by facts, newest first, up to until.
func spansOf(facts []*fact, until time.Time) spans {
	var open spans
	for _, f := range facts {
		open.add(f, until)
	}
	return open
}

// split divides the time covered into local days or hours, whichever key
// formats.
func (s spans) split(key string) map[string]float64 {
	out := map[string]float64{}
	for _, one := range s {
		one.split(key, func(at string, hours float64) { out[at] += hours })
	}
	return out
}

// bucket names the local day or hour that a moment belongs to.
func bucket(t time.Time, key string) string {
	if key == hourKey {
		return t.In(time.Local).Format(key)
	}
	return localDay(t).Format(key)
}

func (s span) split(key string, add func(at string, hours float64)) {
	start, end := s.from.In(time.Local), s.to.In(time.Local)
	for start.Before(end) {
		at, next := bucket(start, key), nextDay(start)
		if key == hourKey {
			next = nextHour(start)
		}
		stop := end
		if next.Before(stop) {
			stop = next
		}
		add(at, stop.Sub(start).Hours())
		start = stop
	}
}

// sharedHours splits the time covered between the groups at work, so that the
// groups add up to it.
func sharedHours(groups map[string]spans, key string) map[string]map[string]float64 {
	type edge struct {
		at    time.Time
		group string
		step  int
	}
	var edges []edge
	out := make(map[string]map[string]float64, len(groups))
	for name, open := range groups {
		out[name] = map[string]float64{}
		for _, one := range open {
			edges = append(edges, edge{one.from, name, 1}, edge{one.to, name, -1})
		}
	}
	slices.SortFunc(edges, func(a, b edge) int { return a.at.Compare(b.at) })
	running := map[string]int{}
	for i, e := range edges {
		if running[e.group] += e.step; running[e.group] == 0 {
			delete(running, e.group)
		}
		if i+1 == len(edges) || len(running) == 0 {
			continue
		}
		span{e.at, edges[i+1].at}.split(key, func(at string, hours float64) {
			for name := range running {
				out[name][at] += hours / float64(len(running))
			}
		})
	}
	return out
}

// foldSubagents adds every subagent to the sessions above it. Pages may still
// read the facts of an earlier load, so the changed ones are copies.
func foldSubagents(facts []*fact) {
	at := make(map[string]int, len(facts))
	for i, f := range facts {
		at[f.ID] = i
	}
	subs := map[string]*subagentSum{}
	for _, f := range facts {
		id := f.Parent
		for range 16 {
			i, ok := at[id]
			if !ok || id == f.ID {
				break
			}
			sum := subs[id]
			if sum == nil {
				sum = &subagentSum{Cost: f.Cost}
				subs[id] = sum
			} else {
				sum.Cost = pricing.CombineCosts(sum.Cost, f.Cost)
			}
			sum.Count++
			sum.Tokens += f.Tokens
			id = facts[i].Parent
		}
	}
	for id, sum := range subs {
		one := *facts[at[id]]
		one.Subs = *sum
		facts[at[id]] = &one
	}
}

// read turns a page of the server's list into facts, with the subagents in
// memory.
func (x *sessionIndex) read(page []*prosav1.Session) []*fact {
	places := map[string]*place{}
	at := make(map[string]*fact, len(page))
	out := make([]*fact, 0, len(page))
	for _, s := range page {
		f := newFact(s, places)
		at[f.ID] = f
		out = append(out, f)
	}
	x.mu.RLock()
	defer x.mu.RUnlock()
	for _, f := range x.facts {
		if one := at[f.ID]; one != nil {
			one.Subs = f.Subs
		}
	}
	return out
}

func (x *sessionIndex) byID(id string) *fact {
	x.mu.RLock()
	defer x.mu.RUnlock()
	for _, f := range x.facts {
		if f.ID == id {
			return f
		}
	}
	return nil
}
