package panel

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/singleflight"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/pricing"
	"github.com/c3-oss/prosa/internal/sessionkind"
	"github.com/c3-oss/prosa/pkg/session"
)

const (
	indexCurrent     = time.Second     // pages this close in time share one look for changes
	indexServeStale  = 5 * time.Minute // how long memory stands in for a server that fails
	indexFullRefresh = 6 * time.Hour
	indexConcurrency = 4
	indexLooks       = 3 // at changes that come in several pages
	indexSettles     = 2 * time.Second
	indexWarmRetry   = 30 * time.Second
	indexLoadLimit   = 2 * time.Minute
)

// fact is the part of a session the map and the project pages add up.
type fact struct {
	S                                                   *prosav1.Session
	ID, Parent, Agent, Model, DeviceID, Profile, Prompt string
	Remote, Marker, Path                                string
	Raw                                                 string // the label the projects report uses
	Place                                               *place
	Loop                                                string // the parent it names when the two lead to each other
	Kinds                                               []string
	Start, End                                          time.Time
	Tokens                                              int64
	Cost                                                session.CostSummary
	Subs                                                subagentSum
}

// namedParent is the parent in the transcript of a session.
func (f *fact) namedParent() string { return cmp.Or(f.Parent, f.Loop) }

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

// sessionList is every session in memory at one moment. It never changes, so
// the figures of a page that keeps to one fit together.
type sessionList struct {
	facts []*fact // newest first, those dated ahead of the clock too
	ids   map[string]*fact
	up    lineage
}

// newSessionList takes over facts. The parent and the kinds of each go by the
// others in the list, whatever moment the server read them at: sessions that
// lead to each other have no parent, and those with subagents are orchestrators.
func newSessionList(facts []*fact) *sessionList {
	l := &sessionList{facts: facts, ids: make(map[string]*fact, len(facts)), up: lineageOf(facts)}
	leads := map[string]bool{}
	for _, parent := range l.up {
		leads[parent] = true
	}
	for i, f := range facts {
		parent, kinds := l.up[f.ID], kindsOf(f.Kinds, leads[f.ID])
		if f.Parent != parent || len(f.Kinds) != len(kinds) {
			one := *f
			one.Parent, one.Loop, one.Kinds = parent, "", kinds
			if parent == "" {
				one.Loop = f.namedParent()
			}
			facts[i] = &one
		}
		l.ids[f.ID] = facts[i]
	}
	return l
}

func kindsOf(kinds []string, leads bool) []string {
	is := func(kind string) bool { return kind == sessionkind.KindOrchestrator }
	switch {
	case slices.ContainsFunc(kinds, is) == leads:
		return kinds
	case leads:
		kinds = append(slices.Clone(kinds), sessionkind.KindOrchestrator)
		slices.Sort(kinds)
		return kinds
	}
	return slices.DeleteFunc(slices.Clone(kinds), is)
}

// relation gives the parent and the kinds of a session that was just read. The
// list may be older, so it only says what a loop makes of them.
func (l *sessionList) relation(s *prosav1.Session) (parent string, kinds []string) {
	f := l.ids[s.Id]
	if f == nil || f.Loop == "" || f.Loop != s.ParentSessionId {
		return s.ParentSessionId, s.Kinds
	}
	return "", kindsOf(s.Kinds, slices.Contains(f.Kinds, sessionkind.KindOrchestrator))
}

// started returns the sessions that have started. The clock of a device may be
// ahead, so some start later.
func (l *sessionList) started() []*fact {
	now := nowFn()
	return l.facts[sort.Search(len(l.facts), func(i int) bool { return !l.facts[i].Start.After(now) }):]
}

// since returns those that started at or after t.
func (l *sessionList) since(t time.Time) []*fact {
	facts := l.started()
	n := sort.Search(len(facts), func(i int) bool { return facts[i].Start.Before(t) })
	return facts[:n:n]
}

// sessionIndex keeps the session list in memory so pages can group it by
// project, a cut the server reports do not offer for tokens, spend or hours.
type sessionIndex struct {
	list func(context.Context, *prosav1.ListRequest) (*prosav1.ListResponse, error)

	load chan struct{} // held by the one full read that runs
	look chan struct{} // held while facts are read and replaced

	mu     sync.RWMutex
	filled chan struct{} // closed when a full read is in, then replaced
	held   *sessionList
	since  time.Time
	asOf   time.Time // where the next look for changes starts, by the server
	seenAt time.Time // the last look, by this clock
	fullAt time.Time
	busy   bool

	whole singleflight.Group // the load of everything that pages wait for
}

