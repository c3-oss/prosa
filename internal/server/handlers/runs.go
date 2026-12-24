package handlers

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"path"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
	"github.com/c3-oss/prosa/internal/runs"
	"github.com/c3-oss/prosa/internal/server/auth"
	"github.com/c3-oss/prosa/pkg/session"
)

const (
	maxPromptBytes = 200 << 10
	// machineAway is how long a machine may be silent. It asks for orders at
	// least every half minute.
	machineAway = 50 * time.Second
)

// RunsHandler implements RunsService and RunnerService.
type RunsHandler struct {
	prosav1connect.UnimplementedRunsServiceHandler
	pool *pgxpool.Pool
	feed *runFeed
}

func NewRunsHandler(pool *pgxpool.Pool) *RunsHandler {
	h := &RunsHandler{pool: pool, feed: newRunFeed(pool)}
	go h.lookForOld()
	return h
}

// Close ends every wait, the connection behind them and the look for old work.
func (h *RunsHandler) Close() { h.feed.close() }

func invalid(format string, args ...any) error {
	return connect.NewError(connect.CodeInvalidArgument, fmt.Errorf(format, args...))
}

func refused(format string, args ...any) error {
	return connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf(format, args...))
}

func internal(err error) error {
	var known *connect.Error
	if errors.As(err, &known) {
		return err
	}
	return connect.NewError(connect.CodeInternal, err)
}

// asker is who a request comes from.
type asker struct {
	owner    bool
	device   string
	by, from string
}

func (h *RunsHandler) asker(ctx context.Context, named string) (asker, error) {
	if auth.IsOwner(ctx) {
		if named = strings.TrimSpace(named); named == "" {
			named = "owner"
		}
		return asker{owner: true, by: named, from: "panel"}, nil
	}
	device, ok := auth.DeviceFromContext(ctx)
	if !ok {
		return asker{}, connect.NewError(connect.CodeUnauthenticated, errors.New("missing device or owner context"))
	}
	a := asker{device: device, by: device, from: "cli"}
	if err := h.pool.QueryRow(ctx, `SELECT COALESCE(NULLIF(friendly_name, ''), hostname) FROM devices WHERE id = $1`, device).Scan(&a.by); err != nil {
		return asker{}, internal(err)
	}
	return a, nil
}

// mayUse says whether the asker may start things on a machine or steer them.
// A device always may on itself, and elsewhere only where that is allowed, so
// that one stolen token does not open every machine.
func (a asker) mayUse(m *prosav1.Machine) error {
	if a.owner || a.device == m.DeviceId || m.AcceptDevices {
		return nil
	}
	return connect.NewError(connect.CodePermissionDenied, fmt.Errorf(
		"%s takes runs only from the panel and from itself. To change that, run there: prosa runner on --from-devices", m.Name,
	))
}

// --- machines ----------------------------------------------------------------

const machineQuery = `
	SELECT r.offer, r.last_seen, COALESCE(NULLIF(d.friendly_name, ''), d.hostname), r.device_id,
	       (SELECT COUNT(*) FROM runs x WHERE x.device_id = r.device_id AND x.state = 'running'),
	       (SELECT COUNT(*) FROM runs x WHERE x.device_id = r.device_id AND x.state = 'queued')
	FROM runners r JOIN devices d ON d.id = r.device_id
	WHERE d.revoked_at IS NULL`

func scanMachine(row pgx.Row) (*prosav1.Machine, error) {
	var (
		offer           []byte
		seen            time.Time
		name, device    string
		running, queued int32
	)
	if err := row.Scan(&offer, &seen, &name, &device, &running, &queued); err != nil {
		return nil, err
	}
	m := &prosav1.Machine{}
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(offer, m); err != nil {
		return nil, fmt.Errorf("offer of %s: %w", device, err)
	}
	m.DeviceId, m.Name, m.Running, m.Queued = device, name, running, queued
	m.LastSeen, m.Online = timestamppb.New(seen), time.Since(seen) < machineAway
	return m, nil
}

func (h *RunsHandler) machine(ctx context.Context, device string) (*prosav1.Machine, error) {
	return h.machineIn(ctx, h.pool, device)
}

func (h *RunsHandler) machineIn(ctx context.Context, q querier, device string) (*prosav1.Machine, error) {
	m, err := h.listed(ctx, q, device)
	if err == nil && m == nil {
		return nil, takesNoRuns()
	}
	return m, err
}

// listed is a machine, or nil when it is not on the list.
func (h *RunsHandler) listed(ctx context.Context, q querier, device string) (*prosav1.Machine, error) {
	m, err := scanMachine(q.QueryRow(ctx, machineQuery+` AND r.device_id = $1`, device))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil //nolint:nilnil // that is an answer
	}
	if err != nil {
		return nil, internal(err)
	}
	return m, nil
}

func takesNoRuns() error {
	return refused("this machine does not take runs. Run there: prosa runner on <folder>")
}

// stays keeps a machine on the list until tx ends, and says whether it is there.
func stays(ctx context.Context, tx pgx.Tx, device string) (bool, error) {
	tag, err := tx.Exec(ctx, `SELECT 1 FROM runners WHERE device_id = $1 FOR SHARE`, device)
	return tag.RowsAffected() > 0, err
}

