package handlers

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
	"github.com/c3-oss/prosa/internal/runs"
	"github.com/c3-oss/prosa/internal/server/auth"
)

const (
	pollWait = 25 * time.Second
	pollLook = 5 * time.Second // looks again by itself, in case no news came
	oldLook  = time.Minute     // looks for work that waited too long
	// handoverBytes is how much of an earlier conversation goes along.
	handoverBytes = 48 << 10
)

// RunnerHandler is the side of the machines.
type RunnerHandler struct {
	prosav1connect.UnimplementedRunnerServiceHandler
	*RunsHandler
}

func NewRunnerHandler(runs *RunsHandler) *RunnerHandler { return &RunnerHandler{RunsHandler: runs} }

func (h *RunnerHandler) Poll(ctx context.Context, req *connect.Request[prosav1.PollRequest]) (*connect.Response[prosav1.PollResponse], error) {
	device, ok := auth.DeviceFromContext(ctx)
	if !ok {
		return nil, connect.NewError(connect.CodePermissionDenied, errors.New("only a machine asks for its orders"))
	}
	if req.Msg.Machine == nil {
		return nil, invalid("missing machine")
	}
	offer, err := protojson.Marshal(req.Msg.Machine)
	if err != nil {
		return nil, internal(err)
	}
	if _, err := h.pool.Exec(ctx, `
		INSERT INTO runners(device_id, offer, last_seen) VALUES ($1, $2, NOW())
		ON CONFLICT (device_id) DO UPDATE SET offer = EXCLUDED.offer, last_seen = NOW()
	`, device, offer); err != nil {
		return nil, internal(err)
	}
	if err := h.acknowledge(ctx, device, req.Msg.DoneKeys); err != nil {
		return nil, internal(err)
	}

	news, leave := h.feed.join("order " + device)
	defer leave()
	until := time.NewTimer(pollWait)
	defer until.Stop()
	again := time.NewTicker(pollLook)
	defer again.Stop()
	for {
		orders, err := h.orders(ctx, device, req.Msg.Machine.MaxRunning)
		if err != nil {
			return nil, internal(err)
		}
		if len(orders) > 0 || req.Msg.NoWait {
			return connect.NewResponse(&prosav1.PollResponse{Orders: orders}), nil
		}
		select {
		case <-news:
		case <-again.C:
		case <-until.C:
			return connect.NewResponse(&prosav1.PollResponse{}), nil
		case <-h.feed.ctx.Done():
			return nil, connect.NewError(connect.CodeUnavailable, errFeedClosed)
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// acknowledge marks what the machine has on its disk, so it does not come again.
func (h *RunnerHandler) acknowledge(ctx context.Context, device string, keys []string) error {
	var orders, messages, cards []int64
	for _, key := range keys {
		id, err := strconv.ParseInt(key[min(1, len(key)):], 10, 64)
		if err != nil {
			continue
		}
		switch key[0] {
		case 'o':
			orders = append(orders, id)
		case 'm':
			messages = append(messages, id)
		case 'c':
			cards = append(cards, id)
		}
	}
	return h.begin(ctx, func(tx pgx.Tx) error {
		if err := lockCardsOf(ctx, tx, device, messages); err != nil {
			return err
		}
		for _, m := range messages {
			var card int64
			err := tx.QueryRow(ctx, `
				SELECT c.id FROM run_messages m JOIN runs r ON r.id = m.run_id JOIN cards c ON c.id = r.card_id JOIN boards b ON b.id = c.board_id WHERE m.id = $1 AND r.device_id = $2 AND (c.removed_at IS NOT NULL OR b.removed_at IS NOT NULL)
			`, m, device).Scan(&card)
			if errors.Is(err, pgx.ErrNoRows) {
				continue
			}
			if err == nil {
				_, err = h.backOnBoard(ctx, tx, card, []int64{m})
			}
			if err != nil {
				return err
			}
		}
		if len(cards) > 0 {
			if _, err := tx.Exec(ctx, `UPDATE card_orders SET done_at = NOW() WHERE device_id = $1 AND id = ANY($2) AND done_at IS NULL`, device, cards); err != nil {
				return err
			}
		}
		if len(messages) > 0 {
			if err := tookAfterAll(ctx, tx, device, messages); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `
				UPDATE run_messages m SET started_at = NOW() FROM runs r
				WHERE r.id = m.run_id AND r.device_id = $1 AND m.id = ANY($2) AND m.started_at IS NULL
			`, device, messages); err != nil {
				return err
			}
		}
		if len(orders) == 0 {
			return nil
		}
		rows, err := tx.Query(ctx, `
			UPDATE run_orders o SET done_at = NOW() FROM runs r
			WHERE r.id = o.run_id AND r.device_id = $1 AND o.id = ANY($2) AND o.done_at IS NULL
			RETURNING CASE WHEN o.kind = 'stop' THEN o.run_id ELSE '' END
		`, device, orders)
		if err != nil {
			return err
		}
		stopped, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		return h.stopOnTheWay(ctx, tx, stopped)
	})
}

// tookAfterAll opens again what lostOnTheWay gave up on, because the machine has
// it. The lock comes first, as in a report.
func tookAfterAll(ctx context.Context, tx pgx.Tx, device string, messages []int64) error {
	if _, err := tx.Exec(ctx, `
		SELECT 1 FROM runs WHERE device_id = $1 AND id IN (SELECT run_id FROM run_messages WHERE id = ANY($2)) ORDER BY id FOR UPDATE
	`, device, messages); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `
		WITH taken AS (
			UPDATE run_messages m SET outcome = '', error = '', finished_at = NULL, started_at = NOW() FROM runs r
			WHERE r.id = m.run_id AND r.device_id = $1 AND m.id = ANY($2) AND m.outcome = 'interrupted' AND m.started_at IS NULL
			RETURNING m.run_id)
		UPDATE runs SET state = 'queued', error = '', finished_at = NULL, updated_at = NOW() WHERE id IN (SELECT run_id FROM taken) AND state = 'interrupted'
	`, device, messages)
	return err
}

// neverSent settles a message that was on its way when the run was stopped and
// that the machine did not take, or else it would go out again.
func neverSent(ctx context.Context, tx pgx.Tx, run string) error {
	tag, err := tx.Exec(ctx, `
		UPDATE run_messages SET outcome = 'stopped', error = 'Your last message was not sent, because the run was stopped.', finished_at = NOW()
		WHERE run_id = $1 AND outcome = '' AND sent_at IS NOT NULL AND started_at IS NULL
	`, run)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	return asBefore(ctx, tx, run, "")
}

// stopOnTheWay does the same for some runs, and puts their cards where they belong.
func (h *RunsHandler) stopOnTheWay(ctx context.Context, tx pgx.Tx, ids []string) error {
	slices.Sort(ids)
	for _, id := range ids {
		card, err := cardOf(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := neverSent(ctx, tx, id); err != nil {
			return err
		}
		if card == 0 {
			continue
		}
		if err := h.rule(ctx, tx, card); err != nil {
			return err
		}
	}
	return nil
}

// asBefore gives a queued run without a message to send the state that its last
// message left.
func asBefore(ctx context.Context, tx pgx.Tx, run, why string) error {
	if _, err := tx.Exec(ctx, `
		UPDATE runs SET error = $2, activity = '', seen = FALSE, updated_at = NOW(), state = COALESCE(
			(SELECT outcome FROM run_messages WHERE run_id = $1 AND outcome <> '' AND (started_at IS NOT NULL OR outcome = 'interrupted') ORDER BY id DESC LIMIT 1), 'stopped')
		WHERE id = $1 AND state = 'queued' AND NOT EXISTS (SELECT 1 FROM run_messages WHERE run_id = $1 AND outcome = '')
	`, run, why); err != nil {
		return err
	}
	return tellRun(ctx, tx, run)
}

// orders are the ones not acknowledged, and new starts while there is room.
func (h *RunnerHandler) orders(ctx context.Context, device string, room int32) ([]*prosav1.RunOrder, error) {
	var out []*prosav1.RunOrder
	err := h.begin(ctx, func(tx pgx.Tx) error {
		out = nil
		if err := lockWaitingCards(ctx, tx, device); err != nil {
			return err
		}
		// One poll of a machine at a time hands out starts, and none does when the
		// machine was taken off the list since it asked.
		if tag, err := tx.Exec(ctx, `SELECT 1 FROM runners WHERE device_id = $1 FOR UPDATE`, device); err != nil || tag.RowsAffected() == 0 {
			return err
		}
		if err := h.controls(ctx, tx, device, &out); err != nil {
			return err
		}
		if err := h.cardControls(ctx, tx, device, &out); err != nil {
			return err
		}
		if err := h.tooOld(ctx, tx, device); err != nil {
			return err
		}
		return h.starts(ctx, tx, device, room, &out)
	})
	return out, err
}

func (h *RunnerHandler) controls(ctx context.Context, tx pgx.Tx, device string, out *[]*prosav1.RunOrder) error {
	rows, err := tx.Query(ctx, `
		SELECT o.id, o.run_id, o.kind, o.answer, o.onto, o.asked_by FROM run_orders o JOIN runs r ON r.id = o.run_id
		WHERE r.device_id = $1 AND o.done_at IS NULL ORDER BY o.id
	`, device)
	if err != nil {
		return err
	}
	orders, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*prosav1.RunOrder, error) {
		var (
			id     int64
			answer []byte
			o      = &prosav1.RunOrder{Run: &prosav1.Run{}}
		)
		if err := row.Scan(&id, &o.Run.Id, &o.Kind, &answer, &o.Onto, &o.AskedBy); err != nil {
			return nil, err
		}
		o.Key = fmt.Sprintf("o%d", id)
		if answer != nil {
			o.Answer = &prosav1.AnswerRunRequest{}
			if err := protojson.Unmarshal(answer, o.Answer); err != nil {
				return nil, err
			}
		}
		return o, nil
	})
	if err != nil {
		return err
	}
	for _, o := range orders {
		if o.Run, err = scanRun(tx.QueryRow(ctx, `SELECT `+runColumns+` FROM runs WHERE id = $1`, o.Run.Id)); err != nil {
			return err
		}
	}
	*out = append(*out, orders...)
	return nil
}

