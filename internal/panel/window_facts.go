package panel

import (
	"log/slog"
	"net/http"
	"net/url"
	"time"
)

// factWindow is every session of a page's window and of the one before it.
type factWindow struct {
	Since, Until, From time.Time
	Compare            bool
	Facts              []*fact
	badWindow          bool
}

func (p *Panel) loadWindow(r *http.Request, last string) (factWindow, error) {
	since, until, err := parseDashboardWindow(last, nowFn().UTC())
	if err != nil {
		return factWindow{badWindow: true}, err
	}
	win := factWindow{Since: since, Until: until, From: since, Compare: last != "all"}
	if win.Compare {
		win.From = since.Add(-until.Sub(since))
	}
	win.Facts, err = p.index.Facts(r.Context(), win.From)
	return win, err
}

func (win factWindow) fail(w http.ResponseWriter, err error) {
	if win.badWindow {
		http.Error(w, "bad last= "+err.Error(), http.StatusBadRequest)
		return
	}
	slog.Error("session index failed", "err", err)
	http.Error(w, err.Error(), http.StatusBadGateway)
}

// before applies ff to the window before this one.
func (win factWindow) before(ff factFilter) []*fact {
	if !win.Compare {
		return nil
	}
	ff.Since, ff.Until = win.From, win.Since
	return ff.apply(win.Facts)
}

// pageFacts is what a page about projects starts from: its window and what
// the filters leave of it and of the window before.
type pageFacts struct {
	factWindow
	Last        string
	Facts, Prev []*fact
	Scope       factFilter // the filters without the window
	Filters     pageFilters
	Query       url.Values // window and filters, for links to other pages
	choice      filterChoice
}

// loadPage reads the page's window and filters and picks its sessions. It
// answers the request itself when it returns nil.
func (p *Panel) loadPage(w http.ResponseWriter, r *http.Request, page, action string) *pageFacts {
	q := r.URL.Query()
	last, defaultLast := p.resolvePageWindow(r, page)
	win, err := p.loadWindow(r, last)
	if err != nil {
		win.fail(w, err)
		return nil
	}

	choice := pickFilters(q)
	deviceNames, lookup := p.deviceLookup(r)
	wf := &pageFacts{
		factWindow: win, Last: last, choice: choice,
		Scope: factFilter{
			Agents: choice.Agents, Projects: choice.Projects, Devices: choice.Devices, Profiles: choice.Profiles,
			DeviceNames: lookup,
		},
	}
	wf.Facts = wf.between(win.Facts, win.Since, win.Until)
	wf.Prev = win.before(wf.Scope)
	window := factFilter{Since: win.Since, Until: win.Until}.apply(win.Facts)
	active := buildDashboardActiveFilters(q, action, last, defaultLast, choice.Agents, choice.Projects, choice.Devices, choice.Profiles)
	menus := p.menus(r, choice, busiestProjects(window), deviceNames, distinct(window, func(f *fact) string { return f.Profile }))
	wf.Filters = newPageFilters(r, action, last, active, defaultLast, menus...)

	wf.Query = url.Values{"last": {last}}
	for _, key := range []string{"agent", "project", "profile", "device"} {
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
