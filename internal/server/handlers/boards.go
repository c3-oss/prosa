package handlers

import (
	"cmp"
	"context"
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
	"github.com/jackc/pgx/v5/pgconn"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
	"github.com/c3-oss/prosa/internal/boards"
	"github.com/c3-oss/prosa/internal/runs"
	"github.com/c3-oss/prosa/internal/server/auth"
)

// BoardsHandler implements BoardsService. What happens to a card when its
// agents start and end is in card_work.go.
type BoardsHandler struct {
	prosav1connect.UnimplementedBoardsServiceHandler
	*RunsHandler
}

func NewBoardsHandler(runs *RunsHandler) *BoardsHandler { return &BoardsHandler{RunsHandler: runs} }

// actor is who does something to a card: a person, an agent of a run, or prosa
// itself when a rule does it.
type actor struct {
	asker
	run *auth.RunCaller
}

var prosaItself = actor{asker: asker{by: "prosa"}}

func (a actor) kind() string {
	switch {
	case a.run != nil:
		return "agent"
	case a.owner || a.device != "":
		return "person"
	}
	return "prosa"
}

func (h *BoardsHandler) actor(ctx context.Context, named string) (actor, error) {
	if run, ok := auth.RunFromContext(ctx); ok {
		return actor{asker: asker{by: run.Name, from: "run"}, run: &run}, nil
	}
	who, err := h.asker(ctx, named)
	return actor{asker: who}, err
}

// person refuses an agent. The list of procedures does it already.
func (h *BoardsHandler) person(ctx context.Context, named string) (actor, error) {
	who, err := h.actor(ctx, named)
	if err == nil && who.run != nil {
		err = connect.NewError(connect.CodePermissionDenied, errors.New("an agent cannot do this"))
	}
	return who, err
}

// begin runs fn in a transaction, and again when it crossed another one.
func (h *RunsHandler) begin(ctx context.Context, fn func(tx pgx.Tx) error) error {
	for try := 0; ; try++ {
		err := pgx.BeginFunc(ctx, h.pool, fn)
		var pg *pgconn.PgError
		if err == nil || try == 5 || !errors.As(err, &pg) || pg.Code != "40P01" {
			return err
		}
	}
}

// tellCard wakes the open pages.
func tellCard(ctx context.Context, tx pgx.Tx, board string, number int32) error {
	_, err := tx.Exec(ctx, `SELECT pg_notify($1, $2)`, runChannel, "card|"+boards.Ref(board, number))
	return err
}

// --- boards --------------------------------------------------------------------

const openWork = `EXISTS (SELECT 1 FROM runs r JOIN run_messages m ON m.run_id = r.id WHERE r.card_id = c.id AND m.outcome = '' AND NOT m.held)`

// waitsForYou has to say the same as waits, below.
const waitsForYou = `(c.halt <> '' OR EXISTS (SELECT 1 FROM runs r WHERE r.card_id = c.id AND r.state = 'waiting') OR (c.review = 'open' AND c.settling = '' AND NOT ` + openWork + `))`

const boardQuery = `
	SELECT b.id, b.name, COALESCE(b.device_id, ''), b.folder, b.remote, b.updated_at,
	       COALESCE(n.backlog, 0), COALESCE(n.todo, 0), COALESCE(n.doing, 0), COALESCE(n.blocked, 0), COALESCE(n.done, 0), COALESCE(n.working, 0), COALESCE(n.needs, 0)
	FROM boards b LEFT JOIN LATERAL (
		SELECT COUNT(*) FILTER (WHERE col = 'backlog') AS backlog, COUNT(*) FILTER (WHERE col = 'todo') AS todo, COUNT(*) FILTER (WHERE col = 'doing') AS doing,
		       COUNT(*) FILTER (WHERE col = 'blocked') AS blocked, COUNT(*) FILTER (WHERE col = 'done') AS done,
		       COUNT(*) FILTER (WHERE ` + openWork + `) AS working, COUNT(*) FILTER (WHERE ` + waitsForYou + `) AS needs
		FROM cards c WHERE c.board_id = b.id AND c.removed_at IS NULL
	) n ON TRUE
	WHERE b.removed_at IS NULL`

func scanBoard(row pgx.Row) (*prosav1.Board, error) {
	b := &prosav1.Board{Counts: make([]int32, len(boards.Columns))}
	var updated time.Time
	err := row.Scan(&b.Id, &b.Name, &b.DeviceId, &b.Folder, &b.Remote, &updated, &b.Counts[0], &b.Counts[1], &b.Counts[2], &b.Counts[3], &b.Counts[4], &b.Working, &b.NeedsYou)
	b.UpdatedAt = timestamppb.New(updated)
	return b, err
}

func (h *BoardsHandler) board(ctx context.Context, q querier, id string) (*prosav1.Board, error) {
	b, err := scanBoard(q.QueryRow(ctx, boardQuery+` AND b.id = $1`, strings.ToLower(strings.TrimSpace(id))))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("there is no board %s", id))
	}
	return b, err
}

