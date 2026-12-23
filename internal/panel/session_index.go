package panel

import (
	"cmp"
	"context"
	"log/slog"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	"golang.org/x/sync/errgroup"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/pricing"
	"github.com/c3-oss/prosa/pkg/session"
)

const (
	indexCurrent     = time.Second     // pages this close in time share one look for changes
	indexServeStale  = 5 * time.Minute // how long memory stands in for a server that fails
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
	IDs    []string
	Tokens int64
	Cost   session.CostSummary
}

// whole is what a session and its subagents used.
func (f *fact) whole() (tokens int64, cost session.CostSummary) {
	if len(f.Subs.IDs) == 0 {
		return f.Tokens, f.Cost
	}
	return f.Tokens + f.Subs.Tokens, pricing.CombineCosts(f.Cost, f.Subs.Cost)
}

// sessionIndex keeps the session list in memory so pages can group it by
// project, a cut the server reports do not offer for tokens, spend or hours.
type sessionIndex struct {
	list func(context.Context, *prosav1.ListRequest) (*prosav1.ListResponse, error)

	load chan struct{} // held by the one full read that runs
	look chan struct{} // held while facts are read and replaced

	mu     sync.RWMutex
	filled chan struct{} // closed when a full read is in, then replaced
	facts  []*fact       // newest first, those dated ahead of the clock too
	since  time.Time
	asOf   time.Time // where the next look for changes starts, by the server
	seenAt time.Time // the last look, by this clock
	fullAt time.Time
	busy   bool
}

func newSessionIndex(client interface {
	List(context.Context, *connect.Request[prosav1.ListRequest]) (*connect.Response[prosav1.ListResponse], error)
},
) *sessionIndex {
	return &sessionIndex{load: make(chan struct{}, 1), look: make(chan struct{}, 1), filled: make(chan struct{}), list: func(ctx context.Context, req *prosav1.ListRequest) (*prosav1.ListResponse, error) {
		resp, err := client.List(ctx, connect.NewRequest(req))
		if err != nil {
			return nil, err
		}
		return resp.Msg, nil
	}}
}

// Facts returns every session started at or after since, newest first, as the
// server has them now.
func (x *sessionIndex) Facts(ctx context.Context, since time.Time) ([]*fact, error) {
	asked := time.Now()
	if !x.covers(since) {
		if err := x.reload(ctx, since); err != nil {
			return nil, err
		}
	}
	if err := x.catchUp(ctx, asked); err != nil {
		x.mu.RLock()
		old := asked.Sub(x.seenAt) > indexServeStale
		x.mu.RUnlock()
		if old || ctx.Err() != nil {
			return nil, err
		}
		slog.Warn("session index did not catch up", "err", err)
	}
	if x.fullDue() {
		x.reloadInBackground(ctx)
	}

	facts := x.loaded()
	n, _ := slices.BinarySearchFunc(facts, since, func(f *fact, t time.Time) int {
		if f.Start.Before(t) {
			return 1
		}
		return -1
	})
	return facts[:n:n], nil
}

// loaded returns the sessions in memory that have started, newest first. The
// clock of a device may be ahead, so some start later.
func (x *sessionIndex) loaded() []*fact {
	x.mu.RLock()
	facts := x.facts
	x.mu.RUnlock()
	now := nowFn()
	return facts[sort.Search(len(facts), func(i int) bool { return !facts[i].Start.After(now) }):]
}

// covers reports whether everything since is already in memory.
func (x *sessionIndex) covers(since time.Time) bool {
	x.mu.RLock()
	defer x.mu.RUnlock()
	return !x.fullAt.IsZero() && !since.Before(x.since)
}

// regionRank sums the regions loaded so far, busiest first.
func (x *sessionIndex) regionRank() []*regionSum {
	_, regions := sumPlaces(x.loaded(), measureSessions)
	return regions
}

func (x *sessionIndex) fullDue() bool {
	x.mu.RLock()
	defer x.mu.RUnlock()
	return time.Since(x.fullAt) > indexFullRefresh
}

func (x *sessionIndex) reloadInBackground(ctx context.Context) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.busy {
		return
	}
	x.busy = true
	go func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
		defer cancel()
		if err := x.reloadAll(ctx); err != nil {
			slog.Warn("session index reload failed", "err", err)
		}
		x.mu.Lock()
		x.busy = false
		x.mu.Unlock()
	}()
}

