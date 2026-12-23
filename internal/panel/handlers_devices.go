package panel

import (
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"connectrpc.com/connect"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
)

const (
	deviceProjectLimit = 6
	deviceSessionLimit = 5
)

// deviceDetail is one machine that sends sessions, with what it sent.
type deviceDetail struct {
	ID, Name, Friendly, Hostname string
	InWindow, SessionsURL        string
	Sessions, AllTimeURL         string // since the device was added
	LastSync, SyncedAt, Added    string
	Revoked, HasData             bool
	Figures                      []figure
	Trend                        regionTrend
	Projects                     []projectRow
	Profiles                     []barRow
	Latest                       []sessionLine
}

// handleDevices renders every device beside a list that jumps to each. The
// server returns all of them regardless of who asks.
func (p *Panel) handleDevices(w http.ResponseWriter, r *http.Request) {
	resp, err := p.clients.Devices.List(r.Context(),
		connect.NewRequest(&prosav1.DevicesServiceListRequest{}))
	if err != nil {
		slog.Error("devices.list failed", "err", err)
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defaultLast := p.currentDefaultWindow(r)
	last := firstNonEmpty(strings.TrimSpace(r.URL.Query().Get("last")), defaultLast)
	win, err := p.loadWindow(r, last)
	if err != nil {
		win.fail(w, err)
		return
	}
	devices := p.deviceDetails(r, resp.Msg.Devices, win, last)
	list := make([]sideItem, 0, len(devices))
	for _, d := range devices {
		link := sideItem{Name: d.Name, Note: "synced " + d.LastSync, Value: d.InWindow, URL: "#device-" + d.ID}
		switch {
		case d.Revoked:
			link.Note = "revoked"
		case d.SyncedAt == "":
			link.Note = "never synced"
		}
		list = append(list, link)
	}
	notice := ""
	if r.URL.Query().Get("notice") != "" {
		notice = "Device updated."
	}
	filters := newPageFilters(r, "/devices", last, nil, defaultLast)
	for i := range filters.Windows {
		filters.Windows[i].URL = "/devices?last=" + filters.Windows[i].Value
	}
	p.render(w, r, "devices", map[string]any{
		"Title": "Devices", "Nav": "devices", "CSRF": p.csrfFromRequest(r), "Notice": notice,
		"Filters": filters, "List": list, "Devices": devices, "Window": windowTitle(last),
	})
}

// deviceDetails puts the devices in use first, the last synced on top.
func (p *Panel) deviceDetails(r *http.Request, devices []*prosav1.Device, win factWindow, last string) []deviceDetail {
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
	facts := factFilter{Since: win.Since, Until: win.Until}.apply(win.Facts)
	total := sumFacts(facts)
	_, regions := sumPlaces(facts, measureSessions)
	fam := p.familiesFor(r, regionNames(regions))
	// One color per agent on the whole page.
	class := map[string]string{}
	for i, g := range groupFacts(facts, func(f *fact) string { return f.Agent }, strings.Compare) {
		class[g.Key] = seriesClass(i)
	}

	out := make([]deviceDetail, 0, len(devices))
	for _, d := range devices {
		query := url.Values{"device": {firstNonEmpty(d.FriendlyName, d.Id)}, "last": {last}}
		mine := factFilter{Since: win.Since, Until: win.Until, Devices: []string{d.Id}}
		own := mine.apply(win.Facts)
		places, _ := sumPlaces(own, measureSessions)
		v := deviceDetail{
			ID: d.Id, Name: firstNonEmpty(d.FriendlyName, d.Hostname, d.Id), Friendly: d.FriendlyName, Hostname: d.Hostname,
			InWindow: formatPanelInt(int64(len(own))), SessionsURL: withQuery("/sessions", query),
			Sessions: formatPanelInt(int64(d.Sessions)), AllTimeURL: withQuery("/sessions", query, "last", "all"),
			LastSync: "never", Added: tokenTime(d.FingerprintedAt), Revoked: d.Revoked, HasData: len(own) > 0,
			Figures:  fleetFigures(sumFacts(own), sumFacts(win.before(mine)), total, win.Compare),
			Projects: fleetProjects(places, fam, deviceProjectLimit, query),
			Latest:   latestSessions(own, fam, deviceSessionLimit, query),
		}
		if d.LastSync != nil {
			v.LastSync, v.SyncedAt = relativeTime(d.LastSync.AsTime()), tokenTime(d.LastSync)
		}
		var series []fleetSeries
		for _, g := range groupFacts(own, func(f *fact) string { return f.Agent }, strings.Compare) {
			series = append(series, fleetSeries{Name: displayAgent(g.Key), Class: class[g.Key], URL: withQuery("/sessions", query, "agent", g.Key), Facts: g.Facts})
		}
		v.Trend = fleetTrend(facts, win.Since, win.Until, series)
		v.Trend.Chart.Height = 170
		profiles := groupFacts(own, profileOf, profileKey.compare)
		for _, g := range profiles[:min(6, len(profiles))] {
			v.Profiles = append(v.Profiles, barRow{
				Name: g.Key.label(), Value: formatPanelInt(g.Sum.Sessions), Percent: percentOf(g.Sum.Sessions, profiles[0].Sum.Sessions),
				URL: withQuery("/profiles", url.Values{"last": {last}, "agent": {g.Key.Agent}, "profile": {g.Key.Profile}}),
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
			http.Error(w, "friendly_name required", http.StatusBadRequest)
			return
		}
		if _, err := p.clients.Devices.Rename(r.Context(),
			connect.NewRequest(&prosav1.RenameRequest{Id: id, FriendlyName: name})); err != nil {
			slog.Error("rename rpc failed", "id", id, "err", err)
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
	case "revoke":
		if _, err := p.clients.Devices.Revoke(r.Context(),
			connect.NewRequest(&prosav1.RevokeRequest{Id: id})); err != nil {
			slog.Error("revoke rpc failed", "id", id, "err", err)
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
	default:
		http.NotFound(w, r)
		return
	}
	http.Redirect(w, r, "/devices?notice=updated", http.StatusSeeOther)
}
