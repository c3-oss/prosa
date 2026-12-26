package rawstore

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
)

// cloud is a folder that lists its files, as a cloud does, and counts what is asked of it.
type cloud struct {
	Backend
	dir                  string
	opened, sized, lists *atomic.Int64
	refuses              bool
	hides                string // the name of a file that the list leaves out
}

func (c cloud) Open(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error) {
	if key != markName && (length < 0 || length > 0) {
		c.opened.Add(1)
	}
	return c.Backend.Open(ctx, key, offset, length)
}

func (c cloud) Size(ctx context.Context, key string) (int64, error) {
	c.sized.Add(1)
	return c.Backend.Size(ctx, key)
}

func (c cloud) List(_ context.Context, prefix string, tell func(string, int64)) error {
	c.lists.Add(1)
	if c.refuses {
		return &Problem{Kind: Denied, Say: "No lists."}
	}
	return filepath.WalkDir(filepath.Join(c.dir, prefix), func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Name() == c.hides {
			return err
		}
		info, err := d.Info()
		if err == nil {
			tell(strings.TrimPrefix(path, c.dir+"/"), info.Size())
		}
		return err
	})
}

// inCloud makes the main place one.
func (h *house) inCloud() *cloud {
	h.Helper()
	main := h.place(h.files, "main")
	c := &cloud{Backend: struct{ Backend }{main.backend}, dir: h.old, opened: new(atomic.Int64), sized: new(atomic.Int64), lists: new(atomic.Int64)}
	main.backend = c
	return c
}

func (h *house) problems() string {
	h.Helper()
	return h.text(`SELECT COALESCE(string_agg(session_id || ' ' || kind, ', ' ORDER BY session_id), '') FROM storage_problems WHERE accepted_at IS NULL`)
}

func TestACheckGoesByTheListOfACloud(t *testing.T) {
	h := newHouse(t, 70)
	c := h.inCloud()
	job := h.do(h.files.Check(t.Context(), ReadNear))
	require.EqualValues(t, 70, job.DoneFiles)
	require.EqualValues(t, 70, job.Unread)
	require.Zero(t, job.Failed)
	require.EqualValues(t, 1, c.lists.Load())
	require.Zero(t, c.opened.Load()+c.sized.Load(), "nothing is asked twice")

	h.spoil(h.path("s001")) // the same size, so no list tells
	require.NoError(t, os.WriteFile(h.path("s002"), []byte("short"), 0o600))
	require.NoError(t, os.Remove(h.path("s003")))
	job = h.do(h.files.Check(t.Context(), ReadNear))
	require.Equal(t, "s002 damaged, s003 missing", h.problems())
	require.EqualValues(t, 2, job.Failed)
	require.EqualValues(t, 68, job.Unread)
	require.False(t, h.held(h.files, "s002"))

	job = h.do(h.files.Check(t.Context(), ReadAll))
	require.Equal(t, "s001 damaged, s002 damaged, s003 missing", h.problems())
	require.Zero(t, job.Unread)

	h.spoil(h.path("s001")) // the same byte again: it is whole now
	job = h.do(h.files.Check(t.Context(), ReadNear))
	require.Equal(t, "s002 damaged, s003 missing", h.problems(), "one that had a fault is read")
	require.EqualValues(t, 67, job.Unread)
}

// A list can be late, and it alone does not make a file missing.
func TestAListIsNoProofThatAFileIsMissing(t *testing.T) {
	h := newHouse(t, 3)
	c := h.inCloud()
	c.hides = filepath.Base(h.path("s001"))
	job := h.do(h.files.Check(t.Context(), ReadNear))
	require.Zero(t, job.Failed)
	require.Empty(t, h.problems())
	require.EqualValues(t, 1, c.sized.Load())

	c.refuses, c.hides = true, ""
	require.NoError(t, os.Remove(h.path("s002")))
	job = h.do(h.files.Check(t.Context(), ReadNear))
	require.EqualValues(t, 1, job.Failed, "a cloud without lists is asked about each file")
	require.Equal(t, "s002 missing", h.problems())
}

func TestACheckReadsWhatIsNear(t *testing.T) {
	h := newHouse(t, 4)
	h.spoil(h.path("s001"))
	job := h.do(h.files.Check(t.Context(), ReadNone))
	require.EqualValues(t, 4, job.Unread)
	require.Empty(t, h.problems())
	job = h.do(h.files.Check(t.Context(), ReadNear))
	require.Zero(t, job.Unread)
	require.Equal(t, "s001 damaged", h.problems())
}

