package panel

import (
	"cmp"
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/i18n"
)

const (
	storagePath      = "/settings/storage"
	storageJustMoved = 24 * time.Hour
)

func (p *Panel) storageNow(ctx context.Context) (*prosav1.GetStorageResponse, error) {
	resp, err := p.clients.Storage.GetStorage(ctx, connect.NewRequest(&prosav1.GetStorageRequest{}))
	if err != nil {
		return nil, err
	}
	return resp.Msg, nil
}

// storagePage draws one of the pages with what the server says now, or says that it does
// not answer.
func (p *Panel) storagePage(w http.ResponseWriter, r *http.Request, view string, draw func(v *storageView) map[string]any) {
	now, err := p.storageNow(r.Context())
	if err != nil {
		slog.Warn("storage did not load", "err", err)
		p.drawSettings(w, r, "storage", "storage", map[string]any{"Unread": err.Error()})
		return
	}
	v := newStorageView(langOf(r), now)
	if page := draw(v); page != nil {
		p.drawSettings(w, r, "storage", view, page)
	}
}

func (p *Panel) handleStorage(w http.ResponseWriter, r *http.Request) {
	p.showStorage(w, r, trouble{})
}

func (p *Panel) showStorage(w http.ResponseWriter, r *http.Request, wrong trouble) {
	p.storagePage(w, r, "storage", func(v *storageView) map[string]any {
		if len(v.now.Problems)+len(v.now.Losses) > 0 {
			v.names = p.deviceNames(r)
			held, err := p.memory(r.Context()).index.soon(r.Context(), indexFrom)
			if err != nil {
				slog.Warn("storage page without sessions", "err", err)
			}
			v.held = held
		}
		if wrong.Text != "" {
			p.status(w, r, http.StatusConflict)
		}
		page := v.page()
		page["Wrong"] = wrong
		return page
	})
}

// page is what /settings/storage shows.
func (v *storageView) page() map[string]any {
	l, now, state := v.l, v.now, v.state()
	coming, gone, devices := v.files(now.Problems)
	if state.Kind == "bad" && len(coming) > 0 && state.Do == nil {
		state.Do = &storageStep{
			Title: l.T("Run this on the device of each session"), Command: "prosa sync",
			Text: l.N(len(coming), "It sends the file again, if it still has it.|It sends the {n} files again, if it still has them."),
		}
		if len(devices) > 0 {
			state.Do.Title = l.T("Run this on {device}", "device", l.List(devices))
		}
	}
	var also []storageFile // that nothing can be done about until the storage answers
	if state.Kind == "away" {
		also, coming, gone = append(coming, gone...), nil, nil
	}
	page := map[string]any{
		"State": state, "Seen": seen(now), "Watch": "60s",
		"Coming": coming, "Gone": gone, "LossAsk": lossAsk(l, gone), "More": max(0, now.ProblemCount-int64(len(now.Problems))),
		"Facts": v.facts(state.Kind == "low"), "Change": "", "Told": v.told(coming),
	}
	if !v.moving() {
		page["Change"] = "calm"
		if (state.Tone != "bad" && state.Kind != "moved") || v.current().GetTrouble().GetKind() == "full" {
			page["Change"] = "main"
		}
	}
	if job := newStorageJob(l, now.Job); job != nil {
		page[map[string]string{"move": "Move", "check": "Check", "clean": "Clean"}[job.Kind]] = job
	}
	if state.Tone == "bad" || state.Kind == "empty" { // somebody does something about it now
		page["Watch"] = "10s"
	}
	if len(also) > 0 {
		page["Also"], page["AlsoTitle"] = also, v.bad().Title
	}
	if v.moving() {
		page["Stages"], page["MoveTitle"] = changeStages(l, 2), v.move().Title
	}
	if now.OldCopies > 0 {
		old := valueRow{Value: l.N(now.OldCopies, "{n} file, {size}|{n} files, {size}", "size", l.Size(now.OldCopyBytes)), Note: l.T("prosa no longer uses them.")}
		if c := now.LastClean; c != nil && c.FailedFiles+c.KeptFiles > 0 && c.FinishedAt.AsTime().After(now.LastMove.GetFinishedAt().AsTime()) {
			old.Note = l.T("These could not be deleted. Their storage does not answer or does not let prosa delete them, or the file that replaced them is not well.")
		}
		page["Old"], page["OldAsk"] = old, l.N(now.OldCopies, "Delete {n} old copy? The file that its session uses stays.|Delete {n} old copies? The files that sessions use stay.")
	}
	if now.LossCount > 0 {
		var lost []storageFile
		for _, one := range now.Losses {
			lost = append(lost, v.file(one))
		}
		page["Lost"], page["LostFiles"] = l.N(now.LossCount, "{n} original|{n} originals // files that are lost"), lost
	}
	return page
}