func (h *BoardsHandler) ListBoards(ctx context.Context, _ *connect.Request[prosav1.ListBoardsRequest]) (*connect.Response[prosav1.ListBoardsResponse], error) {
	if _, err := h.person(ctx, ""); err != nil {
		return nil, err
	}
	rows, err := h.pool.Query(ctx, boardQuery+` ORDER BY b.updated_at DESC, b.id`)
	if err != nil {
		return nil, internal(err)
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*prosav1.Board, error) { return scanBoard(row) })
	if err != nil {
		return nil, internal(err)
	}
	return connect.NewResponse(&prosav1.ListBoardsResponse{Boards: list}), nil
}

func (h *BoardsHandler) SaveBoard(ctx context.Context, req *connect.Request[prosav1.SaveBoardRequest]) (*connect.Response[prosav1.SaveBoardResponse], error) {
	msg := req.Msg
	if _, err := h.person(ctx, msg.AskedBy); err != nil {
		return nil, err
	}
	name, err := checkLine(msg.Name, 80, "the name of a project")
	if err != nil {
		return nil, err
	}
	folder, remote := "", strings.TrimSpace(msg.Remote)
	if msg.DeviceId != "" || msg.Folder != "" {
		m, err := h.machine(ctx, msg.DeviceId)
		if err != nil {
			return nil, err
		}
		folder = path.Clean(msg.Folder)
		f := offeredFolder(m, folder)
		if f == nil {
			return nil, refused("%s is not open to prosa on %s. Run there: prosa runner allow %s", folder, m.Name, folder)
		}
		remote = f.Remote // the folder says which project it is, and not what was there before
	}
	id := strings.ToLower(strings.TrimSpace(msg.Id))
	err = h.begin(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('prosa boards'))`); err != nil {
			return err
		}
		if id != "" {
			if err := h.mayMoveBoard(ctx, tx, id, msg.DeviceId, folder); err != nil {
				return err
			}
			if err := onlyBoard(ctx, tx, id, remote, msg.DeviceId, folder); err != nil {
				return err
			}
			tag, err := tx.Exec(ctx, `UPDATE boards SET name = $2, device_id = NULLIF($3, ''), folder = $4, remote = $5, updated_at = NOW() WHERE id = $1 AND removed_at IS NULL`,
				id, name, msg.DeviceId, folder, remote)
			if err == nil && tag.RowsAffected() == 0 {
				return connect.NewError(connect.CodeNotFound, fmt.Errorf("there is no board %s", id))
			}
			return err
		}
		if msg.RequestId != "" {
			err := tx.QueryRow(ctx, `SELECT id FROM boards WHERE request_id = $1`, msg.RequestId).Scan(&id)
			if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}
		if err := onlyBoard(ctx, tx, "", remote, msg.DeviceId, folder); err != nil {
			return err
		}
		base := cmp.Or(boards.Slug(name, 40), "board")
		for n := 1; ; n++ {
			if id = base; n > 1 {
				id = fmt.Sprintf("%s-%d", base, n)
			}
			if id == "new" { // the page that makes a board
				continue
			}
			tag, err := tx.Exec(ctx, `INSERT INTO boards(id, request_id, name, device_id, folder, remote) VALUES ($1, NULLIF($2, ''), $3, NULLIF($4, ''), $5, $6) ON CONFLICT (id) DO NOTHING`,
				id, msg.RequestId, name, msg.DeviceId, folder, remote)
			if err != nil || tag.RowsAffected() == 1 {
				return err
			}
		}
	})
	if err != nil {
		return nil, internal(err)
	}
	b, err := h.board(ctx, h.pool, id)
	if err != nil {
		return nil, internal(err)
	}
	return connect.NewResponse(&prosav1.SaveBoardResponse{Board: b}), nil
}

func (h *BoardsHandler) RemoveBoard(ctx context.Context, req *connect.Request[prosav1.RemoveBoardRequest]) (*connect.Response[prosav1.RemoveBoardResponse], error) {
	if _, err := h.person(ctx, req.Msg.AskedBy); err != nil {
		return nil, err
	}
	err := h.begin(ctx, func(tx pgx.Tx) error {
		// The cards first, in the order that everybody uses, so that nobody starts one meanwhile.
		if _, err := tx.Exec(ctx, `SELECT id FROM cards WHERE board_id = $1 AND removed_at IS NULL ORDER BY id FOR UPDATE`, req.Msg.Id); err != nil {
			return err
		}
		b, err := h.board(ctx, tx, req.Msg.Id)
		if err != nil {
			return err
		}
		if b.Working > 0 {
			return refused("agents are at work on this board. Stop them first")
		}
		var open int
		if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM cards WHERE board_id = $1 AND removed_at IS NULL AND (review = 'open' OR settling <> '')`, b.Id).Scan(&open); err != nil {
			return err
		}
		if open > 0 {
			return refused("changes on this board wait for a decision. Merge them or discard them first")
		}
		_, err = tx.Exec(ctx, `UPDATE boards SET removed_at = NOW() WHERE id = $1`, b.Id)
		return err
	})
	if err != nil {
		return nil, internal(err)
	}
	return connect.NewResponse(&prosav1.RemoveBoardResponse{}), nil
}

// onlyBoard refuses a second board for one place. It would be two projects that
// look like one.
func onlyBoard(ctx context.Context, tx pgx.Tx, id, remote, device, folder string) error {
	if folder == "" && remote == "" {
		return nil
	}
	var other string
	if err := tx.QueryRow(ctx, `
		SELECT COALESCE((SELECT id FROM boards WHERE removed_at IS NULL AND id <> $4
			AND (($1 <> '' AND remote = $1) OR ($1 = '' AND device_id = $2 AND folder = $3)) LIMIT 1), '')
	`, remote, device, folder, id).Scan(&other); err != nil {
		return err
	}
	if other != "" {
		return connect.NewError(connect.CodeAlreadyExists, fmt.Errorf("this project has a board already: %s", other))
	}
	return nil
}

