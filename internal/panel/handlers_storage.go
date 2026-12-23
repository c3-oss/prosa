package panel

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/panel/charts"
)

const (
	storagePath     = "/settings/storage"
	storageLargest  = 10
	storageRecent   = 30 * 24 * time.Hour
	storageJustDone = 10 * time.Minute
)

func settingsTabs(current string) []choice {
	return []choice{
		{Label: "General", URL: "/settings", Current: current == "general"},
		{Label: "Storage", URL: storagePath, Current: current == "storage"},
	}
}

// storagePlace is one place where raw files are.
type storagePlace struct {
	*prosav1.StoragePlace
	Answer string // "Answers in 3 ms."
	Size   string
	Free   string
	Set    bool // the settings of the server name it
}

func newStoragePlace(p *prosav1.StoragePlace) storagePlace {
	v := storagePlace{StoragePlace: p, Set: p.Name != "", Size: sizeOf(p)}
	if p.Trouble == nil {
		v.Answer = "Answers in " + shortTime(p.Latency.AsDuration()) + "."
	}
	if p.FreeBytes != nil {
		v.Free = fileSize(*p.FreeBytes) + " free."
	}
	return v
}

// sizeOf says what a place holds.
func sizeOf(p *prosav1.StoragePlace) string {
	if p.Files == 0 {
		return "No files."
	}
	s := pluralize(p.Files, "file", "files") + ", " + fileSize(p.RawBytes)
	if p.StoredBytes < p.RawBytes {
		s += ", " + fileSize(p.StoredBytes) + " compressed"
	}
	return s + "."
}

func shortTime(d time.Duration) string {
	switch {
	case d < time.Millisecond:
		return "less than 1 ms"
	case d < time.Second:
		return strconv.FormatInt(d.Milliseconds(), 10) + " ms"
	case d < 10*time.Second:
		return strconv.FormatFloat(d.Seconds(), 'f', 1, 64) + " s"
	}
	return humanDuration(d.Round(time.Second))
}

// storageJob is a job as the page tells it.
type storageJob struct {
	*prosav1.StorageJob
	Title, Progress, Left string
	Percent               float64
	StopAsk               string
}

func newStorageJob(j *prosav1.StorageJob, places []storagePlace) *storageJob {
	if j == nil {
		return nil
	}
	to := j.Place
	if i := slices.IndexFunc(places, func(p storagePlace) bool { return p.Name == j.Place && p.Set }); i >= 0 {
		to = places[i].Kind + ", " + places[i].Where
	}
	v := &storageJob{StorageJob: j}
	switch j.Kind {
	case "move":
		v.Title = "Moving the files to " + to
		v.StopAsk = "Stop the move? The files that are there already stay there, and so do new ones. The others stay where they are. You can start it again at any time."
	case "check":
		v.Title = "Checking that every file is there"
		if j.Whole {
			v.Title = "Reading every file and comparing it with its hash"
		}
		v.StopAsk = "Stop the check?"
	case "clean":
		v.Title = "Removing the old copies"
		v.StopAsk = "Stop removing the old copies? Those already removed are gone."
	}
	v.Progress = fmt.Sprintf("%s of %s, %s of %s", formatPanelInt(j.DoneFiles), pluralize(j.TotalFiles, "file", "files"), fileSize(j.DoneBytes), fileSize(j.TotalBytes))
	v.Percent = percentOf(j.DoneFiles, j.TotalFiles)
	if j.TotalBytes > 0 {
		v.Percent = (v.Percent + percentOf(j.DoneBytes, j.TotalBytes)) / 2
	}
	v.Percent = min(v.Percent, 100)
	if busy := j.Busy.AsDuration(); j.State == "running" && j.Note == "" && v.Percent > 0 && busy > 2*time.Second {
		v.Left = aboutTime(time.Duration(float64(busy)*(100/v.Percent-1))) + " left"
	}
	return v
}

func aboutTime(d time.Duration) string {
	switch {
	case d < 10*time.Second:
		return "A few seconds"
	case d < time.Minute:
		return "Less than a minute"
	}
	return "About " + humanDuration(d.Round(time.Minute))
}

