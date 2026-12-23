package panel

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/i18n"
	"github.com/c3-oss/prosa/internal/panel/charts"
)

const (
	storagePath     = "/settings/storage"
	storageLargest  = 10
	storageRecent   = 30 * 24 * time.Hour
	storageJustDone = 10 * time.Minute

	storageExamples = `PROSA_STORAGE_DISK=file:///mnt/disk/prosa
PROSA_STORAGE_CLOUD=s3://my-bucket?endpoint=https://s3.example.com
PROSA_STORAGE_GOOGLE=gs://my-bucket
PROSA_STORAGE_AZURE=azblob://my-account/my-container
PROSA_STORAGE_NAS=sftp://prosa@nas.local/backup/prosa`
	storageComposeExamples = `PROSA_STORAGE_CLOUD: s3://my-bucket?endpoint=https://s3.example.com
PROSA_STORAGE_CLOUD_KEY: ${PROSA_STORAGE_CLOUD_KEY}
PROSA_STORAGE_CLOUD_SECRET: ${PROSA_STORAGE_CLOUD_SECRET}`
)

func settingsTabs(l *i18n.Locale, current string) []choice {
	return []choice{
		{Label: l.T("General // the first tab of Settings"), URL: "/settings", Current: current == "general"},
		{Label: l.T("Storage // where the raw files are"), URL: storagePath, Current: current == "storage"},
	}
}

// storageTrouble is what is wrong, in the language of the page.
type storageTrouble struct {
	Kind, Say, Fix string
	Said           string // the words of the server and of the place, in English
}

// troubleWords are what to say and what to do for each kind of trouble. The server says
// more in English, so an English page shows that instead.
var troubleWords = map[string][2]string{
	"unreachable": {i18n.Msg("The place does not answer."), i18n.Msg("Check that it is running and that the server can reach it.")},
	"denied":      {i18n.Msg("The place refuses what prosa asks for."), i18n.Msg("Check the user, the key and what they may do there.")},
	"expired":     {i18n.Msg("The key of this place has expired."), i18n.Msg("Give the server a new one and restart it.")},
	"gone":        {i18n.Msg("The folder or bucket is not there."), i18n.Msg("Check the address, and that the disk is mounted.")},
	"stranger":    {i18n.Msg("Something else is at this address."), i18n.Msg("Check that the address leads to the right place, and see what it answered.")},
	"unmarked":    {i18n.Msg("The place answers, but it does not look like the one that prosa used."), i18n.Msg("If it is on another disk, check that the disk is mounted. prosa writes nothing there until you say that this is the right place and that no other prosa uses it.")},
	"unclaimed":   {i18n.Msg("Two installations of prosa could start in this place at once."), i18n.Msg("Make sure that no other prosa uses it or starts in it now, and then accept it. Until then prosa writes nothing there.")},
	"full":        {i18n.Msg("There is not enough room."), i18n.Msg("Free some space, or move the files to a bigger place.")},
	"read-only":   {i18n.Msg("The place takes no changes now."), i18n.Msg("Check that prosa may write there. Disks also turn read-only when they fail.")},
	"unset":       {i18n.Msg("The place is not set up anymore."), i18n.Msg("Add it to the settings of the server again, as PROSA_STORAGE_OLD.")},
	"foreign":     {i18n.Msg("A file came there without prosa, so prosa does not delete it."), i18n.Msg("Delete it by hand.")},
	"unproven":    {i18n.Msg("prosa deletes nothing because of a file that it keeps over SFTP."), i18n.Msg("Move the files to another kind of place first.")},
	"other":       {i18n.Msg("The place answered with an error."), ""},
	"busy":        {i18n.Msg("Another job is running or paused."), i18n.Msg("Finish or stop it first.")},
	"ended":       {i18n.Msg("This job has already ended."), ""},
	"in-use":      {i18n.Msg("This place is in use, so there is nothing to accept."), ""},
	"unknown":     {i18n.Msg("There is no place with this name."), ""},
	"missing":     {i18n.Msg("No check has found it where it was stored."), ""},
	"damaged":     {i18n.Msg("Its content is not what the agent wrote."), ""},
	"unreadable":  {i18n.Msg("It could not be read, although its place answers."), ""},
}

