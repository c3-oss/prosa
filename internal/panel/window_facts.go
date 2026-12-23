package panel

import (
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"time"
)

// selection is what a filter leaves of a window: the sessions started in it,
// and the part inside it of those that were already running. The latter add
// hours and nothing else.
type selection struct {
	Facts, Running []*fact
	Until          time.Time
}

// pick selects the sessions of ff's window, newest first.
func (ff factFilter) pick(facts []*fact) selection {
	sel := selection{Facts: ff.apply(facts), Until: ff.Until}
	since := ff.Since
	ff.Since = since.Add(-openCutoff)
	for _, f := range facts {
		if f.Start.Before(since) && f.End.After(since) && f.works() && ff.match(f) {
			part := *f
			part.Start = since
			sel.Running = append(sel.Running, &part)
		}
	}
	return sel
}

// every is all of a selection, for what lists names and not amounts.
func (s selection) every() []*fact { return slices.Concat(s.Facts, s.Running) }

func (s selection) where(keep func(*fact) bool) selection {
	filter := func(in []*fact) (out []*fact) {
		for _, f := range in {
			if keep(f) {
				out = append(out, f)
			}
		}
		return out
	}
	return selection{Facts: filter(s.Facts), Running: filter(s.Running), Until: s.Until}
}

// folded has rows that stand for their subagents, of those selected.
func (s selection) folded(up lineage) selection {
	s.Facts = foldSubagents(s.Facts, up)
	return s
}

func (s selection) sum() *tally {
	t := &tally{until: s.Until}
	for _, f := range s.Facts {
		t.add(f)
	}
	for _, f := range s.Running {
		t.run(f)
	}
	return t
}

// all lists both kinds, for sums of hours.
func (s selection) all() []*fact { return append(slices.Clone(s.Facts), s.Running...) }

// empty reports a window in which nothing started and nothing ran.
func (s selection) empty() bool { return len(s.Facts) == 0 && s.sum().Busy() == 0 }

// measure is the chosen one, or hours when that is all the window has.
func (s selection) measure(chosen string) string {
	if len(s.Facts) == 0 && !s.empty() {
		return measureHours
	}
	return chosen
}

// shares divides the hours between projects, by slug, so that they add up.
func (s selection) shares() map[string]float64 {
	open := map[string]spans{}
	for _, f := range s.all() {
		own := open[f.Place.Slug]
		own.add(f, s.Until)
		open[f.Place.Slug] = own
	}
	out := make(map[string]float64, len(open))
	for slug, days := range sharedHours(open, time.DateOnly) {
		for _, hours := range days {
			out[slug] += hours
		}
	}
	return out
}

// factWindow is every session of a page's window and of the one before it,
// and of the hours before both, for those still running when they begin.
type factWindow struct {
	Since, Until time.Time
	From, To     time.Time // the window compared with
	Compare      bool
	Facts        []*fact
	held         *sessionList // where Facts are from
	badWindow    bool
}

// loadWindow reads the sessions of a window. A page that shows more than that
// says from when on with reach.
func (p *Panel) loadWindow(r *http.Request, last string, reach func(since time.Time) time.Time) (factWindow, error) {
	since, until, err := parseDashboardWindow(last, nowFn().UTC())
	if err != nil {
		return factWindow{badWindow: true}, err
	}
	win := factWindow{Since: since, Until: until, From: since, To: since.Add(-1), Compare: last != "all"}
	if win.Compare {
		win.From = since.Add(-until.Sub(since))
	}
	first := win.From.Add(-openCutoff)
	from := first
	if reach != nil {
		if far := reach(since); far.Before(from) {
			from = far
		}
	}
	if win.held, err = p.memory(r.Context()).index.Read(r.Context(), from); err != nil {
		return win, err
	}
	win.Facts = win.held.since(first)
	return win, nil
}

func (p *Panel) windowFailed(w http.ResponseWriter, r *http.Request, win factWindow, err error) {
	if r.Context().Err() != nil {
		return // the page was closed
	}
	if win.badWindow {
		http.Error(w, "bad last= "+err.Error(), http.StatusBadRequest)
		return
	}
	slog.Error("session index failed", "err", err)
	p.unavailable(w, r, err)
}

// now applies ff to this window.
func (win factWindow) now(ff factFilter) selection {
	ff.Since, ff.Until = win.Since, win.Until
	return ff.pick(win.Facts).folded(win.held.up)
}

// before applies ff to the window before this one.
func (win factWindow) before(ff factFilter) selection {
	if !win.Compare {
		return selection{}
	}
	ff.Since, ff.Until = win.From, win.To
	return ff.pick(win.Facts)
}

// pageFacts is what a page about projects starts from: its window and what
// the filters leave of it and of the window before.
type pageFacts struct {
	factWindow
	Last      string
	Now, Prev selection
	Scope     factFilter // the filters without the window
	Filters   pageFilters
	Params    url.Values // the page's address, with device IDs for names
	Query     url.Values // window and filters, for links to other pages
	choice    filterChoice
}

// loadPage reads the page's window and filters and picks its sessions. It
// answers the request itself when it returns nil.
func (p *Panel) loadPage(w http.ResponseWriter, r *http.Request, page, action string, reach func(since time.Time) time.Time) *pageFacts {
	r, devices := p.withDevices(r)
	q := r.URL.Query()
	last, defaultLast := p.resolvePageWindow(r, page)
	win, err := p.loadWindow(r, last, reach)
	if err != nil {
		p.windowFailed(w, r, win, err)
		return nil
	}

	wf := p.pageOf(q, win, last)
	choice := wf.choice
	window := win.now(factFilter{}).every()
	active := buildDashboardActiveFilters(q, action, last, defaultLast, choice.Agents, choice.Projects, choice.Devices, choice.Profiles)
	menus := p.menus(r, choice, window, devices)
	wf.Filters = newPageFilters(r, action, last, active, defaultLast, menus...)
	return wf
}

// pageOf picks the sessions of a window that the filters of q leave.
func (p *Panel) pageOf(q url.Values, win factWindow, last string) *pageFacts {
	choice := pickFilters(q)
	wf := &pageFacts{
		factWindow: win, Last: last, Params: q, choice: choice,
		Scope: factFilter{
			Agents: choice.Agents, Projects: choice.Projects, Devices: choice.Devices, Profiles: choice.Profiles,
		},
	}
	wf.Now, wf.Prev = win.now(wf.Scope), win.before(wf.Scope)
	wf.Query = url.Values{"last": {last}}
	for _, key := range []string{"who", "agent", "project", "profile", "device"} {
		if v := q[key]; len(v) > 0 {
			wf.Query[key] = v
		}
	}
	return wf
}

func (wf *pageFacts) between(facts []*fact, since, until time.Time) []*fact {
	ff := wf.Scope
	ff.Since, ff.Until = since, until
	return ff.apply(facts)
}
