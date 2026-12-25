package panel

import (
	"cmp"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"connectrpc.com/connect"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/i18n"
)

const (
	deviceProjectLimit = 6
	deviceSessionLimit = 5
)

// deviceDetail is one machine that sends sessions, with what it sent.
type deviceDetail struct {
	ID, Name, Friendly, Hostname string
	InWindow, SessionsURL        string
	Sessions                     int64 // since the device was added
	AllTimeURL                   string
	LastSync, SyncedAt, Added    string
	Revoked, HasData, Started    bool
	Figures                      []figure
	Trend                        regionTrend
	Projects                     []projectRow
	Profiles                     []barRow
	Latest                       []sessionLine
}

// connecting says how to send sessions from a computer.
type connecting struct {
	Command string
	Known   bool   // the panel knows the address of the server
	Here    string // the organization, for someone who has a choice of them
}

// connect is for the empty page of someone who has no device yet. For anyone else
// it is nil.
func (p *Panel) connect(r *http.Request) *connecting {
	if viewerFrom(r.Context()).Who != "" {
		return nil
	}
	if devices, err := p.listDevices(r.Context()); err != nil || len(devices) > 0 {
		return nil
	}
	return p.connecting(langOf(r), viewerFrom(r.Context()))
}

func (p *Panel) connecting(l *i18n.Locale, v *viewer) *connecting {
	server := cmp.Or(p.cfg.SyncURL, l.T("<address> // stands for the address of a server"))
	c := &connecting{Command: v.setup(server), Known: p.cfg.SyncURL != ""}
	if len(v.All) > 1 {
		c.Here = v.nameOf(l, v.Organization)
	}
	return c
}

// setup is what connects a computer. It may be logged in for someone else, or for
// another organization, and prosa setup keeps that. So only who has never shared
// the server, and has one organization, goes without.
func (v *viewer) setup(server string) string {
	command := "prosa setup --server " + server
	if v.OnlyPerson && len(v.All) < 2 {
		return command
	}
	return "prosa login --server " + server + " &&\n" + command
}

// handleDevices renders one device beside the list of all: the one that
// ?device= names, or the last to sync.
func (p *Panel) handleDevices(w http.ResponseWriter, r *http.Request) {
	l := langOf(r)
	mine, err := p.listDevices(r.Context())
	if err != nil {
		slog.Error("devices.list failed", "err", err)
		p.unavailable(w, r, err)
		return
	}
	last, defaultLast := p.resolvePageWindow(r, windowPageDevices)
	win, err := p.loadWindow(r, last, nil)
	if err != nil {
		p.windowFailed(w, r, win, err)
		return
	}
	devices := p.deviceDetails(r, mine, win, last)
	at := max(0, slices.IndexFunc(devices, func(d deviceDetail) bool { return d.ID == r.URL.Query().Get("device") }))
	list := make([]sideItem, 0, len(devices))
	for i, d := range devices {
		link := sideItem{
			Name: d.Name, Note: l.T("synced {ago}", "ago", d.LastSync), Value: d.InWindow, Current: i == at,
			URL: withQuery("/devices", url.Values{"last": {last}, "device": {d.ID}}),
		}
		switch {
		case d.Revoked:
			link.Note = l.T("revoked // a device")
		case d.SyncedAt == "":
			link.Note = l.T("never synced")
		}
		list = append(list, link)
	}
	notice := ""
	switch r.URL.Query().Get("notice") {
	case "updated":
		notice = l.T("Device updated.")
	case "name":
		notice = l.T("Write a name for the device.")
	}
	filters := newPageFilters(r, "/devices", last, nil, defaultLast)
	var one *deviceDetail
	if len(devices) > 0 {
		one = &devices[at]
		for i := range filters.Windows {
			filters.Windows[i].URL = withQuery("/devices", url.Values{"last": {filters.Windows[i].Value}, "device": {one.ID}})
		}
	}
	data := map[string]any{
		"Title": l.T("Devices"), "Nav": "devices", "CSRF": p.csrfFromRequest(r), "Notice": notice, "Problem": r.URL.Query().Get("notice") == "name",
		"Filters": filters, "List": list, "Device": one, "Window": windowTitle(l, last),
	}
	if one == nil {
		data["Connect"] = p.connect(r)
	}
	p.render(w, r, "devices", data)
}