// mayMoveBoard keeps a board where it is while something of it is there: agents
// at work, or changes that wait for a decision. A machine that is off the list
// holds nothing back.
func (h *BoardsHandler) mayMoveBoard(ctx context.Context, tx pgx.Tx, id, device, folder string) error {
	var hasDevice, hasFolder string
	err := tx.QueryRow(ctx, `SELECT COALESCE(device_id, ''), folder FROM boards WHERE id = $1 AND removed_at IS NULL FOR UPDATE`, id).Scan(&hasDevice, &hasFolder)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && hasDevice == device && hasFolder == folder {
		return nil
	}
	if err != nil {
		return err
	}
	if there, err := stays(ctx, tx, hasDevice); err != nil || !there {
		return err
	}
	var number int32
	if err := tx.QueryRow(ctx, `
		SELECT COALESCE((SELECT number FROM cards c WHERE board_id = $1 AND removed_at IS NULL AND (review = 'open' OR settling <> '' OR `+openWork+`) ORDER BY number LIMIT 1), 0)
	`, id).Scan(&number); err != nil {
		return err
	}
	if number != 0 {
		return refused("%s has agents at work, or changes to decide about. Finish that before the board works somewhere else", boards.Ref(id, number))
	}
	return nil
}

func offeredFolder(m *prosav1.Machine, dir string) *prosav1.MachineFolder {
	var best *prosav1.MachineFolder
	for _, f := range m.Folders {
		if runs.Below(dir, f.Path) && (best == nil || len(f.Path) > len(best.Path)) {
			best = f
		}
	}
	return best
}

func checkLine(s string, most int, what string) (string, error) {
	s = strings.Join(strings.Fields(s), " ")
	switch {
	case s == "":
		return "", invalid("%s is missing", what)
	case !utf8.ValidString(s) || strings.ContainsFunc(s, func(r rune) bool { return r < ' ' || r == 0x7f }):
		return "", invalid("%s has characters that cannot be shown", what)
	case utf8.RuneCountInString(s) > most:
		return "", invalid("%s has up to %d characters", what, most)
	}
	return s, nil
}

func checkText(s string, most int, what string) (string, error) {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n"))
	if len(s) > most {
		return "", invalid("%s is too long. It has room for %d KB", what, most>>10)
	}
	if !utf8.ValidString(s) || strings.ContainsRune(s, 0) {
		return "", invalid("%s has characters that cannot be stored", what)
	}
	return s, nil
}

// --- cards ---------------------------------------------------------------------

const cardQuery = `
	SELECT c.id, c.board_id, b.name, c.number, c.title, c.body, c.version, c.col, c.made_by, COALESCE(c.made_by_agent, ''), COALESCE(c.made_by_run, ''),
	       COALESCE(mv.face, ''), COALESCE(mv.runs_on, ''), c.created_at, c.updated_at, c.moved_at,
	       c.freedom, c.max_usd, c.max_turns, c.may_ask, used.usd, used.turns, c.live,
	       c.halt, c.halt_text, COALESCE(hv.name, ''), COALESCE(c.halt_agent, ''), (SELECT COUNT(*) FROM card_notes n WHERE n.card_id = c.id AND n.kind = 'comment'),
	       c.branch, c.review, c.settling, c.problem, c.files_changed, c.lines_added, c.lines_removed, ` + openWork + `, COALESCE(c.copy_on, ''), c.start
	FROM cards c
	JOIN boards b ON b.id = c.board_id
	LEFT JOIN agents ma ON ma.id = c.made_by_agent LEFT JOIN agent_versions mv ON mv.agent_id = ma.id AND mv.version = ma.version
	LEFT JOIN agents ha ON ha.id = c.halt_agent LEFT JOIN agent_versions hv ON hv.agent_id = ha.id AND hv.version = ha.version
	JOIN LATERAL (
		SELECT COALESCE(SUM(m.cost_usd), 0) AS usd, COUNT(*) FILTER (WHERE m.outcome <> 'stopped' OR m.started_at IS NOT NULL) AS turns
		FROM run_messages m JOIN runs r ON r.id = m.run_id WHERE r.card_id = c.id
	) used ON TRUE
	WHERE c.removed_at IS NULL AND b.removed_at IS NULL`

// card is a card as the server works with it.
type card struct {
	*prosav1.Card
	id     int64
	halt   string
	active bool // an agent works, waits for an answer, or is about to start
	copyOn string
	start  *start // whose work goes on
}

func (c *card) ref() string { return boards.Ref(c.BoardId, c.Number) }