func TestAMoveAndACleanEndACheck(t *testing.T) {
	h := newHouse(t, 5)
	state := func(job *Job) string {
		job, err := h.files.Job(t.Context(), job.ID)
		require.NoError(t, err)
		return job.State
	}
	check, err := h.files.Check(t.Context(), ReadNear)
	require.NoError(t, err)
	_, err = h.files.Check(t.Context(), ReadNear)
	require.ErrorIs(t, err, ErrBusy)
	fuller, err := h.files.Check(t.Context(), ReadAll)
	require.NoError(t, err, "who asks for everything does not wait for less")
	require.Equal(t, Stopped, state(check))
	_, err = h.files.Check(t.Context(), ReadAll)
	require.ErrorIs(t, err, ErrBusy)

	require.NoError(t, h.files.SetState(t.Context(), fuller.ID, Paused))
	move, err := h.files.Move(t.Context(), h.place(h.files, "new"), false)
	require.NoError(t, err)
	require.Equal(t, Stopped, state(fuller))
	_, err = h.files.Move(t.Context(), h.place(h.files, "main"), false)
	require.ErrorIs(t, err, ErrBusy)
	_, err = h.files.Clean(t.Context())
	require.ErrorIs(t, err, ErrBusy)
	require.Equal(t, Done, h.run(h.files, move).State)

	check, err = h.files.Check(t.Context(), ReadAll)
	require.NoError(t, err)
	clean, err := h.files.Clean(t.Context())
	require.NoError(t, err)
	require.Equal(t, Stopped, state(check))
	require.Equal(t, Done, h.run(h.files, clean).State)
	h.requireWhole(h.files)
}

// The check works on the files when the move begins, and both may have one in hand.
func TestAMoveThatEndsACheckInTheMiddle(t *testing.T) {
	h := newHouse(t, 300)
	for i := range 300 {
		if i%7 == 0 {
			h.spoil(h.path(fmt.Sprintf("s%03d", i)))
			delete(h.bodies, fmt.Sprintf("s%03d", i))
		}
	}
	check, err := h.files.Check(t.Context(), ReadAll)
	require.NoError(t, err)
	ctx, stop := context.WithCancel(t.Context())
	ended := make(chan struct{})
	go func() { h.files.Work(ctx); close(ended) }()
	defer func() { stop(); <-ended }()
	require.Eventually(t, func() bool { return h.problems() != "" }, 10*time.Second, time.Millisecond)
	move, err := h.files.Move(t.Context(), h.place(h.files, "new"), true)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		move, err = h.files.Job(t.Context(), move.ID)
		return err == nil && move.State == Done
	}, time.Minute, 20*time.Millisecond)
	check, err = h.files.Job(t.Context(), check.ID)
	require.NoError(t, err)
	require.Equal(t, Stopped, check.State)
	require.EqualValues(t, 43, move.Failed)
	require.EqualValues(t, 257, move.DoneFiles)
	require.Equal(t, 43, inside(t, h.old), "what is damaged stays")
	h.requireWhole(h.files)
}