func tellTrouble(l *i18n.Locale, t *prosav1.StorageTrouble) *storageTrouble {
	if t == nil {
		return nil
	}
	if l == i18n.English && t.Say != "" {
		return &storageTrouble{Kind: t.Kind, Say: t.Say, Fix: t.Fix, Said: t.Cause}
	}
	words, ok := troubleWords[t.Kind]
	if !ok {
		words = troubleWords["other"]
	}
	out := &storageTrouble{Kind: t.Kind, Say: l.T(words[0]), Said: strings.TrimSpace(strings.TrimSpace(t.Say+" "+t.Fix) + "\n" + t.Cause)}
	if words[1] != "" {
		out.Fix = l.T(words[1])
	}
	return out
}

// troubleOf is the trouble that an error of the server tells about, or nil.
func troubleOf(l *i18n.Locale, err error) *storageTrouble {
	var said *connect.Error
	if !errors.As(err, &said) || !connect.IsWireError(err) {
		return nil
	}
	for _, detail := range said.Details() {
		if value, e := detail.Value(); e == nil {
			if t, ok := value.(*prosav1.StorageTrouble); ok {
				if message := said.Message(); message != "" { // it also says what did not work
					t = &prosav1.StorageTrouble{Kind: t.Kind, Say: strings.ToUpper(message[:1]) + strings.TrimSuffix(message[1:], ".") + "."}
				}
				return tellTrouble(l, t)
			}
		}
	}
	return nil
}

// storagePlace is one place where raw files are.
type storagePlace struct {
	*prosav1.StoragePlace
	Kind, Where string
	Answer      string // "Answers in 3 ms."
	Size        string
	Free        string
	Wrong       *storageTrouble
	Set         bool // the settings of the server name it
}

func newStoragePlace(l *i18n.Locale, p *prosav1.StoragePlace) storagePlace {
	v := storagePlace{StoragePlace: p, Kind: serverName(l, p.Kind), Where: whereIs(l, p), Set: p.Name != "", Size: sizeOf(l, p), Wrong: tellTrouble(l, p.Trouble)}
	if p.Trouble == nil {
		v.Answer = l.T("Answers in {time}.", "time", shortTime(l, p.Latency.AsDuration()))
	}
	if p.FreeBytes != nil {
		v.Free = l.T("{size} free.", "size", l.Size(*p.FreeBytes))
	}
	return v
}

// whereIs names the folder or bucket as the server does, in the language of the page.
func whereIs(l *i18n.Locale, p *prosav1.StoragePlace) string {
	at, err := url.Parse(p.Address)
	if err != nil || p.Kind == "" {
		return p.Where
	}
	switch path := strings.Trim(at.Path, "/"); at.Scheme {
	case "s3", "gs":
		name := strings.TrimSuffix(at.Host+"/"+path, "/")
		if end, err := url.Parse(at.Query().Get("endpoint")); err == nil && end.Host != "" && p.Kind == "S3" {
			return l.T("bucket {name} at {host}", "name", name, "host", end.Host)
		}
		return l.T("bucket {name}", "name", name)
	case "azblob":
		return l.T("container {name} in {account}", "name", path, "account", at.Host)
	case "sftp":
		folder := "/" + path
		if home, ok := strings.CutPrefix(folder, "/~/"); ok {
			folder = home
		}
		return l.T("{folder} on {host}", "folder", folder, "host", at.Host)
	case "postgres":
		return l.T("the database of prosa")
	}
	return p.Where
}

// sizeOf says what a place holds.
func sizeOf(l *i18n.Locale, p *prosav1.StoragePlace) string {
	files, size := l.N(p.Files, "{n} file|{n} files"), l.Size(p.RawBytes)
	switch {
	case p.Files == 0:
		return l.T("No files.")
	case p.StoredBytes < p.RawBytes:
		return l.T("{files}, {size}, {stored} compressed.", "files", files, "size", size, "stored", l.Size(p.StoredBytes))
	}
	return l.T("{files}, {size}.", "files", files, "size", size)
}