func scanCard(row pgx.Row) (*card, error) {
	c := &card{Card: &prosav1.Card{MadeBy: &prosav1.Author{Kind: "person"}, Limits: &prosav1.CardLimits{}}}
	var created, updated, moved time.Time
	if err := row.Scan(
		&c.id, &c.BoardId, &c.BoardName, &c.Number, &c.Title, &c.Body, &c.Version, &c.Column, &c.MadeBy.Name, &c.MadeBy.AgentId, &c.MadeBy.RunId,
		&c.MadeBy.Face, &c.MadeBy.RunsOn, &created, &updated, &moved,
		&c.Limits.Freedom, &c.Limits.MaxUsd, &c.Limits.MaxTurns, &c.Limits.MayAsk, &c.SpentUsd, &c.Turns, &c.Live,
		&c.halt, &c.WaitsText, &c.WaitsAgent, &c.WaitsAgentId, &c.Comments,
		&c.Branch, &c.Review, &c.Settling, &c.Problem, &c.FilesChanged, &c.LinesAdded, &c.LinesRemoved, &c.active, &c.copyOn, &c.start,
	); err != nil {
		return nil, err
	}
	if c.MadeBy.AgentId != "" {
		c.MadeBy.Kind, c.MadeBy.Via = "agent", "run"
	}
	c.CreatedAt, c.UpdatedAt, c.MovedAt = timestamppb.New(created), timestamppb.New(updated), timestamppb.New(moved)
	return c, nil
}

// waits says what the card waits for, once its agents are known.
func (c *card) waits() {
	c.WaitsFor = c.halt
	for _, a := range c.Agents {
		if a.State == runs.Waiting {
			c.WaitsFor, c.WaitsAgent, c.WaitsAgentId, c.WaitsText = boards.WaitsQuestion, a.Name, a.AgentId, ""
			if a.Question != nil {
				c.WaitsText = a.Question.Title
			}
			return
		}
	}
	if c.halt == "" && c.Review == runs.ReviewOpen && !c.active && c.Settling == "" {
		c.WaitsFor, c.WaitsText = boards.WaitsChanges, c.Problem
	}
}

// cards reads cards with the agents on them. where goes on from AND.
func (h *RunsHandler) cards(ctx context.Context, q querier, where string, args ...any) ([]*card, error) {
	rows, err := q.Query(ctx, cardQuery+where, args...)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*card, error) { return scanCard(row) })
	if err != nil {
		return nil, err
	}
	by, ids := map[int64]*card{}, []int64{}
	for _, c := range list {
		by[c.id], ids = c, append(ids, c.id)
	}
	// An agent on a card is shown as it was for its run there.
	rows, err = q.Query(ctx, `
		SELECT s.card_id, s.agent_id, v.name, v.face, v.runs_on, v.version, s.starts, s.waits, COALESCE(r.id, ''), COALESCE(r.state, ''), COALESCE(r.activity, ''),
		       COALESCE(r.error, ''), r.question, COALESCE(u.usd, 0), COALESCE(u.turns, 0),
		       a.removed_at IS NOT NULL, CASE r.state WHEN 'running' THEN (SELECT MAX(m.started_at) FROM run_messages m WHERE m.run_id = r.id AND m.outcome = '')
		                    WHEN 'waiting' THEN r.updated_at ELSE r.finished_at END
		FROM card_agents s JOIN agents a ON a.id = s.agent_id LEFT JOIN runs r ON r.id = s.run_id
		JOIN agent_versions v ON v.agent_id = a.id AND v.version = CASE WHEN r.id IS NULL THEN a.version ELSE r.agent_version END
		LEFT JOIN LATERAL (
			SELECT SUM(m.cost_usd) AS usd, COUNT(*) FILTER (WHERE m.outcome <> 'stopped' OR m.started_at IS NOT NULL) AS turns
			FROM run_messages m JOIN runs x ON x.id = m.run_id WHERE x.card_id = s.card_id AND x.agent_id = s.agent_id
		) u ON TRUE
		WHERE s.card_id = ANY($1) ORDER BY s.card_id, s.position, s.agent_id
	`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			id       int64
			question []byte
			since    *time.Time
			a        = &prosav1.CardAgent{}
		)
		if err := rows.Scan(&id, &a.AgentId, &a.Name, &a.Face, &a.RunsOn, &a.AgentVersion, &a.Starts, &a.Waits, &a.RunId, &a.State, &a.Activity, &a.Error, &question, &a.CostUsd, &a.Turns, &a.Removed, &since); err != nil {
			return nil, err
		}
		if since != nil {
			a.Since = timestamppb.New(*since)
		}
		if question != nil {
			a.Question = &prosav1.RunQuestion{}
			if err := protojson.Unmarshal(question, a.Question); err != nil {
				return nil, err
			}
		}
		by[id].Agents = append(by[id].Agents, a)
	}
	for _, c := range list {
		c.waits()
	}
	return list, rows.Err()
}

func (h *RunsHandler) card(ctx context.Context, q querier, id int64) (*card, error) {
	list, err := h.cards(ctx, q, ` AND c.id = $1`, id)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("this card is not there any more"))
	}
	return list[0], nil
}

// cardID finds a card. An agent only finds the ones of its board.
func (h *BoardsHandler) cardID(ctx context.Context, ref *prosav1.CardRef, who actor) (id int64, err error) {
	board := strings.ToLower(strings.TrimSpace(ref.GetBoardId()))
	if who.run != nil {
		if board == "" {
			board = who.run.Board
		}
		if ref.GetNumber() == 0 && board == who.run.Board {
			return who.run.Card, nil
		}
		if board != who.run.Board {
			return 0, connect.NewError(connect.CodePermissionDenied, fmt.Errorf("you work on the board %s and cannot see others", who.run.Board))
		}
	}
	err = h.pool.QueryRow(ctx, `
		SELECT c.id FROM cards c JOIN boards b ON b.id = c.board_id WHERE c.board_id = $1 AND c.number = $2 AND c.removed_at IS NULL AND b.removed_at IS NULL
	`, board, ref.GetNumber()).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, connect.NewError(connect.CodeNotFound, fmt.Errorf("there is no card %s", boards.Ref(board, ref.GetNumber())))
	}
	if err != nil {
		return 0, internal(err)
	}
	return id, nil
}