func TestChecksBeginByThemselves(t *testing.T) {
	h := newHouse(t, 2)
	due := func() bool {
		require.NoError(t, h.files.checkWhenDue(t.Context()))
		job, err := h.files.Active(t.Context())
		require.NoError(t, err)
		return job != nil
	}
	finish := func(state, ago string) {
		h.exec(`UPDATE storage_jobs SET state = $1, finished_at = NOW() - $2::interval WHERE state IN ('running', 'paused')`, state, ago)
	}
	r, err := h.files.Routine(t.Context())
	require.NoError(t, err)
	require.Equal(t, Monthly, r.Every)
	require.Equal(t, ReadNear, r.Reads)
	require.WithinDuration(t, time.Now().Add(time.Hour), *r.Next, time.Minute)
	require.False(t, due(), "the place is new")
	h.exec(`UPDATE storage_places SET added_at = NOW() - INTERVAL '2 hours'`)
	require.True(t, due())
	job, err := h.files.Active(t.Context())
	require.NoError(t, err)
	require.Equal(t, ReadNear, job.Reads)
	require.True(t, due(), "it leaves that one alone")

	finish(Stopped, "2 hours")
	require.False(t, due(), "one that was stopped is not begun again at once")
	h.exec(`UPDATE storage_jobs SET finished_at = NOW() - INTERVAL '25 hours'`)
	require.True(t, due())
	finish(Done, "20 days")
	require.False(t, due())
	require.NoError(t, h.files.SetRoutine(t.Context(), Weekly, ReadAll))
	require.True(t, due())
	job, err = h.files.Active(t.Context())
	require.NoError(t, err)
	require.Equal(t, ReadAll, job.Reads)
	finish(Done, "20 days")
	require.NoError(t, h.files.SetRoutine(t.Context(), Never, ReadAll))
	require.False(t, due())
	r, err = h.files.Routine(t.Context())
	require.NoError(t, err)
	require.Nil(t, r.Next)

	require.NoError(t, h.files.SetRoutine(t.Context(), Monthly, ReadNear))
	h.exec(`UPDATE storage_jobs SET finished_at = NOW() - INTERVAL '40 days'`)
	move, err := h.files.Move(t.Context(), h.place(h.files, "new"), false)
	require.NoError(t, err)
	h.run(h.files, move)
	require.False(t, due(), "a move reads every file")

	h.exec(`UPDATE storage_jobs SET finished_at = NOW() - INTERVAL '40 days'`)
	h.do(h.files.Check(t.Context(), ReadNone))
	require.True(t, due(), "a check that reads less does not take its place")
	finish(Paused, "0")
	h.exec(`UPDATE storage_jobs SET state = 'paused', note = 'No.', lease_until = NOW() - INTERVAL '2 hours' WHERE id = (SELECT max(id) FROM storage_jobs)`)
	require.True(t, due(), "it still waits")
	h.exec(`UPDATE storage_jobs SET lease_until = NOW() - INTERVAL '25 hours' WHERE state = 'paused'`)
	require.False(t, due(), "one that got stuck ends, and the next begins a day later")
	h.exec(`UPDATE storage_jobs SET finished_at = NOW() - INTERVAL '40 days'`)
	away := h.new + "-away"
	require.NoError(t, os.Rename(h.new, away))
	h.place(h.files, "new").look(t.Context())
	require.False(t, due(), "it would only wait")
	require.NoError(t, os.Rename(away, h.new))
	h.place(h.files, "new").look(t.Context())
	require.True(t, due())

	checks, err := h.files.Checks(t.Context(), 2)
	require.NoError(t, err)
	require.Len(t, checks, 2)
}

func TestAServerWithoutFilesChecksNothing(t *testing.T) {
	h := newHouse(t, 0)
	h.exec(`UPDATE storage_places SET added_at = NOW() - INTERVAL '2 days'`)
	r, err := h.files.Routine(t.Context())
	require.NoError(t, err)
	require.Nil(t, r.Next)
	require.NoError(t, h.files.checkWhenDue(t.Context()))
	job, err := h.files.Active(t.Context())
	require.NoError(t, err)
	require.Nil(t, job)
}

