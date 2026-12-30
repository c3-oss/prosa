package panel

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"

	"connectrpc.com/connect"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
)

// diskPage is where the owner sees what a device keeps on its disk.
func diskPage(deviceID string) string { return "/devices/" + url.PathEscape(deviceID) + "/disk" }

// diskOf loads the last scan of the device in the address. It answers itself when there
// is no such device or no server.
func (p *Panel) diskOf(w http.ResponseWriter, r *http.Request) *diskView {
	id := r.PathValue("id")
	names, err := p.loadDeviceNames(r.Context())
	if err != nil {
		p.unavailable(w, r, err)
		return nil
	}
	if names[id] == "" {
		p.missing(w, r)
		return nil
	}
	got, err := p.clients.Disk.GetDiskScan(r.Context(), connect.NewRequest(&prosav1.GetDiskScanRequest{DeviceId: id}))
	if err != nil {
		slog.Error("disk scan failed", "device", id, "err", err)
		p.unavailable(w, r, err)
		return nil
	}
	return &diskView{l: langOf(r), scan: got.Msg.Scan, device: names.of(id), path: diskPage(id)}
}

// withSessions adds what the server knows about the sessions of the scan.
func (p *Panel) withSessions(r *http.Request, v *diskView) *diskView {
	held, err := p.index.soon(r.Context(), indexFrom)
	if err != nil {
		slog.Warn("disk page without sessions", "err", err)
	}
	v.held = held
	return v
}

// handleDisk shows the last disk scan of a device, for the owner to choose what goes.
func (p *Panel) handleDisk(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	v := p.diskOf(w, r)
	if v == nil {
		return
	}
	page := p.withSessions(r, v).page(pickDiskList(r.URL.Query()))
	if list, ok := page["List"].(*diskList); ok {
		list.Filters.Menus = p.diskMenus(r, v)
		nameChips(list.Filters.Active, list.Filters.Menus)
	}
	if r.URL.Query().Get("notice") == "changed" {
		page["Notice"] = v.l.T("The choice or the scan changed in the meantime. Look at it again before you confirm.")
	}
	page["Title"], page["Nav"], page["CSRF"] = v.l.T("Disk space on {device}", "device", v.device), "devices", p.csrfFromRequest(r)
	page["DeviceURL"] = withQuery("/devices", url.Values{"device": {r.PathValue("id")}})
	p.render(w, r, "disk", page)
}

// diskMenus filter the list by what is in the scan.
func (p *Panel) diskMenus(r *http.Request, v *diskView) []filterMenu {
	l, c := v.l, pickDiskList(r.URL.Query())
	var agents, profiles, projects []string
	add := func(list *[]string, value string) {
		if value != "" && !slices.Contains(*list, value) {
			*list = append(*list, value)
		}
	}
	for _, i := range v.scan.Items {
		add(&agents, i.Agent)
		add(&profiles, i.Profile)
		if f := v.fact(i); f != nil {
			add(&projects, f.Raw)
		}
	}
	slices.SortFunc(agents, l.Compare)
	slices.SortFunc(profiles, l.Compare)
	slices.SortFunc(projects, l.Compare)
	all := []filterMenu{
		newFilterMenu(l, filterMenu{Param: "agent", Label: l.T("Agent"), Short: l.T("Agents"), Summary: l.T("All agents")},
			dashboardOptions(agents, c.Agents), c.Agents, func(a string) filterOption { return filterOption{Label: displayAgent(a)} }),
		newFilterMenu(l, filterMenu{Param: "profile", Label: l.T("Profile"), Short: l.T("Profiles"), Summary: l.T("All profiles")},
			dashboardOptions(profiles, c.Profiles), c.Profiles, nil),
		newFilterMenu(l, filterMenu{Param: "project", Label: l.T("Project"), Short: l.T("Projects"), Summary: l.T("All projects")},
			dashboardOptions(projects, c.Projects), c.Projects, p.projectOption(r, projects)),
	}
	return slices.DeleteFunc(all, func(m filterMenu) bool { return len(m.Options) < 2 && !m.Active })
}

