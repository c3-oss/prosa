package handlers

import (
	"context"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
	"github.com/c3-oss/prosa/internal/runs"
	"github.com/c3-oss/prosa/internal/server/auth"
)

type runsLab struct {
	ctx           context.Context
	pool          *pgxpool.Pool
	owner, laptop prosav1connect.RunsServiceClient
	studio, other prosav1connect.RunnerServiceClient
	devices       prosav1connect.DevicesServiceClient
	offer         *prosav1.Machine
	boards        prosav1connect.BoardsServiceClient
	crew          prosav1connect.AgentsServiceClient
	url           string
	as            func(token string) connect.ClientOption
}

func newRunsLab(t *testing.T) *runsLab {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	t.Cleanup(cancel)
	pool := newHandlersPostgresPool(t, ctx)
	svc := auth.New(pool, "admin", "http://panel.test")
	insertDeviceToken(t, ctx, pool, "studio", "studio-token")
	_, err := pool.Exec(ctx, `INSERT INTO devices(id, hostname, machine_id, friendly_name, fingerprinted_at) VALUES ('laptop', 'l', 'l', 'Laptop', NOW())`)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO device_tokens(token_hash, device_id) VALUES ($1, 'laptop')`, auth.HashBearer("laptop-token"))
	require.NoError(t, err)

	h := NewRunsHandler(pool)
	t.Cleanup(h.Close)
	mux := http.NewServeMux()
	with := connect.WithInterceptors(auth.Interceptor(svc))
	mux.Handle(prosav1connect.NewRunsServiceHandler(h, with))
	mux.Handle(prosav1connect.NewRunnerServiceHandler(NewRunnerHandler(h), with))
	mux.Handle(prosav1connect.NewBoardsServiceHandler(NewBoardsHandler(h), with))
	mux.Handle(prosav1connect.NewAgentsServiceHandler(NewAgentsHandler(h), with))
	mux.Handle(prosav1connect.NewDevicesServiceHandler(NewDevicesHandler(pool), with))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	as := func(token string) connect.ClientOption {
		return connect.WithInterceptors(connect.UnaryInterceptorFunc(func(next connect.UnaryFunc) connect.UnaryFunc {
			return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
				req.Header().Set("Authorization", token)
				return next(ctx, req)
			}
		}))
	}
	return &runsLab{
		ctx: ctx, pool: pool, url: srv.URL, as: as,
		boards:  prosav1connect.NewBoardsServiceClient(srv.Client(), srv.URL, as("Admin admin")),
		crew:    prosav1connect.NewAgentsServiceClient(srv.Client(), srv.URL, as("Admin admin")),
		owner:   prosav1connect.NewRunsServiceClient(srv.Client(), srv.URL, as("Admin admin")),
		laptop:  prosav1connect.NewRunsServiceClient(srv.Client(), srv.URL, as("Bearer laptop-token")),
		studio:  prosav1connect.NewRunnerServiceClient(srv.Client(), srv.URL, as("Bearer studio-token")),
		other:   prosav1connect.NewRunnerServiceClient(srv.Client(), srv.URL, as("Bearer laptop-token")),
		devices: prosav1connect.NewDevicesServiceClient(srv.Client(), srv.URL, as("Admin admin")),
		offer: &prosav1.Machine{
			MaxFreedom: runs.Edit, MaxRunning: 1, MaxCostRun: 2,
			Agents:  []*prosav1.MachineAgent{{Name: "claude-code", Efforts: []string{"low"}}, {Name: "codex", Models: []string{"gpt-6"}, Problem: "Codex is not logged in"}},
			Folders: []*prosav1.MachineFolder{{Path: "/w/shop", Git: true, Remote: "github.com/marlow/shop", Branch: "main"}, {Path: "/w/notes"}},
		},
	}
}

func (l *runsLab) poll(t *testing.T, done ...string) []*prosav1.RunOrder {
	t.Helper()
	res, err := l.studio.Poll(l.ctx, connect.NewRequest(&prosav1.PollRequest{Machine: l.offer, DoneKeys: done, NoWait: true}))
	require.NoError(t, err)
	return res.Msg.Orders
}

func (l *runsLab) ask(folder, freedom, prompt string) *prosav1.CreateRunRequest {
	return &prosav1.CreateRunRequest{DeviceId: "studio", Folder: folder, Agent: "claude-code", Freedom: freedom, Prompt: prompt, AskedBy: "Marlow"}
}

func (l *runsLab) create(t *testing.T, req *prosav1.CreateRunRequest) *prosav1.Run {
	t.Helper()
	res, err := l.owner.CreateRun(l.ctx, connect.NewRequest(req))
	require.NoError(t, err)
	return res.Msg.Run
}

func (l *runsLab) report(t *testing.T, seq, message int64, run *prosav1.Run) {
	t.Helper()
	_, err := l.studio.Report(l.ctx, connect.NewRequest(&prosav1.ReportRequest{Run: run, MessageId: message, Seq: seq}))
	require.NoError(t, err)
}

func (l *runsLab) get(t *testing.T, id string) *prosav1.GetRunResponse {
	t.Helper()
	res, err := l.owner.GetRun(l.ctx, connect.NewRequest(&prosav1.GetRunRequest{Id: id}))
	require.NoError(t, err)
	return res.Msg
}

// done is a run that got to its end.
func (l *runsLab) done(t *testing.T, freedom string) *prosav1.Run {
	t.Helper()
	l.poll(t)
	run := l.create(t, l.ask("/w/shop", freedom, "one"))
	l.poll(t, l.poll(t)[0].Key)
	l.report(t, 1, l.get(t, run.Id).Messages[0].Id, &prosav1.Run{Id: run.Id, State: runs.Done, SessionId: "s1"})
	return run
}

func TestRunsStayInsideWhatTheMachineOffers(t *testing.T) {
	l := newRunsLab(t)
	_, err := l.owner.CreateRun(l.ctx, connect.NewRequest(l.ask("/w/shop", "", "hi")))
	require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err), "a device without a runner takes nothing")
	l.poll(t)

	for name, tc := range map[string]struct {
		change func(*prosav1.CreateRunRequest)
		says   string
	}{
		"folder outside":   {func(r *prosav1.CreateRunRequest) { r.Folder = "/w/secret" }, "not open to prosa"},
		"folder by dots":   {func(r *prosav1.CreateRunRequest) { r.Folder = "/w/shop/../secret" }, "not open to prosa"},
		"folder by prefix": {func(r *prosav1.CreateRunRequest) { r.Folder = "/w/shopping" }, "not open to prosa"},
		"too much freedom": {func(r *prosav1.CreateRunRequest) { r.Freedom = runs.Full }, "this much freedom"},
		"unknown freedom":  {func(r *prosav1.CreateRunRequest) { r.Freedom = "yolo" }, "look, edit or full"},
		"no number":        {func(r *prosav1.CreateRunRequest) { r.LimitUsd = math.NaN() }, "amount of dollars"},
		"no such profile":  {func(r *prosav1.CreateRunRequest) { r.Profile = "work" }, "no profile called"},
		"model of another": {func(r *prosav1.CreateRunRequest) { r.Model = "gpt-6" }, "a model of another agent"},
		"unknown agent":    {func(r *prosav1.CreateRunRequest) { r.Agent = "bash" }, "does not offer"},
		"agent with a problem": {
			func(r *prosav1.CreateRunRequest) { r.Agent = "codex" }, "not logged in",
		},
		"unknown effort": {func(r *prosav1.CreateRunRequest) { r.Effort = "--yolo" }, "no effort"},
		"flag as model":  {func(r *prosav1.CreateRunRequest) { r.Model = "--settings=x" }, "name of a model"},
		"over the limit": {func(r *prosav1.CreateRunRequest) { r.LimitUsd = 3 }, "$2.00"},
		"nothing asked":  {func(r *prosav1.CreateRunRequest) { r.Prompt = " \n" }, "write what"},
		"unknown source": {func(r *prosav1.CreateRunRequest) { r.ResumeSessionId = "nope" }, "not here"},
	} {
		t.Run(name, func(t *testing.T) {
			req := l.ask("/w/shop", "", "hi")
			tc.change(req)
			_, err := l.owner.CreateRun(l.ctx, connect.NewRequest(req))
			require.ErrorContains(t, err, tc.says)
		})
	}
	require.Empty(t, l.poll(t))

	run := l.create(t, l.ask("/w/shop/web", "", "hi"))
	require.Equal(t, runs.Look, run.Freedom, "the least freedom is what you get without asking")
	require.True(t, run.OwnCopy)
	require.InDelta(t, 2, run.LimitUsd, 0, "the limit of the machine holds when none is asked for")
	require.Equal(t, "github.com/marlow/shop", run.ProjectRemote)
	require.Equal(t, "Marlow", run.AskedBy)
}

func TestOneDeviceCannotStartOnAnother(t *testing.T) {
	l := newRunsLab(t)
	l.poll(t)
	req := l.ask("/w/shop", "", "hi")
	req.AskedBy = "Marlow"
	_, err := l.laptop.CreateRun(l.ctx, connect.NewRequest(req))
	require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))

	run := l.create(t, l.ask("/w/shop", "", "hi"))
	for _, action := range []string{"stop", "delete", "start"} {
		_, err = l.laptop.ControlRun(l.ctx, connect.NewRequest(&prosav1.ControlRunRequest{Id: run.Id, Action: action}))
		require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err), action)
	}
	_, err = l.laptop.ReplyToRun(l.ctx, connect.NewRequest(&prosav1.ReplyToRunRequest{Id: run.Id, Body: "more"}))
	require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))

	// A report of another machine changes nothing, and it gets no orders.
	_, err = l.other.Report(l.ctx, connect.NewRequest(&prosav1.ReportRequest{Seq: 9, Run: &prosav1.Run{Id: run.Id, State: runs.Done}}))
	require.NoError(t, err)
	require.Equal(t, runs.Queued, l.get(t, run.Id).Run.State)
	res, err := l.other.Poll(l.ctx, connect.NewRequest(&prosav1.PollRequest{Machine: &prosav1.Machine{}, NoWait: true}))
	require.NoError(t, err)
	require.Empty(t, res.Msg.Orders)

	l.offer.AcceptDevices = true
	l.poll(t)
	got, err := l.laptop.CreateRun(l.ctx, connect.NewRequest(req))
	require.NoError(t, err)
	require.Equal(t, "Laptop", got.Msg.Run.AskedBy, "a device does not choose its name")
	require.Equal(t, "cli", got.Msg.Run.AskedVia)
}

func TestAStartComesUntilAcknowledgedAndRunsInTurn(t *testing.T) {
	l := newRunsLab(t)
	l.poll(t)
	req := l.ask("/w/shop", runs.Edit, "first")
	req.RequestId = "same"
	first := l.create(t, req)
	require.Equal(t, first.Id, l.create(t, req).Id, "a request sent twice makes one run")
	second := l.create(t, l.ask("/w/shop", runs.Edit, "second"))

	got := l.poll(t)
	require.Len(t, got, 1, "one at a time")
	require.Equal(t, first.Id, got[0].Run.Id)
	key := got[0].Key
	require.Equal(t, key, l.poll(t)[0].Key, "it comes again until the machine has it")
	require.Empty(t, l.poll(t, key))

	m := l.get(t, first.Id).Messages[0].Id
	l.report(t, 10, m, &prosav1.Run{Id: first.Id, State: runs.Running, SessionId: "s1", Activity: "Reading"})
	l.report(t, 9, m, &prosav1.Run{Id: first.Id, State: runs.Done})
	require.Equal(t, runs.Running, l.get(t, first.Id).Run.State, "an older report is ignored")

	reply, err := l.owner.ReplyToRun(l.ctx, connect.NewRequest(&prosav1.ReplyToRunRequest{Id: first.Id, Body: "and then this"}))
	require.NoError(t, err)
	require.Equal(t, runs.Running, reply.Msg.Run.State)
	require.Empty(t, l.poll(t), "a reply waits for the run")

	l.report(t, 11, m, &prosav1.Run{Id: first.Id, State: runs.Done, CostUsd: 0.2})
	after := l.get(t, first.Id)
	require.Equal(t, runs.Queued, after.Run.State)
	require.Equal(t, runs.Done, after.Messages[0].Outcome)

	got = l.poll(t)
	require.Len(t, got, 1)
	require.Equal(t, second.Id, got[0].Run.Id, "the older request goes first")
	l.poll(t, got[0].Key)
	l.report(t, 20, l.get(t, second.Id).Messages[0].Id, &prosav1.Run{Id: second.Id, State: runs.Failed, Error: "no"})
	got = l.poll(t)
	require.Len(t, got, 1)
	require.Equal(t, "and then this", got[0].Message.Body)
	require.Equal(t, "s1", got[0].Run.SessionId)
}

func TestTwoRunsNeverEditOneFolderInPlace(t *testing.T) {
	l := newRunsLab(t)
	l.offer.MaxRunning = 5
	l.poll(t)
	l.create(t, l.ask("/w/notes", runs.Edit, "one"))
	l.create(t, l.ask("/w/notes", runs.Edit, "two"))
	l.create(t, l.ask("/w/notes", runs.Look, "look"))
	l.create(t, l.ask("/w/shop", runs.Edit, "own copy"))
	l.create(t, l.ask("/w/shop", runs.Edit, "own copy too"))
	var bodies []string
	for _, o := range l.poll(t) {
		bodies = append(bodies, o.Message.Body)
	}
	require.ElementsMatch(t, []string{"one", "look", "own copy", "own copy too"}, bodies)
}

func TestStopAnswerAndReview(t *testing.T) {
	l := newRunsLab(t)
	l.offer.MaxRunning = 5
	l.poll(t)
	control := func(id, action string) error {
		_, err := l.owner.ControlRun(l.ctx, connect.NewRequest(&prosav1.ControlRunRequest{Id: id, Action: action}))
		return err
	}

	saved := l.ask("/w/shop", "", "later")
	saved.SaveOnly = true
	later := l.create(t, saved)
	require.Equal(t, runs.Saved, later.State)
	require.Empty(t, l.poll(t))
	require.NoError(t, control(later.Id, "start"))
	require.NoError(t, control(later.Id, "stop"))
	require.Equal(t, runs.Stopped, l.get(t, later.Id).Run.State)
	require.Empty(t, l.poll(t), "what was stopped in the queue never starts")

	run := l.create(t, l.ask("/w/shop", runs.Edit, "now"))
	key := l.poll(t)[0].Key
	l.poll(t, key)
	m := l.get(t, run.Id).Messages[0].Id
	l.report(t, 1, m, &prosav1.Run{Id: run.Id, State: runs.Waiting, Question: &prosav1.RunQuestion{Id: "q1", Kind: runs.Permission, Detail: "go test"}})
	require.False(t, l.get(t, run.Id).Run.Seen)
	answer := func(q string) error {
		_, err := l.owner.AnswerRun(l.ctx, connect.NewRequest(&prosav1.AnswerRunRequest{Id: run.Id, QuestionId: q, Allow: true}))
		return err
	}
	require.ErrorContains(t, answer("q0"), "answered already", "an answer is for the question it was given to")
	require.NoError(t, answer("q1"))
	require.ErrorContains(t, answer("q1"), "answered already")
	orders := l.poll(t)
	require.Len(t, orders, 1)
	require.True(t, orders[0].Answer.Allow)
	require.Equal(t, "q1", orders[0].Answer.QuestionId)

	require.ErrorContains(t, control(run.Id, "keep"), "no changes")
	require.NoError(t, control(run.Id, "stop"))
	require.NoError(t, control(run.Id, "stop"))
	orders = l.poll(t, orders[0].Key)
	require.Len(t, orders, 1, "stopping twice is one order")
	require.Equal(t, runs.OrderStop, orders[0].Kind)
	l.report(t, 2, m, &prosav1.Run{Id: run.Id, State: runs.Stopped, Review: runs.ReviewOpen, FilesChanged: 1})
	require.NoError(t, control(run.Id, "keep"))
	require.NoError(t, control(run.Id, "keep"))
	require.ErrorContains(t, control(run.Id, "discard"), "decided already: bringing", "the first decision counts")
	orders = l.poll(t, orders[0].Key)
	require.Len(t, orders, 1)
	require.Equal(t, runs.OrderKeep, orders[0].Kind)
	require.Equal(t, "main", orders[0].Onto, "where the project was when this was decided")
	l.report(t, 3, m, &prosav1.Run{Id: run.Id, State: runs.Stopped, Review: runs.ReviewOpen, FilesChanged: 1})
	require.NotEmpty(t, l.get(t, run.Id).Run.Activity, "a report from before the decision does not hide it")
	l.poll(t, orders[0].Key)
	require.ErrorContains(t, control(run.Id, "discard"), "decided already", "the machine is at it")
	l.report(t, 4, m, &prosav1.Run{Id: run.Id, State: runs.Stopped, Review: runs.ReviewOpen, FilesChanged: 1, Error: "It does not fit."})
	require.NoError(t, control(run.Id, "discard"), "keeping did not work, so there is a new decision")
	require.ErrorContains(t, control(run.Id, "delete"), "stays in the record")
}

func TestAnAnswerSaysAllThatItShould(t *testing.T) {
	one := &prosav1.RunQuestion{Kind: runs.Choice, Choices: []*prosav1.RunChoice{{}}}
	two := &prosav1.RunQuestion{Kind: runs.Choice, Choices: []*prosav1.RunChoice{{}, {}}}
	permission := &prosav1.RunQuestion{Kind: runs.Permission}
	for name, tc := range map[string]struct {
		q    *prosav1.RunQuestion
		a    *prosav1.AnswerRunRequest
		says string
	}{
		"allowed":             {permission, &prosav1.AnswerRunRequest{Allow: true}, ""},
		"refused with a note": {permission, &prosav1.AnswerRunRequest{Note: "Use the other"}, ""},
		"allowed with a note": {permission, &prosav1.AnswerRunRequest{Allow: true, Note: "Use the other"}, "only goes along when you don't allow it"},
		"no answer":           {one, &prosav1.AnswerRunRequest{Allow: true, Answers: []string{" "}}, "choose an answer"},
		"half an answer":      {two, &prosav1.AnswerRunRequest{Allow: true, Answers: []string{"a"}}, "asks 2 things"},
		"both answers":        {two, &prosav1.AnswerRunRequest{Allow: true, Answers: []string{"a", "b"}}, ""},
		"left to the agent":   {two, &prosav1.AnswerRunRequest{}, ""},
	} {
		if err := checkAnswer(tc.q, tc.a); tc.says == "" {
			require.NoError(t, err, name)
		} else {
			require.ErrorContains(t, err, tc.says, name)
		}
	}
}

func TestTheMachineSaysWhereAndWhetherAllArrived(t *testing.T) {
	l := newRunsLab(t)
	l.poll(t)
	req := l.ask("/w/notes/deep/project", runs.Edit, "one")
	run := l.create(t, req)
	require.False(t, run.OwnCopy || run.InPlace, "the list does not have this folder")
	require.False(t, l.poll(t)[0].Run.InPlace, "the machine hears that nobody asked for it")
	m := l.get(t, run.Id).Messages[0].Id
	l.report(t, 1, m, &prosav1.Run{Id: run.Id, State: runs.Running, OwnCopy: true, Unsent: true})
	got := l.get(t, run.Id).Run
	require.True(t, got.OwnCopy)
	require.False(t, got.Unsent, "it is not at its end")
	l.report(t, 2, m, &prosav1.Run{Id: run.Id, State: runs.Done, OwnCopy: true, Unsent: true})
	require.True(t, l.get(t, run.Id).Run.Unsent)
	l.report(t, 3, m, &prosav1.Run{Id: run.Id, State: runs.Done, OwnCopy: true})
	require.False(t, l.get(t, run.Id).Run.Unsent)

	req.InPlace = true
	require.True(t, l.create(t, req).InPlace)
}

func TestAMessageKnowsWhereItBegins(t *testing.T) {
	l := newRunsLab(t)
	l.poll(t)
	run := l.create(t, l.ask("/w/shop", runs.Edit, "one"))
	l.poll(t, l.poll(t)[0].Key)
	m := l.get(t, run.Id).Messages[0].Id
	require.Nil(t, l.get(t, run.Id).Messages[0].TurnsBefore, "the machine has not said it yet")
	for seq, before := range []*int64{new(int64(-1)), new(int64(0)), new(int64(7)), nil} {
		_, err := l.studio.Report(l.ctx, connect.NewRequest(&prosav1.ReportRequest{
			Run: &prosav1.Run{Id: run.Id, State: runs.Running}, MessageId: m, Seq: int64(seq + 1), TurnsBefore: before,
		}))
		require.NoError(t, err)
		require.Equal(t, before, l.get(t, run.Id).Messages[0].TurnsBefore)
	}
}

func TestAnOldRequestDoesNotStartByItself(t *testing.T) {
	l := newRunsLab(t)
	l.poll(t)
	run := l.create(t, l.ask("/w/shop", "", "old"))
	_, err := l.pool.Exec(l.ctx, `UPDATE run_messages SET created_at = NOW() - INTERVAL '13 hours'`)
	require.NoError(t, err)
	require.Empty(t, l.poll(t))
	got := l.get(t, run.Id).Run
	require.Equal(t, runs.Saved, got.State)
	require.Contains(t, got.Error, "12 hours")
}

// The machine never asks again here, so the server has to look by itself.
func TestWorkStopsWaitingWhileItsMachineIsAway(t *testing.T) {
	l := newRunsLab(t)
	begun := l.done(t, runs.Edit)
	_, err := l.owner.ReplyToRun(l.ctx, connect.NewRequest(&prosav1.ReplyToRunRequest{Id: begun.Id, Body: "two"}))
	require.NoError(t, err)
	onItsWay := l.create(t, l.ask("/w/shop", "", "on its way"))
	_, err = l.pool.Exec(l.ctx, `UPDATE run_messages SET sent_at = NOW() WHERE run_id = $1`, onItsWay.Id)
	require.NoError(t, err)
	old := l.create(t, l.ask("/w/shop", "", "old"))
	_, err = l.pool.Exec(l.ctx, `UPDATE run_messages SET created_at = created_at - INTERVAL '13 hours', sent_at = sent_at - INTERVAL '13 hours', finished_at = finished_at - INTERVAL '13 hours'`)
	require.NoError(t, err)
	young := l.create(t, l.ask("/w/shop", "", "young"))

	for range 2 { // two servers on one database
		h := NewRunsHandler(l.pool)
		t.Cleanup(h.Close)
	}
	states := func() []string {
		var out []string
		for _, id := range []string{begun.Id, onItsWay.Id, old.Id, young.Id} {
			out = append(out, l.get(t, id).Run.State)
		}
		return out
	}
	want := []string{runs.Done, runs.Interrupted, runs.Saved, runs.Queued}
	require.Eventually(t, func() bool { return slices.Equal(want, states()) }, 10*time.Second, 50*time.Millisecond)
	require.Contains(t, l.get(t, begun.Id).Run.Error, "was not sent")
}

func TestALateReplyIsNotSent(t *testing.T) {
	l := newRunsLab(t)
	run := l.done(t, runs.Edit)
	_, err := l.owner.ReplyToRun(l.ctx, connect.NewRequest(&prosav1.ReplyToRunRequest{Id: run.Id, Body: "and this"}))
	require.NoError(t, err)
	_, err = l.pool.Exec(l.ctx, `UPDATE run_messages SET created_at = NOW() - INTERVAL '13 hours' WHERE sent_at IS NULL`)
	require.NoError(t, err)
	require.Len(t, l.poll(t), 1, "it counts from when it could go")
	_, err = l.pool.Exec(l.ctx, `UPDATE run_messages SET sent_at = NULL WHERE started_at IS NULL`)
	require.NoError(t, err)
	_, err = l.pool.Exec(l.ctx, `UPDATE run_messages SET finished_at = NOW() - INTERVAL '13 hours' WHERE finished_at IS NOT NULL`)
	require.NoError(t, err)
	require.Empty(t, l.poll(t))
	got := l.get(t, run.Id)
	require.Equal(t, runs.Done, got.Run.State, "the run is how it was")
	require.Contains(t, got.Run.Error, "was not sent")
	require.False(t, got.Run.Seen)
	require.Equal(t, runs.Stopped, got.Messages[1].Outcome)
}

// The page says until when a run waits, and the server has to mean the same.
func TestARunSaysUntilWhenItWaits(t *testing.T) {
	l := newRunsLab(t)
	until := func(id string) time.Time {
		at := l.get(t, id).Run.WaitsUntil
		require.NotNil(t, at)
		return at.AsTime()
	}
	in := func(d time.Duration) time.Time { return time.Now().Add(d) }
	run := l.done(t, runs.Edit)
	require.Nil(t, l.get(t, run.Id).Run.WaitsUntil)
	_, err := l.owner.ReplyToRun(l.ctx, connect.NewRequest(&prosav1.ReplyToRunRequest{Id: run.Id, Body: "and this"}))
	require.NoError(t, err)
	_, err = l.pool.Exec(l.ctx, `UPDATE run_messages SET created_at = NOW() - INTERVAL '5 hours'`)
	require.NoError(t, err)
	_, err = l.pool.Exec(l.ctx, `UPDATE run_messages SET finished_at = NOW() - INTERVAL '2 hours' WHERE finished_at IS NOT NULL`)
	require.NoError(t, err)
	require.WithinDuration(t, in(10*time.Hour), until(run.Id), time.Minute, "since the agent was done with the message before it")

	// A run that never began goes to Later with its first message.
	first := l.create(t, l.ask("/w/shop", "", "one"))
	_, err = l.pool.Exec(l.ctx, `UPDATE run_messages SET created_at = NOW() - INTERVAL '5 hours' WHERE run_id = $1`, first.Id)
	require.NoError(t, err)
	_, err = l.owner.ReplyToRun(l.ctx, connect.NewRequest(&prosav1.ReplyToRunRequest{Id: first.Id, Body: "two"}))
	require.NoError(t, err)
	require.WithinDuration(t, in(7*time.Hour), until(first.Id), time.Minute)
}

// A machine can go to sleep while an order is on its way to it.
func TestAnOrderThatGotLostDoesNotStartDaysLater(t *testing.T) {
	l := newRunsLab(t)
	run := l.done(t, runs.Edit)
	_, err := l.owner.ReplyToRun(l.ctx, connect.NewRequest(&prosav1.ReplyToRunRequest{Id: run.Id, Body: "and this"}))
	require.NoError(t, err)
	l.offer.MaxRunning = 5
	first := l.create(t, l.ask("/w/shop", "", "old"))
	require.Len(t, l.poll(t), 2)
	require.Len(t, l.poll(t), 2, "they come again")
	_, err = l.pool.Exec(l.ctx, `UPDATE run_messages SET created_at = created_at - INTERVAL '13 hours', sent_at = sent_at - INTERVAL '13 hours', finished_at = finished_at - INTERVAL '13 hours'`)
	require.NoError(t, err)
	require.Empty(t, l.poll(t))
	for _, id := range []string{first.Id, run.Id} {
		require.Equal(t, runs.Interrupted, l.get(t, id).Run.State)
		require.Contains(t, l.get(t, id).Run.Error, "may have started there")
	}

	// It had them after all, and says so late.
	reply := l.get(t, run.Id).Messages[1].Id
	l.report(t, 9, reply, &prosav1.Run{Id: run.Id, State: runs.Interrupted, Error: "cut off"})
	got := l.get(t, run.Id)
	require.Equal(t, runs.Interrupted, got.Messages[1].Outcome)
	require.NotNil(t, got.Messages[1].StartedAt)
}

// giveUp are the two ways in which work stops waiting for a machine.
func (l *runsLab) giveUp(t *testing.T) map[string]func() {
	t.Helper()
	return map[string]func(){
		"taken off the list": func() {
			_, err := l.owner.ForgetMachine(l.ctx, connect.NewRequest(&prosav1.ForgetMachineRequest{DeviceId: "studio"}))
			require.NoError(t, err)
		},
		"more than 12 hours": func() {
			_, err := l.pool.Exec(l.ctx, `UPDATE run_messages SET created_at = created_at - INTERVAL '13 hours', sent_at = sent_at - INTERVAL '13 hours', finished_at = finished_at - INTERVAL '13 hours'`)
			require.NoError(t, err)
			require.Empty(t, l.poll(t))
		},
	}
}

// The machine can have work of which it did not say so yet.
func TestWhatWasOnItsWayMayHaveStarted(t *testing.T) {
	for _, why := range []string{"taken off the list", "more than 12 hours"} {
		for how, comesBack := range map[string]func(l *runsLab, key string){
			"says that it has it": func(l *runsLab, key string) { require.Empty(t, l.poll(t, key)) },
			"reports at once":     func(*runsLab, string) {},
		} {
			t.Run(why+", "+how, func(t *testing.T) {
				l := newRunsLab(t)
				l.poll(t)
				run := l.create(t, l.ask("/w/shop", runs.Edit, "one"))
				key := l.poll(t)[0].Key
				_, err := l.owner.ReplyToRun(l.ctx, connect.NewRequest(&prosav1.ReplyToRunRequest{Id: run.Id, Body: "two"}))
				require.NoError(t, err)
				l.giveUp(t)[why]()

				got := l.get(t, run.Id)
				require.Equal(t, runs.Interrupted, got.Run.State)
				require.Contains(t, got.Run.Error, why)
				require.Contains(t, got.Run.Error, "may have started there")
				require.False(t, got.Run.Seen)
				require.Equal(t, runs.Interrupted, got.Messages[0].Outcome)
				require.Equal(t, runs.Stopped, got.Messages[1].Outcome, "nothing starts behind it")

				_, err = l.other.Poll(l.ctx, connect.NewRequest(&prosav1.PollRequest{Machine: l.offer, NoWait: true}))
				require.NoError(t, err)
				move := l.ask("/w/shop", "", "one")
				move.DeviceId = "laptop"
				_, err = l.owner.ChangeRun(l.ctx, connect.NewRequest(&prosav1.ChangeRunRequest{Id: run.Id, Run: move}))
				require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err), "it does not go to another machine")
				for _, action := range []string{"start", "delete"} {
					_, err = l.owner.ControlRun(l.ctx, connect.NewRequest(&prosav1.ControlRunRequest{Id: run.Id, Action: action}))
					require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err), action)
				}
				require.Empty(t, l.poll(t), "it does not go out again")

				comesBack(l, key)
				m := got.Messages[0].Id
				l.report(t, 1, m, &prosav1.Run{Id: run.Id, State: runs.Running, SessionId: "s1"})
				got = l.get(t, run.Id)
				require.Equal(t, runs.Running, got.Run.State)
				require.Empty(t, got.Run.Error)
				require.Nil(t, got.Run.FinishedAt)
				require.Empty(t, got.Messages[0].Outcome)
				l.report(t, 2, m, &prosav1.Run{Id: run.Id, State: runs.Done, SessionId: "s1"})
				got = l.get(t, run.Id)
				require.Equal(t, runs.Done, got.Run.State)
				require.Equal(t, runs.Done, got.Messages[0].Outcome)
				require.Empty(t, got.Messages[0].Error)
				require.Empty(t, l.poll(t))
			})
		}
	}
}

func TestAMachineThatEndedItMeanwhileSaysHow(t *testing.T) {
	l := newRunsLab(t)
	for why := range l.giveUp(t) {
		for _, acknowledged := range []bool{true, false} {
			l.poll(t)
			run := l.create(t, l.ask("/w/shop", runs.Edit, "one"))
			key := l.poll(t)[0].Key
			l.giveUp(t)[why]()
			if acknowledged {
				require.Empty(t, l.poll(t, key))
				require.Equal(t, runs.Queued, l.get(t, run.Id).Run.State)
			}
			l.report(t, 1, l.get(t, run.Id).Messages[0].Id, &prosav1.Run{Id: run.Id, State: runs.Done})
			got := l.get(t, run.Id)
			require.Equal(t, runs.Done, got.Run.State, why)
			require.Equal(t, runs.Done, got.Messages[0].Outcome, why)
			require.NotNil(t, got.Messages[0].StartedAt)
		}
	}
}

func TestSettlingChangesDoesNotHideWhatMayHaveStarted(t *testing.T) {
	l := newRunsLab(t)
	run := l.done(t, runs.Edit)
	first := l.get(t, run.Id).Messages[0].Id
	l.report(t, 2, first, &prosav1.Run{Id: run.Id, State: runs.Done, Review: runs.ReviewOpen})
	_, err := l.owner.ReplyToRun(l.ctx, connect.NewRequest(&prosav1.ReplyToRunRequest{Id: run.Id, Body: "two"}))
	require.NoError(t, err)
	require.Len(t, l.poll(t), 1)
	l.giveUp(t)["taken off the list"]()
	l.report(t, 3, first, &prosav1.Run{Id: run.Id, State: runs.Done, Review: runs.ReviewKept})
	got := l.get(t, run.Id).Run
	require.Equal(t, runs.ReviewKept, got.Review)
	require.Equal(t, runs.Interrupted, got.State)
	require.Contains(t, got.Error, "may have started there")
}

func TestWhatMayHaveStartedNeverGoesToLater(t *testing.T) {
	for _, why := range []string{"taken off the list", "more than 12 hours"} {
		t.Run(why, func(t *testing.T) {
			l := newRunsLab(t)
			l.poll(t)
			run := l.create(t, l.ask("/w/shop", runs.Edit, "one"))
			key := l.poll(t)[0].Key
			require.True(t, l.get(t, run.Id).Messages[0].OnItsWay)
			l.giveUp(t)["more than 12 hours"]()
			require.False(t, l.get(t, run.Id).Messages[0].OnItsWay)
			_, err := l.owner.ReplyToRun(l.ctx, connect.NewRequest(&prosav1.ReplyToRunRequest{Id: run.Id, Body: "two"}))
			require.NoError(t, err)
			l.giveUp(t)[why]()
			got := l.get(t, run.Id)
			require.Equal(t, runs.Interrupted, got.Run.State)
			require.Equal(t, runs.Stopped, got.Messages[1].Outcome)
			_, err = l.owner.ChangeRun(l.ctx, connect.NewRequest(&prosav1.ChangeRunRequest{Id: run.Id, Run: l.ask("/w/shop", runs.Edit, "one")}))
			require.Error(t, err)
			l.poll(t, key)
			l.report(t, 1, got.Messages[0].Id, &prosav1.Run{Id: run.Id, State: runs.Done})
			require.Equal(t, runs.Done, l.get(t, run.Id).Run.State, "what its machine says later counts")
		})
	}
}

func TestAnOldReplyDoesNotEndWhatWasJustSent(t *testing.T) {
	l := newRunsLab(t)
	l.poll(t)
	run := l.create(t, l.ask("/w/shop", runs.Edit, "one"))
	_, err := l.owner.ReplyToRun(l.ctx, connect.NewRequest(&prosav1.ReplyToRunRequest{Id: run.Id, Body: "two"}))
	require.NoError(t, err)
	key := l.poll(t)[0].Key
	_, err = l.pool.Exec(l.ctx, `UPDATE run_messages SET created_at = NOW() - INTERVAL '13 hours'`)
	require.NoError(t, err)
	require.Equal(t, key, l.poll(t)[0].Key, "it comes again, and the reply waits for it")
	require.Equal(t, runs.Queued, l.get(t, run.Id).Run.State)
}

func TestTheOwnerMovesOrDeletesWorkOfAForgottenMachine(t *testing.T) {
	l := newRunsLab(t)
	l.poll(t)
	control := func(by prosav1connect.RunsServiceClient, id, action string) error {
		_, err := by.ControlRun(l.ctx, connect.NewRequest(&prosav1.ControlRunRequest{Id: id, Action: action}))
		return err
	}
	later := l.ask("/w/shop", "", "later")
	later.SaveOnly = true
	saved, onItsWay := l.create(t, later), l.create(t, l.ask("/w/shop", "", "on its way"))
	require.Len(t, l.poll(t), 1)
	stopping := l.create(t, l.ask("/w/shop", "", "stopped on its way"))
	_, err := l.pool.Exec(l.ctx, `UPDATE run_messages SET sent_at = NOW() WHERE run_id = $1`, stopping.Id)
	require.NoError(t, err)
	require.NoError(t, control(l.owner, stopping.Id, "stop"))
	waiting, second := l.create(t, l.ask("/w/shop", "", "waiting")), l.create(t, l.ask("/w/shop", "", "second"))

	_, err = l.owner.ForgetMachine(l.ctx, connect.NewRequest(&prosav1.ForgetMachineRequest{DeviceId: "studio"}))
	require.NoError(t, err)
	for _, id := range []string{onItsWay.Id, stopping.Id} {
		require.Equal(t, runs.Interrupted, l.get(t, id).Run.State, "it may be at work there")
	}
	for _, id := range []string{waiting.Id, second.Id} {
		got := l.get(t, id).Run
		require.Equal(t, runs.Saved, got.State)
		require.Contains(t, got.Error, "taken off the list")
	}
	require.ErrorContains(t, control(l.owner, waiting.Id, "start"), "does not take runs")
	require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(control(l.laptop, saved.Id, "delete")))
	require.NoError(t, control(l.owner, saved.Id, "delete"))
	require.ErrorContains(t, control(l.owner, onItsWay.Id, "delete"), "stays in the record")
	require.NoError(t, control(l.owner, second.Id, "stop"))

	_, err = l.other.Poll(l.ctx, connect.NewRequest(&prosav1.PollRequest{Machine: l.offer, NoWait: true}))
	require.NoError(t, err)
	move := l.ask("/w/shop", "", "waiting")
	move.DeviceId = "laptop"
	_, err = l.owner.ChangeRun(l.ctx, connect.NewRequest(&prosav1.ChangeRunRequest{Id: waiting.Id, Run: move}))
	require.NoError(t, err)

	back := l.poll(t)
	require.Len(t, back, 1, "the machine is back, and none of this is its work any more")
	require.Equal(t, runs.OrderStop, back[0].Kind, "in case it got that one")
	res, err := l.other.Poll(l.ctx, connect.NewRequest(&prosav1.PollRequest{Machine: l.offer, NoWait: true}))
	require.NoError(t, err)
	require.Len(t, res.Msg.Orders, 1)
	require.Equal(t, waiting.Id, res.Msg.Orders[0].Run.Id)
}

func TestAReplyDoesNotStartWhenAForgottenMachineIsBack(t *testing.T) {
	l := newRunsLab(t)
	l.poll(t)
	run := l.create(t, l.ask("/w/shop", runs.Edit, "one"))
	l.poll(t, l.poll(t)[0].Key)
	m := l.get(t, run.Id).Messages[0].Id
	l.report(t, 1, m, &prosav1.Run{Id: run.Id, State: runs.Running, SessionId: "s1"})
	_, err := l.owner.ReplyToRun(l.ctx, connect.NewRequest(&prosav1.ReplyToRunRequest{Id: run.Id, Body: "two"}))
	require.NoError(t, err)
	_, err = l.owner.ForgetMachine(l.ctx, connect.NewRequest(&prosav1.ForgetMachineRequest{DeviceId: "studio"}))
	require.NoError(t, err)
	require.Equal(t, runs.Running, l.get(t, run.Id).Run.State, "only the machine knows how that goes")
	l.report(t, 2, m, &prosav1.Run{Id: run.Id, State: runs.Done, SessionId: "s1"})
	require.Empty(t, l.poll(t))
	got := l.get(t, run.Id)
	require.Equal(t, runs.Done, got.Run.State)
	require.Contains(t, got.Messages[1].Error, "was not sent, because its machine was taken off the list")
}

func TestARevokedMachineLeavesItsWorkToTheOwner(t *testing.T) {
	l := newRunsLab(t)
	l.poll(t)
	run := l.create(t, l.ask("/w/shop", "", "one"))
	_, err := l.devices.Revoke(l.ctx, connect.NewRequest(&prosav1.RevokeRequest{Id: "studio"}))
	require.NoError(t, err)
	require.Equal(t, runs.Saved, l.get(t, run.Id).Run.State)
	_, err = l.owner.ControlRun(l.ctx, connect.NewRequest(&prosav1.ControlRunRequest{Id: run.Id, Action: "delete"}))
	require.NoError(t, err)
}

func TestAReplyIsNotLostToAnEndThatComesAgain(t *testing.T) {
	l := newRunsLab(t)
	l.poll(t)
	for _, state := range []string{runs.Failed, runs.Interrupted, runs.Done} {
		run := l.create(t, l.ask("/w/shop", runs.Edit, "one"))
		l.poll(t, l.poll(t)[0].Key)
		m := l.get(t, run.Id).Messages[0].Id
		end := &prosav1.Run{Id: run.Id, State: state, Error: "why", SessionId: "s-" + state, CostUsd: 1, Review: runs.ReviewOpen}
		l.report(t, 5, m, end)
		_, err := l.owner.ReplyToRun(l.ctx, connect.NewRequest(&prosav1.ReplyToRunRequest{Id: run.Id, Body: "two"}))
		require.NoError(t, err)

		end.Review = runs.ReviewKept
		l.report(t, 6, m, end)
		got := l.get(t, run.Id)
		require.Equal(t, runs.Queued, got.Run.State, state)
		require.Empty(t, got.Run.Error)
		require.Equal(t, runs.ReviewKept, got.Run.Review)
		require.Equal(t, state, got.Messages[0].Outcome)
		orders := l.poll(t)
		require.Len(t, orders, 1)
		require.Equal(t, "two", orders[0].Message.Body)
		l.poll(t, orders[0].Key)
		began := got.Run.StartedAt.AsTime()
		l.report(t, 7, orders[0].Message.Id, &prosav1.Run{Id: run.Id, State: runs.Running})
		require.True(t, l.get(t, run.Id).Run.StartedAt.AsTime().After(began), "the time is the time of this message")
		l.report(t, 8, orders[0].Message.Id, &prosav1.Run{Id: run.Id, State: runs.Done})
	}
}

func TestStoppingAReplyThatIsOnItsWay(t *testing.T) {
	l := newRunsLab(t)
	run := l.done(t, runs.Edit)
	_, err := l.owner.ReplyToRun(l.ctx, connect.NewRequest(&prosav1.ReplyToRunRequest{Id: run.Id, Body: "two"}))
	require.NoError(t, err)
	require.Equal(t, runs.OrderStart, l.poll(t)[0].Kind) // the answer gets lost
	_, err = l.owner.ControlRun(l.ctx, connect.NewRequest(&prosav1.ControlRunRequest{Id: run.Id, Action: runs.OrderStop}))
	require.NoError(t, err)
	stop := l.poll(t)
	require.Len(t, stop, 1)
	require.Equal(t, runs.OrderStop, stop[0].Kind)
	l.report(t, 9, l.get(t, run.Id).Messages[0].Id, &prosav1.Run{Id: run.Id, State: runs.Stopped})
	require.Empty(t, l.poll(t, stop[0].Key))
	got := l.get(t, run.Id)
	require.Equal(t, runs.Done, got.Run.State)
	require.Equal(t, runs.Stopped, got.Messages[1].Outcome)
	require.Nil(t, got.Messages[1].StartedAt)
	l.report(t, 10, got.Messages[0].Id, &prosav1.Run{Id: run.Id, State: runs.Stopped})
	require.Equal(t, runs.Done, l.get(t, run.Id).Run.State)
	l.report(t, 11, got.Messages[0].Id, &prosav1.Run{Id: run.Id, State: runs.Stopped, Error: "It does not fit."})
	require.Equal(t, "It does not fit.", l.get(t, run.Id).Run.Error)
}

func TestFullFreedomDoesNotCarryOver(t *testing.T) {
	l := newRunsLab(t)
	l.offer.MaxFreedom = runs.Full
	run := l.done(t, runs.Full)
	for _, want := range []string{"", runs.Full} {
		_, err := l.owner.ReplyToRun(l.ctx, connect.NewRequest(&prosav1.ReplyToRunRequest{Id: run.Id, Body: "more", Freedom: want}))
		require.NoError(t, err)
	}
	messages := l.get(t, run.Id).Messages
	require.Equal(t, runs.Edit, messages[1].Freedom)
	require.Equal(t, runs.Full, messages[2].Freedom)
}

func TestOneSessionGetsOneRun(t *testing.T) {
	l := newRunsLab(t)
	l.poll(t)
	_, err := l.pool.Exec(l.ctx, `
		INSERT INTO sessions(id, agent, device_id, project_path, started_at, last_activity_at, raw_uri, raw_hash, raw_size)
		VALUES ('s', 'claude-code', 'studio', '/w/shop', NOW(), NOW(), '', '', 0)
	`)
	require.NoError(t, err)
	ids, refusals := make(chan string, 8), make(chan error, 8)
	var all sync.WaitGroup
	for i := range 8 {
		all.Go(func() {
			req := l.ask("", "", "go on")
			req.ResumeSessionId, req.RequestId = "s", []string{"one", "two"}[i%2]
			res, err := l.owner.CreateRun(l.ctx, connect.NewRequest(req))
			if err != nil {
				refusals <- err
				return
			}
			ids <- res.Msg.Run.Id
		})
	}
	all.Wait()
	close(ids)
	close(refusals)
	require.Len(t, ids, 4, "the request that came first gets its run each time")
	first := <-ids
	for id := range ids {
		require.Equal(t, first, id)
	}
	for err := range refusals {
		require.Equal(t, connect.CodeAlreadyExists, connect.CodeOf(err))
	}
}

func TestChangingASavedRunKeepsItsSession(t *testing.T) {
	l := newRunsLab(t)
	l.poll(t)
	_, err := l.pool.Exec(l.ctx, `
		INSERT INTO sessions(id, agent, device_id, project_path, started_at, last_activity_at, raw_uri, raw_hash, raw_size)
		VALUES ('s', 'claude-code', 'studio', '/w/shop', NOW(), NOW(), '', '', 0), ('taken', 'claude-code', 'studio', '/w/shop', NOW(), NOW(), '', '', 0)
	`)
	require.NoError(t, err)
	other := l.ask("", "", "somebody else")
	other.ResumeSessionId = "taken"
	l.create(t, other)
	req := l.ask("", "", "go on")
	req.ResumeSessionId, req.SaveOnly, req.RequestId = "s", true, "one"
	run := l.create(t, req)

	change := func(by prosav1connect.RunsServiceClient, edit func(*prosav1.CreateRunRequest)) (*prosav1.Run, error) {
		req := l.ask("", runs.Edit, "go on, and test it")
		req.ResumeSessionId, req.SaveOnly, req.RequestId = "s", true, "two"
		edit(req)
		res, err := by.ChangeRun(l.ctx, connect.NewRequest(&prosav1.ChangeRunRequest{Id: run.Id, Run: req}))
		if err != nil {
			return nil, err
		}
		return res.Msg.Run, nil
	}
	_, err = change(l.laptop, func(*prosav1.CreateRunRequest) {})
	require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	_, err = change(l.owner, func(r *prosav1.CreateRunRequest) { r.Freedom = runs.Full })
	require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err), "the machine still says how much")
	_, err = change(l.owner, func(r *prosav1.CreateRunRequest) { r.ResumeSessionId = "taken" })
	require.Equal(t, connect.CodeAlreadyExists, connect.CodeOf(err))

	got, err := change(l.owner, func(*prosav1.CreateRunRequest) {})
	require.NoError(t, err)
	require.Equal(t, run.Id, got.Id)
	require.Equal(t, runs.Saved, got.State)
	require.Equal(t, "s", got.SessionId)
	require.Equal(t, runs.Edit, got.Freedom)
	saved := l.get(t, run.Id)
	require.Len(t, saved.Messages, 1)
	require.Equal(t, "go on, and test it", saved.Messages[0].Body)

	start := func(r *prosav1.CreateRunRequest) { r.SaveOnly, r.RequestId = false, "three" }
	for range 2 { // the second is the same request again
		got, err = change(l.owner, start)
		require.NoError(t, err)
		require.Equal(t, runs.Queued, got.State)
	}
	_, err = change(l.owner, func(r *prosav1.CreateRunRequest) { r.RequestId = "four" })
	require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err), "it started, so it is on the record")
}

func TestASavedRunIsNotChangedOverSomebody(t *testing.T) {
	l := newRunsLab(t)
	l.poll(t)
	ask := func(request, prompt string) *prosav1.CreateRunRequest {
		req := l.ask("/w/shop", "", prompt)
		req.RequestId, req.SaveOnly = request, true
		return req
	}
	run := l.create(t, ask("a", "one"))
	seen := l.get(t, run.Id).Run.UpdatedAt
	change := func(request, prompt string, seen *timestamppb.Timestamp) error {
		_, err := l.owner.ChangeRun(l.ctx, connect.NewRequest(&prosav1.ChangeRunRequest{Id: run.Id, Run: ask(request, prompt), Seen: seen}))
		return err
	}
	require.NoError(t, change("b", "two", seen))
	require.ErrorContains(t, change("c", "one, with another model", seen), "somebody changed this run")
	require.Equal(t, "two", l.get(t, run.Id).Messages[0].Body)
	require.NoError(t, change("b", "two", seen), "the same request again is no news")
	require.NoError(t, change("d", "three", l.get(t, run.Id).Run.UpdatedAt))
}

func TestARepeatedRequestChangesNothing(t *testing.T) {
	l := newRunsLab(t)
	l.poll(t)
	ask := func(request, prompt string) *prosav1.CreateRunRequest {
		req := l.ask("/w/shop", "", prompt)
		req.RequestId, req.SaveOnly = request, true
		return req
	}
	run := l.create(t, ask("a", "one"))
	change := func(request, prompt string) {
		res, err := l.owner.ChangeRun(l.ctx, connect.NewRequest(&prosav1.ChangeRunRequest{Id: run.Id, Run: ask(request, prompt)}))
		require.NoError(t, err)
		require.Equal(t, run.Id, res.Msg.Run.Id)
	}
	change("b", "two")
	change("c", "three")
	require.Equal(t, run.Id, l.create(t, ask("a", "one")).Id, "the request that made it still finds it")
	change("b", "two")
	change("c", "three")
	require.Equal(t, "three", l.get(t, run.Id).Messages[0].Body, "an earlier change does not come back")
	all, err := l.owner.ListRuns(l.ctx, connect.NewRequest(&prosav1.ListRunsRequest{}))
	require.NoError(t, err)
	require.Len(t, all.Msg.Runs, 1)

	l.giveUp(t)["taken off the list"]()
	change("c", "three")
	res, err := l.owner.ChangeRun(l.ctx, connect.NewRequest(&prosav1.ChangeRunRequest{Id: run.Id, Run: ask("d", "four")}))
	require.Error(t, err, "a new one needs the machine: %v", res)
}

// A run that waited too long for its machine may have replies behind it.
func TestChangingASavedRunLeavesItsRepliesAlone(t *testing.T) {
	l := newRunsLab(t)
	l.offer.MaxFreedom = runs.Full
	l.poll(t)
	run := l.create(t, l.ask("/w/shop", runs.Look, "find the bug"))
	for _, reply := range []*prosav1.ReplyToRunRequest{{Body: "then fix it", Freedom: runs.Edit}, {Body: "then tidy up", Freedom: runs.Look}} {
		reply.Id = run.Id
		_, err := l.owner.ReplyToRun(l.ctx, connect.NewRequest(reply))
		require.NoError(t, err)
	}
	// The last reply came later than the rest, and still waits with them.
	_, err := l.pool.Exec(l.ctx, `UPDATE run_messages SET created_at = NOW() - INTERVAL '13 hours' WHERE body <> 'then tidy up'`)
	require.NoError(t, err)
	require.Empty(t, l.poll(t))
	require.Equal(t, runs.Saved, l.get(t, run.Id).Run.State)

	asked := func() (out [][2]string) {
		for _, m := range l.get(t, run.Id).Messages {
			out = append(out, [2]string{m.Body, m.Freedom})
		}
		return out
	}
	for _, save := range []bool{true, false} {
		req := l.ask("/w/shop", runs.Full, "find the other bug")
		req.SaveOnly = save
		_, err = l.owner.ChangeRun(l.ctx, connect.NewRequest(&prosav1.ChangeRunRequest{Id: run.Id, Run: req}))
		require.NoError(t, err)
		require.Equal(t, [][2]string{{"find the other bug", runs.Full}, {"then fix it", runs.Edit}, {"then tidy up", runs.Look}}, asked())
	}
	for i, want := range asked() {
		orders := l.poll(t)
		require.Len(t, orders, 1, "one after the other")
		require.Equal(t, want, [2]string{orders[0].Message.Body, orders[0].Message.Freedom})
		l.poll(t, orders[0].Key)
		l.report(t, int64(i+1), orders[0].Message.Id, &prosav1.Run{Id: run.Id, State: runs.Done, SessionId: "s1"})
	}
	require.Empty(t, l.poll(t))
}

func TestStartingASavedRunKeepsWhoAskedForWhat(t *testing.T) {
	for _, change := range []bool{false, true} {
		l := newRunsLab(t)
		l.offer.AcceptDevices = true
		l.poll(t)
		made, err := l.laptop.CreateRun(l.ctx, connect.NewRequest(l.ask("/w/shop", "", "one")))
		require.NoError(t, err)
		id := made.Msg.Run.Id
		_, err = l.laptop.ReplyToRun(l.ctx, connect.NewRequest(&prosav1.ReplyToRunRequest{Id: id, Body: "two"}))
		require.NoError(t, err)
		_, err = l.pool.Exec(l.ctx, `UPDATE run_messages SET created_at = NOW() - INTERVAL '13 hours'`)
		require.NoError(t, err)
		require.Empty(t, l.poll(t))
		before := l.get(t, id)
		require.Equal(t, runs.Saved, before.Run.State)

		if change {
			_, err = l.owner.ChangeRun(l.ctx, connect.NewRequest(&prosav1.ChangeRunRequest{Id: id, Run: l.ask("/w/shop", "", "another one")}))
		} else {
			_, err = l.owner.ControlRun(l.ctx, connect.NewRequest(&prosav1.ControlRunRequest{Id: id, Action: "start", AskedBy: "Marlow"}))
		}
		require.NoError(t, err)
		after := l.get(t, id)
		require.WithinDuration(t, time.Now().Add(runs.StartWaits), after.Run.WaitsUntil.AsTime(), time.Minute, "the 12 hours begin again")
		for i, m := range after.Messages {
			if i == 0 && change {
				require.Equal(t, []string{"Marlow", "panel"}, []string{m.AskedBy, m.AskedVia}, "these are the words of the change")
				continue
			}
			require.Equal(t, []string{"Laptop", "cli"}, []string{m.AskedBy, m.AskedVia})
			require.Equal(t, before.Messages[i].CreatedAt.AsTime(), m.CreatedAt.AsTime())
		}

		for i := range after.Messages {
			orders := l.poll(t)
			require.Len(t, orders, 1)
			require.Equal(t, []string{"Marlow", "Marlow", "panel"}, []string{orders[0].AskedBy, orders[0].Message.AskedBy, orders[0].Message.AskedVia},
				"the log of the machine names who let it start")
			l.poll(t, orders[0].Key)
			l.report(t, int64(i+1), orders[0].Message.Id, &prosav1.Run{Id: id, State: runs.Done, SessionId: "s1"})
		}
	}
}

func TestHandoverIsTheEndOfTheConversation(t *testing.T) {
	l := newRunsLab(t)
	l.poll(t)
	_, err := l.pool.Exec(l.ctx, `
		INSERT INTO sessions(id, agent, device_id, started_at, last_activity_at, raw_uri, raw_hash, raw_size) VALUES ('s', 'codex', 'laptop', NOW(), NOW(), '', '', 0)
	`)
	require.NoError(t, err)
	for i, content := range []string{strings.Repeat("x", handoverBytes), "the plan", "do it"} {
		_, err = l.pool.Exec(l.ctx, `INSERT INTO turns(session_id, role, ts, content) VALUES ('s', $1, NOW() + make_interval(secs => $2), $3)`, []string{"assistant", "user"}[i%2], i, content)
		require.NoError(t, err)
	}
	req := l.ask("/w/shop", "", "go on")
	req.ContextSessionId = "s"
	l.create(t, req)
	text := l.poll(t)[0].Context
	require.True(t, strings.HasPrefix(text, "(What came before is left out.)"))
	require.Contains(t, text, "User: the plan\n\nAgent: do it")
}

func TestASessionGoesOnWithAModelOfItsAgent(t *testing.T) {
	l := newRunsLab(t)
	l.poll(t)
	_, err := l.pool.Exec(l.ctx, `
		INSERT INTO sessions(id, agent, profile, device_id, project_path, started_at, last_activity_at, raw_uri, raw_hash, raw_size)
		VALUES ('s', 'claude-code', 'work', 'studio', '/w/shop', NOW(), NOW(), '', '', 0)
	`)
	require.NoError(t, err)
	req := l.ask("", "", "go on")
	req.ResumeSessionId, req.Model = "s", "gpt-6"
	_, err = l.owner.CreateRun(l.ctx, connect.NewRequest(req))
	require.ErrorContains(t, err, "a model of another agent")
	req.Model = "one-that-nobody-lists"
	require.Equal(t, "work", l.create(t, req).Profile, "it keeps the profile it has")
}
