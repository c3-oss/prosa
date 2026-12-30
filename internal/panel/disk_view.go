package panel

import (
	"cmp"
	"html/template"
	"net/url"
	"slices"
	"strconv"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/diskchoice"
	"github.com/c3-oss/prosa/internal/i18n"
)

// How far a disk scan is.
const (
	diskNone   = "none"   // the device has no scan
	diskChoose = "choose" // the owner chooses
	diskRun    = "run"    // confirmed, and the device has not begun
	diskGoing  = "going"  // the device removes files
	diskDone   = "done"
)

const diskRowsPerPage = 100

// diskParts are the files of a session that can go apart from each other.
var diskParts = []struct{ Value, Name, Text string }{
	{"agent", i18n.Msg("Files of the agent"), i18n.Msg("The agent cannot resume these sessions anymore. You still read them in prosa, and `prosa show --raw` brings the file back.")},
	{"copy", i18n.Msg("Copies of prosa"), i18n.Msg("The server keeps the same files. prosa asks it for them when it needs them.")},
	{"extra", i18n.Msg("Files that only this device has"), i18n.Msg("Saved outputs of tools and other files that the agent keeps beside a session. The server does not have them, so they are gone for good.")},
}

// diskReasons say why a session stays, in the words of the scan and of the device.
var diskReasons = map[string]string{
	"unsynced": i18n.Msg("The server does not have its latest version"),
	"recent":   i18n.Msg("Used in the last 24 hours"),
	"no_usage": i18n.Msg("prosa does not keep it, because it used no tokens"),
	"changed":  i18n.Msg("Changed since the scan"),
	"not_held": i18n.Msg("The server does not have it whole"),
	"failed":   i18n.Msg("It could not be removed. The command says why."),
}

type diskView struct {
	l            *i18n.Locale
	scan         *prosav1.DiskScan // nothing when the device has none
	held         *sessionList
	device, path string
}

func (v *diskView) step() string {
	switch {
	case v.scan == nil:
		return diskNone
	case v.scan.FinishedAt != nil:
		return diskDone
	case v.scan.StartedAt != nil:
		return diskGoing
	case v.scan.ConfirmedAt != nil:
		return diskRun
	}
	return diskChoose
}

// seen changes when an open page has to load again.
func (v *diskView) seen() string { return v.scan.GetId() + "-" + v.step() }

func (v *diskView) fact(i *prosav1.DiskItem) *fact {
	if v.held == nil {
		return nil
	}
	return v.held.ids[i.SessionId]
}

// free is what goes of a session with the parts that are ticked.
func (v *diskView) free(i *prosav1.DiskItem) int64 {
	var sum int64
	for _, part := range v.scan.Parts {
		sum += partBytes(i, part)
	}
	return sum
}

func partBytes(i *prosav1.DiskItem, part string) int64 {
	switch part {
	case "agent":
		return i.AgentBytes
	case "copy":
		return i.CopyBytes
	case "extra":
		return i.ExtraBytes
	}
	return 0
}

// diskQuery is what the address asks of the list.
type diskQuery struct {
	Agents, Profiles, Projects []string

	Days       int    // not used for so long
	Show, Sort string // empty for the first of each
	Page       int
	Params     url.Values
}

var diskAges = []int{0, 7, 30, 90, 365}

func pickDiskList(q url.Values) diskQuery {
	days, _ := strconv.Atoi(q.Get("days"))
	if !slices.Contains(diskAges, days) {
		days = 0
	}
	page, _ := strconv.Atoi(q.Get("page"))
	return diskQuery{
		Agents: pickMulti(q, "agent"), Profiles: pickMulti(q, "profile"), Projects: pickMulti(q, "project"),
		Days: days, Show: q.Get("show"), Sort: q.Get("sort"), Page: max(1, page), Params: stripQuery(q, "page", "notice"),
	}
}

// shows are the lists of a step, the first of them open. An empty one is left out at the end.
func (v *diskView) shows() []string {
	switch v.step() {
	case diskChoose:
		return []string{"go", "chosen", "stay"}
	case diskDone:
		has := func(show string) bool {
			return slices.ContainsFunc(v.scan.Items, func(i *prosav1.DiskItem) bool { return v.belongs(i, show) })
		}
		return slices.DeleteFunc([]string{"kept", "removed"}, func(show string) bool { return !has(show) })
	}
	return []string{"chosen"}
}

func (v *diskView) belongs(i *prosav1.DiskItem, show string) bool {
	free := v.free(i) > 0
	switch show {
	case "chosen":
		return free && i.Chosen
	case "stay":
		return !free
	case "kept":
		return free && i.Chosen && i.Outcome != "removed"
	case "removed":
		return i.Chosen && i.Outcome == "removed"
	}
	return free
}

