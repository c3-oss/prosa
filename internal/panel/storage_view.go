package panel

import (
	"cmp"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/i18n"
)

// troubleWords are what is wrong with a storage, what to do, and how that helps.
type troubleWords struct{ Wrong, Do, How string }

var storageTroubles = map[string]troubleWords{
	"unreachable": {i18n.Msg("The storage does not answer"), i18n.Msg("Check that it is running"), i18n.Msg("The prosa server has to reach it over the network.")},
	"denied":      {i18n.Msg("The storage refuses prosa"), i18n.Msg("Check its key"), i18n.Msg("prosa has to read, write, delete and list files there.")},
	"expired":     {i18n.Msg("The key of the storage has expired"), i18n.Msg("Give the server a new key"), i18n.Msg("Change it in the settings of the server, and restart the server.")},
	"gone":        {i18n.Msg("prosa cannot find its storage"), i18n.Msg("Check that it is still there"), i18n.Msg("A disk may not be mounted, or a bucket may have been deleted.")},
	"stranger":    {i18n.Msg("Something else answers at the address of the storage"), i18n.Msg("Check the address"), i18n.Msg("It is in the settings of the server.")},
	"unmarked":    {i18n.Msg("prosa cannot find its files"), i18n.Msg("Check the address"), i18n.Msg("The storage answers, but it does not look like the one that prosa used.")},
	"unclaimed":   {i18n.Msg("The storage waits for your OK"), i18n.Msg("Make sure that no other prosa uses it"), i18n.Msg("prosa writes nothing there until you accept it.")},
	"full":        {i18n.Msg("The storage is full"), i18n.Msg("Free some space"), i18n.Msg("Or change to a bigger storage.")},
	"read-only":   {i18n.Msg("The storage takes no changes"), i18n.Msg("Check that prosa may write there"), i18n.Msg("A disk also turns read-only when it fails.")},
	"unset":       {i18n.Msg("Some files are in a storage that is not set up anymore"), i18n.Msg("Set it up again"), i18n.Msg("Add its address to the settings of the server as PROSA_STORAGE_OLD, and restart the server.")},
	"other":       {i18n.Msg("The storage does not work"), i18n.Msg("See what it answered"), ""},

	"missing":    {i18n.Msg("The original file is missing"), "", ""},
	"damaged":    {i18n.Msg("The original file is damaged"), "", ""},
	"unreadable": {i18n.Msg("The original file cannot be read"), "", ""},

	"busy":    {i18n.Msg("Something else is running"), i18n.Msg("Wait for it, or stop it"), ""},
	"early":   {i18n.Msg("A device may still send these files"), i18n.Msg("Run prosa sync there first, and come back an hour later"), ""},
	"ended":   {i18n.Msg("This has already ended"), "", ""},
	"in-use":  {i18n.Msg("This storage is in use already"), "", ""},
	"unknown": {i18n.Msg("There is no storage with this name"), "", ""},
}

func wordsFor(kind string) troubleWords {
	if words, ok := storageTroubles[kind]; ok {
		return words
	}
	return storageTroubles["other"]
}

// told is what the server and the storage said, in English.
func told(t *prosav1.StorageTrouble) string {
	return strings.TrimSpace(strings.TrimSpace(t.GetSay()+" "+t.GetFix()) + "\n" + t.GetCause())
}

// troubleOf is the trouble that an error of the server tells about, or nil.
func troubleOf(err error) *prosav1.StorageTrouble {
	var said *connect.Error
	if !errors.As(err, &said) || !connect.IsWireError(err) {
		return nil
	}
	for _, detail := range said.Details() {
		if value, e := detail.Value(); e == nil {
			if t, ok := value.(*prosav1.StorageTrouble); ok {
				return t
			}
		}
	}
	return nil
}

// notDone says why something was refused.
func notDone(l *i18n.Locale, t *prosav1.StorageTrouble) trouble {
	words := wordsFor(t.Kind)
	text := l.T(words.Wrong) + "."
	if words.Do != "" {
		text += " " + l.T(words.Do) + "."
	}
	return trouble{Text: text, Reason: told(t)}
}