func hold(ctx context.Context, token chan struct{}) error {
	select {
	case token <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// reload fills the index back to since. While another load runs, it returns as
// soon as what is in memory reaches that far.
func (x *sessionIndex) reload(ctx context.Context, since time.Time) error {
	for {
		x.mu.RLock()
		filled := x.filled
		x.mu.RUnlock()
		if x.covers(since) {
			return nil
		}
		select {
		case x.load <- struct{}{}:
			defer func() { <-x.load }()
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
	if err := hold(ctx, x.load); err != nil {
		return err
	}
	defer func() { <-x.load }()
	if !x.fullDue() {
		return nil
	}
	x.mu.RLock()
	since := x.since
	x.mu.RUnlock()
	return x.fill(ctx, since)
}

func (x *sessionIndex) fill(ctx context.Context, since time.Time) error {
	seenAt := time.Now()
	facts, asOf, err := x.fetch(ctx, &prosav1.ListRequest{Since: timestamppb.New(since)})
	if err != nil {
		return err
	}
	if err := hold(ctx, x.look); err != nil {
		return err
	}
	defer func() { <-x.look }()
	x.mu.RLock()
	behind := x.seenAt.After(seenAt)
	x.mu.RUnlock()
	if behind { // changes came in during the read
		seenAt = time.Now()
		var changed []*fact
		if changed, asOf, err = x.changes(ctx, asOf); err != nil {
			return err
		}
		facts = merge(facts, changed, since)
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	x.facts, x.since, x.asOf, x.seenAt, x.fullAt = facts, since, asOf, seenAt, time.Now()
	close(x.filled)
	x.filled = make(chan struct{})
	return nil
}

// catchUp reads the sessions pushed since the last look, for a page asked for
// at that time.
func (x *sessionIndex) catchUp(ctx context.Context, asked time.Time) error {
	if err := hold(ctx, x.look); err != nil {
		return err
	}
	defer func() { <-x.look }()
	x.mu.RLock()
	facts, since, asOf, seenAt := x.facts, x.since, x.asOf, x.seenAt
	x.mu.RUnlock()
	if asked.Sub(seenAt) < indexCurrent {
		return nil
	}
	seenAt = time.Now()
	changed, asOf, err := x.changes(ctx, asOf)
	if err != nil {
		return err
	}
	facts = merge(facts, changed, since)
	x.mu.Lock()
	defer x.mu.Unlock()
	x.facts, x.asOf, x.seenAt = facts, asOf, seenAt
	return nil
}

func (x *sessionIndex) changes(ctx context.Context, since time.Time) ([]*fact, time.Time, error) {
	return x.fetch(ctx, &prosav1.ListRequest{
		Since: timestamppb.New(time.Unix(0, 0)), SyncedSince: timestamppb.New(since),
	})
}

// newer orders facts from the latest to the earliest.
func newer(a, b *fact) int {
	return cmp.Or(b.Start.Compare(a.Start), strings.Compare(a.ID, b.ID))
}

// merge puts changed sessions in the place of their earlier versions. Pages may
// still read old, so it stays as it is.
func merge(old, changed []*fact, since time.Time) []*fact {
	if len(changed) == 0 {
		return old
	}
	next := make(map[string]*fact, len(changed))
	for _, f := range changed {
		next[f.ID] = f
	}
	changed = slices.DeleteFunc(slices.Clone(changed), func(f *fact) bool { return f.Start.Before(since) })
	out := make([]*fact, 0, len(old)+len(changed))
	for _, f := range old {
		if next[f.ID] != nil {
			continue
		}
		for len(changed) > 0 && newer(changed[0], f) < 0 {
			out, changed = append(out, changed[0]), changed[1:]
		}
		out = append(out, f)
	}
	return append(out, changed...)
}

// indexUntil is past every session, also one from a clock that is ahead.
var indexUntil = time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)

// fetch reads every session that req asks for, newest first, and where the
// next look for changes starts.
func (x *sessionIndex) fetch(ctx context.Context, req *prosav1.ListRequest) ([]*fact, time.Time, error) {
	req.Until, req.Limit = timestamppb.New(indexUntil), sessionsListBatch
	sessions, asOf, whole, err := x.readAtOnce(ctx, req)
	if err == nil && !whole {
		sessions, err = x.readInTurn(ctx, req)
	}
	if err != nil {
		return nil, asOf, err
	}
	places := map[string]*place{}
	out := make([]*fact, 0, len(sessions))
	for _, s := range sessions {
		out = append(out, newFact(s, places))
	}
	slices.SortStableFunc(out, newer)
	return out, asOf, nil
}

// readAtOnce reads the pages of a list side by side. A push in between moves
// sessions from one page to another, and then the list is not whole.
func (x *sessionIndex) readAtOnce(ctx context.Context, req *prosav1.ListRequest) (out []*prosav1.Session, asOf time.Time, whole bool, err error) {
	page := func(ctx context.Context, offset int) (*prosav1.ListResponse, error) {
		one := proto.Clone(req).(*prosav1.ListRequest)
		one.Offset = int32(offset)
		return x.list(ctx, one)
	}
	asOf = time.Now()
	first, err := page(ctx, 0)
	if err != nil {
		return nil, asOf, false, err
	}
	if first.AsOf != nil {
		asOf = first.AsOf.AsTime()
	}
	if len(first.Sessions) < sessionsListBatch {
		return first.Sessions, asOf, true, nil
	}
	pages := make([]*prosav1.ListResponse, 1+max(0, int(first.TotalCount)-1)/sessionsListBatch)
	pages[0] = first
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(indexConcurrency)
	for i := 1; i < len(pages); i++ {
		g.Go(func() error {
			resp, err := page(gctx, i*sessionsListBatch)
			pages[i] = resp
			return err
		})
	}
	if err := g.Wait(); err != nil {
		return nil, asOf, false, err
	}
	seen := make(map[string]bool, first.TotalCount)
	whole = true
	for _, resp := range pages {
		whole = whole && resp.TotalCount == first.TotalCount
		for _, s := range resp.Sessions {
			seen[s.Id] = true
			out = append(out, s)
		}
	}
	return out, asOf, whole && len(seen) == len(out) && int64(len(out)) == first.TotalCount, nil
}

// readInTurn reads a list from the latest session back. Each page begins where
// the last one ended, so that no push can move a session past it.
func (x *sessionIndex) readInTurn(ctx context.Context, req *prosav1.ListRequest) (out []*prosav1.Session, err error) {
	next, seen := proto.Clone(req).(*prosav1.ListRequest), map[string]bool{}
	for {
		resp, err := x.list(ctx, proto.Clone(next).(*prosav1.ListRequest))
		if err != nil {
			return nil, err
		}
		for _, s := range resp.Sessions {
			if !seen[s.Id] {
				seen[s.Id] = true
				out = append(out, s)
			}
		}
		if len(resp.Sessions) < sessionsListBatch {
			return out, nil
		}
		last := resp.Sessions[len(resp.Sessions)-1].StartedAt
		if last.AsTime().Equal(next.Until.AsTime()) { // more than a page began at this moment
			next.Offset += sessionsListBatch
		} else {
			next.Until, next.Offset = last, 0
		}
	}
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
	Agents, Projects, Devices, Profiles []string
	Since, Until                        time.Time
}

func (ff factFilter) match(f *fact) bool {
	in := func(set []string, v string) bool { return len(set) == 0 || slices.Contains(set, v) }
	if f.Start.Before(ff.Since) || (!ff.Until.IsZero() && f.Start.After(ff.Until)) {
		return false
	}
	if !in(ff.Agents, f.Agent) || !in(ff.Profiles, f.Profile) || !in(ff.Devices, f.DeviceID) {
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

// above lists the sessions that led to f, the nearest first, as far as byID has
// them.
func above(f *fact, byID map[string]*fact) []*fact {
	var out []*fact
	for up := byID[f.Parent]; up != nil; up = byID[up.Parent] {
		if up.ID == f.ID {
			return nil // sessions that lead to each other stand alone
		}
		if i := slices.Index(out, up); i >= 0 {
			return out[:i+1]
		}
		out = append(out, up)
	}
	return out
}

func factsByID(facts []*fact) map[string]*fact {
	out := make(map[string]*fact, len(facts))
	for _, f := range facts {
		out[f.ID] = f
	}
	return out
}

// foldSubagents adds the subagents among facts to every session above them.
// Pages share facts, so the changed ones are copies.
func foldSubagents(facts []*fact) []*fact {
	byID := factsByID(facts)
	subs := map[string]*subagentSum{}
	for _, f := range facts {
		for _, up := range above(f, byID) {
			sum := subs[up.ID]
			if sum == nil {
				sum = &subagentSum{Cost: f.Cost}
				subs[up.ID] = sum
			} else {
				sum.Cost = pricing.CombineCosts(sum.Cost, f.Cost)
			}
			sum.IDs = append(sum.IDs, f.ID)
			sum.Tokens += f.Tokens
		}
	}
	out := slices.Clone(facts)
	for i, f := range out {
		if sum := subs[f.ID]; sum != nil {
			one := *f
			one.Subs = *sum
			out[i] = &one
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