func TestALossIsAcceptedAfterTheDevicesHadTheirChance(t *testing.T) {
	h := newHouse(t, 6)
	h.spoil(h.path("s001"))
	require.NoError(t, os.Remove(h.path("s002")))
	h.do(h.files.Check(t.Context(), ReadAll))
	sender := func(id string) string {
		trouble, err := h.files.Trouble(t.Context(), id)
		require.NoError(t, err)
		return string(trouble.NoSender)
	}
	refused := func(ids ...string) {
		t.Helper()
		var p *Problem
		require.True(t, errors.As(h.files.AcceptLoss(t.Context(), ids), &p))
		require.Equal(t, Early, p.Kind)
		require.Equal(t, "0", h.text(`SELECT count(*)::text FROM storage_problems WHERE accepted_at IS NOT NULL`))
	}
	require.Empty(t, sender("s001"))
	refused("s001")

	main := h.place(h.files, "main")
	main.saw(&Problem{Kind: Full, Say: "Full."}, 0)
	tell := func() { t.Helper(); require.NoError(t, h.files.Tell(t.Context(), []string{"s000", "s001"})) }
	tell()
	require.Equal(t, "2", h.text(`SELECT count(*)::text FROM storage_problems WHERE told_at IS NULL`), "it could not have sent them")
	main.saw(nil, 0)
	tell()
	tell()
	require.Equal(t, "1", h.text(`SELECT count(*)::text FROM storage_problems WHERE told_at IS NOT NULL AND asked_at IS NULL`), "one sync can ask more than once")
	h.exec(`UPDATE storage_problems SET told_at = NOW() - INTERVAL '3 days' WHERE session_id = 's001'`)
	refused("s001") // that sync may have broken off
	tell()
	refused("s001") // and the next one goes on
	h.exec(`UPDATE storage_problems SET asked_at = NOW() - INTERVAL '2 hours' WHERE session_id = 's001'`)
	tell()
	require.Equal(t, "asked", sender("s001"))
	refused("s001", "s002")
	require.NoError(t, h.files.AcceptLoss(t.Context(), []string{"s001", "s000"}), "one that is well by now is no reason to refuse")
	require.Equal(t, "s002 missing", h.problems())
	_, lost, err := h.files.Losses(t.Context())
	require.NoError(t, err)
	require.EqualValues(t, 1, lost)
	require.FileExists(t, h.path("s001"), "nothing is deleted")
	require.False(t, h.held(h.files, "s001"), "a device that has it keeps it and sends it")

	h.exec(`UPDATE storage_problems SET found_at = NOW() - INTERVAL '31 days' WHERE session_id = 's002'`)
	require.Equal(t, "silent", sender("s002"))
	h.exec(`UPDATE storage_problems SET told_at = NOW() - INTERVAL '31 days' WHERE session_id = 's002'`)
	require.Equal(t, "silent", sender("s002"), "it heard of it once and never came back")
	h.exec(`UPDATE devices SET last_sync = NOW()`)
	require.Empty(t, sender("s002"))
	h.exec(`UPDATE devices SET revoked_at = NOW()`)
	require.Equal(t, "revoked", sender("s002"))
	require.NoError(t, h.files.AcceptLoss(t.Context(), []string{"s002"}))

	job := h.do(h.files.Check(t.Context(), ReadAll))
	require.Zero(t, job.Failed, "a loss is told once")
	require.EqualValues(t, 2, job.Lost)
	require.EqualValues(t, 6, job.DoneFiles)
	require.Equal(t, "2", h.text(`SELECT count(*)::text FROM storage_problems WHERE accepted_at IS NOT NULL`), "a check does not take it back")
	plan, err := h.files.PlanMove(t.Context(), main)
	require.NoError(t, err)
	require.EqualValues(t, 4, plan.AlreadyThere)

	job = h.do(h.files.Move(t.Context(), h.place(h.files, "new"), true))
	require.Equal(t, Done, job.State)
	require.EqualValues(t, 4, job.DoneFiles)
	require.EqualValues(t, 2, job.Lost)
	require.Zero(t, job.Failed)
	require.Equal(t, 1, inside(t, h.old), "the damaged file stays")
	held, err := h.files.Holdings(t.Context())
	require.NoError(t, err)
	require.Len(t, held, 2)
	require.EqualValues(t, 2, held[1].Lost)
	require.EqualValues(t, 2, held[1].Files)

	h.spoil(h.path("s001")) // the same byte again
	h.do(h.files.Check(t.Context(), ReadNear))
	_, lost, err = h.files.Losses(t.Context())
	require.NoError(t, err)
	require.EqualValues(t, 1, lost, "one that is well after all is no loss")
	require.True(t, h.held(h.files, "s001"))
}

// The old copy of a lost file is damaged too, or it would have repaired it.
func TestACleanKeepsTheCopyOfALostFile(t *testing.T) {
	h := newHouse(t, 3)
	h.do(h.files.Move(t.Context(), h.place(h.files, "new"), false))
	old := h.text(`SELECT uri FROM storage_copies WHERE session_id = 's001'`)
	h.spoil(strings.TrimPrefix(old, "file://"))
	require.NoError(t, os.WriteFile(h.path("s001"), []byte("rubbish"), 0o600))
	h.do(h.files.Check(t.Context(), ReadAll))
	h.exec(`UPDATE storage_problems SET told_at = NOW() - INTERVAL '2 days', asked_at = NOW() - INTERVAL '2 hours'`)
	require.NoError(t, h.files.AcceptLoss(t.Context(), []string{"s001"}))
	job := h.do(h.files.Clean(t.Context()))
	require.Zero(t, job.Failed)
	require.EqualValues(t, 1, job.Kept)
	require.EqualValues(t, 2, job.DoneFiles)
	require.Equal(t, 1, inside(t, h.old))
}