// storageLocation is where files are, or can go.
type storageLocation struct {
	*prosav1.StoragePlace
	Title, Where, Icon string
	Set                bool // the settings of the server name it
	Note               string
}

func newLocation(l *i18n.Locale, p *prosav1.StoragePlace) storageLocation {
	v := storageLocation{StoragePlace: p, Title: p.Kind, Where: whereIs(l, p), Icon: "cloud", Set: p.Name != ""}
	switch p.Kind {
	case "Folder":
		v.Title, v.Icon = l.T("Folder on this server"), "folder"
	case "Postgres":
		v.Title, v.Icon, v.Where = l.T("prosa's database"), "disk", l.T("Postgres, with everything else")
	case "":
		v.Title, v.Icon = l.T("A storage that is not set up anymore"), "disk"
	}
	return v
}

// to and in name a location inside a sentence.
func (v storageLocation) to(l *i18n.Locale) string {
	switch v.Kind {
	case "Folder":
		return l.T("to the folder {path} // files go there", "path", v.StoragePlace.Where)
	case "Postgres":
		return l.T("to prosa's database // files go there")
	case "S3":
		return l.T("to the {bucket} // files go there", "bucket", v.Where)
	}
	return l.T("to {cloud} // files go there", "cloud", v.Title)
}

func (v storageLocation) in(l *i18n.Locale) string {
	switch v.Kind {
	case "Folder":
		return l.T("in the folder {path} // files are there", "path", v.StoragePlace.Where)
	case "Postgres":
		return l.T("in prosa's database // files are there")
	case "S3":
		return l.T("in the {bucket} // files are there", "bucket", v.Where)
	}
	return l.T("in {cloud} // files are there", "cloud", v.Title)
}

// whereIs names the folder or bucket as the server does, in the language of the page.
func whereIs(l *i18n.Locale, p *prosav1.StoragePlace) string {
	at, err := url.Parse(p.Address)
	if err != nil || p.Kind == "" {
		return cmp.Or(p.Where, p.Address)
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
	}
	return p.Where
}

// storageJob is a move, a check or a removal that has not ended.
type storageJob struct {
	*prosav1.StorageJob
	Files, Left string
	Percent     float64
	Waits       string // for what, in a sentence
	Reason      string
	StopAsk     string
}

func newStorageJob(l *i18n.Locale, j *prosav1.StorageJob) *storageJob {
	if j == nil {
		return nil
	}
	v := &storageJob{StorageJob: j, Files: l.N(j.TotalFiles, "{done} of {n} file|{done} of {n} files", "done", l.Int(min(j.DoneFiles, j.TotalFiles)))}
	switch j.Kind {
	case "move":
		v.StopAsk = l.T("Stop the move? The files that have moved stay there, and so do new ones. The others stay where they are, and you can move them later.")
	case "check":
		v.StopAsk = l.T("Stop the check?")
	case "clean":
		v.StopAsk = l.T("Stop deleting? The old copies that are gone stay gone.")
	}
	v.Percent = percentOf(j.DoneFiles, j.TotalFiles)
	if j.TotalBytes > 0 {
		v.Percent = (v.Percent + percentOf(j.DoneBytes, j.TotalBytes)) / 2
	}
	v.Percent = min(v.Percent, 100)
	busy := j.Busy.AsDuration()
	switch {
	case j.State == "paused":
		v.Left = l.T("Paused // a move or a check")
	case j.Note != "":
		v.Left = l.T("Waiting // a move or a check")
	case v.Percent > 0 && busy > 2*time.Second:
		v.Left = timeLeft(l, time.Duration(float64(busy)*(100/v.Percent-1)))
	}
	if j.Note != "" {
		words := wordsFor(j.NoteKind)
		v.Waits, v.Reason = l.T(words.Wrong)+".", j.Note
		if words.Do != "" {
			v.Waits += " " + l.T(words.Do) + "."
		}
		if j.State == "running" {
			v.Waits += " " + l.T("It goes on by itself after that.")
		}
	}
	return v
}