const (
	// begun is for a run r of which its machine took something, or may have.
	begun = `(r.started_at IS NOT NULL OR EXISTS (SELECT 1 FROM run_messages b WHERE b.run_id = r.id AND (b.started_at IS NOT NULL OR b.outcome = 'interrupted')))`
	// waitsSince is when a message m came to wait for nothing but its machine. The
	// time that the agent needed for the message before it does not count, and
	// while the machine has that one or it is on its way, there is no such time.
	waitsSince = `CASE WHEN NOT EXISTS (SELECT 1 FROM run_messages p WHERE p.run_id = m.run_id AND p.id < m.id AND p.outcome = '' AND p.sent_at IS NOT NULL)
		THEN GREATEST(m.created_at, m.released_at, m.sent_at, (SELECT MAX(p.finished_at) FROM run_messages p WHERE p.run_id = m.run_id AND p.id < m.id)) END`
	// cardWaitsSince is the same for the run r of a card, where the messages of all
	// its agents count.
	cardWaitsSince = `CASE WHEN NOT EXISTS (SELECT 1 FROM run_messages p JOIN runs x ON x.id = p.run_id WHERE x.card_id = r.card_id AND p.outcome = '' AND p.sent_at IS NOT NULL)
		THEN GREATEST(m.created_at, m.released_at, (SELECT MAX(p.finished_at) FROM run_messages p JOIN runs x ON x.id = p.run_id WHERE x.card_id = r.card_id)) END`
)