func (h *RunsHandler) ListMachines(ctx context.Context, _ *connect.Request[prosav1.ListMachinesRequest]) (*connect.Response[prosav1.ListMachinesResponse], error) {
	if _, err := h.asker(ctx, ""); err != nil {
		return nil, err
	}
	rows, err := h.pool.Query(ctx, machineQuery+` ORDER BY r.last_seen DESC`)
	if err != nil {
		return nil, internal(err)
	}
	machines, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*prosav1.Machine, error) { return scanMachine(row) })
	if err != nil {
		return nil, internal(err)
	}
	return connect.NewResponse(&prosav1.ListMachinesResponse{Machines: machines}), nil
}

func (h *RunsHandler) ForgetMachine(ctx context.Context, req *connect.Request[prosav1.ForgetMachineRequest]) (*connect.Response[prosav1.ForgetMachineResponse], error) {
	who, err := h.asker(ctx, "")
	if err != nil {
		return nil, err
	}
	if !who.owner && who.device != req.Msg.DeviceId {
		return nil, connect.NewError(connect.CodePermissionDenied, errors.New("a device can only forget itself"))
	}
	if err := h.begin(ctx, func(tx pgx.Tx) error { return h.takeOff(ctx, tx, req.Msg.DeviceId) }); err != nil {
		return nil, internal(err)
	}
	return connect.NewResponse(&prosav1.ForgetMachineResponse{}), nil
}

// --- runs ----------------------------------------------------------------------

const runColumns = `id, device_id, title, agent, profile, folder, project_remote, model, effort, freedom, own_copy, in_place, limit_usd,
	state, session_id, unsent, resume_session_id, context_session_id, activity, live_text, question, error, cost_usd,
	branch, review, files_changed, lines_added, lines_removed, asked_by, asked_via, seen,
	created_at, started_at, finished_at, updated_at,
	COALESCE((SELECT c.board_id || '/' || c.number FROM cards c WHERE c.id = runs.card_id), ''), COALESCE((SELECT c.title FROM cards c WHERE c.id = runs.card_id), ''),
	COALESCE(agent_id, ''), agent_version,
	COALESCE((SELECT v.name FROM agent_versions v WHERE v.agent_id = runs.agent_id AND v.version = runs.agent_version), ''),
	COALESCE((SELECT v.face FROM agent_versions v WHERE v.agent_id = runs.agent_id AND v.version = runs.agent_version), ''),
	ARRAY(SELECT s->>'name' FROM jsonb_array_elements(COALESCE(skills, '[]')) s)`

func scanRun(row pgx.Row) (*prosav1.Run, error) {
	var (
		r                 prosav1.Run
		question          []byte
		created, updated  time.Time
		started, finished *time.Time
	)
	if err := row.Scan(
		&r.Id, &r.DeviceId, &r.Title, &r.Agent, &r.Profile, &r.Folder, &r.ProjectRemote, &r.Model, &r.Effort, &r.Freedom, &r.OwnCopy, &r.InPlace, &r.LimitUsd,
		&r.State, &r.SessionId, &r.Unsent, &r.ResumeSessionId, &r.ContextSessionId, &r.Activity, &r.LiveText, &question, &r.Error, &r.CostUsd,
		&r.Branch, &r.Review, &r.FilesChanged, &r.LinesAdded, &r.LinesRemoved, &r.AskedBy, &r.AskedVia, &r.Seen,
		&created, &started, &finished, &updated,
		&r.Card, &r.CardTitle, &r.AgentId, &r.AgentVersion, &r.AgentName, &r.AgentFace, &r.Skills,
	); err != nil {
		return nil, err
	}
	if question != nil {
		r.Question = &prosav1.RunQuestion{}
		if err := protojson.Unmarshal(question, r.Question); err != nil {
			return nil, fmt.Errorf("question of %s: %w", r.Id, err)
		}
	}
	r.CreatedAt, r.UpdatedAt = timestamppb.New(created), timestamppb.New(updated)
	r.StartedAt, r.FinishedAt = stampOrNil(started), stampOrNil(finished)
	return &r, nil
}

func stampOrNil(t *time.Time) *timestamppb.Timestamp {
	if t == nil {
		return nil
	}
	return timestamppb.New(*t)
}

// find reads the one run whose ID starts with id.
func (h *RunsHandler) find(ctx context.Context, id string) (*prosav1.Run, error) {
	if id = strings.ToLower(strings.TrimSpace(id)); id == "" {
		return nil, invalid("which run? Give its ID")
	}
	rows, err := h.pool.Query(ctx, `SELECT `+runColumns+` FROM runs WHERE left(id, length($1)) = $1 ORDER BY id LIMIT 2`, id)
	if err != nil {
		return nil, internal(err)
	}
	found, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*prosav1.Run, error) { return scanRun(row) })
	switch {
	case err != nil:
		return nil, internal(err)
	case len(found) == 0:
		return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("there is no run %s", id))
	case len(found) > 1 && found[0].Id != id:
		return nil, invalid("more than one run starts with %s. Give more of the ID", id)
	}
	return found[0], nil
}

func newRunID() string { return strings.ToLower(rand.Text()[:10]) }