func timeLeft(l *i18n.Locale, d time.Duration) string {
	switch {
	case d < time.Minute:
		return l.T("Less than a minute left")
	case d < 90*time.Minute:
		return l.N(int64(d.Round(time.Minute)/time.Minute), "About {n} minute left|About {n} minutes left")
	}
	return l.N(int64(d.Round(time.Hour)/time.Hour), "About {n} hour left|About {n} hours left")
}

// roomFor writes for how long there is room.
func roomFor(l *i18n.Locale, days int64) string {
	switch {
	case days >= 3650:
		return l.T("over 10 years // how long there is room")
	case days >= 730:
		return l.N(days/365, "{n} year|{n} years // how long there is room")
	case days >= 60:
		return l.N(days/30, "{n} month|{n} months // how long there is room")
	case days >= 14:
		return l.N(days/7, "{n} week|{n} weeks // how long there is room")
	}
	return l.N(max(days, 1), "{n} day|{n} days // how long there is room")
}

// storageState is the one thing to know now.
type storageState struct {
	Kind, Tone, Icon string
	Title, Text      string
	Do               *storageStep
	Reason           string
}

// storageStep is what a person can do about it.
type storageStep struct {
	Title, Text, Command string
	Accept, Button, Ask  string // the name of a place to accept, and the question before it
}

type storageView struct {
	l     *i18n.Locale
	now   *prosav1.GetStorageResponse
	names deviceNames
	held  *sessionList // may be nil

	Files int64 // without the lost ones
}

func newStorageView(l *i18n.Locale, now *prosav1.GetStorageResponse) *storageView {
	v := &storageView{l: l, now: now}
	for _, p := range now.Places {
		v.Files += p.Files
	}
	v.Files -= now.LossCount
	return v
}

func (v *storageView) current() *prosav1.StoragePlace {
	for _, p := range v.now.Places {
		if p.Current {
			return p
		}
	}
	return nil
}

func (v *storageView) moving() bool { return v.now.Job.GetKind() == "move" }

// state picks the most important thing. What needs a person comes first.
func (v *storageView) state() storageState {
	for _, find := range []func() *storageState{v.away, v.bad, v.move, v.low} {
		if s := find(); s != nil {
			return *s
		}
	}
	return v.well()
}

func (v *storageView) away() *storageState {
	l := v.l
	var at *prosav1.StoragePlace
	for _, p := range v.now.Places {
		if p.Trouble != nil && (p.Current || (p.Files > p.BadFiles && at == nil)) {
			at = p
		}
	}
	if at == nil {
		if v.now.Trouble == nil {
			return nil
		}
		at = &prosav1.StoragePlace{Current: true, Trouble: v.now.Trouble}
	}
	words, kind := wordsFor(at.Trouble.Kind), at.Trouble.Kind
	s := &storageState{Kind: "away", Tone: "bad", Icon: "alert", Title: l.T(words.Wrong), Reason: told(at.Trouble)}
	s.Do = &storageStep{Title: l.T(words.Do)}
	if words.How != "" {
		s.Do.Text = l.T(words.How)
	}
	if at.Current {
		s.Text = l.T("New sessions wait on their devices until this is solved.")
	} else {
		s.Text = l.N(at.Files, "{n} file is {there}. New ones are not affected.|{n} files are {there}. New ones are not affected.", "there", newLocation(l, at).in(l))
	}
	switch {
	case kind == "unset" && !at.Current:
		s.Title = l.N(at.Files, "{n} file is in a storage that is not set up anymore|{n} files are in a storage that is not set up anymore")
		s.Text = l.T("New ones are not affected. // raw files")
	case kind == "unmarked" && at.Kind == "Folder":
		s.Text = l.T("The folder answers, but the files are not there. The disk may not be mounted.")
		s.Do = &storageStep{Title: l.T("Mount the disk again"), Text: l.T("This page notices by itself. Until then new sessions wait on their devices.")}
		s.Do.Accept, s.Do.Button = at.Name, l.T("Use this folder anyway")
	case kind == "unmarked":
		s.Do.Accept, s.Do.Button = at.Name, l.T("Use this storage anyway")
	case kind == "unclaimed":
		s.Do.Accept, s.Do.Button = at.Name, l.T("Use this storage")
	}
	s.Do.Ask = acceptAsk(l, kind)
	return s
}