// takeOff removes a machine from the list. When it comes back, it starts nothing
// of what waited for it.
func (h *RunsHandler) takeOff(ctx context.Context, tx pgx.Tx, device string) error {
	if err := lockWaitingCards(ctx, tx, device); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM runners WHERE device_id = $1`, device); err != nil {
		return err
	}
	if err := h.lostOnTheWay(ctx, tx, device, 0,
		"This was on its way when its machine was taken off the list. It may have started there, so look there before you ask for it again."); err != nil {
		return err
	}
	const why = "The machine that this waited for was taken off the list, so it did not start."
	if err := putAside(ctx, tx, device, 0, why, "Your last message was not sent, because its machine was taken off the list."); err != nil {
		return err
	}
	if err := h.lateCards(ctx, tx, device, 0, why); err != nil {
		return err
	}
	return h.undecided(ctx, tx, device)
}

// tooOld puts aside what waited too long.
func (h *RunsHandler) tooOld(ctx context.Context, tx pgx.Tx, device string) error {
	if err := h.lostOnTheWay(ctx, tx, device, runs.StartWaits,
		"This was sent more than 12 hours ago, and its machine did not say that it has it. It may have started there, so look there before you ask for it again."); err != nil {
		return err
	}
	const why = "This waited for its machine for more than 12 hours, so it did not start by itself."
	if err := putAside(ctx, tx, device, runs.StartWaits, why, "Your last message was not sent, because it waited for its machine for more than 12 hours."); err != nil {
		return err
	}
	return h.lateCards(ctx, tx, device, runs.StartWaits, why)
}

// lookForOld does for the machines that stay away what a poll does for its own.
func (h *RunsHandler) lookForOld() {
	again := time.NewTicker(oldLook)
	defer again.Stop()
	for {
		if err := h.putOldAside(h.feed.ctx); err != nil && h.feed.ctx.Err() == nil {
			slog.Warn("runs: old work not put aside", "err", err)
		}
		select {
		case <-again.C:
		case <-h.feed.ctx.Done():
			return
		}
	}
}

func (h *RunsHandler) putOldAside(ctx context.Context) error {
	rows, err := h.pool.Query(ctx, `SELECT device_id FROM runners ORDER BY device_id`)
	if err != nil {
		return err
	}
	devices, err := pgx.CollectRows(rows, pgx.RowTo[string])
	for _, device := range devices {
		err = errors.Join(err, h.begin(ctx, func(tx pgx.Tx) error {
			if err := lockWaitingCards(ctx, tx, device); err != nil {
				return err
			}
			// While its poll, another server or a change has the machine, the next look does it.
			tag, err := tx.Exec(ctx, `SELECT 1 FROM runners WHERE device_id = $1 FOR UPDATE SKIP LOCKED`, device)
			if err != nil || tag.RowsAffected() == 0 {
				return err
			}
			return h.tooOld(ctx, tx, device)
		}))
	}
	return err
}

// lostOnTheWay ends the runs with a message that was sent this long ago and that
// the machine never acknowledged. The agent may be at work there, so the run stays
// with its machine and starts nowhere else, and its card waits for a person. What
// the machine says later counts.
func (h *RunsHandler) lostOnTheWay(ctx context.Context, tx pgx.Tx, device string, after time.Duration, why string) error {
	rows, err := tx.Query(ctx, `
		SELECT r.id FROM runs r WHERE r.device_id = $1 AND r.state = 'queued' AND EXISTS (
			SELECT 1 FROM run_messages m WHERE m.run_id = r.id AND m.outcome = '' AND m.started_at IS NULL AND m.sent_at <= NOW() - make_interval(secs => $2))
		ORDER BY r.id FOR UPDATE
	`, device, after.Seconds())
	if err != nil {
		return err
	}
	lost, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, id := range lost {
		card, err := cardOf(ctx, tx, id)
		if err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `
			UPDATE run_messages SET outcome = 'interrupted', error = $2, finished_at = NOW()
			WHERE run_id = $1 AND outcome = '' AND started_at IS NULL AND sent_at IS NOT NULL
		`, id, why)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 { // the machine said something just now
			continue
		}
		if _, err := tx.Exec(ctx, `
			UPDATE run_messages SET outcome = 'stopped', error = 'Your last message was not sent, because the run ended before it.', finished_at = NOW() WHERE run_id = $1 AND outcome = ''
		`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			UPDATE runs SET state = 'interrupted', error = $2, activity = '', seen = FALSE, finished_at = NOW(), updated_at = NOW() WHERE id = $1
		`, id, why); err != nil {
			return err
		}
		if err := tellRun(ctx, tx, id); err != nil {
			return err
		}
		if card == 0 {
			continue
		}
		if err := h.haltFor(ctx, tx, card, why); err != nil {
			return err
		}
	}
	return nil
}