func shortTime(l *i18n.Locale, d time.Duration) string {
	switch {
	case d < time.Millisecond:
		return l.T("less than {time}", "time", l.Int(1)+" ms")
	case d < time.Second:
		return l.Int(d.Milliseconds()) + " ms"
	case d < 10*time.Second:
		return l.Decimal(d.Seconds(), 1) + " s"
	}
	return l.Duration(d.Round(time.Second))
}

// storageJob is a job as the page tells it.
type storageJob struct {
	*prosav1.StorageJob
	Title, Progress, Left string
	Percent               float64
	StopAsk               string
	Waits                 *storageTrouble
}

func newStorageJob(l *i18n.Locale, j *prosav1.StorageJob, places []storagePlace) *storageJob {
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
		v.Title = l.T("Moving the files to {place}", "place", to)
		v.StopAsk = l.T("Stop the move? The files that are there already stay there, and so do new ones. The others stay where they are. You can start it again at any time.")
	case "check":
		v.Title = l.T("Checking that every file is there")
		if j.Whole {
			v.Title = l.T("Reading every file and comparing it with its hash")
		}
		v.StopAsk = l.T("Stop the check?")
	case "clean":
		v.Title = l.T("Removing the old copies")
		v.StopAsk = l.T("Stop removing the old copies? Those already removed are gone.")
	}
	if j.Note != "" {
		v.Waits = tellTrouble(l, &prosav1.StorageTrouble{Kind: j.NoteKind, Say: j.Note})
	}
	v.Progress = l.T("{done} of {files}, {size} of {total}", "done", l.Int(j.DoneFiles), "files", l.N(j.TotalFiles, "{n} file|{n} files"), "size", l.Size(j.DoneBytes), "total", l.Size(j.TotalBytes))
	v.Percent = percentOf(j.DoneFiles, j.TotalFiles)
	if j.TotalBytes > 0 {
		v.Percent = (v.Percent + percentOf(j.DoneBytes, j.TotalBytes)) / 2
	}
	v.Percent = min(v.Percent, 100)
	if busy := j.Busy.AsDuration(); j.State == "running" && j.Note == "" && v.Percent > 0 && busy > 2*time.Second {
		v.Left = timeLeft(l, time.Duration(float64(busy)*(100/v.Percent-1)))
	}
	return v
}

func timeLeft(l *i18n.Locale, d time.Duration) string {
	switch {
	case d < 10*time.Second:
		return l.T("A few seconds left")
	case d < time.Minute:
		return l.T("Less than a minute left")
	}
	return l.T("About {time} left", "time", l.Duration(d.Round(time.Minute)))
}

// outcome is what to say about a job that has ended.
func outcome(l *i18n.Locale, j *prosav1.StorageJob) string {
	var out []string
	stopped := j.State == "stopped"
	switch j.Kind {
	case "move":
		if stopped {
			return l.N(j.DoneFiles, "The move was stopped after {n} file.|The move was stopped after {n} files.")
		}
		out = append(out, l.N(j.DoneFiles, "{n} file moved.|{n} files moved."))
		if j.FailedFiles > 0 {
			out = append(out, l.N(j.FailedFiles, "{n} file could not be read, see below.|{n} files could not be read, see below."))
		}
		switch {
		case j.KeptFiles > 0:
			out = append(out, l.N(j.KeptFiles, "{n} old copy is still there, see below.|{n} old copies are still there, see below."))
		case j.RemoveOld:
			out = append(out, l.T("The old copies are removed."))
		case j.FailedFiles == 0:
			out = append(out, l.T("Each one was read back and compared with its hash."))
		}
	case "clean":
		switch {
		case stopped:
			return l.N(j.DoneFiles, "Stopped after {n} file.|Stopped after {n} files.")
		case j.FailedFiles+j.KeptFiles == 0:
			return l.T("The old copies are removed.")
		}
		out = append(out, l.N(j.FailedFiles+j.KeptFiles, "{n} old copy stays.|{n} old copies stay."),
			l.T("Its place is not set up or does not let prosa delete it, the file came there without prosa, or the one that replaced it is not well. A check of the files repairs that last kind."))
	default:
		if stopped {
			return l.N(j.DoneFiles, "The check was stopped after {n} file.|The check was stopped after {n} files.")
		}
		out = append(out, l.N(j.DoneFiles, "Checked {n} file.|Checked {n} files."))
		switch {
		case j.FailedFiles > 0:
			out = append(out, l.N(j.FailedFiles, "{n} file is missing, damaged or out of reach.|{n} files are missing, damaged or out of reach."))
		case j.Whole:
			out = append(out, l.T("Each one is there and whole."))
		default:
			out = append(out, l.T("Each one is there with its right size."))
		}
		if j.FixedFiles > 0 {
			out = append(out, l.N(j.FixedFiles, "{n} file was repaired from an old copy.|{n} files were repaired from an old copy."))
		}
	}
	return strings.Join(out, " ")
}