func acceptAsk(l *i18n.Locale, kind string) string {
	if kind == "unclaimed" {
		return l.T("Is this storage only for this prosa? If another one starts in it at the same moment, one of the two loses track of its files.")
	}
	return l.T("Is this the right storage, and does no other prosa use it? prosa then reads every file there, and asks the devices for what is missing.")
}

func (v *storageView) bad() *storageState {
	l, n := v.l, v.now.ProblemCount
	if n == 0 {
		return nil
	}
	s := &storageState{
		Kind: "bad", Tone: "bad", Icon: "alert",
		Title: l.N(n, "{n} of {files} files is damaged or missing|{n} of {files} files are damaged or missing", "files", l.Int(v.Files)),
		Text:  l.T("You can still read these sessions. Only the original files are affected."),
	}
	if v.Files == 1 {
		s.Title = l.T("The only file is damaged or missing")
	}
	switch {
	case v.only("unset"):
		words := storageTroubles["unset"]
		s.Title, s.Do = l.T(words.Wrong), &storageStep{Title: l.T(words.Do), Text: l.T(words.How)}
	case v.only("unreadable"):
		s.Title = l.N(n, "{n} of {files} files cannot be read|{n} of {files} files cannot be read", "files", l.Int(v.Files))
		s.Do = &storageStep{Title: l.T("Check the permissions of these files"), Text: l.T("The storage has them, but does not let prosa read them. Their devices also send them again with prosa sync.")}
	}
	return s
}

func (v *storageView) only(kind string) bool {
	return !slices.ContainsFunc(v.now.Problems, func(p *prosav1.StorageProblem) bool { return p.Kind != kind })
}

func (v *storageView) move() *storageState {
	if !v.moving() {
		return nil
	}
	l := v.l
	s := &storageState{Kind: "move", Icon: "arrow", Title: l.T("Moving your files"), Text: l.T("You can leave this page and keep using prosa.")}
	if v.now.Job.State == "paused" {
		s.Title, s.Text = l.T("The move is paused"), l.T("Every file is in one of the two storages. prosa needs both until the move is over.")
		return s
	}
	for _, p := range v.now.Places {
		if p.Name != "" && p.Name == v.now.Job.Place {
			s.Title = l.T("Moving your files {to}", "to", newLocation(l, p).to(l))
		}
	}
	return s
}

func (v *storageView) low() *storageState {
	l, at := v.l, v.current()
	if !v.now.RoomLow || at == nil || at.FreeBytes == nil {
		return nil
	}
	s := &storageState{Kind: "low", Tone: "warn", Icon: "alert", Title: l.T("The storage is almost full"), Text: l.T("{size} free.", "size", l.Size(*at.FreeBytes))}
	if v.now.RoomDays != nil {
		s.Text = l.T("{size} free, enough for about {time}.", "size", l.Size(*at.FreeBytes), "time", roomFor(l, *v.now.RoomDays))
	}
	s.Text += " " + l.T("Free some space on the disk, or change to a bigger storage.")
	return s
}

// looked is the newest check, or the newest move when that read every file.
func (v *storageView) looked() *prosav1.StorageJob {
	var newest *prosav1.StorageJob
	for _, j := range append(slices.Clone(v.now.Checks), v.now.LastMove) {
		if j.GetState() != "done" || j.MissedFiles > 0 || (j.Kind == "move" && j.UnreadFiles > 0) {
			continue
		}
		if newest == nil || j.FinishedAt.AsTime().After(newest.FinishedAt.AsTime()) {
			newest = j
		}
	}
	return newest
}