// putAside saves the runs of no card that waited this long and were never sent, for their
// owner to start again, with the replies behind them. A reply to a run that began
// is not sent, and the run is again how it was.
func putAside(ctx context.Context, tx pgx.Tx, device string, after time.Duration, why, whyReply string) error {
	rows, err := tx.Query(ctx, `
		SELECT DISTINCT m.run_id FROM run_messages m JOIN runs r ON r.id = m.run_id
		WHERE r.device_id = $1 AND r.card_id IS NULL AND r.state = 'queued' AND NOT `+begun+`
		  AND NOT m.held AND m.outcome = '' AND `+waitsSince+` <= NOW() - make_interval(secs => $2)
	`, device, after.Seconds())
	if err != nil {
		return err
	}
	old, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, id := range old {
		if _, err := tx.Exec(ctx, `UPDATE run_messages SET held = TRUE WHERE run_id = $1 AND outcome = ''`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE runs SET state = 'saved', error = $2, updated_at = NOW() WHERE id = $1`, id, why); err != nil {
			return err
		}
		if err := tellRun(ctx, tx, id); err != nil {
			return err
		}
	}
	rows, err = tx.Query(ctx, `
		UPDATE run_messages m SET outcome = 'stopped', error = $3, finished_at = NOW() FROM runs r
		WHERE r.id = m.run_id AND r.device_id = $1 AND r.card_id IS NULL AND (r.state = 'queued' OR $2 = 0) AND `+begun+`
		  AND NOT m.held AND m.started_at IS NULL AND m.outcome = '' AND ($2 = 0 OR `+waitsSince+` <= NOW() - make_interval(secs => $2))
		RETURNING m.run_id
	`, device, after.Seconds(), whyReply)
	if err != nil {
		return err
	}
	late, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, id := range late {
		if err := asBefore(ctx, tx, id, whyReply); err != nil {
			return err
		}
	}
	return nil
}

func (h *RunnerHandler) starts(ctx context.Context, tx pgx.Tx, device string, room int32, out *[]*prosav1.RunOrder) error {
	// A message that was sent and never acknowledged goes out again. A new one
	// waits for room, for the message before it, and for another run that
	// changes the same folder in place or the same copy of a card.
	rows, err := tx.Query(ctx, `
		SELECT m.id, m.sent_at IS NOT NULL, r.id FROM run_messages m JOIN runs r ON r.id = m.run_id
		WHERE r.device_id = $1 AND m.outcome = '' AND m.started_at IS NULL AND NOT m.held
		  AND (m.sent_at IS NOT NULL OR r.state = 'queued')
		  AND NOT EXISTS (SELECT 1 FROM run_messages e WHERE e.run_id = m.run_id AND e.outcome = '' AND e.id < m.id)
		  AND NOT EXISTS (SELECT 1 FROM run_orders o WHERE o.run_id = m.run_id AND o.done_at IS NULL)
		  AND (m.sent_at IS NOT NULL OR r.own_copy OR m.freedom = 'look' OR NOT EXISTS (
		        SELECT 1 FROM runs b JOIN run_messages bm ON bm.run_id = b.id
		        WHERE b.device_id = $1 AND b.id <> r.id AND b.folder = r.folder AND NOT b.own_copy
		          AND bm.freedom <> 'look' AND bm.outcome = '' AND bm.sent_at IS NOT NULL))
		  AND (r.card_id IS NULL OR NOT EXISTS (SELECT 1 FROM card_orders o WHERE o.card_id = r.card_id AND o.done_at IS NULL)
		        AND (m.sent_at IS NOT NULL OR m.freedom = 'look' OR NOT EXISTS (
		          SELECT 1 FROM runs b JOIN run_messages bm ON bm.run_id = b.id
		          WHERE b.card_id = r.card_id AND b.id <> r.id AND bm.freedom <> 'look' AND bm.outcome = '' AND bm.sent_at IS NOT NULL)))
		ORDER BY m.sent_at NULLS LAST, m.id
	`, device)
	if err != nil {
		return err
	}
	type start struct {
		message int64
		sent    bool
		run     string
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (s start, err error) {
		err = row.Scan(&s.message, &s.sent, &s.run)
		return s, err
	})
	if err != nil {
		return err
	}
	var busy int32
	if err := tx.QueryRow(ctx, `
		SELECT COUNT(*) FROM runs r WHERE r.device_id = $1 AND (r.state = 'running'
			OR EXISTS (SELECT 1 FROM run_messages m WHERE m.run_id = r.id AND m.outcome = '' AND m.sent_at IS NOT NULL AND r.state <> 'waiting'))
	`, device).Scan(&busy); err != nil {
		return err
	}
	folders := map[string]bool{}
	for _, s := range list {
		if !s.sent && busy >= max(1, room) {
			continue
		}
		card, err := cardOf(ctx, tx, s.run)
		if err != nil {
			return err
		}
		if card != 0 && !s.sent {
			if ok, err := h.mayStart(ctx, tx, card, s.run, folders); err != nil {
				return err
			} else if !ok {
				continue
			}
		}
		m, err := scanRunMessage(tx.QueryRow(ctx, `
			UPDATE run_messages SET sent_at = COALESCE(sent_at, NOW()) WHERE id = $1
			RETURNING `+messageColumns, s.message))
		if err != nil {
			return err
		}
		run, err := scanRun(tx.QueryRow(ctx, `UPDATE runs SET freedom = $2 WHERE id = $1 RETURNING `+runColumns, s.run, m.Freedom))
		if err != nil {
			return err
		}
		if alone := !run.OwnCopy && m.Freedom != runs.Look; alone && !s.sent {
			if folders[run.Folder] { // two of them became free in this look
				if _, err := tx.Exec(ctx, `UPDATE run_messages SET sent_at = NULL WHERE id = $1`, s.message); err != nil {
					return err
				}
				continue
			}
			folders[run.Folder] = true
		}
		if !s.sent {
			busy++
		}
		// The log of the machine names who let it start.
		if err := tx.QueryRow(ctx, `
			SELECT COALESCE(released_by, asked_by), COALESCE(released_via, asked_via) FROM run_messages WHERE id = $1
		`, m.Id).Scan(&m.AskedBy, &m.AskedVia); err != nil {
			return err
		}
		o := &prosav1.RunOrder{Key: fmt.Sprintf("m%d", m.Id), Kind: runs.OrderStart, Run: run, Message: m, AskedBy: m.AskedBy}
		if run.ContextSessionId != "" && run.SessionId == "" {
			if o.Context, err = handover(ctx, tx, run.ContextSessionId); err != nil {
				return err
			}
		}
		if card != 0 {
			if o.Kit, err = h.kit(ctx, tx, run, m.Id); err != nil {
				return err
			}
		}
		*out = append(*out, o)
	}
	return nil
}

// handover is the end of a conversation as text, for an agent that was not there.
func handover(ctx context.Context, tx pgx.Tx, id string) (string, error) {
	rows, err := tx.Query(ctx, `
		SELECT role, content FROM turns
		WHERE session_id = $1 AND COALESCE(NULLIF(kind, ''), 'message') = 'message' AND role IN ('user', 'assistant') AND content <> ''
		ORDER BY ts DESC, id DESC LIMIT 200
	`, id)
	if err != nil {
		return "", err
	}
	type turn struct{ Role, Content string }
	turns, err := pgx.CollectRows(rows, pgx.RowToStructByPos[turn])
	if err != nil {
		return "", err
	}
	var parts []string
	left := handoverBytes
	for _, t := range turns {
		who := "Agent"
		if t.Role == "user" {
			who = "User"
		}
		text := who + ": " + strings.TrimSpace(t.Content)
		if len(text) > left {
			if len(parts) == 0 {
				parts = append(parts, strings.ToValidUTF8(text[:left], ""))
			}
			parts = append(parts, "(What came before is left out.)")
			break
		}
		left -= len(text)
		parts = append(parts, text)
	}
	slices.Reverse(parts)
	return strings.Join(parts, "\n\n"), nil
}

func (h *RunnerHandler) Report(ctx context.Context, req *connect.Request[prosav1.ReportRequest]) (*connect.Response[prosav1.ReportResponse], error) {
	device, ok := auth.DeviceFromContext(ctx)
	if !ok {
		return nil, connect.NewError(connect.CodePermissionDenied, errors.New("only a machine reports its runs"))
	}
	r := proto.CloneOf(req.Msg.Run)
	if r == nil || r.Id == "" {
		return nil, invalid("missing run")
	}
	switch r.State {
	case runs.Running, runs.Waiting, runs.Done, runs.Failed, runs.Stopped, runs.Interrupted:
	default:
		return nil, invalid("a machine cannot report the state %q", r.State)
	}
	var question, changes []byte
	var err error
	if r.Question != nil {
		if question, err = protojson.Marshal(r.Question); err != nil {
			return nil, internal(err)
		}
	}
	if req.Msg.HasChanges {
		if changes, err = json.Marshal(req.Msg.Changes); err != nil {
			return nil, internal(err)
		}
	}
	err = h.begin(ctx, func(tx pgx.Tx) error {
		r := proto.CloneOf(r) // a second try begins with what the machine said
		card, err := cardOf(ctx, tx, r.Id)
		if err != nil {
			return err
		}
		if card != 0 {
			if there, err := h.backOnBoard(ctx, tx, card, []int64{req.Msg.MessageId}); err != nil {
				return err
			} else if !there {
				card = 0
			}
		}
		var state, outcome, problem string
		var lost bool // a later message may have started, and nobody knows
		err = tx.QueryRow(ctx, `
			SELECT state, error, COALESCE((SELECT outcome FROM run_messages WHERE id = $3 AND run_id = $1 AND started_at IS NOT NULL), ''),
				EXISTS (SELECT 1 FROM run_messages WHERE run_id = $1 AND id > $3 AND outcome = 'interrupted' AND started_at IS NULL)
			FROM runs WHERE id = $1 AND device_id = $2 FOR UPDATE
		`, r.Id, device, req.Msg.MessageId).Scan(&state, &problem, &outcome, &lost)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // a run of another machine
		}
		if err != nil {
			return err
		}
		if err := tookAfterAll(ctx, tx, device, []int64{req.Msg.MessageId}); err != nil {
			return err
		}
		// The end of a message comes again when changes are settled or an answer
		// got lost. A reply that waits by then is not touched.
		again := outcome != "" && runs.Ended(r.State)
		switch {
		case again && state == runs.Queued:
			r.State, r.Error, r.Activity = runs.Queued, "", ""
		case again && lost && state == runs.Interrupted:
			r.State, r.Error = state, cmp.Or(r.Error, problem)
		case again && r.State == runs.Stopped && state != runs.Stopped && runs.Ended(state): // there was nothing left to stop
			r.State = state
			if r.Error == "" {
				r.Error = problem
			}
		}
		// seen turns off when a run comes to need its owner, or ends.
		tag, err := tx.Exec(ctx, `
			UPDATE runs SET
				state = $4, session_id = CASE WHEN $5 = '' THEN session_id ELSE $5 END, live_text = $7, question = $8, error = $9,
				cost_usd = $10, branch = $11, review = $12, files_changed = $13, lines_added = $14, lines_removed = $15,
				changes = CASE WHEN $16 THEN $17::jsonb ELSE changes END, own_copy = $18, unsent = $19,
				-- what was decided about the changes stays in sight until it is done
				activity = CASE WHEN $6 = '' AND $9 = '' AND $12 = 'open' AND state = $4 AND EXISTS (
					SELECT 1 FROM run_orders WHERE run_id = $1 AND kind IN ('keep', 'branch', 'discard') AND done_at IS NULL) THEN activity ELSE $6 END,
				seen = CASE WHEN state <> $4 AND $4 <> 'running' THEN FALSE ELSE seen END,
				started_at = CASE WHEN state = 'queued' OR started_at IS NULL THEN NOW() ELSE started_at END,
				finished_at = CASE WHEN $4 IN ('running', 'waiting') THEN NULL WHEN state <> $4 OR finished_at IS NULL THEN NOW() ELSE finished_at END,
				seq = $3, updated_at = NOW()
			WHERE id = $1 AND device_id = $2 AND seq < $3
		`, r.Id, device, req.Msg.Seq, r.State, r.SessionId, r.Activity, r.LiveText, question, r.Error,
			r.CostUsd, r.Branch, r.Review, r.FilesChanged, r.LinesAdded, r.LinesRemoved, req.Msg.HasChanges, changes, r.OwnCopy, r.Unsent && runs.Ended(r.State))
		if err != nil || tag.RowsAffected() == 0 {
			return err // an older report
		}
		if again {
			_, err = tx.Exec(ctx, `UPDATE run_messages SET cost_usd = $3 WHERE id = $1 AND run_id = $2`, req.Msg.MessageId, r.Id, req.Msg.MessageCostUsd)
		} else {
			err = h.settleMessage(ctx, tx, req.Msg)
		}
		if err == nil && card != 0 {
			err = h.afterReport(ctx, tx, card, req.Msg, !again && runs.Ended(r.State) && req.Msg.MessageId > 0)
		}
		if err != nil {
			return err
		}
		return tellMachine(ctx, tx, device, r.Id)
	})
	if err != nil {
		return nil, internal(err)
	}
	return connect.NewResponse(&prosav1.ReportResponse{}), nil
}

// settleMessage writes how the asked thing went, and lets the next one go when
// it went well.
func (h *RunnerHandler) settleMessage(ctx context.Context, tx pgx.Tx, msg *prosav1.ReportRequest) error {
	r := msg.Run
	ended := runs.Ended(r.State)
	outcome, problem := "", ""
	if ended {
		outcome, problem = r.State, r.Error
	}
	if msg.MessageId > 0 {
		if _, err := tx.Exec(ctx, `
			UPDATE run_messages SET started_at = COALESCE(started_at, NOW()), outcome = $3, error = $4, cost_usd = $5, turns_before = $6,
			       finished_at = CASE WHEN $3 = '' THEN NULL ELSE COALESCE(finished_at, NOW()) END
			WHERE id = $1 AND run_id = $2
		`, msg.MessageId, r.Id, outcome, problem, msg.MessageCostUsd, msg.TurnsBefore); err != nil {
			return err
		}
	}
	if !ended {
		return nil
	}
	// Nothing that waits behind a run that did not go well starts by itself, and
	// neither does what was put aside before the machine said that it had begun.
	if _, err := tx.Exec(ctx, `
		UPDATE run_messages SET outcome = 'stopped', error = 'Your last message was not sent, because the run ended before it.', finished_at = NOW()
		WHERE run_id = $1 AND outcome = '' AND (sent_at IS NULL OR started_at IS NULL) AND id <> $2 AND (held OR $3)
	`, r.Id, msg.MessageId, r.State != runs.Done); err != nil || r.State != runs.Done {
		return err
	}
	_, err := tx.Exec(ctx, `
		UPDATE runs SET state = 'queued' WHERE id = $1
		  AND EXISTS (SELECT 1 FROM run_messages WHERE run_id = $1 AND outcome = '' AND NOT held)
	`, r.Id)
	return err
}