func TestHowLongTheRoomLasts(t *testing.T) {
	h := newHouse(t, 4)
	main := h.place(h.files, "main")
	outlook := func(free int64) Outlook {
		main.mu.Lock()
		main.health.Free = free
		main.mu.Unlock()
		out, err := h.files.Outlook(t.Context(), main)
		require.NoError(t, err)
		return out
	}
	const mb, gb = 1 << 20, 1 << 30
	require.Equal(t, Outlook{Days: -1}, outlook(-1), "a cloud does not say")
	require.Equal(t, Outlook{Days: -1}, outlook(gb), "nothing is known after one day")
	require.Equal(t, Outlook{Days: -1, Low: true}, outlook(100*mb))

	h.exec(`UPDATE sessions SET raw_stored = $1, last_activity_at = NOW() - INTERVAL '10 days'`, 100*mb)
	h.exec(`UPDATE sessions SET last_activity_at = NOW() - INTERVAL '50 days' WHERE id = 's000'`)
	require.Equal(t, Outlook{Days: 128}, outlook(gb), "400 MB in 50 days")
	require.Equal(t, Outlook{Days: 25, Low: true}, outlook(200*mb))
	h.exec(`UPDATE sessions SET last_activity_at = NOW() - INTERVAL '900 days' WHERE id = 's000'`)
	require.Equal(t, Outlook{Days: 307}, outlook(gb), "300 MB in the last 90 days")
	h.exec(`UPDATE sessions SET last_activity_at = NOW() - INTERVAL '900 days'`)
	require.Equal(t, Outlook{Days: -1}, outlook(gb))
}

// Everything counts as missing after a place was accepted, so nothing may end that check early.
func TestTheCheckOfAnAcceptedPlaceComesToItsEnd(t *testing.T) {
	h := newHouse(t, 5)
	require.NoError(t, os.Remove(filepath.Join(h.old, markName)))
	main := h.place(h.files, "main")
	main.look(t.Context())
	require.Equal(t, Unmarked, main.Health().Problem.Kind)
	job, err := main.Accept(t.Context())
	require.NoError(t, err)
	require.Equal(t, ByAccept, job.Cause)
	require.Equal(t, "5", h.text(`SELECT count(*)::text FROM storage_problems`))

	_, err = h.files.Clean(t.Context())
	require.ErrorIs(t, err, ErrBusy)
	_, err = h.files.Move(t.Context(), h.place(h.files, "new"), true)
	require.ErrorIs(t, err, ErrBusy)
	_, err = h.files.Check(t.Context(), ReadAll)
	require.ErrorIs(t, err, ErrBusy)
	h.exec(`UPDATE storage_problems SET told_at = NOW() - INTERVAL '2 days', asked_at = NOW() - INTERVAL '1 day'`)
	var early *Problem
	require.ErrorAs(t, h.files.AcceptLoss(t.Context(), []string{"s001"}), &early)
	require.Equal(t, Early, early.Kind, "nobody has looked for it")

	require.NoError(t, h.files.SetRoutine(t.Context(), Never, ReadNear))
	require.NoError(t, h.files.SetState(t.Context(), job.ID, Stopped))
	require.NoError(t, h.files.checkWhenDue(t.Context()))
	active, err := h.files.Active(t.Context())
	require.NoError(t, err)
	require.Nil(t, active)
	require.ErrorAs(t, h.files.AcceptLoss(t.Context(), []string{"s001"}), &early)
	h.exec(`UPDATE storage_jobs SET finished_at = NOW() - INTERVAL '2 hours'`)
	require.NoError(t, h.files.checkWhenDue(t.Context()))
	active, err = h.files.Active(t.Context())
	require.NoError(t, err)
	require.NotNil(t, active, "it comes back, whatever the routine is")
	require.Equal(t, ReadAll, active.Reads)
	require.Equal(t, Done, h.run(h.files, active).State)
	require.Empty(t, h.problems())
	r, err := h.files.Routine(t.Context())
	require.NoError(t, err)
	require.Nil(t, r.Next)
}

// One place that is away does not keep the files of the others from being looked at.
func TestACheckGoesOnWithoutAPlaceThatIsAway(t *testing.T) {
	h := newHouse(t, 6)
	h.files.patience, h.files.retry = 50*time.Millisecond, time.Millisecond
	old := h.place(h.files, "main")
	require.NoError(t, h.files.Choose(t.Context(), h.place(h.files, "new")))
	for _, id := range []string{"s004", "s005"} { // these are in the new one
		h.push(id, "another "+id)
	}
	h.spoil(h.path("s005"))
	away := h.old + "-away"
	require.NoError(t, os.Rename(h.old, away))
	old.look(t.Context())
	job := h.do(h.files.Check(t.Context(), ReadAll))
	require.Equal(t, Done, job.State)
	require.EqualValues(t, 4, job.Missed)
	require.EqualValues(t, 1, job.Failed)
	require.EqualValues(t, 6, job.DoneFiles)
	require.Equal(t, "s005 damaged", h.problems(), "nothing is said about the files that are away")

	require.NoError(t, os.Rename(away, h.old))
	old.look(t.Context())
	job = h.do(h.files.Check(t.Context(), ReadAll))
	require.Zero(t, job.Missed)
	require.EqualValues(t, 1, job.Failed)
}