func newSessionIndex(client interface {
	List(context.Context, *connect.Request[prosav1.ListRequest]) (*connect.Response[prosav1.ListResponse], error)
},
) *sessionIndex {
	return &sessionIndex{load: make(chan struct{}, 1), look: make(chan struct{}, 1), filled: make(chan struct{}), held: &sessionList{}, list: func(ctx context.Context, req *prosav1.ListRequest) (*prosav1.ListResponse, error) {
		resp, err := client.List(ctx, connect.NewRequest(req))
		if err != nil {
			return nil, err
		}
		return resp.Msg, nil
	}}
}

// warm loads the sessions since recent, then all there are. It tries again for as
// long as the server fails.
func (x *sessionIndex) warm(ctx context.Context, recent time.Time) error {
	for _, since := range []time.Time{recent, indexFrom} {
		for {
			attempt, cancel := context.WithTimeout(ctx, indexLoadLimit)
			_, err := x.Read(attempt, since)
			cancel()
			if err == nil {
				break
			}
			slog.Warn("session index warm-up failed", "err", err)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(indexWarmRetry):
			}
		}
	}
	return nil
}

// Read returns the sessions as the server has them now, with all that started
// at or after since. Older ones may be there too.
func (x *sessionIndex) Read(ctx context.Context, since time.Time) (*sessionList, error) {
	return x.read(ctx, since, indexCurrent)
}

// read is Read with the age that a look for changes may have.
func (x *sessionIndex) read(ctx context.Context, since time.Time, current time.Duration) (*sessionList, error) {
	asked := time.Now()
	if !x.covers(since) {
		if err := x.reload(ctx, since); err != nil {
			return nil, err
		}
	}
	if err := x.catchUp(ctx, asked, current); err != nil {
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
	return x.loaded(), nil
}

// loaded returns what is in memory without asking the server.
func (x *sessionIndex) loaded() *sessionList {
	x.mu.RLock()
	defer x.mu.RUnlock()
	return x.held
}

// settled returns every session as the server has it now, for a page that asked
// the server itself and needs the list only to tell loops. It does not wait for
// long, and what it cannot find out in that time it leaves to the server's answer.
func (x *sessionIndex) settled(ctx context.Context) *sessionList {
	ctx, cancel := context.WithTimeout(ctx, indexSettles)
	defer cancel()
	if !x.covers(indexFrom) {
		load := x.whole.DoChan("", func() (any, error) { // goes on for the next page
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), indexLoadLimit)
			defer cancel()
			return nil, x.reload(ctx, indexFrom)
		})
		select {
		case <-load:
		case <-ctx.Done():
		}
	}
	if x.covers(indexFrom) {
		if held, err := x.read(ctx, indexFrom, 0); err == nil {
			return held
		}
	}
	return &sessionList{}
}

// covers reports whether everything since is already in memory.
func (x *sessionIndex) covers(since time.Time) bool {
	x.mu.RLock()
	defer x.mu.RUnlock()
	return !x.fullAt.IsZero() && !since.Before(x.since)
}

// regionRank sums the regions loaded so far, busiest first.
func (x *sessionIndex) regionRank() []*regionSum {
	_, regions := sumPlaces(x.loaded().started(), measureSessions)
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
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), indexLoadLimit)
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
	facts, asOf, _, err := x.fetch(ctx, &prosav1.ListRequest{Since: timestamppb.New(since)})
	if err != nil {
		return err
	}
	if err := hold(ctx, x.look); err != nil {
		return err
	}
	defer func() { <-x.look }()
	seenAt := time.Now()
	changed, asOf, err := x.changes(ctx, asOf) // during the read
	if err != nil {
		return err
	}
	held := newSessionList(merge(facts, changed, since))
	x.mu.Lock()
	defer x.mu.Unlock()
	x.held = held
	x.since, x.asOf, x.seenAt, x.fullAt = since, asOf, seenAt, time.Now()
	close(x.filled)
	x.filled = make(chan struct{})
	return nil
}