func (p *Panel) handleStorage(w http.ResponseWriter, r *http.Request) {
	p.showStorage(w, r, nil)
}

func (p *Panel) showStorage(w http.ResponseWriter, r *http.Request, failure *storageTrouble) {
	l := langOf(r)
	resp, err := p.clients.Storage.GetStorage(r.Context(), connect.NewRequest(&prosav1.GetStorageRequest{}))
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	msg := resp.Msg
	places := make([]storagePlace, 0, len(msg.Places))
	var files, raw, stored int64
	for _, place := range msg.Places {
		places = append(places, newStoragePlace(l, place))
		files, raw, stored = files+place.Files, raw+place.RawBytes, stored+place.StoredBytes
	}
	data := map[string]any{
		"Title": l.T("Storage // where the raw files are"), "Nav": "settings", "CSRF": p.csrfFromRequest(r), "Tabs": settingsTabs(l, "storage"), "Failure": failure,
		"Trouble": tellTrouble(l, msg.Trouble), "Places": places, "Files": files, "Job": newStorageJob(l, msg.Job, places),
		"OldCopies": msg.OldCopies, "OldStay": msg.OldCopiesStaying, "OldGo": msg.OldCopies - msg.OldCopiesStaying, "OldBytes": msg.OldCopyBytes, "ProblemCount": msg.ProblemCount,
		"Examples": storageExamples, "ComposeExamples": storageComposeExamples,
		"Choices": len(slices.DeleteFunc(slices.Clone(places), func(p storagePlace) bool { return !p.Set })) > 1,
	}
	for _, j := range []*prosav1.StorageJob{msg.LastMove, msg.LastCheck, msg.LastClean} {
		if msg.Job == nil && j != nil && nowFn().Sub(j.FinishedAt.AsTime()) < storageJustDone && failure == nil {
			if at, ok := data["ended"].(time.Time); !ok || j.FinishedAt.AsTime().After(at) {
				data["ended"], data["Outcome"], data["OutcomeBad"] = j.FinishedAt.AsTime(), outcome(l, j), j.FailedFiles+j.KeptFiles > 0
			}
		}
	}
	if j := msg.LastCheck; j != nil {
		data["Checked"], data["CheckedAt"], data["CheckSaid"] = relativeTime(l, j.FinishedAt.AsTime()), stamp(l, j.FinishedAt.AsTime()), outcome(l, j)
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
	data["Problems"] = storageProblems(l, msg.Problems, held, names)
	data["Figures"] = storageFigures(l, files, raw, stored, kept, places)
	if len(kept) > 0 {
		_, regions := sumPlaces(kept, measureSessions)
		fam := p.familiesFor(r, regionNames(regions))
		by := cmp.Or(r.URL.Query().Get("by"), "agent")
		data["Growth"], data["GrowthBy"] = storageGrowth(l, kept, by, fam, names), []choice{
			{Label: l.T("Agent"), URL: storagePath, Current: by == "agent"},
			{Label: l.T("Project"), URL: storagePath + "?by=project", Current: by == "project"},
			{Label: l.T("Device"), URL: storagePath + "?by=device", Current: by == "device"},
		}
		data["Largest"] = largestSessions(l, kept)
	}
	if failure != nil {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusConflict)
	}
	p.render(w, r, "storage", data)
}