// Another server may know the place, or its settings are older than the files.
func TestARoutineSaysNothingAboutAnUnknownPlace(t *testing.T) {
	h := newHouse(t, 3)
	h.exec(`UPDATE sessions SET raw_uri = 's3://elsewhere/a' WHERE id = 's001'`)
	job := h.do(h.files.checkFor(t.Context(), ReadAll, ByRoutine))
	require.EqualValues(t, 1, job.Missed)
	require.Zero(t, job.Failed)
	require.Empty(t, h.problems())
	require.True(t, h.held(h.files, "s000"))
	job = h.do(h.files.Check(t.Context(), ReadAll))
	require.Zero(t, job.Missed)
	require.Equal(t, "s001 unset", h.problems())
}

// What the owner accepted was about the file before.
func TestAnotherFileIsAnotherLoss(t *testing.T) {
	h := newHouse(t, 2)
	h.spoil(h.path("s001"))
	h.do(h.files.Check(t.Context(), ReadAll))
	h.exec(`UPDATE storage_problems SET told_at = NOW() - INTERVAL '2 days', asked_at = NOW() - INTERVAL '1 day', uri = 'file:///before'`)
	require.NoError(t, h.files.AcceptLoss(t.Context(), []string{"s001"}))
	job := h.do(h.files.Check(t.Context(), ReadAll))
	require.EqualValues(t, 1, job.Failed)
	require.Equal(t, "s001 damaged", h.problems())
	trouble, err := h.files.Trouble(t.Context(), "s001")
	require.NoError(t, err)
	require.Nil(t, trouble.Told)
	require.Empty(t, trouble.NoSender)
}

// What cannot be read may be whole.
func TestAFileThatCannotBeReadIsNoLoss(t *testing.T) {
	h := newHouse(t, 2)
	h.exec(`INSERT INTO storage_problems(session_id, kind, uri, told_at, asked_at) SELECT id, 'unreadable', raw_uri, NOW() - INTERVAL '2 days', NOW() - INTERVAL '1 day' FROM sessions WHERE id = 's001'`)
	var early *Problem
	require.ErrorAs(t, h.files.AcceptLoss(t.Context(), []string{"s001"}), &early)
}

// A check that a move ended can still put a repaired file where new files went before.
func TestARepairDoesNotComeInBehindAMove(t *testing.T) {
	h := newHouse(t, 2)
	var s spool
	defer s.Close()
	rows, err := h.files.pool.Query(t.Context(), `SELECT `+oneColumns+` FROM sessions s WHERE id = 's001'`)
	require.NoError(t, err)
	o, err := pgx.CollectOneRow(rows, scanOne)
	require.NoError(t, err)
	require.NoError(t, h.files.copyOut(t.Context(), o, &s))
	require.NoError(t, h.files.Choose(t.Context(), h.place(h.files, "new")))
	_, err = h.files.shift(t.Context(), o, h.place(h.files, "main"), "", &s, &repair{job: 7})
	require.ErrorIs(t, err, errMoved)
	require.Equal(t, o.uri, h.text(`SELECT raw_uri FROM sessions WHERE id = 's001'`))
	require.Equal(t, 2, inside(t, h.old), "what it wrote is gone again")
}

func TestAnOldListIsReadAgain(t *testing.T) {
	h := newHouse(t, 3)
	c := h.inCloud()
	job, err := h.files.Check(t.Context(), ReadNear)
	require.NoError(t, err)
	r := &run{f: h.files, job: job, away: map[string]time.Time{}, listed: map[string]int64{}, listedAt: time.Now().Add(-2 * listAge)}
	require.NoError(t, r.check(t.Context()))
	require.EqualValues(t, 1, c.lists.Load())
	require.WithinDuration(t, time.Now(), r.listedAt, time.Minute)
	require.Len(t, r.listed, 3)
}