// outcome is the sentence for a job that has ended.
// old is how many old copies there still are.
func outcome(j *prosav1.StorageJob, old int64) string {
	files := pluralize(j.DoneFiles, "file", "files")
	stopped := j.State == "stopped"
	switch {
	case j.Kind == "move" && stopped:
		return "The move was stopped after " + files + "."
	case j.Kind == "move" && j.FailedFiles > 0:
		return files + " moved. " + pluralize(j.FailedFiles, "file", "files") + " could not be read, see below."
	case j.Kind == "move" && j.RemoveOld && old > 0:
		return files + " moved. " + pluralize(old, "old copy is", "old copies are") + " still there, see below."
	case j.Kind == "move" && j.RemoveOld:
		return files + " moved, and the old copies are removed."
	case j.Kind == "move":
		return files + " moved. Each one was read back and compared with its hash."
	case j.Kind == "clean" && stopped:
		return "Stopped after " + files + "."
	case j.Kind == "clean" && j.FailedFiles > 0:
		return pluralize(j.FailedFiles, "old copy stays", "old copies stay") + ". Its place is not set up, the file came there without prosa, or the one that replaced it is not well. A check of the files repairs that last kind."
	case j.Kind == "clean":
		return "The old copies are removed."
	}
	how := "Each one is there with its right size."
	if j.Whole {
		how = "Each one is there and whole."
	}
	switch {
	case stopped:
		return "The check was stopped after " + files + "."
	case j.FailedFiles > 0:
		how = pluralize(j.FailedFiles, "file is", "files are") + " missing or damaged."
	}
	if j.FixedFiles > 0 {
		how += " " + pluralize(j.FixedFiles, "file was", "files were") + " repaired from an old copy."
	}
	return "Checked " + files + ". " + how
}

func (p *Panel) handleStorage(w http.ResponseWriter, r *http.Request) {
	p.showStorage(w, r, "")
}

func (p *Panel) showStorage(w http.ResponseWriter, r *http.Request, failure string) {
	resp, err := p.clients.Storage.GetStorage(r.Context(), connect.NewRequest(&prosav1.GetStorageRequest{}))
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	msg := resp.Msg
	places := make([]storagePlace, 0, len(msg.Places))
	var files, raw, stored int64
	for _, place := range msg.Places {
		places = append(places, newStoragePlace(place))
		files, raw, stored = files+place.Files, raw+place.RawBytes, stored+place.StoredBytes
	}
	data := map[string]any{
		"Title": "Storage", "Nav": "settings", "CSRF": p.csrfFromRequest(r), "Tabs": settingsTabs("storage"), "Failure": failure,
		"Trouble": msg.Trouble, "Places": places, "Files": files, "Job": newStorageJob(msg.Job, places),
		"OldCopies": msg.OldCopies, "OldBytes": msg.OldCopyBytes, "ProblemCount": msg.ProblemCount,
		"Choices": len(slices.DeleteFunc(slices.Clone(places), func(p storagePlace) bool { return !p.Set })) > 1,
	}
	for _, j := range []*prosav1.StorageJob{msg.LastMove, msg.LastCheck, msg.LastClean} {
		if msg.Job == nil && j != nil && nowFn().Sub(j.FinishedAt.AsTime()) < storageJustDone && failure == "" {
			if at, ok := data["ended"].(time.Time); !ok || j.FinishedAt.AsTime().After(at) {
				data["ended"], data["Outcome"], data["OutcomeBad"] = j.FinishedAt.AsTime(), outcome(j, msg.OldCopies), j.FailedFiles > 0
			}
		}
	}
	if j := msg.LastCheck; j != nil {
		data["Checked"], data["CheckedAt"], data["CheckSaid"] = relativeTime(j.FinishedAt.AsTime()), stamp(j.FinishedAt.AsTime()), outcome(j, 0)
	}

	held, err := p.index.soon(r.Context(), indexFrom)
	if err != nil {
		slog.Warn("storage page without sessions", "err", err)
	}
	var kept []*fact
	for _, f := range held.started() {
		if f.S.GetRawSize() > 0 {
			kept = append(kept, f)
		}
	}
	names := p.deviceNames(r)
	data["Problems"] = storageProblems(msg.Problems, held, names)
	data["Figures"] = storageFigures(files, raw, stored, kept, places)
	if len(kept) > 0 {
		_, regions := sumPlaces(kept, measureSessions)
		fam := p.familiesFor(r, regionNames(regions))
		by := cmp.Or(r.URL.Query().Get("by"), "agent")
		data["Growth"], data["GrowthBy"] = storageGrowth(kept, by, fam, names), []choice{
			{Label: "Agent", URL: storagePath, Current: by == "agent"},
			{Label: "Project", URL: storagePath + "?by=project", Current: by == "project"},
			{Label: "Device", URL: storagePath + "?by=device", Current: by == "device"},
		}
		data["Largest"] = largestSessions(kept)
	}
	if failure != "" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusConflict)
	}
	p.render(w, r, "storage", data)
}