func (v *storageView) well() storageState {
	l := v.l
	if v.Files <= 0 {
		return storageState{
			Kind: "empty", Icon: "disk", Title: l.T("No files yet"), Text: l.T("prosa keeps the original of every session here."),
			Do: &storageStep{Title: l.T("Send the first ones"), Text: l.T("Run this on a device that has prosa."), Command: "prosa sync"},
		}
	}
	files, last := v.intact()
	s := storageState{Kind: "well", Tone: "good", Icon: "check", Title: files}
	switch {
	case last == nil:
		s.Kind, s.Tone, s.Icon = "stored", "", "disk"
		s.Text = l.T("prosa has not checked them yet.")
	case last.Kind == "move" && nowFn().Sub(last.FinishedAt.AsTime()) < storageJustMoved && v.current() != nil:
		s.Kind = "moved"
		s.Title = l.N(v.Files, "Your file is now {there}|All {n} files are now {there}", "there", newLocation(l, v.current()).in(l))
		s.Text = l.T("Each one was read back and compared with the original.")
	default:
		s.Text = v.since(last)
	}
	return s
}

// intact says what the last check allows to say, and which one that was.
func (v *storageView) intact() (string, *prosav1.StorageJob) {
	l, last := v.l, v.looked()
	switch {
	case last == nil:
		return l.N(v.Files, "{n} file is stored|{n} files are stored"), nil
	case last.UnreadFiles > 0:
		return l.N(v.Files, "Your file is there|All {n} files are there"), last
	}
	return l.N(v.Files, "Your file is intact|All {n} files are intact"), last
}

func (v *storageView) since(last *prosav1.StorageJob) string {
	ago := relativeTime(v.l, last.FinishedAt.AsTime())
	if v.now.NewerFiles {
		return v.l.T("Checked {ago}, and newer ones when they arrived.", "ago", ago)
	}
	return v.l.T("Checked {ago}.", "ago", ago)
}

// facts are what does not change much. When the storage is almost full, that says how much
// is free, and the state of the files is a line here.
func (v *storageView) facts(low bool) (out []valueRow) {
	l := v.l
	at := v.locations()
	for i, one := range at {
		row := valueRow{Name: l.T("Location // of the raw files"), Value: one.Title, Note: commas(one.Where, one.Note)}
		if i > 0 {
			row.Name = l.T("Also in // where other raw files are")
			if v.now.Job == nil && at[0].Current && at[0].Set {
				row.Action, row.URL = l.T("Move the rest // of the files"), withQuery(storagePath+"/change", url.Values{"to": {at[0].Name}})
			}
		}
		out = append(out, row)
	}
	if files, last := v.intact(); !low {
		out = append(out, v.space())
	} else if last != nil {
		out = append(out, valueRow{Name: l.T("Files"), Value: files, Note: v.since(last)})
	}
	if v.now.Job.GetKind() == "check" {
		return out // it is drawn as it goes on
	}
	checks := valueRow{Name: l.T("Checks // of the raw files"), Value: l.T("Only when you ask // the checks"), Note: nextCheck(l, v.now.Routine), Action: l.T("See checks"), URL: storagePath + "/checks"}
	switch v.now.Routine.GetEvery() {
	case "week":
		checks.Value = l.T("Every week")
	case "month":
		checks.Value = l.T("Every month")
	}
	return append(out, checks)
}

func (v *storageView) space() valueRow {
	l := v.l
	var used int64
	for _, p := range v.now.Places {
		used += p.StoredBytes
	}
	out := valueRow{Name: l.T("Space // on a disk"), Value: l.T("{size} used", "size", l.Size(used))}
	if at := v.current(); at != nil && at.FreeBytes != nil {
		out.Value = l.T("{size} used, {free} free", "size", l.Size(used), "free", l.Size(*at.FreeBytes))
		if v.now.RoomDays != nil {
			out.Note = l.T("Enough for {time} at this pace", "time", roomFor(l, *v.now.RoomDays))
		}
	}
	return out
}