// deviceDetails puts the devices in use first, the last synced on top.
func (p *Panel) deviceDetails(r *http.Request, devices []*prosav1.Device, win factWindow, last string) []deviceDetail {
	l := langOf(r)
	devices = slices.Clone(devices)
	slices.SortStableFunc(devices, func(a, b *prosav1.Device) int {
		if a.Revoked != b.Revoked {
			if a.Revoked {
				return 1
			}
			return -1
		}
		return b.LastSync.AsTime().Compare(a.LastSync.AsTime())
	})
	names := newDeviceNames(devices)
	window := win.now(factFilter{})
	facts, total := window.Facts, window.sum()
	_, regions := window.places(measureSessions)
	fam := p.familiesFor(r, regionNames(regions))

	out := make([]deviceDetail, 0, len(devices))
	for _, d := range devices {
		query := url.Values{"device": {d.Id}, "last": {last}}
		mine := factFilter{Devices: []string{d.Id}}
		now := win.now(mine)
		own := now.Facts
		places, _ := now.places(measureSessions)
		v := deviceDetail{
			ID: d.Id, Name: names.of(d.Id), Friendly: d.FriendlyName, Hostname: d.Hostname,
			InWindow: startedOrRan(l, now.sum()), SessionsURL: withQuery("/sessions", query),
			Sessions: int64(d.Sessions), AllTimeURL: withQuery("/sessions", query, "last", "all"),
			LastSync: l.T("never // synced"), Added: tokenTime(l, d.FingerprintedAt), Revoked: d.Revoked, HasData: !now.empty(), Started: len(own) > 0,
			Figures:  fleetFigures(l, now.sum(), win.before(mine).sum(), total, win.Compare),
			Projects: fleetProjects(l, places, fam, deviceProjectLimit, query),
			Latest:   latestSessions(l, own, fam, deviceSessionLimit, query),
		}
		if d.LastSync != nil {
			v.LastSync, v.SyncedAt = relativeTime(l, d.LastSync.AsTime()), tokenTime(l, d.LastSync)
		}
		var series []fleetSeries
		for _, g := range groupFacts(own, func(f *fact) string { return f.Agent }, strings.Compare) {
			series = append(series, fleetSeries{Name: displayAgent(g.Key), Class: agentColors.of(g.Key), URL: withQuery("/sessions", query, "agent", g.Key), Facts: g.Facts})
		}
		v.Trend = fleetTrend(l, facts, win.Since, win.Until, series)
		v.Trend.Chart.Height = 170
		profiles := groupFacts(own, profileOf, profilesByName(l))
		for _, g := range profiles[:min(6, len(profiles))] {
			v.Profiles = append(v.Profiles, barRow{
				Name: g.Key.label(), Value: l.Int(g.Sum.Sessions), Percent: percentOf(g.Sum.Sessions, profiles[0].Sum.Sessions),
				URL: withQuery("/profiles", url.Values{"last": {last}, "agent": {g.Key.Agent}, "profile": {g.Key.Profile}, "device": {d.Id}}),
			})
		}
		out = append(out, v)
	}
	return out
}

// handleDevicesAction dispatches POST /devices/<id>/rename | revoke.
func (p *Panel) handleDevicesAction(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/devices/")
	parts := strings.SplitN(rest, "/", 2)
	if len(parts) != 2 {
		http.NotFound(w, r)
		return
	}
	id, action := parts[0], parts[1]
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	switch action {
	case "rename":
		name := strings.TrimSpace(r.FormValue("friendly_name"))
		if name == "" {
			http.Redirect(w, r, "/devices?notice=name&device="+url.QueryEscape(id), http.StatusSeeOther)
			return
		}
		if _, err := p.clients.Devices.Rename(r.Context(),
			connect.NewRequest(&prosav1.RenameRequest{Id: id, FriendlyName: name})); err != nil {
			slog.Error("rename rpc failed", "id", id, "err", err)
			p.unavailable(w, r, err)
			return
		}
	case "revoke":
		if _, err := p.clients.Devices.Revoke(r.Context(),
			connect.NewRequest(&prosav1.RevokeRequest{Id: id})); err != nil {
			slog.Error("revoke rpc failed", "id", id, "err", err)
			p.unavailable(w, r, err)
			return
		}
	default:
		http.NotFound(w, r)
		return
	}
	http.Redirect(w, r, "/devices?notice=updated&device="+url.QueryEscape(id), http.StatusSeeOther)
}