func storageFigures(files, raw, stored int64, facts []*fact, places []storagePlace) []figure {
	recent := int64(0)
	for _, f := range facts {
		if nowFn().Sub(f.Start) <= storageRecent {
			recent += f.S.GetRawSize()
		}
	}
	taken := newFigure("Space taken", fileSize(stored), "not compressed")
	if stored < raw {
		taken.Note = "compressed from " + fileSize(raw)
	}
	out := []figure{newFigure("Files", formatPanelInt(files), "one per session"), taken}
	if len(facts) > 0 {
		out = append(out, newFigure("New in 30 days", fileSize(recent), "before compression"))
	}
	for _, p := range places {
		if p.Current && p.FreeBytes != nil {
			out = append(out, newFigure("Room left", fileSize(*p.FreeBytes), roomLasts(*p.FreeBytes, recent, raw, stored)))
		}
	}
	return out
}

// roomLasts says for how long the room lasts at the pace of the last 30 days.
func roomLasts(free, recent, raw, stored int64) string {
	if recent <= 0 || raw <= 0 {
		return "on this disk"
	}
	years := float64(free) / (float64(recent) * float64(stored) / float64(raw)) * storageRecent.Hours() / 24 / 365
	switch {
	case years >= 10:
		return "enough for over 10 years at this pace"
	case years >= 2:
		return fmt.Sprintf("enough for %.0f years at this pace", years)
	}
	return "enough for " + pluralize(int64(years*12), "month", "months") + " at this pace"
}

// storageGrowth adds up the size of the files over time, by the day their
// session began.
func storageGrowth(facts []*fact, by string, fam *families, names deviceNames) regionTrend {
	var series []fleetSeries
	add := func(name, class, link string, in []*fact) {
		series = append(series, fleetSeries{Name: name, Class: class, URL: link, Facts: in})
	}
	switch by {
	case "project":
		at := map[string]*place{}
		for _, f := range facts {
			at[f.Place.Slug] = f.Place
		}
		for _, g := range groupFacts(facts, func(f *fact) string { return f.Place.Slug }, strings.Compare) {
			add(at[g.Key].Name, fam.land(*at[g.Key]), at[g.Key].URL(), g.Facts)
		}
	case "device":
		for i, g := range groupFacts(facts, func(f *fact) string { return f.DeviceID }, names.compare) {
			add(names.of(g.Key), seriesClass(i), withQuery("/devices", url.Values{"device": {g.Key}}), g.Facts)
		}
	default:
		for _, g := range groupFacts(facts, func(f *fact) string { return f.Agent }, strings.Compare) {
			add(displayAgent(g.Key), agentColors.of(g.Key), withQuery("/sessions", url.Values{"agent": {g.Key}, "last": {"all"}}), g.Facts)
			series[len(series)-1].Mark = agentMark(g.Key)
		}
	}
	slices.SortStableFunc(series, func(a, b fleetSeries) int { return cmp.Compare(rawBytes(b.Facts), rawBytes(a.Facts)) })
	if len(series) > fleetSeriesLimit+1 {
		rest := fleetSeries{Name: pluralizeInt(len(series)-fleetSeriesLimit, "other", "others"), Class: fleetNeutralSeries}
		for _, s := range series[fleetSeriesLimit:] {
			rest.Facts = append(rest.Facts, s.Facts...)
		}
		series = append(series[:fleetSeriesLimit], rest)
	}

	first, last := localDay(facts[len(facts)-1].Start), localDay(nowFn())
	step := 1
	if days := int(last.Sub(first).Hours() / 24); days > weeklyBucketCutoverDays {
		step = 7
	}
	var ends []time.Time
	for day := last; ; day = addDays(day, -step) {
		ends = append(ends, addDays(day, 1))
		if !day.After(first) {
			break
		}
	}
	slices.Reverse(ends)
	labels := make([]string, len(ends))
	for i, end := range ends {
		labels[i] = addDays(end, -1).Format("01-02")
	}
	scale, unit := 1.0, "B"
	for _, next := range []string{"KB", "MB", "GB"} {
		if float64(rawBytes(facts))/scale < 2048 {
			break
		}
		scale, unit = scale*1024, next
	}
	out := regionTrend{Chart: charts.Spec{Type: "line", Labels: labels, Stacked: true, RegionFill: true, Height: fleetTrendHeight, ValueSuffix: " " + unit}}
	for _, s := range series {
		values := make([]float64, len(ends))
		for _, f := range s.Facts {
			at, _ := slices.BinarySearchFunc(ends, f.Start, func(end, t time.Time) int {
				if end.After(t) {
					return 1
				}
				return -1
			})
			if at < len(values) {
				values[at] += float64(f.S.GetRawSize()) / scale
			}
		}
		for i := 1; i < len(values); i++ {
			values[i] += values[i-1]
		}
		out.Chart.Datasets = append(out.Chart.Datasets, charts.Dataset{Name: s.Name, Values: values, Class: s.Class})
		out.Legend = append(out.Legend, legendRow{Name: s.Name, Mark: s.Mark, Class: s.Class, Value: fileSize(rawBytes(s.Facts)), URL: s.URL})
	}
	return out
}