func storageFigures(l *i18n.Locale, files, raw, stored int64, facts []*fact, places []storagePlace) []figure {
	recent := int64(0)
	for _, f := range facts {
		if nowFn().Sub(f.Start) <= storageRecent {
			recent += f.S.GetRawSize()
		}
	}
	taken := newFigure(l.T("Space taken"), l.Size(stored), l.T("not compressed"))
	if stored < raw {
		taken.Note = l.T("compressed from {size}", "size", l.Size(raw))
	}
	out := []figure{newFigure(l.T("Files"), l.Int(files), l.T("one per session")), taken}
	if len(facts) > 0 {
		out = append(out, newFigure(l.T("New in 30 days"), l.Size(recent), l.T("before compression")))
	}
	for _, p := range places {
		if p.Current && p.FreeBytes != nil {
			out = append(out, newFigure(l.T("Room left"), l.Size(*p.FreeBytes), roomLasts(l, *p.FreeBytes, recent, raw, stored)))
		}
	}
	return out
}

// roomLasts says for how long the room lasts at the pace of the last 30 days.
func roomLasts(l *i18n.Locale, free, recent, raw, stored int64) string {
	if recent <= 0 || raw <= 0 {
		return l.T("on this disk")
	}
	years := float64(free) / (float64(recent) * float64(stored) / float64(raw)) * storageRecent.Hours() / 24 / 365
	switch {
	case years >= 10:
		return l.T("enough for over 10 years at this pace")
	case years >= 2:
		return l.N(int64(math.Round(years)), "enough for {n} year at this pace|enough for {n} years at this pace")
	case years < 1.0/12:
		return l.T("enough for less than a month at this pace")
	}
	return l.N(int64(years*12), "enough for {n} month at this pace|enough for {n} months at this pace")
}

// storageGrowth adds up the size of the files over time, by the day their
// session began.
func storageGrowth(l *i18n.Locale, facts []*fact, by string, fam *families, names deviceNames) regionTrend {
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
		for _, g := range groupFacts(facts, func(f *fact) string { return f.Place.Slug }, func(a, b string) int { return cmp.Or(l.Compare(at[a].label(l), at[b].label(l)), strings.Compare(a, b)) }) {
			add(at[g.Key].label(l), fam.land(*at[g.Key]), at[g.Key].URL(), g.Facts)
		}
	case "device":
		for i, g := range groupFacts(facts, func(f *fact) string { return f.DeviceID }, names.byName(l)) {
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
		rest := fleetSeries{Name: l.N(len(series)-fleetSeriesLimit, "{n} other|{n} others // projects, devices or agents"), Class: fleetNeutralSeries}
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
		labels[i] = l.Format(addDays(end, -1), l.Dates.Day)
	}
	scale, unit := 1.0, charts.Bytes
	for _, next := range []charts.Unit{charts.Kilobytes, charts.Megabytes, charts.Gigabytes} {
		if float64(rawBytes(facts))/scale < 2048 {
			break
		}
		scale, unit = scale*1024, next
	}
	out := regionTrend{Chart: charts.Spec{Type: "line", Lang: l, Labels: labels, Stacked: true, RegionFill: true, Height: fleetTrendHeight, Unit: unit}}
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
		out.Legend = append(out.Legend, legendRow{Name: s.Name, Mark: s.Mark, Class: s.Class, Value: l.Size(rawBytes(s.Facts)), URL: s.URL})
	}
	return out
}

func rawBytes(facts []*fact) (n int64) {
	for _, f := range facts {
		n += f.S.GetRawSize()
	}
	return n
}

func largestSessions(l *i18n.Locale, facts []*fact) []barRow {
	facts = slices.Clone(facts)
	slices.SortStableFunc(facts, func(a, b *fact) int { return cmp.Compare(b.S.GetRawSize(), a.S.GetRawSize()) })
	var out []barRow
	for _, f := range facts[:min(storageLargest, len(facts))] {
		title, _ := promptTitle(l, f.Prompt)
		out = append(out, barRow{
			Name: title, Title: cmp.Or(f.Prompt, title) + "\n" + commas(displayAgent(f.Agent), f.Place.label(l), stamp(l, f.Start)),
			URL: withQuery("/sessions", url.Values{"session": {f.ID}, "last": {"all"}}), Value: l.Size(f.S.GetRawSize()), Percent: percentOf(f.S.GetRawSize(), facts[0].S.GetRawSize()),
		})
	}
	return out
}

// storageProblem is a file that is missing or damaged.
type storageProblem struct {
	Title, URL, Kind, Detail, Address, Next string
}