// showing is the list that is open.
func (v *diskView) showing(c diskQuery) string {
	shows := v.shows()
	if slices.Contains(shows, c.Show) || len(shows) == 0 {
		return c.Show
	}
	return shows[0]
}

// matches reports whether the filters leave a session in.
func (v *diskView) matches(i *prosav1.DiskItem, c diskQuery) bool {
	in := func(list []string, value string) bool { return len(list) == 0 || slices.Contains(list, value) }
	if !in(c.Agents, i.Agent) || !in(c.Profiles, i.Profile) {
		return false
	}
	// A session must not age into "Choose all" between displaying and submitting the list.
	if c.Days > 0 && (i.LastActivityAt == nil || i.LastActivityAt.AsTime().After(v.scan.CreatedAt.AsTime().AddDate(0, 0, -c.Days))) {
		return false
	}
	if len(c.Projects) == 0 {
		return true
	}
	f := v.fact(i)
	return f != nil && slices.Contains(c.Projects, f.Raw)
}

// pick lists the sessions that the address asks for, in its order.
func (v *diskView) pick(c diskQuery) []*prosav1.DiskItem {
	show := v.showing(c)
	var out []*prosav1.DiskItem
	for _, i := range v.scan.Items {
		if v.belongs(i, show) && v.matches(i, c) {
			out = append(out, i)
		}
	}
	size := func(i *prosav1.DiskItem) int64 { return cmp.Or(v.free(i), i.KeptBytes) }
	slices.SortStableFunc(out, func(a, b *prosav1.DiskItem) int {
		if c.Sort == "age" {
			return a.LastActivityAt.AsTime().Compare(b.LastActivityAt.AsTime())
		}
		return cmp.Compare(size(b), size(a))
	})
	return out
}

// page is what /devices/<id>/disk shows.
func (v *diskView) page(c diskQuery) map[string]any {
	l, step := v.l, v.step()
	page := map[string]any{"Device": v.device, "Path": v.path, "Seen": v.seen(), "Step": step, "State": v.state()}
	at := map[string]int{diskChoose: 0, diskRun: 1, diskGoing: 1, diskDone: 3}[step]
	page["Stages"] = newStages(at, l.T("Choose // a step"), l.T("Remove on the device // a step"), l.T("Done // a step"))
	if step == diskNone {
		return page
	}
	page["Scan"], page["Made"], page["MadeAt"] = v.scan.Id, relativeTime(l, v.scan.CreatedAt.AsTime()), tokenTime(l, v.scan.CreatedAt)
	page["List"] = v.list(c)
	switch step {
	case diskChoose:
		page["Figures"], page["Profiles"], page["Rest"] = v.figures(), v.profiles(), v.rest()
		page["Parts"], page["Choice"] = v.parts(), v.choice()
	case diskGoing:
		page["Progress"] = v.progress()
	}
	return page
}

// state is the one thing to know once the choice is confirmed.
func (v *diskView) state() storageState {
	l := v.l
	switch v.step() {
	case diskNone:
		return storageState{
			Icon: "disk", Title: l.T("Nothing is known yet about the disk of {device}", "device", v.device),
			Text: l.T("Run this command there. It measures what the sessions take up, and nothing is removed."),
			Do:   &storageStep{Command: "prosa disk scan"},
		}
	case diskRun:
		choice := v.choice()
		return storageState{
			Icon: "disk", Title: l.N(choice.Items, "Now remove {n} session on {device}|Now remove {n} sessions on {device}", "device", v.device),
			Text: l.T("Run this command there. It asks once more, compares every session with the copy on the server, and frees up to {size}.", "size", choice.Size),
			Do:   &storageStep{Command: "prosa disk apply"},
		}
	case diskGoing:
		return storageState{
			Icon: "disk", Title: l.T("{device} is removing files", "device", v.device),
			Text: l.T("If the command stopped, run it again there. It goes on where it was."),
			Do:   &storageStep{Command: "prosa disk apply"},
		}
	case diskDone:
		kept, freed := 0, int64(0)
		for _, i := range v.scan.Items {
			freed += i.FreedBytes
			if v.belongs(i, "kept") {
				kept++
			}
		}
		state := storageState{
			Tone: "good", Icon: "check", Title: l.T("{size} freed on {device}", "size", l.Size(freed), "device", v.device),
			Text: l.T("You still read these sessions in prosa. To look for more, run this command there."),
			Do:   &storageStep{Command: "prosa disk scan"},
		}
		if kept > 0 {
			state.Tone, state.Icon = "warn", "alert"
			state.Text = l.N(kept, "{n} session stayed, and the list says why. To try it again, run this command there.|{n} sessions stayed, and the list says why. To try them again, run this command there.")
		}
		return state
	}
	return storageState{}
}