func nextCheck(l *i18n.Locale, r *prosav1.StorageRoutine) string {
	if r.GetNext() == nil {
		return ""
	}
	next := r.Next.AsTime().In(time.Local)
	switch in := next.Sub(nowFn()); {
	case in <= 0:
		return l.T("The next one starts soon // a check")
	case in < 90*time.Minute:
		return l.T("The next one starts within the hour // a check")
	}
	return l.T("Next on {day} // a check", "day", longDay(l, next.Format(time.DateOnly)))
}

// locations are the ones with files, and where new files go, which is the first.
func (v *storageView) locations() []storageLocation {
	l := v.l
	var out []storageLocation
	for _, p := range v.now.Places {
		if p.Current || p.Files > p.BadFiles {
			out = append(out, newLocation(l, p))
		}
	}
	slices.SortStableFunc(out, func(a, b storageLocation) int {
		switch {
		case a.Current == b.Current:
			return 0
		case a.Current:
			return -1
		}
		return 1
	})
	if len(out) > 1 {
		for i := range out {
			out[i].Note = l.N(out[i].Files, "{n} file|{n} files")
			if out[i].Current {
				out[i].Note = l.N(out[i].Files, "{n} file. New ones go here.|{n} files. New ones go here.")
			}
		}
	}
	return out
}

// storageFile is a file that is not well, by its session.
type storageFile struct {
	ID, Title, URL, Tag, Note, Device string
}

var problemTags = map[string]string{
	"missing": i18n.Msg("Missing // a raw file"), "damaged": i18n.Msg("Damaged // a raw file"),
	"unreadable": i18n.Msg("Unreadable // a raw file"), "unset": i18n.Msg("Out of reach // a raw file"),
}

func (v *storageView) file(p *prosav1.StorageProblem) storageFile {
	l := v.l
	out := storageFile{ID: p.SessionId, Title: p.SessionId, URL: withQuery("/sessions", url.Values{"session": {p.SessionId}, "last": {"all"}}), Tag: l.T(problemTags[p.Kind])}
	if v.held == nil {
		return out
	}
	if f := v.held.ids[p.SessionId]; f == nil || f.S.GetFiguresOnly() { // of somebody else, and not theirs to open
		out.Title, out.Note, out.URL = l.T("A session of somebody else"), p.SessionId, ""
	} else {
		out.Title, _ = promptTitle(l, f.Prompt)
		out.Note, out.Device = commas(f.Place.label(l), l.Format(localDay(f.Start), l.Dates.Day)), v.names.of(f.DeviceID)
	}
	return out
}

// files parts them into those that a device may still send, by name in devices, and the
// rest, with why none does.
func (v *storageView) files(list []*prosav1.StorageProblem) (coming, gone []storageFile, devices []string) {
	l := v.l
	for _, p := range list {
		one := v.file(p)
		device := cmp.Or(one.Device, l.T("Its device // the device of a session"))
		switch p.NoSender {
		case "":
			coming = append(coming, one)
			if one.Device != "" && p.Kind != "unset" && !slices.Contains(devices, one.Device) {
				devices = append(devices, one.Device)
			}
			continue
		case "asked":
			one.Note = l.T("{device} was asked on {day}, and does not have it.", "device", device, "day", l.Format(localDay(p.AskedAt.AsTime()), l.Dates.Day))
		case "revoked":
			one.Note = l.T("{device} may not send anything anymore.", "device", device)
		default:
			one.Note = l.T("{device} has sent nothing for over a month.", "device", device)
		}
		gone = append(gone, one)
	}
	slices.SortFunc(devices, l.Compare)
	return coming, gone, devices
}