// handleDiskLive has an open page follow the device: it loads again at every step, and
// gets the progress in between.
func (p *Panel) handleDiskLive(w http.ResponseWriter, r *http.Request) {
	got, err := p.clients.Disk.GetDiskScan(r.Context(), connect.NewRequest(&prosav1.GetDiskScanRequest{DeviceId: r.PathValue("id")}))
	if err != nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	v := &diskView{l: langOf(r), scan: got.Msg.Scan}
	switch {
	case v.seen() != r.URL.Query().Get("seen"):
		w.Header().Set("HX-Refresh", "true")
		w.WriteHeader(http.StatusNoContent)
	case v.step() == diskGoing:
		p.render(w, r, "storage_progress", v.progress())
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// handleDiskAction changes the choice, confirms it or takes that back.
func (p *Panel) handleDiskAction(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// A tick counts even when the page is left before the answer.
	ctx, form := context.WithoutCancel(r.Context()), r.PostForm
	scan, back := form.Get("scan"), withQuery(diskPage(r.PathValue("id")), stripQuery(r.URL.Query(), "notice"))
	part := r.Header.Get("HX-Request") != ""
	var err error
	switch r.PathValue("do") {
	case "choose":
		v := p.diskOf(w, r)
		if v == nil {
			return
		}
		if v.scan.GetId() != scan || v.step() != diskChoose {
			p.diskChanged(w, r)
			return
		}
		if err = p.chooseDiskItems(ctx, r, v); err == nil && part {
			// Unticking a chosen session can pull one from the next page into this one.
			if r.URL.Query().Get("show") == "chosen" {
				w.Header().Set("HX-Refresh", "true")
				return
			}
			p.render(w, r, "disk_choice", map[string]any{"Choice": v.choice(), "CSRF": p.csrfFromRequest(r)})
			return
		}
	case "parts":
		_, err = p.clients.Disk.ChooseDiskParts(ctx, connect.NewRequest(&prosav1.ChooseDiskPartsRequest{ScanId: scan, Parts: form["part"]}))
	case "confirm":
		items, _ := strconv.ParseInt(form.Get("items"), 10, 64)
		bytes, _ := strconv.ParseInt(form.Get("bytes"), 10, 64)
		_, err = p.clients.Disk.ConfirmDiskScan(ctx, connect.NewRequest(&prosav1.ConfirmDiskScanRequest{
			ScanId: scan, Confirmed: true, Items: items, Bytes: bytes, Selection: form.Get("selection"),
		}))
		back = diskPage(r.PathValue("id"))
	case "reopen":
		_, err = p.clients.Disk.ConfirmDiskScan(ctx, connect.NewRequest(&prosav1.ConfirmDiskScanRequest{ScanId: scan}))
	default:
		p.missing(w, r)
		return
	}
	switch connect.CodeOf(err) {
	case connect.CodeNotFound, connect.CodeAborted, connect.CodeFailedPrecondition:
		p.diskChanged(w, r)
		return
	}
	if err != nil {
		slog.Error("disk choice failed", "do", r.PathValue("do"), "err", err)
		p.unavailable(w, r, err)
		return
	}
	if part {
		w.Header().Set("HX-Refresh", "true")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}

// diskChanged answers a page that shows a scan or a choice that is another one by now.
func (p *Panel) diskChanged(w http.ResponseWriter, r *http.Request) {
	to := withQuery(diskPage(r.PathValue("id")), r.URL.Query(), "notice", "changed")
	if r.Header.Get("HX-Request") != "" {
		w.Header().Set("HX-Redirect", to)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

// chooseDiskItems takes over the ticks of the sessions that the page shows, or with "all"
// one answer for every session that the filters leave. v changes along.
func (p *Panel) chooseDiskItems(ctx context.Context, r *http.Request, v *diskView) error {
	want := map[int32]bool{}
	if all := r.PostForm.Get("all"); all != "" {
		for _, i := range p.withSessions(r, v).pick(pickDiskList(r.URL.Query())) {
			want[i.Number] = all == "1"
		}
	} else {
		for _, field := range []string{"shown", "go"} {
			for _, text := range r.PostForm[field] {
				if n, err := strconv.ParseInt(text, 10, 32); err == nil {
					want[int32(n)] = field == "go"
				}
			}
		}
	}
	changed := map[bool][]int32{}
	for _, i := range v.scan.Items {
		if chosen, ok := want[i.Number]; ok && chosen != i.Chosen && (!chosen || i.AgentBytes+i.CopyBytes+i.ExtraBytes > 0) {
			i.Chosen = chosen
			changed[chosen] = append(changed[chosen], i.Number)
		}
	}
	for chosen, numbers := range changed {
		req := &prosav1.ChooseDiskItemsRequest{ScanId: v.scan.Id, Numbers: numbers, Chosen: chosen}
		if _, err := p.clients.Disk.ChooseDiskItems(ctx, connect.NewRequest(req)); err != nil {
			return err
		}
	}
	return nil
}