// diskChoice is what the owner has chosen so far.
type diskChoice struct {
	Scan, Size, Text, Ask, Path string
	Selection                   string
	Items, Bytes                int64
}

func (v *diskView) choice() diskChoice {
	l, out := v.l, diskChoice{Scan: v.scan.Id, Path: v.path}
	sums := map[string]int64{}
	var numbers []int32
	for _, i := range v.scan.Items {
		if !v.belongs(i, "chosen") {
			continue
		}
		numbers = append(numbers, i.Number)
		out.Bytes += v.free(i)
		for _, part := range v.scan.Parts {
			sums[part] += partBytes(i, part)
		}
	}
	out.Items = int64(len(numbers))
	out.Selection = diskchoice.Selection(v.scan.Parts, numbers)
	out.Size = l.Size(out.Bytes)
	var texts []string
	for _, part := range diskParts {
		if sums[part.Value] > 0 {
			texts = append(texts, l.T("{part}: {size}", "part", l.T(part.Name), "size", l.Size(sums[part.Value])))
		}
	}
	out.Text = commas(texts...)
	out.Ask = l.N(out.Items, "Let {device} remove the files of {n} session, {size}? They go when you run the command there.|Let {device} remove the files of {n} sessions, {size}? They go when you run the command there.",
		"device", v.device, "size", out.Size)
	if sums["extra"] > 0 {
		out.Ask += " " + l.T("{size} of it is not on the server and is gone for good.", "size", l.Size(sums["extra"]))
	}
	return out
}

// diskProgress is how far the device is, for storage_progress.
type diskProgress struct {
	Percent     float64
	Files, Left string
	FailedFiles int64
	Waits       string
	Reason      string
}

func (v *diskView) progress() diskProgress {
	var all, done, freed int64
	for _, i := range v.scan.Items {
		if v.belongs(i, "chosen") {
			all++
			if i.Outcome != "" {
				done++
			}
			freed += i.FreedBytes
		}
	}
	return diskProgress{
		Percent: percentOf(done, all), Files: v.l.N(all, "{done} of {n} session|{done} of {n} sessions", "done", v.l.Int(done)),
		Left: v.l.T("{size} freed", "size", v.l.Size(freed)),
	}
}

func (v *diskView) figures() []figure {
	l, scan := v.l, v.scan
	var sessions, stored, synced, free, extra, goes int64
	for _, p := range scan.Profiles {
		sessions, stored, synced = sessions+p.Sessions, stored+p.AgentBytes+p.CopyBytes, synced+p.SyncedBytes
	}
	for _, i := range scan.Items {
		if i.AgentBytes+i.CopyBytes > 0 {
			goes++
		}
		free, extra = free+i.AgentBytes+i.CopyBytes, extra+i.ExtraBytes
	}
	out := []figure{
		{Label: l.T("On this disk"), Value: l.Size(stored + scan.DatabaseBytes + scan.OtherBytes), Note: l.N(sessions, "{n} session|{n} sessions")},
		{Label: l.T("On the server too"), Value: l.Size(synced), Note: l.T("{share} of what the sessions take up", "share", l.Share(float64(synced), float64(stored)))},
		{Label: l.T("Can go"), Value: l.Size(free), Note: l.N(goes, "from {n} session|from {n} sessions")},
	}
	if extra > 0 {
		out = append(out, figure{Label: l.T("Can go, but is only here"), Value: l.Size(extra), Note: l.T("the server does not have it")})
	}
	return out
}

// diskProfileRow is one profile of an agent on the device.
type diskProfileRow struct {
	Mark                         template.HTML
	Name, Agent, URL, Note       string
	Sessions                     string
	Takes, Files, Copies, Synced string
	Free                         string
	Percent                      float64
	SessionsN, TakesN, FilesN    int64 // to sort by
	CopiesN, SyncedN, FreeN      int64
}