// catchUp reads the sessions pushed since the last look, for a page asked for
// at that time.
func (x *sessionIndex) catchUp(ctx context.Context, asked time.Time, current time.Duration) error {
	if err := hold(ctx, x.look); err != nil {
		return err
	}
	defer func() { <-x.look }()
	x.mu.RLock()
	held, since, asOf, seenAt := x.held, x.since, x.asOf, x.seenAt
	x.mu.RUnlock()
	if asked.Sub(seenAt) < current {
		return nil
	}
	seenAt = time.Now()
	changed, asOf, err := x.changes(ctx, asOf)
	if err != nil {
		return err
	}
	if len(changed) > 0 {
		held = newSessionList(merge(held.facts, changed, since))
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	x.held, x.asOf, x.seenAt = held, asOf, seenAt
	return nil
}

// changes reads the sessions pushed since a moment, and where the next look
// starts. A push can hide a session between two pages, so it looks again from
// when it began, until all that came since fits in one page.
func (x *sessionIndex) changes(ctx context.Context, since time.Time) ([]*fact, time.Time, error) {
	var changed []*fact
	for range indexLooks {
		found, asOf, paged, err := x.fetch(ctx, &prosav1.ListRequest{
			Since: timestamppb.New(indexFrom), SyncedSince: timestamppb.New(since),
		})
		if err != nil {
			return nil, since, err
		}
		changed, since = merge(changed, found, indexFrom), asOf
		if !paged {
			break
		}
	}
	return changed, since, nil
}

// newer orders facts from the latest to the earliest.
func newer(a, b *fact) int {
	return cmp.Or(b.Start.Compare(a.Start), strings.Compare(a.ID, b.ID))
}

// merge puts changed sessions in the place of their earlier versions. Pages may
// still read old, so it stays as it is.
func merge(old, changed []*fact, since time.Time) []*fact {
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

// Every session starts between these two, also one from a clock that is wrong.
var (
	indexFrom  = time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC)
	indexUntil = time.Date(9999, 12, 31, 23, 59, 59, 999999999, time.UTC)
)

// goesOn reports whether a list has more than this page of it.
func goesOn(page *prosav1.ListResponse) bool {
	return len(page.Sessions) == sessionsListBatch && page.TotalCount > sessionsListBatch
}

// fetch reads every session that req asks for, newest first, and where the
// next look for changes starts. When it is paged, a push meanwhile can hide only
// the session it changes, and that look finds it.
func (x *sessionIndex) fetch(ctx context.Context, req *prosav1.ListRequest) (out []*fact, asOf time.Time, paged bool, err error) {
	req.Until, req.Limit = timestamppb.New(indexUntil), sessionsListBatch
	asOf = time.Now()
	first, err := x.list(ctx, req)
	if err != nil {
		return nil, asOf, false, err
	}
	sessions := first.Sessions
	if goesOn(first) {
		rest, err := x.fetchRest(ctx, req, sessions[len(sessions)-1], int(first.TotalCount)-len(sessions))
		if err != nil {
			return nil, asOf, false, err
		}
		sessions = append(sessions, rest...)
	}
	if first.AsOf != nil { // an older server lists everything again at each look
		asOf, paged = first.AsOf.AsTime(), goesOn(first)
	}
	places, seen := map[string]*place{}, make(map[string]bool, len(sessions))
	out = make([]*fact, 0, len(sessions))
	for _, s := range sessions {
		if !seen[s.Id] {
			seen[s.Id] = true
			out = append(out, newFact(s, places))
		}
	}
	slices.SortStableFunc(out, newer)
	return out, asOf, paged, nil
}

// fetchRest reads the sessions after last, about count of them, in stretches
// side by side. Each stretch begins where the one before it ends, so it makes
// no difference where they are cut.
func (x *sessionIndex) fetchRest(ctx context.Context, req *prosav1.ListRequest, last *prosav1.Session, count int) ([]*prosav1.Session, error) {
	stretches := min(indexConcurrency, 1+max(0, count)/sessionsListBatch)
	ends := make([]*timestamppb.Timestamp, stretches)
	cuts, cctx := errgroup.WithContext(ctx)
	for i := range ends {
		ends[i] = req.Since
		if i == stretches-1 {
			break
		}
		cuts.Go(func() error {
			one := proto.Clone(req).(*prosav1.ListRequest)
			one.Limit, one.Offset = 1, int32(sessionsListBatch+count*(i+1)/stretches)
			resp, err := x.list(cctx, one)
			if err == nil && len(resp.Sessions) > 0 {
				ends[i] = resp.Sessions[0].StartedAt
			}
			return err
		})
	}
	if err := cuts.Wait(); err != nil {
		return nil, err
	}

	read := make([][]*prosav1.Session, stretches)
	g, gctx := errgroup.WithContext(ctx)
	for i, end := range ends {
		next := proto.Clone(req).(*prosav1.ListRequest)
		next.Since = end
		if i == 0 {
			next.Until, next.AfterId = last.StartedAt, last.Id
		} else {
			next.Until = ends[i-1]
		}
		g.Go(func() error {
			for {
				resp, err := x.list(gctx, next)
				if err != nil {
					return err
				}
				read[i] = append(read[i], resp.Sessions...)
				if !goesOn(resp) {
					return nil
				}
				last := resp.Sessions[len(resp.Sessions)-1]
				if last.Id == next.AfterId && last.StartedAt.AsTime().Equal(next.Until.AsTime()) {
					return fmt.Errorf("the server repeats the page that ends with session %s, so it may be older than the panel", last.Id)
				}
				next.Until, next.AfterId = last.StartedAt, last.Id
			}
		})
	}
	err := g.Wait()
	return slices.Concat(read...), err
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