func rawBytes(facts []*fact) (n int64) {
	for _, f := range facts {
		n += f.S.GetRawSize()
	}
	return n
}

func largestSessions(facts []*fact) []barRow {
	facts = slices.Clone(facts)
	slices.SortStableFunc(facts, func(a, b *fact) int { return cmp.Compare(b.S.GetRawSize(), a.S.GetRawSize()) })
	var out []barRow
	for _, f := range facts[:min(storageLargest, len(facts))] {
		title, _ := promptTitle(f.Prompt)
		out = append(out, barRow{
			Name: cmp.Or(title, "(no prompt)"), Title: cmp.Or(f.Prompt, "(no prompt)") + "\n" + commas(displayAgent(f.Agent), f.Place.Name, stamp(f.Start)),
			URL: withQuery("/sessions", url.Values{"session": {f.ID}, "last": {"all"}}), Value: fileSize(f.S.GetRawSize()), Percent: percentOf(f.S.GetRawSize(), facts[0].S.GetRawSize()),
		})
	}
	return out
}

// storageProblem is a file that is missing or damaged.
type storageProblem struct {
	Title, URL, Kind, Detail, Address, Found, Next string
}

func storageProblems(list []*prosav1.StorageProblem, held *sessionList, names deviceNames) []storageProblem {
	var out []storageProblem
	for _, one := range list {
		v := storageProblem{
			Title: one.SessionId, URL: withQuery("/sessions", url.Values{"session": {one.SessionId}, "last": {"all"}}), Detail: one.Detail, Address: one.Uri, Found: relativeTime(one.FoundAt.AsTime()),
			Kind: map[string]string{"missing": "Missing", "damaged": "Damaged", "unset": "Out of reach"}[one.Kind],
		}
		if f := held.ids[one.SessionId]; f != nil {
			title, _ := promptTitle(f.Prompt)
			v.Title = cmp.Or(title, "(no prompt)")
			v.Next = names.of(f.DeviceID) + " sends it again on its next sync, if it still has it."
		}
		out = append(out, v)
	}
	return out
}

// handleStorageAlert says on Home that the raw files need attention, or nothing.
func (p *Panel) handleStorageAlert(w http.ResponseWriter, r *http.Request) {
	resp, err := p.clients.Storage.GetStorage(r.Context(), connect.NewRequest(&prosav1.GetStorageRequest{}))
	if err != nil {
		slog.Warn("storage alert", "err", err)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	said := ""
	if n := resp.Msg.ProblemCount; n > 0 {
		said = pluralize(n, "raw file is", "raw files are") + " missing, damaged or out of reach."
	}
	for _, place := range resp.Msg.Places {
		if place.Trouble != nil && (place.Current || place.Files > 0) {
			said = place.Trouble.Say
		}
	}
	if resp.Msg.Trouble != nil {
		said = resp.Msg.Trouble.Say
	}
	p.render(w, r, "storage_alert", said)
}

// handleStorageJob answers the page that watches a job. A change of state redraws
// the page, because its controls change too.
func (p *Panel) handleStorageJob(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.URL.Query().Get("id"), 10, 64)
	resp, err := p.clients.Storage.GetStorageJob(r.Context(), connect.NewRequest(&prosav1.GetStorageJobRequest{Id: id}))
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	if resp.Msg.Job.State != r.URL.Query().Get("state") {
		w.Header().Set("HX-Refresh", "true")
		return
	}
	p.render(w, r, "storage_progress", newStorageJob(resp.Msg.Job, nil))
}