func (v *diskView) profiles() []diskProfileRow {
	l, free := v.l, map[profileKey]int64{}
	for _, i := range v.scan.Items {
		free[profileKey{i.Agent, i.Profile}] += i.AgentBytes + i.CopyBytes
	}
	var most int64
	var out []diskProfileRow
	for _, p := range v.scan.Profiles {
		takes, goes := p.AgentBytes+p.CopyBytes, free[profileKey{p.Agent, p.Profile}]
		most = max(most, takes)
		row := diskProfileRow{
			Mark: agentMark(p.Agent), Name: p.Profile, Agent: displayAgent(p.Agent), Sessions: l.Int(p.Sessions),
			URL:   withQuery(v.path, url.Values{"agent": {p.Agent}, "profile": {p.Profile}}) + "#sessions",
			Takes: l.Size(takes), Files: l.Size(p.AgentBytes), Copies: l.Size(p.CopyBytes), Synced: l.Size(p.SyncedBytes), Free: l.Size(goes),
			SessionsN: p.Sessions, TakesN: takes, FilesN: p.AgentBytes, CopiesN: p.CopyBytes, SyncedN: p.SyncedBytes, FreeN: goes,
		}
		switch {
		case !p.Configured:
			row.Note = l.T("not set up anymore, only copies of prosa are left // a profile")
		case !p.Removable && p.AgentBytes > 0:
			row.Note = l.T("only copies of prosa can go // a profile")
		}
		out = append(out, row)
	}
	for i := range out {
		out[i].Percent = percentOf(out[i].TakesN, most)
	}
	slices.SortStableFunc(out, func(a, b diskProfileRow) int { return cmp.Compare(b.TakesN, a.TakesN) })
	return out
}

// rest names what prosa keeps beside the sessions, which stays.
func (v *diskView) rest() string {
	if v.scan.DatabaseBytes+v.scan.OtherBytes == 0 {
		return ""
	}
	return v.l.T("The database of prosa takes {size} more, and its other files {other}. They stay.", "size", v.l.Size(v.scan.DatabaseBytes), "other", v.l.Size(v.scan.OtherBytes))
}

type diskPart struct {
	Value, Name, Size string
	Text              template.HTML
	Checked           bool
}

func (v *diskView) parts() []diskPart {
	var out []diskPart
	for _, part := range diskParts {
		var sum int64
		for _, i := range v.scan.Items {
			sum += partBytes(i, part.Value)
		}
		checked := slices.Contains(v.scan.Parts, part.Value)
		if sum == 0 && !checked {
			continue
		}
		out = append(out, diskPart{Value: part.Value, Name: v.l.T(part.Name), Size: v.l.Size(sum), Text: v.l.Rich(part.Text), Checked: checked})
	}
	return out
}

// diskList are the sessions of the scan, one page of them.
type diskList struct {
	Filters           pageFilters
	Tabs, Ages, Sorts []choice
	Rows              []diskRow
	Open              bool // the ticks can change
	Count             int
	Size              string
	Post              string // where the ticks go
	Unsynced          int
	Page, PageCount   int
	PrevURL, NextURL  string
}

// diskRow is one session with its subagents.
type diskRow struct {
	Number           int32
	Title, URL, Note string
	Why              string // it stays, or a part of it does
	Last, LastFull   string
	Agent, Copy      string
	Extra, Size      string
	Chosen           bool
	Tag              string
	Bad              bool
}

func (v *diskView) list(c diskQuery) *diskList {
	l, show, step := v.l, v.showing(c), v.step()
	picked := v.pick(c)
	out := &diskList{Open: step == diskChoose && show != "stay", Count: len(picked)}
	link := func(set ...string) string { return withQuery(v.path, c.Params, set...) + "#sessions" }
	out.Post = withQuery(v.path+"/choose", c.Params)

	if shows := v.shows(); len(shows) > 1 {
		names := map[string]string{
			"go": l.T("Can go"), "chosen": l.T("Chosen // sessions to remove"), "stay": l.T("Stays // sessions that cannot be removed"),
			"kept": l.T("Stayed // sessions that were not removed"), "removed": l.T("Removed // sessions"),
		}
		for _, s := range shows {
			tab := choice{Label: names[s], URL: link("show", s), Current: s == show}
			if s != "chosen" { // the ticks change that one
				n := int64(0)
				for _, i := range v.scan.Items {
					if v.belongs(i, s) {
						n++
					}
				}
				tab.Note = l.Int(n)
			}
			out.Tabs = append(out.Tabs, tab)
		}
	}
	for _, days := range diskAges {
		if step != diskChoose {
			break
		}
		age := choice{Label: l.T("Any time // a session was last used"), URL: link("days", ""), Current: days == c.Days}
		if days > 0 {
			age.Label, age.URL = l.N(days, "{n} day|{n} days // how long a session was not used"), link("days", strconv.Itoa(days))
		}
		out.Ages = append(out.Ages, age)
	}
	out.Sorts = []choice{
		{Label: l.T("Size // of files"), Title: l.T("Biggest first"), URL: link("sort", ""), Current: c.Sort != "age"},
		{Label: l.T("Last used"), Title: l.T("Longest unused first"), URL: link("sort", "age"), Current: c.Sort == "age"},
	}
	out.Filters = v.filters(c)

	var bytes int64
	for _, i := range picked {
		bytes += v.free(i)
		if step == diskChoose && i.KeptReason == "unsynced" {
			out.Unsynced++
		}
	}
	out.Size = l.Size(bytes)
	picked, out.Page, out.PageCount = pageOf(picked, c.Page, diskRowsPerPage)
	if out.Page > 1 {
		out.PrevURL = link("page", strconv.Itoa(out.Page-1))
	}
	if out.Page < out.PageCount {
		out.NextURL = link("page", strconv.Itoa(out.Page+1))
	}
	for _, i := range picked {
		out.Rows = append(out.Rows, v.row(i, show))
	}
	return out
}