func (h *RunsHandler) CreateRun(ctx context.Context, req *connect.Request[prosav1.CreateRunRequest]) (*connect.Response[prosav1.CreateRunResponse], error) {
	msg := req.Msg
	who, err := h.asker(ctx, msg.AskedBy)
	if err != nil {
		return nil, err
	}
	prompt, err := checkPrompt(msg.Prompt)
	if err != nil {
		return nil, err
	}
	// The same request again gets its run, which may have the session by now.
	if id, err := askedBefore(ctx, h.pool, msg.RequestId); err != nil {
		return nil, internal(err)
	} else if id != "" {
		run, err := h.find(ctx, id)
		if err != nil {
			return nil, err
		}
		return connect.NewResponse(&prosav1.CreateRunResponse{Run: run}), nil
	}
	m, err := h.machine(ctx, msg.DeviceId)
	if err != nil {
		return nil, err
	}
	if err := who.mayUse(m); err != nil {
		return nil, err
	}
	run := &prosav1.Run{
		Id: newRunID(), DeviceId: m.DeviceId, Title: runs.Title(prompt), Agent: msg.Agent, Profile: msg.Profile,
		Folder: path.Clean(msg.Folder), Model: strings.TrimSpace(msg.Model), Effort: msg.Effort, Freedom: msg.Freedom,
		InPlace: msg.InPlace, LimitUsd: msg.LimitUsd, State: runs.Queued, ResumeSessionId: msg.ResumeSessionId, ContextSessionId: msg.ContextSessionId,
		AskedBy: who.by, AskedVia: who.from,
	}
	if run.Freedom == "" {
		run.Freedom = runs.Look
	}
	if msg.SaveOnly {
		run.State = runs.Saved
	}
	if err := h.checkSource(ctx, run); err != nil {
		return nil, err
	}
	if err := checkOffer(m, run); err != nil {
		return nil, err
	}

	err = pgx.BeginFunc(ctx, h.pool, func(tx pgx.Tx) error {
		if there, err := stays(ctx, tx, run.DeviceId); err != nil {
			return err
		} else if !there {
			return takesNoRuns()
		}
		if run.ResumeSessionId != "" {
			// Two people who continue one session at once get one run.
			if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, run.ResumeSessionId); err != nil {
				return err
			}
			if id, err := askedBefore(ctx, tx, msg.RequestId); err != nil || id != "" {
				run.Id = id
				return err
			}
			if err := sessionIsFree(ctx, tx, run.ResumeSessionId); err != nil {
				return err
			}
		}
		tag, err := tx.Exec(ctx, `
			INSERT INTO runs(id, request_id, device_id, title, agent, profile, folder, project_remote, model, effort, freedom, own_copy, in_place, limit_usd,
			                 state, session_id, resume_session_id, context_session_id, asked_by, asked_via)
			VALUES ($1, NULLIF($2, ''), $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20)
			ON CONFLICT (request_id) DO NOTHING
		`, run.Id, msg.RequestId, run.DeviceId, run.Title, run.Agent, run.Profile, run.Folder, run.ProjectRemote, run.Model, run.Effort, run.Freedom, run.OwnCopy, run.InPlace,
			run.LimitUsd, run.State, run.SessionId, run.ResumeSessionId, run.ContextSessionId, run.AskedBy, run.AskedVia)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 { // the same request again
			return tx.QueryRow(ctx, `SELECT id FROM runs WHERE request_id = $1`, msg.RequestId).Scan(&run.Id)
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO run_messages(run_id, body, freedom, asked_by, asked_via, held) VALUES ($1, $2, $3, $4, $5, $6)
		`, run.Id, prompt, run.Freedom, who.by, who.from, msg.SaveOnly); err != nil {
			return err
		}
		return tellMachine(ctx, tx, run.DeviceId, run.Id)
	})
	if err != nil {
		return nil, internal(err)
	}
	if run, err = h.find(ctx, run.Id); err != nil {
		return nil, err
	}
	return connect.NewResponse(&prosav1.CreateRunResponse{Run: run}), nil
}

// ChangeRun gives a saved run all that a new one would have. It stays the same
// run, so it keeps the session that it goes on with.
func (h *RunsHandler) ChangeRun(ctx context.Context, req *connect.Request[prosav1.ChangeRunRequest]) (*connect.Response[prosav1.ChangeRunResponse], error) {
	msg := req.Msg.Run
	if msg == nil {
		return nil, invalid("write what the agent should do")
	}
	who, err := h.asker(ctx, msg.AskedBy)
	if err != nil {
		return nil, err
	}
	old, err := h.find(ctx, req.Msg.Id)
	if err != nil {
		return nil, err
	}
	// The same request again gets its answer, whatever its machine takes by now.
	if done, err := askedBefore(ctx, h.pool, msg.RequestId); err != nil {
		return nil, internal(err)
	} else if done == old.Id {
		if old, err = h.change(ctx, old.Id, msg.AskedBy, func(pgx.Tx, *prosav1.Run, *prosav1.Machine, asker) error { return nil }); err != nil {
			return nil, err
		}
		return connect.NewResponse(&prosav1.ChangeRunResponse{Run: old}), nil
	}
	prompt, err := checkPrompt(msg.Prompt)
	if err != nil {
		return nil, err
	}
	m, err := h.machine(ctx, msg.DeviceId)
	if err != nil {
		return nil, err
	}
	if err := who.mayUse(m); err != nil {
		return nil, err
	}
	run := &prosav1.Run{
		DeviceId: m.DeviceId, Title: runs.Title(prompt), Agent: msg.Agent, Profile: msg.Profile,
		Folder: path.Clean(msg.Folder), Model: strings.TrimSpace(msg.Model), Effort: msg.Effort, Freedom: cmp.Or(msg.Freedom, runs.Look),
		InPlace: msg.InPlace, LimitUsd: msg.LimitUsd, State: runs.Queued, ResumeSessionId: msg.ResumeSessionId, ContextSessionId: msg.ContextSessionId,
	}
	if msg.SaveOnly {
		run.State = runs.Saved
	}
	if err := h.checkSource(ctx, run); err != nil {
		return nil, err
	}
	if err := checkOffer(m, run); err != nil {
		return nil, err
	}
	run, err = h.change(ctx, req.Msg.Id, msg.AskedBy, func(tx pgx.Tx, old *prosav1.Run, _ *prosav1.Machine, who asker) error {
		if id, err := askedBefore(ctx, tx, msg.RequestId); err != nil || id == old.Id { // the same request again
			return err
		}
		if old.State != runs.Saved {
			return refused("this run has started already")
		}
		if seen := req.Msg.Seen; seen != nil && !seen.AsTime().Equal(old.UpdatedAt.AsTime()) {
			return connect.NewError(connect.CodeAborted, errors.New("somebody changed this run in the meantime. Look at it before you save yours over it"))
		}
		if there, err := stays(ctx, tx, run.DeviceId); err != nil {
			return err
		} else if !there {
			return takesNoRuns()
		}
		if run.ResumeSessionId != "" && run.ResumeSessionId != old.SessionId {
			if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, run.ResumeSessionId); err != nil {
				return err
			}
			if err := sessionIsFree(ctx, tx, run.ResumeSessionId); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `
			UPDATE runs SET change_requests = change_requests || array_remove(ARRAY[$2::text], ''), device_id = $3, title = $4, agent = $5, profile = $6, folder = $7, project_remote = $8,
				model = $9, effort = $10, freedom = $11, own_copy = $12, in_place = $13, limit_usd = $14, state = $15, session_id = $16,
				resume_session_id = $17, context_session_id = $18, asked_by = $19, asked_via = $20, error = '', seen = TRUE, updated_at = NOW()
			WHERE id = $1
		`, old.Id, msg.RequestId, run.DeviceId, run.Title, run.Agent, run.Profile, run.Folder, run.ProjectRemote, run.Model, run.Effort, run.Freedom, run.OwnCopy, run.InPlace,
			run.LimitUsd, run.State, run.SessionId, run.ResumeSessionId, run.ContextSessionId, who.by, who.from); err != nil {
			return err
		}
		// The form is about what was asked first. Replies behind it stay as they are.
		if _, err := tx.Exec(ctx, `
			UPDATE run_messages SET body = $2, freedom = $3, asked_by = $4, asked_via = $5, created_at = NOW()
			WHERE id = (SELECT MIN(id) FROM run_messages WHERE run_id = $1 AND held)
		`, old.Id, prompt, run.Freedom, who.by, who.from); err != nil {
			return err
		}
		if !msg.SaveOnly {
			if err := letGo(ctx, tx, old.Id, who); err != nil {
				return err
			}
		}
		return tellMachine(ctx, tx, run.DeviceId, old.Id) // it may be another one now
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&prosav1.ChangeRunResponse{Run: run}), nil
}

// letGo puts all that a saved run has to say in the queue. Who asked for it, and
// when, stays as it was.
func letGo(ctx context.Context, tx pgx.Tx, run string, who asker) error {
	_, err := tx.Exec(ctx, `UPDATE run_messages SET held = FALSE, released_at = NOW(), released_by = $2, released_via = $3 WHERE run_id = $1 AND held`, run, who.by, who.from)
	return err
}

// askedBefore is the run a request made or changed, or nothing.
func askedBefore(ctx context.Context, q querier, request string) (id string, err error) {
	if request == "" {
		return "", nil
	}
	err = q.QueryRow(ctx, `SELECT COALESCE((SELECT id FROM runs WHERE request_id = $1 OR $1 = ANY(change_requests) LIMIT 1), '')`, request).Scan(&id)
	return id, err
}

// sessionIsFree refuses a session that a run has already.
func sessionIsFree(ctx context.Context, q querier, session string) error {
	var other string
	if err := q.QueryRow(ctx, `SELECT COALESCE((SELECT id FROM runs WHERE session_id = $1 LIMIT 1), '')`, session).Scan(&other); err != nil {
		return internal(err)
	}
	if other != "" {
		return connect.NewError(connect.CodeAlreadyExists, fmt.Errorf("this session belongs to run %s. Reply there", other))
	}
	return nil
}

func checkPrompt(body string) (string, error) {
	body = strings.TrimSpace(strings.ReplaceAll(body, "\r\n", "\n"))
	switch {
	case body == "":
		return "", invalid("write what the agent should do")
	case len(body) > maxPromptBytes:
		return "", invalid("this text is too long. Put it in a file and name the file")
	case !utf8.ValidString(body) || strings.ContainsRune(body, 0):
		return "", invalid("this text has characters that cannot be sent")
	}
	return body, nil
}

// checkSource reads the session a run goes on with. Its folder and agent are
// the session's, whatever the request says.
func (h *RunsHandler) checkSource(ctx context.Context, run *prosav1.Run) error {
	if run.ResumeSessionId != "" && run.ContextSessionId != "" {
		return invalid("a run goes on with one session or gets one as text, not both")
	}
	if run.ContextSessionId != "" {
		var n int
		if err := h.pool.QueryRow(ctx, `SELECT COUNT(*) FROM sessions WHERE id = $1`, run.ContextSessionId).Scan(&n); err != nil {
			return internal(err)
		}
		if n == 0 {
			return invalid("the session to hand over is not here")
		}
	}
	if run.ResumeSessionId == "" {
		return nil
	}
	var device, agent, profile, folder string
	err := h.pool.QueryRow(ctx, `SELECT device_id, agent, profile, COALESCE(project_path, '') FROM sessions WHERE id = $1`, run.ResumeSessionId).
		Scan(&device, &agent, &profile, &folder)
	if errors.Is(err, pgx.ErrNoRows) {
		return invalid("the session to continue is not here")
	}
	if err != nil {
		return internal(err)
	}
	if device != run.DeviceId {
		return refused("this session is on another machine. Hand it over as text instead")
	}
	run.Agent, run.Profile, run.Folder, run.SessionId = agent, profile, path.Clean(folder), run.ResumeSessionId
	return nil
}

// checkOffer compares a run with what its machine offers. The machine checks
// again, so this is here to answer early and in words.
func checkOffer(m *prosav1.Machine, run *prosav1.Run) error {
	at := slices.IndexFunc(m.Agents, func(a *prosav1.MachineAgent) bool { return a.Name == run.Agent })
	if at < 0 {
		return refused("%s does not offer this agent", m.Name)
	}
	if p := m.Agents[at].Problem; p != "" {
		return refused("%s", p)
	}
	if e := m.Agents[at].Efforts; run.Effort != "" && !slices.Contains(e, run.Effort) {
		return invalid("this agent has no effort called %q", run.Effort)
	}
	if !runs.ValidModel(run.Model) {
		return invalid("%q does not look like the name of a model", run.Model)
	}
	if err := checkFits(m, at, run); err != nil {
		return err
	}
	if err := checkFreedom(m, run.Freedom); err != nil {
		return err
	}
	if !(run.LimitUsd >= 0) || math.IsInf(run.LimitUsd, 0) { // also what is no number
		return invalid("a limit is an amount of dollars")
	}
	if m.MaxCostRun > 0 {
		if run.LimitUsd > m.MaxCostRun {
			return refused("%s allows up to $%.2f per run", m.Name, m.MaxCostRun)
		}
		if run.LimitUsd == 0 {
			run.LimitUsd = m.MaxCostRun
		}
	}
	var folder *prosav1.MachineFolder
	for _, f := range m.Folders {
		if runs.Below(run.Folder, f.Path) && (folder == nil || len(f.Path) > len(folder.Path)) {
			folder = f
		}
	}
	if folder == nil {
		return refused("%s is not open to prosa on %s. Run there: prosa runner allow %s", run.Folder, m.Name, run.Folder)
	}
	// The machine looks again: a project may be too deep to be on the list.
	run.OwnCopy, run.ProjectRemote = folder.Git && !run.InPlace, folder.Remote
	return nil
}

// checkFits refuses a model or a profile that belongs to another agent of the
// machine, which a form may still have after the agent changed. A session goes on
// in the profile it has, also when the machine does not list that one.
func checkFits(m *prosav1.Machine, at int, run *prosav1.Run) error {
	a := m.Agents[at]
	if run.ResumeSessionId == "" && run.Profile != "" && run.Profile != session.DefaultProfile && !slices.Contains(a.Profiles, run.Profile) {
		return invalid("this agent has no profile called %q", run.Profile)
	}
	if run.Model == "" || slices.Contains(a.Models, run.Model) {
		return nil
	}
	if slices.ContainsFunc(m.Agents, func(o *prosav1.MachineAgent) bool { return slices.Contains(o.Models, run.Model) }) {
		return invalid("%s is a model of another agent. Choose one of this agent", run.Model)
	}
	return nil
}

func checkFreedom(m *prosav1.Machine, want string) error {
	if !runs.ValidFreedom(want) {
		return invalid("freedom is look, edit or full")
	}
	if !runs.Within(want, m.MaxFreedom) {
		return refused("%s does not allow this much freedom. To change that, run there: prosa runner on --freedom %s", m.Name, want)
	}
	return nil
}

func (h *RunsHandler) ListRuns(ctx context.Context, req *connect.Request[prosav1.ListRunsRequest]) (*connect.Response[prosav1.ListRunsResponse], error) {
	if _, err := h.asker(ctx, ""); err != nil {
		return nil, err
	}
	limit := req.Msg.Limit
	if limit <= 0 {
		limit = 200
	}
	limit = min(limit, 1000)
	rows, err := h.pool.Query(ctx, `
		SELECT `+runColumns+` FROM runs
		WHERE (cardinality($1::text[]) = 0 OR state = ANY($1)) AND ($2 = '' OR session_id = $2) AND ($3 = '' OR device_id = $3)
		  AND (NOT $5 OR state = 'waiting' OR (review = 'open' AND state IN ('done', 'failed', 'stopped', 'interrupted')))
		ORDER BY updated_at DESC, id LIMIT $4
	`, nonNil(req.Msg.States), req.Msg.SessionId, req.Msg.DeviceId, limit, req.Msg.NeedsYou)
	if err != nil {
		return nil, internal(err)
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*prosav1.Run, error) { return scanRun(row) })
	if err != nil {
		return nil, internal(err)
	}
	return connect.NewResponse(&prosav1.ListRunsResponse{Runs: list}), nil
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func (h *RunsHandler) GetRun(ctx context.Context, req *connect.Request[prosav1.GetRunRequest]) (*connect.Response[prosav1.GetRunResponse], error) {
	if _, err := h.asker(ctx, ""); err != nil {
		return nil, err
	}
	run, err := h.find(ctx, req.Msg.Id)
	if err != nil {
		return nil, err
	}
	if req.Msg.MarkSeen && !run.Seen {
		if _, err := h.pool.Exec(ctx, `UPDATE runs SET seen = TRUE WHERE id = $1`, run.Id); err != nil {
			return nil, internal(err)
		}
	}
	out := &prosav1.GetRunResponse{Run: run}
	rows, err := h.pool.Query(ctx, `SELECT `+messageColumns+` FROM run_messages WHERE run_id = $1 ORDER BY id`, run.Id)
	if err != nil {
		return nil, internal(err)
	}
	out.Messages, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (*prosav1.RunMessage, error) { return scanRunMessage(row) })
	if err != nil {
		return nil, internal(err)
	}
	if run.State == runs.Queued {
		var since *time.Time
		if err := h.pool.QueryRow(ctx, `
			SELECT MIN(CASE WHEN r.card_id IS NULL THEN `+waitsSince+` ELSE `+cardWaitsSince+` END) FROM run_messages m JOIN runs r ON r.id = m.run_id WHERE r.id = $1 AND m.outcome = '' AND m.started_at IS NULL AND NOT m.held
		`, run.Id).Scan(&since); err != nil {
			return nil, internal(err)
		}
		if since != nil {
			run.WaitsUntil = timestamppb.New(since.Add(runs.StartWaits))
		}
	}
	if req.Msg.WithChanges {
		var changes []byte
		if err := h.pool.QueryRow(ctx, `SELECT changes FROM runs WHERE id = $1`, run.Id).Scan(&changes); err != nil {
			return nil, internal(err)
		}
		if changes != nil {
			if err := json.Unmarshal(changes, &out.Changes); err != nil {
				return nil, internal(err)
			}
		}
	}
	return connect.NewResponse(out), nil
}

const messageColumns = `id, run_id, body, freedom, asked_by, asked_via, created_at, started_at, finished_at, outcome, error, cost_usd, turns_before,
	outcome = '' AND sent_at IS NOT NULL AND started_at IS NULL`

func scanRunMessage(row pgx.Row) (*prosav1.RunMessage, error) {
	var (
		m                 prosav1.RunMessage
		created           time.Time
		started, finished *time.Time
	)
	if err := row.Scan(&m.Id, &m.RunId, &m.Body, &m.Freedom, &m.AskedBy, &m.AskedVia, &created, &started, &finished, &m.Outcome, &m.Error, &m.CostUsd, &m.TurnsBefore, &m.OnItsWay); err != nil {
		return nil, err
	}
	m.CreatedAt, m.StartedAt, m.FinishedAt = timestamppb.New(created), stampOrNil(started), stampOrNil(finished)
	return &m, nil
}

// change runs fn on a locked run whose machine the asker may use. There is no
// machine when it is not on the list any more.
func (h *RunsHandler) change(ctx context.Context, id, askedBy string, fn func(tx pgx.Tx, run *prosav1.Run, m *prosav1.Machine, who asker) error) (*prosav1.Run, error) {
	who, err := h.asker(ctx, askedBy)
	if err != nil {
		return nil, err
	}
	run, err := h.find(ctx, id)
	if err != nil {
		return nil, err
	}
	m, err := h.listed(ctx, h.pool, run.DeviceId)
	if err != nil {
		return nil, err
	}
	if err := who.mayUse(cmp.Or(m, &prosav1.Machine{DeviceId: run.DeviceId, Name: "this machine"})); err != nil {
		return nil, err
	}
	err = h.begin(ctx, func(tx pgx.Tx) error {
		card, err := cardOf(ctx, tx, run.Id)
		if err != nil {
			return err
		}
		if there, err := stays(ctx, tx, run.DeviceId); err != nil {
			return err
		} else if !there {
			m = nil
		}
		run, err := scanRun(tx.QueryRow(ctx, `SELECT `+runColumns+` FROM runs WHERE id = $1 FOR UPDATE`, run.Id))
		if err != nil {
			return err
		}
		if err := fn(tx, run, m, who); err != nil {
			return err
		}
		if card != 0 {
			if err := h.rule(ctx, tx, card); err != nil {
				return err
			}
		}
		return tellMachine(ctx, tx, run.DeviceId, run.Id)
	})
	if err != nil {
		return nil, internal(err)
	}
	return h.find(ctx, run.Id)
}

func (h *RunsHandler) ReplyToRun(ctx context.Context, req *connect.Request[prosav1.ReplyToRunRequest]) (*connect.Response[prosav1.ReplyToRunResponse], error) {
	body, err := checkPrompt(req.Msg.Body)
	if err != nil {
		return nil, err
	}
	var id int64
	run, err := h.change(ctx, req.Msg.Id, req.Msg.AskedBy, func(tx pgx.Tx, run *prosav1.Run, m *prosav1.Machine, who asker) error {
		if m == nil {
			return takesNoRuns()
		}
		if run.State == runs.Saved {
			return refused("this run has not started yet")
		}
		if run.Card != "" {
			card, err := cardOf(ctx, tx, run.Id)
			if err != nil {
				return err
			}
			if req.Msg.RequestId != "" {
				if err := tx.QueryRow(ctx, `SELECT COALESCE((SELECT id FROM run_messages WHERE request_id = $1), 0)`, req.Msg.RequestId).Scan(&id); err != nil || id != 0 {
					return err
				}
			}
			if err := h.replyOnCard(ctx, tx, card, run, body, req.Msg.Freedom, who); err != nil {
				return err
			}
			return tx.QueryRow(ctx, `
				UPDATE run_messages SET request_id = NULLIF($2, '') WHERE id = (SELECT MAX(id) FROM run_messages WHERE run_id = $1) RETURNING id
			`, run.Id, req.Msg.RequestId).Scan(&id)
		}
		freedom := req.Msg.Freedom
		if freedom == "" {
			// Full freedom is asked for each time.
			if freedom = run.Freedom; freedom == runs.Full {
				freedom = runs.Edit
			}
		}
		if err := checkFreedom(m, freedom); err != nil {
			return err
		}
		err := tx.QueryRow(ctx, `
			INSERT INTO run_messages(request_id, run_id, body, freedom, asked_by, asked_via) VALUES (NULLIF($1, ''), $2, $3, $4, $5, $6)
			ON CONFLICT (request_id) DO NOTHING RETURNING id
		`, req.Msg.RequestId, run.Id, body, freedom, who.by, who.from).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) { // the same reply again
			return tx.QueryRow(ctx, `SELECT id FROM run_messages WHERE request_id = $1`, req.Msg.RequestId).Scan(&id)
		}
		if err != nil || !runs.Ended(run.State) {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE runs SET state = 'queued', error = '', activity = '', seen = TRUE, updated_at = NOW() WHERE id = $1`, run.Id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&prosav1.ReplyToRunResponse{Run: run, MessageId: id}), nil
}

func (h *RunsHandler) AnswerRun(ctx context.Context, req *connect.Request[prosav1.AnswerRunRequest]) (*connect.Response[prosav1.AnswerRunResponse], error) {
	run, err := h.change(ctx, req.Msg.Id, req.Msg.AskedBy, func(tx pgx.Tx, run *prosav1.Run, m *prosav1.Machine, who asker) error {
		if m == nil {
			return takesNoRuns()
		}
		if run.State != runs.Waiting || run.Question == nil || run.Question.Id != req.Msg.QuestionId {
			return refused("this question has been answered already")
		}
		if err := checkAnswer(run.Question, req.Msg); err != nil {
			return err
		}
		answer := &prosav1.AnswerRunRequest{
			Id: run.Id, QuestionId: req.Msg.QuestionId, Allow: req.Msg.Allow, Always: req.Msg.Always,
			Note: strings.TrimSpace(req.Msg.Note), Answers: req.Msg.Answers, AskedBy: who.by,
		}
		stored, err := protojson.Marshal(answer)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO run_orders(run_id, kind, answer, asked_by) VALUES ($1, 'answer', $2, $3)`, run.Id, stored, who.by); err != nil {
			return err
		}
		if err := noteAnswer(ctx, tx, run, answer, who); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE runs SET state = 'running', question = NULL, activity = '', seen = TRUE, updated_at = NOW() WHERE id = $1`, run.Id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&prosav1.AnswerRunResponse{Run: run}), nil
}

// checkAnswer refuses an answer that says less, or something else, than the
// person who gave it may think.
func checkAnswer(q *prosav1.RunQuestion, a *prosav1.AnswerRunRequest) error {
	if !a.Allow {
		return nil
	}
	if q.Kind != runs.Choice {
		if strings.TrimSpace(a.Note) != "" {
			return refused("what you wrote only goes along when you don't allow it. Take it away to allow this, or refuse")
		}
		return nil
	}
	for i := range q.Choices {
		if i >= len(a.Answers) || strings.TrimSpace(a.Answers[i]) == "" {
			if len(q.Choices) == 1 {
				return refused("choose an answer, write your own, or let the agent decide")
			}
			return refused("the agent asks %d things. Answer each, or let the agent decide", len(q.Choices))
		}
	}
	return nil
}

// settling are the words for what a machine does about the changes.
var settling = map[string]string{
	runs.OrderKeep: "Bringing the changes into the project", runs.OrderBranch: "Putting the changes on a branch", runs.OrderDiscard: "Throwing the changes away",
}

func (h *RunsHandler) ControlRun(ctx context.Context, req *connect.Request[prosav1.ControlRunRequest]) (*connect.Response[prosav1.ControlRunResponse], error) {
	if req.Msg.Action == "delete" {
		return h.deleteRun(ctx, req.Msg)
	}
	run, err := h.change(ctx, req.Msg.Id, req.Msg.AskedBy, func(tx pgx.Tx, run *prosav1.Run, m *prosav1.Machine, who asker) error {
		if m == nil && req.Msg.Action != runs.OrderStop { // that one is there when the machine comes back
			return takesNoRuns()
		}
		onto := req.Msg.Onto
		if req.Msg.Action == runs.OrderKeep && onto == "" {
			onto = branchAt(m, run.Folder)
		}
		switch req.Msg.Action {
		case runs.OrderStart:
			if run.State != runs.Saved {
				return refused("this run has started already")
			}
			if err := letGo(ctx, tx, run.Id, who); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `UPDATE runs SET state = 'queued', error = '', updated_at = NOW() WHERE id = $1`, run.Id)
			return err
		case runs.OrderStop:
			return stopRun(ctx, tx, run, who)
		case runs.OrderKeep, runs.OrderBranch, runs.OrderDiscard:
			if run.Review != runs.ReviewOpen {
				return refused("there are no changes to settle")
			}
			if !runs.Ended(run.State) {
				return refused("wait until the agent is done, or stop it first")
			}
			// The first decision counts, until the machine says how it went.
			var open string
			if err := tx.QueryRow(ctx, `
				SELECT COALESCE((SELECT kind FROM run_orders WHERE run_id = $1 AND kind IN ('keep', 'branch', 'discard') AND done_at IS NULL LIMIT 1), '')
			`, run.Id).Scan(&open); err != nil {
				return err
			}
			want := settling[req.Msg.Action]
			switch decided := cmp.Or(settling[open], run.Activity); decided {
			case "":
				return orderRun(ctx, tx, run, req.Msg.Action, want, onto, who)
			case want:
				return nil
			default:
				return refused("this was decided already: %s", strings.ToLower(decided[:1])+decided[1:])
			}
		}
		return invalid("a run can be started, stopped, kept, branched, discarded or deleted")
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&prosav1.ControlRunResponse{Run: run}), nil
}

// orderRun gives the machine of a run something to do, once.
func orderRun(ctx context.Context, tx pgx.Tx, run *prosav1.Run, kind, activity, onto string, who asker) error {
	if _, err := tx.Exec(ctx, `
		INSERT INTO run_orders(run_id, kind, asked_by, onto)
		SELECT $1, $2, $3, $4 WHERE NOT EXISTS (SELECT 1 FROM run_orders WHERE run_id = $1 AND kind = $2 AND done_at IS NULL)
	`, run.Id, kind, who.by, onto); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE runs SET activity = $2, updated_at = NOW() WHERE id = $1`, run.Id, activity)
	return err
}

func stopRun(ctx context.Context, tx pgx.Tx, run *prosav1.Run, who asker) error {
	// What is still in the queue never starts.
	if _, err := tx.Exec(ctx, `UPDATE run_messages SET outcome = 'stopped', error = 'Your last message was not sent, because the run was stopped.', finished_at = NOW() WHERE run_id = $1 AND outcome = '' AND sent_at IS NULL`, run.Id); err != nil {
		return err
	}
	var sent int
	if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM run_messages WHERE run_id = $1 AND outcome = ''`, run.Id).Scan(&sent); err != nil {
		return err
	}
	if sent > 0 {
		if err := orderRun(ctx, tx, run, runs.OrderStop, "Stopping", "", who); err != nil {
			return err
		}
		there, err := stays(ctx, tx, run.DeviceId)
		if err != nil || there {
			return err
		}
		return unheard(ctx, tx, run.Id)
	}
	if run.State != runs.Queued && run.State != runs.Saved {
		return refused("this run is not working")
	}
	_, err := tx.Exec(ctx, `UPDATE runs SET state = 'stopped', activity = '', finished_at = NOW(), updated_at = NOW() WHERE id = $1`, run.Id)
	return err
}

// unheard ends work that was stopped on a machine that is off the list, as work
// that got lost on the way. What the machine says when it comes back counts.
func unheard(ctx context.Context, tx pgx.Tx, run string) error {
	const why = "Its machine is not on the list any more, so nobody knows how this ended."
	if _, err := tx.Exec(ctx, `
		UPDATE run_messages SET outcome = 'interrupted', error = $2, started_at = NULL, finished_at = NOW() WHERE run_id = $1 AND outcome = ''
	`, run, why); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `
		UPDATE runs SET state = 'interrupted', error = $2, activity = '', question = NULL, finished_at = NOW(), updated_at = NOW() WHERE id = $1
	`, run, why)
	return err
}