func storageProblems(l *i18n.Locale, list []*prosav1.StorageProblem, held *sessionList, names deviceNames) []storageProblem {
	kinds := map[string]string{"missing": l.T("Missing // a raw file"), "damaged": l.T("Damaged // a raw file"), "unreadable": l.T("Unreadable // a raw file"), "unset": l.T("Out of reach // a raw file")}
	var out []storageProblem
	for _, one := range list {
		v := storageProblem{
			Title: one.SessionId, URL: withQuery("/sessions", url.Values{"session": {one.SessionId}, "last": {"all"}}), Address: one.Uri,
			Kind: kinds[one.Kind], Detail: tellTrouble(l, &prosav1.StorageTrouble{Kind: one.Kind, Say: one.Detail}).Say,
		}
		if f := held.ids[one.SessionId]; f != nil {
			v.Title, _ = promptTitle(l, f.Prompt)
			v.Next = l.T("{device} sends it again on its next sync, if it still has it.", "device", names.of(f.DeviceID))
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
	l, said := langOf(r), ""
	if n := resp.Msg.ProblemCount; n > 0 {
		said = l.N(n, "{n} raw file is missing, damaged or out of reach.|{n} raw files are missing, damaged or out of reach.")
	}
	for _, place := range resp.Msg.Places {
		if place.Trouble != nil && (place.Current || place.Files > 0) {
			said = tellTrouble(l, place.Trouble).Say
			if l != i18n.English { // these words do not name the place
				said = whereIs(l, place) + ": " + said
			}
		}
	}
	if resp.Msg.Trouble != nil {
		said = tellTrouble(l, resp.Msg.Trouble).Say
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
	p.render(w, r, "storage_progress", newStorageJob(langOf(r), resp.Msg.Job, nil))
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
	l, plan := langOf(r), resp.Msg
	from := make([]storagePlace, 0, len(plan.From))
	for _, one := range plan.From {
		from = append(from, newStoragePlace(l, one))
	}
	need := l.T("not compressed there")
	if plan.To.Packed {
		need = l.T("about, because files are compressed there")
	}
	// Too little room for everything may be enough for what is still to come.
	tight := plan.Trouble != nil && plan.Trouble.Kind == "full" && plan.To.Trouble == nil
	p.render(w, r, "storage_move", map[string]any{
		"Title": l.T("Move the files"), "Nav": "settings", "CSRF": p.csrfFromRequest(r), "Plan": plan, "Why": tellTrouble(l, plan.Trouble), "To": newStoragePlace(l, plan.To), "From": from, "Need": need, "Tight": tight,
	})
}

func (p *Panel) handleStorageTest(w http.ResponseWriter, r *http.Request) {
	resp, err := p.clients.Storage.TestStoragePlace(r.Context(), connect.NewRequest(&prosav1.TestStoragePlaceRequest{Name: r.FormValue("name")}))
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	l := langOf(r)
	type step struct {
		Name, Took string
		Trouble    *storageTrouble
	}
	var steps []step
	passed := true
	for _, s := range resp.Msg.Steps {
		steps = append(steps, step{serverName(l, s.Name), shortTime(l, s.Took.AsDuration()), tellTrouble(l, s.Trouble)})
		passed = passed && s.Trouble == nil
	}
	p.render(w, r, "storage_test", map[string]any{"Steps": steps, "Passed": passed})
}

// serverNames are names that the server sends in English.
var serverNames = map[string]string{
	"Folder":       i18n.Msg("Folder // where the raw files are"),
	"Find it":      i18n.Msg("Find it"),
	"Write 1 MB":   i18n.Msg("Write 1 MB"),
	"Read it back": i18n.Msg("Read it back"),
	"Read a part":  i18n.Msg("Read a part"),
	"Remove it":    i18n.Msg("Remove it"),
}

func serverName(l *i18n.Locale, name string) string {
	if msg, ok := serverNames[name]; ok {
		return l.T(msg)
	}
	return name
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
	trouble := troubleOf(langOf(r), err)
	switch {
	case err == nil:
		http.Redirect(w, r, storagePath, http.StatusSeeOther)
	case trouble != nil:
		p.showStorage(w, r, trouble)
	default:
		p.unavailable(w, r, err)
	}
}