// rawProblem is what the page of a session says about its original file, or nothing.
func rawProblem(l *i18n.Locale, p *prosav1.StorageProblem) string {
	switch {
	case p == nil:
		return ""
	case p.AcceptedAt != nil:
		return l.T("The original file of this session is lost. What you read here stays.")
	case p.Kind == "damaged":
		return l.T("The original file of this session is damaged. What you read here is fine.")
	case p.Kind == "missing":
		return l.T("The original file of this session is missing. What you read here is fine.")
	}
	return l.T("The original file of this session cannot be read now. What you read here is fine.")
}

// told says what comes next for files that a device was asked for already.
func (v *storageView) told(coming []storageFile) string {
	l := v.l
	var last time.Time
	again := false
	for _, p := range v.now.Problems {
		if p.NoSender != "" || p.Kind == "unset" || p.Kind == "unreadable" {
			continue
		}
		if p.ToldAt == nil {
			return "" // the device comes first
		}
		if at := p.ToldAt.AsTime(); at.After(last) {
			last = at
		}
		again = again || p.AskedAt != nil
	}
	switch {
	case last.IsZero() || len(coming) == 0:
		return ""
	case again:
		return l.N(len(coming), "A second sync has not brought it so far. An hour after that you can accept the loss here.|A second sync has not brought them so far. An hour after that you can accept the loss here.")
	}
	return l.N(len(coming), "The sync {ago} did not bring it. If the next one does not either, you can accept the loss an hour later.|The sync {ago} did not bring them. If the next one does not either, you can accept the loss an hour later.", "ago", relativeTime(l, last))
}

// lossAsk names the sessions before their files are given up.
func lossAsk(l *i18n.Locale, files []storageFile) string {
	const named = 5
	var names []string
	for _, f := range files[:min(named, len(files))] {
		names = append(names, "“"+shorten(f.Title, 60)+"”")
	}
	if more := len(files) - named; more > 0 {
		names = append(names, l.N(more, "{n} other|{n} others // sessions"))
	}
	return l.N(len(files), "Accept that the original of {sessions} is lost? You can still read the session.|Accept that the originals of {sessions} are lost? You can still read these sessions.", "sessions", l.List(names))
}

func shorten(s string, most int) string {
	if r := []rune(s); len(r) > most {
		return strings.TrimSpace(string(r[:most])) + "…"
	}
	return s
}

// checkRow is a check that has ended.
type checkRow struct {
	Day, When, Result, Files, Took string
	Bad                            bool
}

func newCheckRow(l *i18n.Locale, j *prosav1.StorageJob) checkRow {
	at := j.FinishedAt.AsTime()
	row := checkRow{Day: dayTime(l, at), When: stamp(l, at), Files: l.Int(j.DoneFiles), Took: l.Duration(max(j.Busy.AsDuration(), time.Second))}
	switch {
	case j.State == "stopped":
		row.Result = l.T("Stopped // a check")
	case j.MissedFiles > 0:
		row.Bad, row.Result = true, l.N(j.MissedFiles, "{n} could not be checked|{n} could not be checked // raw files")
	case j.FailedFiles > 0:
		row.Bad, row.Result = true, l.N(j.FailedFiles, "{n} damaged or missing|{n} damaged or missing // raw files")
	case j.FixedFiles > 0:
		row.Result = l.N(j.FixedFiles, "{n} repaired from its old copy|{n} repaired from their old copies // raw files")
	case j.LostFiles > 0:
		row.Result = l.N(j.LostFiles, "{n} lost, the others are fine|{n} lost, the others are fine // raw files")
	case j.UnreadFiles > 0:
		row.Result = l.T("All there // raw files")
	default:
		row.Result = l.T("All intact // raw files")
	}
	return row
}

// seen tells one answer of the server from another that would change the page.
func seen(now *prosav1.GetStorageResponse) string {
	key := fmt.Sprint(now.ProblemCount, now.RoomLow, now.Job.GetId(), now.Job.GetState(), now.Trouble.GetKind())
	for _, p := range now.Places {
		key += fmt.Sprint(" ", p.Trouble.GetKind(), p.Current, p.Files == 0)
	}
	return key
}