// branchAt is the branch that the project of a folder was on when its machine last
// told. Changes go there and nowhere else, also when nobody named a branch.
func branchAt(m *prosav1.Machine, dir string) string {
	var in *prosav1.MachineFolder
	for _, f := range m.GetFolders() {
		if runs.Below(dir, f.Path) && len(f.Path) > len(in.GetPath()) {
			in = f
		}
	}
	return in.GetBranch()
}

// deleteRun removes a run that never started. One that did, or may have, is the
// record of who started what, so it stays.
func (h *RunsHandler) deleteRun(ctx context.Context, msg *prosav1.ControlRunRequest) (*connect.Response[prosav1.ControlRunResponse], error) {
	run, err := h.change(ctx, msg.Id, msg.AskedBy, func(tx pgx.Tx, run *prosav1.Run, _ *prosav1.Machine, _ asker) error {
		var sent int
		if err := tx.QueryRow(ctx, `
			SELECT COUNT(*) FROM run_messages WHERE run_id = $1 AND (started_at IS NOT NULL OR sent_at IS NOT NULL AND outcome IN ('', 'interrupted'))
		`, run.Id).Scan(&sent); err != nil {
			return err
		}
		if sent > 0 {
			return refused("this run was sent to its machine, so it stays in the record")
		}
		_, err := tx.Exec(ctx, `DELETE FROM runs WHERE id = $1`, run.Id)
		return err
	})
	if connect.CodeOf(err) == connect.CodeNotFound {
		return connect.NewResponse(&prosav1.ControlRunResponse{}), nil
	}
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&prosav1.ControlRunResponse{Run: run}), nil
}