func lockCard(ctx context.Context, tx pgx.Tx, id int64) error {
	_, err := tx.Exec(ctx, `SELECT 1 FROM cards WHERE id = $1 FOR UPDATE`, id)
	return err
}

func (h *BoardsHandler) GetBoard(ctx context.Context, req *connect.Request[prosav1.GetBoardRequest]) (*connect.Response[prosav1.GetBoardResponse], error) {
	who, err := h.actor(ctx, "")
	if err != nil {
		return nil, err
	}
	id := strings.ToLower(req.Msg.Id)
	if who.run != nil {
		if id != "" && id != who.run.Board {
			return nil, connect.NewError(connect.CodePermissionDenied, fmt.Errorf("you work on the board %s and cannot see others", who.run.Board))
		}
		id = who.run.Board
	}
	b, err := h.board(ctx, h.pool, id)
	if err != nil {
		return nil, internal(err)
	}
	most := req.Msg.DoneLimit
	if most <= 0 {
		most = 30
	}
	// Done shows the last ones that came, and the others as somebody put them.
	list, err := h.cards(ctx, h.pool, `
		AND c.board_id = $1 AND (c.col <> 'done' OR c.id IN (SELECT d.id FROM cards d WHERE d.board_id = $1 AND d.col = 'done' AND d.removed_at IS NULL ORDER BY d.place, d.id LIMIT $2))
		ORDER BY c.place, c.id
	`, b.Id, most)
	if err != nil {
		return nil, internal(err)
	}
	out := &prosav1.GetBoardResponse{Board: b}
	for _, c := range list {
		c.Body = clipText(c.Body, 300)
		out.Cards = append(out.Cards, c.Card)
	}
	return connect.NewResponse(out), nil
}

func clipText(s string, most int) string {
	if len(s) <= most {
		return s
	}
	return strings.ToValidUTF8(s[:most], "") + "…"
}

func (h *BoardsHandler) ListCards(ctx context.Context, req *connect.Request[prosav1.ListCardsRequest]) (*connect.Response[prosav1.ListCardsResponse], error) {
	if _, err := h.person(ctx, ""); err != nil {
		return nil, err
	}
	most := req.Msg.Limit
	switch {
	case most < 0:
		most = math.MaxInt32
	case most == 0 || most > 500:
		most = 100
	}
	where := ` ORDER BY c.updated_at DESC, c.id LIMIT $1`
	if req.Msg.NeedsYou {
		where = ` AND ` + waitsForYou + where
	}
	list, err := h.cards(ctx, h.pool, where, most)
	if err != nil {
		return nil, internal(err)
	}
	out := &prosav1.ListCardsResponse{}
	for _, c := range list {
		out.Cards = append(out.Cards, c.Card)
	}
	return connect.NewResponse(out), nil
}

const noteQuery = `
	SELECT n.id, n.kind, n.by_kind, n.by_name, COALESCE(n.agent_id, ''), COALESCE(n.run_id, ''), n.via, n.body, n.data, n.created_at, COALESCE(v.face, ''), COALESCE(v.runs_on, '')
	FROM card_notes n LEFT JOIN runs r ON r.id = n.run_id LEFT JOIN agents a ON a.id = n.agent_id
	LEFT JOIN agent_versions v ON v.agent_id = a.id AND v.version = COALESCE(NULLIF(r.agent_version, 0), a.version)`

type noteData struct {
	From  string   `json:"from,omitempty"`
	To    string   `json:"to,omitempty"`
	Names []string `json:"names,omitempty"`

	Run      string          `json:"run,omitempty"` // that asked
	Question json.RawMessage `json:"question,omitempty"`
	Answers  []string        `json:"answers,omitempty"`
}

func scanNote(row pgx.Row) (*prosav1.CardNote, error) {
	var (
		n       = &prosav1.CardNote{By: &prosav1.Author{}}
		data    []byte
		more    noteData
		created time.Time
	)
	if err := row.Scan(&n.Id, &n.Kind, &n.By.Kind, &n.By.Name, &n.By.AgentId, &n.By.RunId, &n.By.Via, &n.Body, &data, &created, &n.By.Face, &n.By.RunsOn); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &more); err != nil {
		return nil, err
	}
	n.From, n.To, n.Names, n.Answers, n.CreatedAt = more.From, more.To, more.Names, more.Answers, timestamppb.New(created)
	if more.Question != nil {
		n.Question = &prosav1.RunQuestion{}
		if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(more.Question, n.Question); err != nil {
			return nil, err
		}
	}
	return n, nil
}