func (v *diskView) row(i *prosav1.DiskItem, show string) diskRow {
	l := v.l
	size := func(n int64) string {
		if n == 0 {
			return ""
		}
		return l.Size(n)
	}
	row := diskRow{
		Number: i.Number, Title: i.SessionId, Chosen: i.Chosen,
		Agent: size(i.AgentBytes), Copy: size(i.CopyBytes), Extra: size(i.ExtraBytes), Size: l.Size(v.free(i)),
	}
	project, subagents := "", ""
	if f := v.fact(i); f != nil {
		row.Title, _ = promptTitle(l, f.Prompt)
		row.URL = withQuery("/sessions", url.Values{"session": {i.SessionId}, "last": {"all"}})
		project = f.Place.label(l)
	}
	if i.Sessions > 1 {
		subagents = l.N(i.Sessions-1, "{n} subagent|{n} subagents")
	}
	row.Note = commas(project, profileKey{i.Agent, i.Profile}.label(), subagents)
	if i.LastActivityAt != nil {
		row.Last, row.LastFull = relativeTime(l, i.LastActivityAt.AsTime()), stamp(l, i.LastActivityAt.AsTime())
	}
	reason := l.T(diskReasons[i.KeptReason])
	switch {
	case i.Outcome == "removed":
		row.Tag, row.Size = l.T("Removed // sessions"), l.Size(i.FreedBytes)
	case i.Outcome != "":
		row.Tag, row.Bad, row.Why = l.T("Stayed // sessions that were not removed"), true, l.T(diskReasons[i.Outcome])
	case show == "stay":
		row.Size, row.Why = l.Size(cmp.Or(i.KeptBytes, i.AgentBytes+i.CopyBytes+i.ExtraBytes)), cmp.Or(reason, l.T("You left its files out above"))
	case i.KeptBytes > 0:
		row.Why = l.T("{size} stays", "size", l.Size(i.KeptBytes))
		if reason != "" {
			row.Why = l.T("{size} stays: {why}", "size", l.Size(i.KeptBytes), "why", reason)
		}
	}
	if show != "chosen" { // the name of the list says it
		row.Tag = ""
	}
	return row
}

func (v *diskView) filters(c diskQuery) pageFilters {
	l, out := v.l, pageFilters{Action: v.path}
	for _, key := range []string{"days", "show", "sort"} {
		if value := c.Params.Get(key); value != "" {
			out.Hidden = append(out.Hidden, hiddenField{key, value})
		}
	}
	for _, one := range []struct {
		param, label string
		chosen       []string
	}{{"agent", l.T("Agent"), c.Agents}, {"profile", l.T("Profile"), c.Profiles}, {"project", l.T("Project"), c.Projects}} {
		for _, value := range one.chosen {
			left := cloneValues(c.Params)
			removeFromMulti(left, one.param, value)
			out.Active = append(out.Active, activeFilter{Param: one.param, Label: one.label, Value: value, RemoveURL: withQuery(v.path, left) + "#sessions"})
		}
	}
	if len(out.Active) > 0 {
		out.Clear = withQuery(v.path, stripQuery(c.Params, "agent", "profile", "project")) + "#sessions"
	}
	return out
}

// nameChips writes on the chips what the menus call their values.
func nameChips(chips []activeFilter, menus []filterMenu) {
	for i, chip := range chips {
		for _, m := range menus {
			for _, o := range m.Options {
				if m.Param == chip.Param && o.Value == chip.Value {
					chips[i].Value = o.Label
				}
			}
		}
	}
}