func changeStages(l *i18n.Locale, at int) []stage {
	out := newStages(at, l.T("Choose // a step"), l.T("Review // a step"), l.T("Move // a step"))
	if at == 1 {
		out[0].URL = storagePath + "/change"
	}
	return out
}

// handleStorageAlert says on Home what is wrong, or nothing.
func (p *Panel) handleStorageAlert(w http.ResponseWriter, r *http.Request) {
	now, err := p.storageNow(r.Context())
	if err != nil {
		slog.Warn("storage alert", "err", err)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	v := newStorageView(langOf(r), now)
	state := v.state()
	if state.Tone != "bad" && state.Tone != "warn" {
		state = storageState{}
	}
	p.render(w, r, "storage_alert", state)
}

// handleStorageLive has a page load again when something on it changed.
func (p *Panel) handleStorageLive(w http.ResponseWriter, r *http.Request) {
	now, err := p.storageNow(r.Context())
	if err == nil && seen(now) != r.URL.Query().Get("seen") {
		w.Header().Set("HX-Refresh", "true")
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleStorageJob answers a page that watches a job. A change of state loads the page
// again, because its controls change too.
func (p *Panel) handleStorageJob(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.URL.Query().Get("id"), 10, 64)
	resp, err := p.clients.Storage.GetStorageJob(r.Context(), connect.NewRequest(&prosav1.GetStorageJobRequest{Id: id}))
	if err != nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if resp.Msg.Job.State != r.URL.Query().Get("state") {
		w.Header().Set("HX-Refresh", "true")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	job := newStorageJob(langOf(r), resp.Msg.Job)
	if r.URL.Query().Get("as") == "words" {
		p.render(w, r, "storage_words", job)
		return
	}
	p.render(w, r, "storage_progress", job)
}

// handleStorageChange is the way to another storage: choose one, set it up, review.
func (p *Panel) handleStorageChange(w http.ResponseWriter, r *http.Request) {
	switch q := r.URL.Query(); {
	case q.Get("to") != "":
		p.reviewStorage(w, r, q.Get("to"))
	case q.Get("kind") != "":
		p.storagePage(w, r, "storage_setup", func(v *storageView) map[string]any {
			setup, ok := newStorageSetup(v.l, q.Get("kind"), q.Get("of"), v.now.Places)
			if !ok {
				p.missing(w, r)
				return nil
			}
			return map[string]any{"Title": v.l.T("Change storage"), "Stages": changeStages(v.l, 0), "Setup": setup}
		})
	default:
		p.storagePage(w, r, "storage_change", (*storageView).choices)
	}
}

func (v *storageView) choices() map[string]any {
	l, now := v.l, v.current()
	var ready []storageLocation
	folders, table := false, false
	for _, place := range v.now.Places {
		one := newLocation(l, place)
		folders, table = folders || place.Kind == "Folder", table || place.Kind == "Postgres"
		if one.Set && (!place.Current || place.Files < v.Files) {
			if place.Trouble != nil {
				one.Note = l.T(wordsFor(place.Trouble.Kind).Wrong)
			}
			ready = append(ready, one)
		}
	}
	slices.SortStableFunc(ready, func(a, b storageLocation) int { // what works, and what needs no other service
		rank := func(o storageLocation) (n int) {
			if o.Note != "" {
				n = 2
			}
			if o.Icon != "folder" {
				n++
			}
			return n
		}
		return cmp.Compare(rank(a), rank(b))
	})
	kinds := slices.Clone(storageKinds)
	if !folders {
		kinds[1].Name = i18n.Msg("A folder")
	}
	if table {
		kinds = slices.DeleteFunc(kinds, func(k storageKind) bool { return k.ID == "postgres" })
	}
	lead := l.T("Where should your files go?")
	if now != nil && v.Files > 0 {
		lead = l.N(v.Files, "Your file is {there} now. Where should it go?|Your {n} files are {there} now. Where should they go?", "there", newLocation(l, now).in(l))
		if len(v.locations()) > 1 {
			lead = l.T("New files go here now: {place}. Where should all of them go?", "place", newLocation(l, now).Title)
		}
	}
	return map[string]any{"Title": l.T("Change storage"), "Stages": changeStages(l, 0), "Lead": lead, "Ready": ready, "Kinds": kinds}
}

// handleStorageReady answers a page that waits for the server to know a new place.
func (p *Panel) handleStorageReady(w http.ResponseWriter, r *http.Request) {
	known := r.URL.Query().Get("known")
	now, err := p.storageNow(r.Context())
	for _, name := range placeNames(now.GetPlaces()) {
		if !slices.Contains(strings.Fields(known), name) {
			w.Header().Set("HX-Redirect", withQuery(storagePath+"/change", url.Values{"to": {name}}))
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	if up := err == nil; strconv.FormatBool(up) == r.URL.Query().Get("up") {
		w.WriteHeader(http.StatusNoContent) // or a screen reader says the same again and again
	} else {
		p.render(w, r, "storage_waits", map[string]any{"Known": known, "Up": up})
	}
}

func (p *Panel) planMove(ctx context.Context, to string) (*prosav1.PlanStorageMoveResponse, error) {
	resp, err := p.clients.Storage.PlanStorageMove(ctx, connect.NewRequest(&prosav1.PlanStorageMoveRequest{To: to}))
	if err != nil {
		return nil, err
	}
	return resp.Msg, nil
}

// reviewStorage says what a move does, before anything has changed.
func (p *Panel) reviewStorage(w http.ResponseWriter, r *http.Request, to string) {
	l := langOf(r)
	plan, err := p.planMove(r.Context(), to)
	if t := troubleOf(err); t != nil && t.Kind == "unknown" {
		p.missing(w, r)
		return
	} else if err != nil {
		p.unavailable(w, r, err)
		return
	}
	dest := newLocation(l, plan.To)
	var from []storageLocation
	for _, one := range plan.From {
		if one.Files > one.BadFiles {
			at := newLocation(l, one)
			at.Note = l.N(one.Files-one.LostFiles, "{n} file, {size}|{n} files, {size}", "size", l.Size(one.StoredBytes))
			from = append(from, at)
		}
	}
	page := map[string]any{
		"Title": l.T("Change storage"), "Stages": changeStages(l, 1), "To": dest, "From": from, "Plan": plan,
		"Ask": l.N(plan.Files, "Move your file {to}?|Move your files {to}?", "to", dest.to(l)),
	}
	if len(from) == 0 {
		page["Ask"] = l.T("Every file is there already")
		if !plan.NewFilesThere {
			page["Ask"] = l.T("Keep your files {there}?", "there", dest.in(l))
		}
	}
	p.drawSettings(w, r, "storage", "storage_review", page)
}

// handleStorageTest tries a place out, for the page that reviews the move to it.
func (p *Panel) handleStorageTest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Redirect(w, r, storagePath, http.StatusSeeOther)
		return
	}
	l, name := langOf(r), r.FormValue("name")
	resp, err := p.clients.Storage.TestStoragePlace(r.Context(), connect.NewRequest(&prosav1.TestStoragePlaceRequest{Name: name}))
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	plan, err := p.planMove(r.Context(), name)
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	out := map[string]any{"CSRF": p.csrfFromRequest(r), "Name": name, "Plan": plan, "Works": true, "Move": plan.Files > 0, "Only": !plan.NewFilesThere}
	failed := plan.Trouble
	for _, s := range resp.Msg.Steps {
		if s.Trouble != nil {
			failed = s.Trouble
			out["Works"] = false
		}
	}
	if failed != nil {
		words := wordsFor(failed.Kind)
		out["Wrong"] = trouble{Text: l.T(words.Wrong) + ".", Reason: told(failed)}
		out["Do"], out["Move"] = commas(l.T(words.Do)), false
		if failed.Kind == "full" && out["Works"] == true {
			out["Wrong"] = trouble{Text: l.T("There is not enough room for all files.")}
			out["Do"] = l.T("They need about {size}. There may still be room for the new ones.", "size", l.Size(plan.NeedBytes))
		} else {
			out["Works"], out["Only"] = false, false
		}
		if failed.Kind == "unmarked" || failed.Kind == "unclaimed" {
			out["Accept"] = acceptAsk(l, failed.Kind)
		}
	}
	var facts []valueRow
	if out["Move"] == true {
		if takes := moveTime(l, plan, resp.Msg.Steps); takes != "" {
			facts = append(facts, valueRow{Name: l.T("Time // that something takes"), Value: takes, Note: l.T("You and your devices can keep working.")})
		}
		facts = append(facts, valueRow{Name: l.T("Old copies"), Value: l.T("They stay until you delete them")})
	}
	if plan.OutOfReach > 0 {
		facts = append(facts, valueRow{Name: l.T("Out of reach // a raw file"), Value: l.N(plan.OutOfReach, "{n} file is in a storage that is not set up anymore, so it stays there.|{n} files are in a storage that is not set up anymore, so they stay there.")})
	}
	out["Facts"] = facts
	p.render(w, r, "storage_tested", out)
}

func (p *Panel) handleStorageMove(w http.ResponseWriter, r *http.Request) {
	p.storageDo(w, r, storagePath, func(ctx context.Context) error {
		if r.FormValue("what") == "new" {
			_, err := p.clients.Storage.ChooseStoragePlace(ctx, connect.NewRequest(&prosav1.ChooseStoragePlaceRequest{Name: r.FormValue("to")}))
			return err
		}
		return p.startJob(ctx, &prosav1.StartStorageJobRequest{Kind: "move", To: r.FormValue("to")})
	})
}

func (p *Panel) startJob(ctx context.Context, job *prosav1.StartStorageJobRequest) error {
	_, err := p.clients.Storage.StartStorageJob(ctx, connect.NewRequest(job))
	return err
}

// handleStorageAccept says that a place is the right one. From a review it goes back there.
func (p *Panel) handleStorageAccept(w http.ResponseWriter, r *http.Request) {
	next, name := storagePath, r.FormValue("name")
	if r.FormValue("back") != "" {
		next = withQuery(storagePath+"/change", url.Values{"to": {name}})
	}
	p.storageDo(w, r, next, func(ctx context.Context) error {
		_, err := p.clients.Storage.AcceptStoragePlace(ctx, connect.NewRequest(&prosav1.AcceptStoragePlaceRequest{Name: name}))
		return err
	})
}

func (p *Panel) handleStorageLoss(w http.ResponseWriter, r *http.Request) {
	p.storageDo(w, r, storagePath, func(ctx context.Context) error {
		_, err := p.clients.Storage.AcceptStorageLoss(ctx, connect.NewRequest(&prosav1.AcceptStorageLossRequest{SessionIds: r.Form["session"]}))
		return err
	})
}

func (p *Panel) handleStorageClean(w http.ResponseWriter, r *http.Request) {
	p.storageDo(w, r, storagePath, func(ctx context.Context) error {
		return p.startJob(ctx, &prosav1.StartStorageJobRequest{Kind: "clean"})
	})
}

func (p *Panel) handleStorageState(w http.ResponseWriter, r *http.Request) {
	next := storagePath
	if r.FormValue("back") != "" {
		next += "/checks"
	}
	p.storageDo(w, r, next, func(ctx context.Context) error {
		id, _ := strconv.ParseInt(r.FormValue("id"), 10, 64)
		_, err := p.clients.Storage.SetStorageJobState(ctx, connect.NewRequest(&prosav1.SetStorageJobStateRequest{Id: id, State: r.FormValue("state")}))
		return err
	})
}

// storageDo changes something and goes on, or shows the page with why it did not work.
func (p *Panel) storageDo(w http.ResponseWriter, r *http.Request, next string, do func(context.Context) error) {
	if r.Method != http.MethodPost {
		http.Redirect(w, r, storagePath, http.StatusSeeOther)
		return
	}
	err := do(r.Context())
	t := troubleOf(err)
	switch {
	case err == nil:
		http.Redirect(w, r, next, http.StatusSeeOther)
	case t != nil:
		p.showStorage(w, r, notDone(langOf(r), t))
	default:
		p.unavailable(w, r, err)
	}
}

// handleStorageChecks shows when checks run and what the last ones found, and starts one.
func (p *Panel) handleStorageChecks(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		p.storageDo(w, r, storagePath+"/checks", func(ctx context.Context) error {
			return p.startJob(ctx, &prosav1.StartStorageJobRequest{Kind: "check", Reads: "all"})
		})
		return
	}
	p.storagePage(w, r, "storage_checks", func(v *storageView) map[string]any {
		l, now := v.l, v.now
		var rows []checkRow
		for _, j := range now.Checks {
			rows = append(rows, newCheckRow(l, j))
		}
		var every []choice
		for _, one := range []choice{{Value: "week", Label: l.T("Every week")}, {Value: "month", Label: l.T("Every month")}, {Value: "never", Label: l.T("Never // checks begin by themselves")}} {
			one.Current = one.Value == now.Routine.GetEvery()
			every = append(every, one)
		}
		page := map[string]any{"Title": l.T("Checks // of the raw files"), "Every": every, "Next": nextCheck(l, now.Routine), "Whole": now.Routine.GetReads() == "all", "Rows": rows, "Files": v.Files}
		var far int64
		about, near := l.T("Reads every file and compares it with what the agent wrote."), false
		for _, place := range now.Places {
			if place.Files == 0 && !place.Current {
				continue
			}
			if place.Kind != "Folder" && place.Kind != "Postgres" && place.Kind != "" {
				page["Cloud"] = true
				far += place.StoredBytes
			} else {
				near = true
			}
		}
		if page["CloudSize"] = far; page["Cloud"] == true {
			about = l.T("Looks that every file is there and has its size.")
			if near {
				about = l.T("Reads the files on this server and compares them with what the agents wrote. For files in a cloud it looks that each is there and has its size.")
			}
		}
		page["About"] = about
		if now.Job.GetKind() == "check" {
			page["Check"], page["Next"] = newStorageJob(l, now.Job), ""
		} else {
			page["Busy"] = now.Job != nil
		}
		return page
	})
}

// handleStorageRoutine saves when checks begin by themselves, and answers with the next one.
func (p *Panel) handleStorageRoutine(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Redirect(w, r, storagePath+"/checks", http.StatusSeeOther)
		return
	}
	l, reads := langOf(r), "near"
	if r.FormValue("whole") != "" {
		reads = "all"
	}
	_, err := p.clients.Storage.SetStorageRoutine(r.Context(), connect.NewRequest(&prosav1.SetStorageRoutineRequest{Every: r.FormValue("every"), Reads: reads}))
	if err != nil {
		slog.Warn("storage routine", "err", err)
		p.render(w, r, "storage_routine", valueRow{Value: l.T("Not saved. Try again.")})
		return
	}
	said := valueRow{Value: l.T("Saved")}
	if now, err := p.storageNow(r.Context()); err == nil {
		said.Note = nextCheck(l, now.Routine)
	}
	p.render(w, r, "storage_routine", said)
}