func (h *BoardsHandler) GetCard(ctx context.Context, req *connect.Request[prosav1.GetCardRequest]) (*connect.Response[prosav1.GetCardResponse], error) {
	who, err := h.actor(ctx, "")
	if err != nil {
		return nil, err
	}
	id, err := h.cardID(ctx, req.Msg.Card, who)
	if err != nil {
		return nil, err
	}
	c, err := h.card(ctx, h.pool, id)
	if err != nil {
		return nil, internal(err)
	}
	out := &prosav1.GetCardResponse{Card: c.Card}
	if out.Board, err = h.board(ctx, h.pool, c.BoardId); err != nil {
		return nil, internal(err)
	}
	rows, err := h.pool.Query(ctx, noteQuery+` WHERE n.card_id = $1 ORDER BY n.id`, id)
	if err != nil {
		return nil, internal(err)
	}
	if out.Notes, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (*prosav1.CardNote, error) { return scanNote(row) }); err != nil {
		return nil, internal(err)
	}
	made, err := h.cards(ctx, h.pool, ` AND c.made_by_run IN (SELECT id FROM runs WHERE card_id = $1) ORDER BY c.id`, id)
	if err != nil {
		return nil, internal(err)
	}
	for _, m := range made {
		out.Made = append(out.Made, m.Card)
	}
	if req.Msg.WithChanges {
		var changes []byte
		if err := h.pool.QueryRow(ctx, `SELECT changes FROM cards WHERE id = $1`, id).Scan(&changes); err != nil {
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

// note writes down what happened to a card.
func note(ctx context.Context, tx pgx.Tx, id int64, kind string, who actor, body string, data noteData, request string) (int64, error) {
	more, err := json.Marshal(data)
	if err != nil {
		return 0, err
	}
	var agent, run string
	if who.run != nil {
		agent, run = who.run.Agent, who.run.Run
	}
	var n int64
	err = tx.QueryRow(ctx, `
		INSERT INTO card_notes(request_id, card_id, kind, by_kind, by_name, agent_id, run_id, via, body, data)
		VALUES (NULLIF($1, ''), $2, $3, $4, $5, NULLIF($6, ''), NULLIF($7, ''), $8, $9, $10) RETURNING id
	`, request, id, kind, who.kind(), who.by, agent, run, who.from, body, more).Scan(&n)
	return n, err
}

func (h *BoardsHandler) CreateCard(ctx context.Context, req *connect.Request[prosav1.CreateCardRequest]) (*connect.Response[prosav1.CreateCardResponse], error) {
	msg := req.Msg
	who, err := h.actor(ctx, msg.AskedBy)
	if err != nil {
		return nil, err
	}
	board := strings.ToLower(strings.TrimSpace(msg.BoardId))
	if who.run != nil {
		board = who.run.Board
	}
	title, err := checkLine(msg.Title, boards.MaxTitle, "the title of a card")
	if err != nil {
		return nil, err
	}
	body, err := checkText(msg.Body, boards.MaxBody, "the description")
	if err != nil {
		return nil, err
	}
	col := cmp.Or(msg.Column, boards.Backlog)
	if !slices.Contains(boards.Columns, col) || who.run != nil && col != boards.Backlog && col != boards.Todo {
		return nil, invalid("a new card goes to Backlog or To do")
	}
	var id int64
	said := ""
	err = h.begin(ctx, func(tx pgx.Tx) error {
		if who.run != nil {
			// The card it is made from comes first, so that everybody locks in
			// the same order.
			if err := lockCard(ctx, tx, who.run.Card); err != nil {
				return err
			}
		}
		var number int32
		err := tx.QueryRow(ctx, `UPDATE boards SET last_card = last_card + 1, updated_at = NOW() WHERE id = $1 AND removed_at IS NULL RETURNING last_card`, board).Scan(&number)
		if errors.Is(err, pgx.ErrNoRows) {
			return connect.NewError(connect.CodeNotFound, fmt.Errorf("there is no board %s", board))
		}
		if err != nil {
			return err
		}
		if msg.RequestId != "" {
			err := tx.QueryRow(ctx, `
				SELECT id, COALESCE((SELECT n.data->>'said' FROM card_notes n WHERE n.card_id = c.id AND n.kind = 'made'), '') FROM cards c WHERE request_id = $1 AND board_id = $2
			`, msg.RequestId, board).Scan(&id, &said)
			if err == nil {
				return errSame // the number that was taken goes back
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}
		agent, run, freedom, usd, turns := "", "", runs.Edit, boards.DefaultUSD, boards.DefaultTurns
		if who.run != nil {
			agent, run = who.run.Agent, who.run.Run
			if err := h.mayMake(ctx, tx, who, title); err != nil {
				return err
			}
		}
		if err := tx.QueryRow(ctx, `
			INSERT INTO cards(request_id, board_id, number, title, body, col, place, made_by, made_by_agent, made_by_run, freedom, max_usd, max_turns)
			SELECT NULLIF($1, ''), $2, $3, $4, $5, $6, COALESCE(CASE WHEN $6 = 'backlog' THEN MAX(place) + 1 ELSE MIN(place) - 1 END, 0), $7, NULLIF($8, ''), NULLIF($9, ''), $10, $11, $12
			FROM cards WHERE board_id = $2 AND col = $6 AND removed_at IS NULL
			RETURNING id
		`, msg.RequestId, board, number, title, body, col, who.by, agent, run, freedom, usd, turns).Scan(&id); err != nil {
			return err
		}
		made, err := note(ctx, tx, id, "made", who, "", noteData{To: col}, "")
		if err != nil {
			return err
		}
		if who.run != nil {
			if said, err = h.seatMade(ctx, tx, who, id, msg.ForAgent); err != nil {
				return err
			}
			if err := keepSaid(ctx, tx, made, said); err != nil {
				return err
			}
		}
		return tellCard(ctx, tx, board, number)
	})
	if err != nil && !errors.Is(err, errSame) {
		return nil, internal(err)
	}
	c, err := h.card(ctx, h.pool, id)
	if err != nil {
		return nil, internal(err)
	}
	return connect.NewResponse(&prosav1.CreateCardResponse{Card: c.Card, Note: said}), nil
}

// keepSaid stores what the caller was told, for when the same request comes again.
func keepSaid(ctx context.Context, tx pgx.Tx, id int64, said string) error {
	_, err := tx.Exec(ctx, `UPDATE card_notes SET data = data || jsonb_build_object('said', $2::text) WHERE id = $1`, id, said)
	return err
}

var errSame = errors.New("the same request again")

func (h *BoardsHandler) EditCard(ctx context.Context, req *connect.Request[prosav1.EditCardRequest]) (*connect.Response[prosav1.EditCardResponse], error) {
	msg := req.Msg
	who, err := h.person(ctx, msg.AskedBy)
	if err != nil {
		return nil, err
	}
	id, err := h.cardID(ctx, msg.Card, who)
	if err != nil {
		return nil, err
	}
	var title, body string
	if msg.Title != nil {
		if title, err = checkLine(*msg.Title, boards.MaxTitle, "the title of a card"); err != nil {
			return nil, err
		}
	}
	if msg.Body != nil {
		if body, err = checkText(*msg.Body, boards.MaxBody, "the description"); err != nil {
			return nil, err
		}
	}
	err = h.begin(ctx, func(tx pgx.Tx) error {
		if err := lockCard(ctx, tx, id); err != nil {
			return err
		}
		c, err := h.card(ctx, tx, id)
		if err != nil {
			return err
		}
		if msg.Title == nil {
			title = c.Title
		}
		if msg.Body == nil {
			body = c.Body
		}
		if title != c.Title || body != c.Body {
			if msg.Version != c.Version {
				return connect.NewError(connect.CodeAborted, errors.New("somebody changed this card in the meantime. Look at it again before you save"))
			}
			if _, err := tx.Exec(ctx, `UPDATE cards SET title = $2, body = $3, version = version + 1, updated_at = NOW() WHERE id = $1`, id, title, body); err != nil {
				return err
			}
			if _, err := note(ctx, tx, id, "edited", who, "", noteData{}, ""); err != nil {
				return err
			}
		}
		if msg.Limits != nil {
			if err := h.fullNeedsWork(c, msg.Limits); err != nil {
				return err
			}
			if err := h.setLimits(ctx, tx, c, msg.Limits, who); err != nil {
				return err
			}
		}
		return tellCard(ctx, tx, c.BoardId, c.Number)
	})
	if err != nil {
		return nil, internal(err)
	}
	c, err := h.card(ctx, h.pool, id)
	if err != nil {
		return nil, internal(err)
	}
	return connect.NewResponse(&prosav1.EditCardResponse{Card: c.Card}), nil
}

// fullNeedsWork refuses Full on a card that nobody works on. It lasts for the
// work that it was chosen for, and there is none.
func (h *BoardsHandler) fullNeedsWork(c *card, l *prosav1.CardLimits) error {
	if l.Freedom == runs.Full && c.Limits.Freedom != runs.Full && !c.active {
		return refused("full lasts for the work that you start with it. Choose it when you start the card")
	}
	return nil
}

func (h *BoardsHandler) setLimits(ctx context.Context, tx pgx.Tx, c *card, l *prosav1.CardLimits, who actor) error {
	if l.MaxUsd == c.Limits.MaxUsd && l.MaxTurns == c.Limits.MaxTurns && l.Freedom == c.Limits.Freedom && l.MayAsk == c.Limits.MayAsk {
		return nil
	}
	if !runs.ValidFreedom(l.Freedom) {
		return invalid("freedom is look, edit or full")
	}
	if !(l.MaxUsd >= leastUSD) || math.IsInf(l.MaxUsd, 0) || l.MaxUsd > 1000 {
		return invalid("a card needs a limit of money, between $0.01 and $1000")
	}
	if l.MaxTurns < 1 || l.MaxTurns > boards.MaxTurns {
		return invalid("a card has 1 to %d turns", boards.MaxTurns)
	}
	if _, err := tx.Exec(ctx, `UPDATE cards SET freedom = $2, max_usd = $3, max_turns = $4, may_ask = $5, updated_at = NOW() WHERE id = $1`,
		c.id, l.Freedom, l.MaxUsd, l.MaxTurns, l.MayAsk); err != nil {
		return err
	}
	if err := noMoreThan(ctx, tx, c.id, l.Freedom); err != nil {
		return err
	}
	c.Limits = l
	_, err := note(ctx, tx, c.id, "limits", who, fmt.Sprintf("%s · $%.2f · %d", l.Freedom, l.MaxUsd, l.MaxTurns), noteData{}, "")
	return err
}

// noMoreThan holds who waits in the queue of a card to what the card says now.
func noMoreThan(ctx context.Context, tx pgx.Tx, id int64, freedom string) error {
	_, err := tx.Exec(ctx, `
		UPDATE run_messages m SET freedom = $2 FROM runs r
		WHERE r.id = m.run_id AND r.card_id = $1 AND m.outcome = '' AND m.sent_at IS NULL
		  AND array_position(ARRAY['look', 'edit', 'full'], m.freedom) > array_position(ARRAY['look', 'edit', 'full'], $2)
	`, id, freedom)
	return err
}

func (h *BoardsHandler) MoveCard(ctx context.Context, req *connect.Request[prosav1.MoveCardRequest]) (*connect.Response[prosav1.MoveCardResponse], error) {
	msg := req.Msg
	who, err := h.actor(ctx, msg.AskedBy)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(boards.Columns, msg.Column) {
		return nil, invalid("the columns are backlog, todo, doing, blocked and done")
	}
	reason, err := checkText(msg.Reason, 4<<10, "the reason")
	if err != nil {
		return nil, err
	}
	id, err := h.cardID(ctx, msg.Card, who)
	if err != nil {
		return nil, err
	}
	said := ""
	err = h.begin(ctx, func(tx pgx.Tx) error {
		if err := lockCard(ctx, tx, id); err != nil {
			return err
		}
		c, err := h.card(ctx, tx, id)
		if err != nil {
			return err
		}
		was := c.Column
		if who.run != nil {
			if said, err = h.agentMoves(ctx, tx, who, c, msg.Column, reason); err != nil || said != "" {
				return err
			}
		}
		if err := h.moveTo(ctx, tx, c, msg.Column, msg.After, who, reason); err != nil {
			return err
		}
		if who.run == nil {
			// Whoever takes a card out of Blocked has seen why it was there. Nobody
			// else starts then, also when a last turn is still open.
			left := was == boards.Blocked && msg.Column != was
			ends := left && (!c.active || c.halt != "")
			_, err = tx.Exec(ctx, `
				UPDATE cards SET placed_by_you = TRUE, halt = CASE WHEN $2 THEN '' ELSE halt END, halt_text = CASE WHEN $2 THEN '' ELSE halt_text END,
				       start = CASE WHEN $2 AND $3 THEN NULL ELSE start END, live = live AND NOT $4 WHERE id = $1
			`, id, left, !c.active, ends)
			if err == nil && ends {
				err = endOrder(ctx, tx, id)
			}
		}
		return err
	})
	if err != nil {
		return nil, internal(err)
	}
	c, err := h.card(ctx, h.pool, id)
	if err != nil {
		return nil, internal(err)
	}
	return connect.NewResponse(&prosav1.MoveCardResponse{Card: c.Card, Note: said}), nil
}

// moveTo puts a card in a column, below another card, on top (0) or at the end
// (-1). A move inside of a column is not worth a line on the card.
func (h *RunsHandler) moveTo(ctx context.Context, tx pgx.Tx, c *card, col string, after int32, who actor, reason string) error {
	place, err := placeIn(ctx, tx, c.BoardId, col, c.id, after)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE cards SET col = $2, place = $3, updated_at = NOW(), moved_at = CASE WHEN col = $2 THEN moved_at ELSE NOW() END WHERE id = $1
	`, c.id, col, place); err != nil {
		return err
	}
	if c.Column != col {
		if _, err := note(ctx, tx, c.id, "moved", who, reason, noteData{From: c.Column, To: col}, ""); err != nil {
			return err
		}
		c.Column = col
	}
	if _, err := tx.Exec(ctx, `UPDATE boards SET updated_at = NOW() WHERE id = $1`, c.BoardId); err != nil {
		return err
	}
	return tellCard(ctx, tx, c.BoardId, c.Number)
}

// placeIn finds a number between two neighbours. The board is locked, so two
// people who drop a card at the same spot get two places.
func placeIn(ctx context.Context, tx pgx.Tx, board, col string, id int64, after int32) (float64, error) {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('board ' || $1, 0))`, board); err != nil {
		return 0, err
	}
	for {
		rows, err := tx.Query(ctx, `SELECT number, place FROM cards WHERE board_id = $1 AND col = $2 AND id <> $3 AND removed_at IS NULL ORDER BY place, id`, board, col, id)
		if err != nil {
			return 0, err
		}
		type spot struct {
			Number int32
			Place  float64
		}
		list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[spot])
		if err != nil {
			return 0, err
		}
		if len(list) == 0 {
			return 0, nil
		}
		at := 0
		switch {
		case after < 0:
			at = len(list)
		case after > 0: // a card that went away since then counts as none
			at = 1 + slices.IndexFunc(list, func(s spot) bool { return s.Number == after })
		}
		if at == 0 {
			return list[0].Place - 1, nil
		}
		if at == len(list) {
			return list[at-1].Place + 1, nil
		}
		low, high := list[at-1].Place, list[at].Place
		if mid := low + (high-low)/2; mid > low && mid < high {
			return mid, nil
		}
		// There is no number left between them.
		if _, err := tx.Exec(ctx, `
			UPDATE cards c SET place = o.n FROM (SELECT id, ROW_NUMBER() OVER (ORDER BY place, id) AS n FROM cards WHERE board_id = $1 AND col = $2 AND id <> $3 AND removed_at IS NULL) o WHERE c.id = o.id
		`, board, col, id); err != nil {
			return 0, err
		}
	}
}