// handleStorageMove is the page that says what a move will do, and starts it.
func (p *Panel) handleStorageMove(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		p.storageDo(w, r, func(ctx context.Context) error {
			if r.FormValue("what") == "new" {
				_, err := p.clients.Storage.ChooseStoragePlace(ctx, connect.NewRequest(&prosav1.ChooseStoragePlaceRequest{Name: r.FormValue("to")}))
				return err
			}
			_, err := p.clients.Storage.StartStorageJob(ctx, connect.NewRequest(&prosav1.StartStorageJobRequest{Kind: "move", To: r.FormValue("to"), RemoveOld: r.FormValue("remove") != ""}))
			return err
		})
		return
	}
	to := r.URL.Query().Get("to")
	resp, err := p.clients.Storage.PlanStorageMove(r.Context(), connect.NewRequest(&prosav1.PlanStorageMoveRequest{To: to}))
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	plan := resp.Msg
	from := make([]storagePlace, 0, len(plan.From))
	for _, one := range plan.From {
		from = append(from, newStoragePlace(one))
	}
	need := "not compressed there"
	if plan.To.Packed {
		need = "about, because files are compressed there"
	}
	// Too little room for everything may be enough for what is still to come.
	tight := plan.Trouble != nil && plan.Trouble.Kind == "full" && plan.To.Trouble == nil
	p.render(w, r, "storage_move", map[string]any{
		"Title": "Move the files", "Nav": "settings", "CSRF": p.csrfFromRequest(r), "Plan": plan, "To": newStoragePlace(plan.To), "From": from, "Need": need, "Tight": tight,
	})
}

func (p *Panel) handleStorageTest(w http.ResponseWriter, r *http.Request) {
	resp, err := p.clients.Storage.TestStoragePlace(r.Context(), connect.NewRequest(&prosav1.TestStoragePlaceRequest{Name: r.FormValue("name")}))
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	type step struct {
		Name, Took string
		Trouble    *prosav1.StorageTrouble
	}
	var steps []step
	passed := true
	for _, s := range resp.Msg.Steps {
		steps = append(steps, step{s.Name, shortTime(s.Took.AsDuration()), s.Trouble})
		passed = passed && s.Trouble == nil
	}
	p.render(w, r, "storage_test", map[string]any{"Steps": steps, "Passed": passed})
}

func (p *Panel) handleStorageAccept(w http.ResponseWriter, r *http.Request) {
	p.storageDo(w, r, func(ctx context.Context) error {
		_, err := p.clients.Storage.AcceptStoragePlace(ctx, connect.NewRequest(&prosav1.AcceptStoragePlaceRequest{Name: r.FormValue("name")}))
		return err
	})
}

func (p *Panel) handleStorageCheck(w http.ResponseWriter, r *http.Request) {
	p.storageDo(w, r, func(ctx context.Context) error {
		_, err := p.clients.Storage.StartStorageJob(ctx, connect.NewRequest(&prosav1.StartStorageJobRequest{Kind: "check", Whole: r.FormValue("whole") != ""}))
		return err
	})
}

func (p *Panel) handleStorageClean(w http.ResponseWriter, r *http.Request) {
	p.storageDo(w, r, func(ctx context.Context) error {
		_, err := p.clients.Storage.StartStorageJob(ctx, connect.NewRequest(&prosav1.StartStorageJobRequest{Kind: "clean"}))
		return err
	})
}

func (p *Panel) handleStorageState(w http.ResponseWriter, r *http.Request) {
	p.storageDo(w, r, func(ctx context.Context) error {
		id, _ := strconv.ParseInt(r.FormValue("id"), 10, 64)
		_, err := p.clients.Storage.SetStorageJobState(ctx, connect.NewRequest(&prosav1.SetStorageJobStateRequest{Id: id, State: r.FormValue("state")}))
		return err
	})
}

// storageDo changes something and shows the page again, with the reason when it
// did not work.
func (p *Panel) storageDo(w http.ResponseWriter, r *http.Request, do func(context.Context) error) {
	if r.Method != http.MethodPost {
		http.Redirect(w, r, storagePath, http.StatusSeeOther)
		return
	}
	err := do(r.Context())
	var said *connect.Error
	switch {
	case err == nil:
		http.Redirect(w, r, storagePath, http.StatusSeeOther)
	case errors.As(err, &said) && (said.Code() == connect.CodeFailedPrecondition || said.Code() == connect.CodeNotFound):
		p.showStorage(w, r, said.Message())
	default:
		p.unavailable(w, r, err)
	}
}

// storageTrouble is what the server says about a raw file that it cannot read,
// or empty when err is about something else.
func storageTrouble(err error) string {
	var said *connect.Error
	if errors.As(err, &said) && connect.IsWireError(err) && said.Message() != "" && (said.Code() == connect.CodeUnavailable || said.Code() == connect.CodeDataLoss) {
		reason := said.Message()
		return strings.ToUpper(reason[:1]) + strings.TrimSuffix(reason[1:], ".") + "."
	}
	return ""
}
