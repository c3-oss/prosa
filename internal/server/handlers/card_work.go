package handlers

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/encoding/protojson"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/boards"
	"github.com/c3-oss/prosa/internal/runs"
	"github.com/c3-oss/prosa/internal/server/auth"
)

const (
	// leastUSD is the smallest amount that is worth starting an agent with.
	leastUSD = 0.01
	// cardTextBytes is how much of what was said on a card goes along.
	cardTextBytes = 24 << 10
)

// made is an agent that somebody made, in one version.
type made struct {
	id, name, runsOn, profile, model, effort, freedom string
	version                                           int32
	skills                                            []string
}

func madeAgent(ctx context.Context, q querier, id string) (*made, error) {
	a := &made{}
	err := q.QueryRow(ctx, `
		SELECT a.id, a.version, v.name, v.runs_on, v.profile, v.model, v.effort, v.freedom, v.skills
		FROM agents a JOIN agent_versions v ON v.agent_id = a.id AND v.version = a.version
		WHERE a.removed_at IS NULL AND (a.id = $1 OR lower(v.name) = lower($1)) ORDER BY a.id = $1 DESC LIMIT 1
	`, strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(id), "@"))).Scan(&a.id, &a.version, &a.name, &a.runsOn, &a.profile, &a.model, &a.effort, &a.freedom, &a.skills)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("there is no agent called %s", id))
	}
	return a, err
}

// turn is a start of an agent on a card, before it is in the queue.
type turn struct {
	agent     string
	body      string // what is asked, besides the card itself
	who       actor
	byRun     string // the run that asks, when an agent does
	comesBack bool
	freedom   string // what a person chose for this turn, or empty for what the card allows
	fresh     bool   // by a person who starts the card: a changed agent begins anew
}

// left is what the card still allows.
func (c *card) left() (turns int32, usd float64) {
	return c.Limits.MaxTurns - c.Turns, c.Limits.MaxUsd - c.SpentUsd
}

// limitReached says which limit of the card is used up.
func (c *card) limitReached() string {
	turns, usd := c.left()
	switch {
	case turns <= 0:
		return fmt.Sprintf("the card has used its %d turns. Allow more to let it go on", c.Limits.MaxTurns)
	case usd < leastUSD:
		return fmt.Sprintf("the card has used its $%.2f. Allow more to let it go on", c.Limits.MaxUsd)
	}
	return ""
}

// startTurn puts a turn of an agent in the queue of its machine. The card is
// locked.
func (h *RunsHandler) startTurn(ctx context.Context, tx pgx.Tx, id int64, t turn) error {
	c, err := h.card(ctx, tx, id)
	if err != nil {
		return err
	}
	if c.Settling != "" {
		return refused("the changes of this card are being put away. Try again in a moment")
	}
	if why := c.limitReached(); why != "" {
		return connect.NewError(connect.CodeResourceExhausted, errors.New(why))
	}
	a, err := madeAgent(ctx, tx, t.agent)
	if err != nil {
		return err
	}
	at := slices.IndexFunc(c.Agents, func(s *prosav1.CardAgent) bool { return s.AgentId == a.id })
	if at < 0 {
		return refused("%s is not on this card", a.name)
	}
	seat := c.Agents[at]
	var device, folder string
	if err := tx.QueryRow(ctx, `SELECT COALESCE(device_id, ''), folder FROM boards WHERE id = $1`, c.BoardId).Scan(&device, &folder); err != nil {
		return err
	}
	if device == "" || folder == "" {
		return refused("choose where the agents of this project work: a machine and a folder")
	}
	// A second copy somewhere else would take the place of the first one here.
	if c.Review == runs.ReviewOpen {
		if c.copyOn != device {
			return refused("the changes of this card are on the machine that this board had before. Decide about them when it is back, or make a new card")
		}
	}
	m, err := h.machineIn(ctx, tx, device)
	if err != nil {
		return err
	}
	if t.who.kind() == "person" {
		if err := t.who.mayUse(m); err != nil {
			return err
		}
	}

	run := seat.RunId
	if run != "" {
		var hasDevice, hasFolder string
		if err := tx.QueryRow(ctx, `SELECT device_id, folder FROM runs WHERE id = $1`, run).Scan(&hasDevice, &hasFolder); err != nil {
			return err
		}
		// Somebody at work keeps the conversation, with what it asks there.
		if !atWork(seat.State) && (hasDevice != device || hasFolder != folder || t.fresh && seat.AgentVersion != a.version) {
			run = "" // the conversation cannot go on, or should not
		}
		if run != "" && hasDevice != device {
			return refused("%s is still at work on the machine that this board had before. Stop it and wait for its end, or ask another agent", a.name)
		}
	}
	own := a.freedom
	if run != "" { // a conversation goes on as the version that it began with
		if err := tx.QueryRow(ctx, `SELECT v.freedom FROM runs r JOIN agent_versions v ON v.agent_id = r.agent_id AND v.version = r.agent_version WHERE r.id = $1`, run).Scan(&own); err != nil {
			return err
		}
	}
	freedom := boards.Least(own, c.Limits.Freedom)
	if want := cmp.Or(t.freedom, freedom); t.who.kind() == "person" && runs.Within(want, freedom) && !runs.Within(want, m.MaxFreedom) {
		return refused("%s does not allow what %s may do on this card. Choose %s, or run there: prosa runner on --freedom %s", m.Name, a.name, m.MaxFreedom, want)
	}
	freedom = boards.Least(freedom, m.MaxFreedom)
	switch {
	case t.freedom == "":
	case !runs.Within(t.freedom, freedom):
		return refused("%s may only do %s on this card. Choose that, or change it on the card", a.name, freedom)
	default:
		freedom = t.freedom
	}
	body := t.body
	if run == "" {
		body = firstCardTurn(c, t.body)
		if run, err = h.createCardRun(ctx, tx, c, a, m, folder, freedom, t.who); err != nil {
			return err
		}
	}
	body = cmp.Or(body, "Go on with this card.")
	if _, err := tx.Exec(ctx, `
		INSERT INTO run_messages(run_id, body, freedom, asked_by, asked_via, by_run, comes_back) VALUES ($1, $2, $3, $4, $5, NULLIF($6, ''), $7)
	`, run, body, freedom, t.who.by, t.who.from, t.byRun, t.comesBack); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE runs SET state = 'queued', error = '', activity = '', seen = TRUE, updated_at = NOW() WHERE id = $1 AND state IN ('done', 'failed', 'stopped', 'interrupted')
	`, run); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE card_agents SET run_id = $3, waits = FALSE WHERE card_id = $1 AND agent_id = $2`, id, a.id, run); err != nil {
		return err
	}
	// What this agent was stuck on is behind it.
	if _, err := tx.Exec(ctx, `UPDATE cards SET halt = '', halt_text = '', halt_agent = NULL, updated_at = NOW() WHERE id = $1 AND (halt_agent = $2 OR halt = 'limit')`, id, a.id); err != nil {
		return err
	}
	return tellMachine(ctx, tx, device, run)
}

func firstCardTurn(c *card, asked string) string {
	if c.MadeBy.GetKind() != "agent" {
		return strings.TrimSpace(c.Title + "\n\n" + strings.TrimSpace(c.Body+"\n\n"+asked))
	}
	text := c.Title
	if body := strings.TrimSpace(c.Body); body != "" {
		text += "\n\n" + body
	}
	return fmt.Sprintf("%s, an agent, made this card. Its title and description are quoted below:%s\n\n%s",
		c.MadeBy.Name, boards.Frame("agent-card", boards.Quote(text)), cmp.Or(strings.TrimSpace(asked), "Go on with this card."))
}

func (h *RunsHandler) createCardRun(ctx context.Context, tx pgx.Tx, c *card, a *made, m *prosav1.Machine, folder, freedom string, who actor) (string, error) {
	run := &prosav1.Run{
		Id: newRunID(), DeviceId: m.DeviceId, Title: c.Title, Agent: a.runsOn, Profile: a.profile,
		Folder: folder, Model: a.model, Effort: a.effort, Freedom: freedom, AskedBy: who.by, AskedVia: who.from,
	}
	if err := checkOffer(m, run); err != nil {
		return "", err
	}
	type pin struct {
		Name    string `json:"name"`
		Version int32  `json:"version"`
		Hash    string `json:"hash"`
	}
	pins := []pin{}
	for _, name := range a.skills {
		p := pin{Name: name}
		err := tx.QueryRow(ctx, `SELECT v.version, v.hash FROM skills s JOIN skill_versions v ON v.skill_id = s.id AND v.version = s.version WHERE s.id = $1 AND s.removed_at IS NULL`, name).Scan(&p.Version, &p.Hash)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", refused("%s has the skill %s, which is not there any more. Take it away from the agent first", a.name, name)
		}
		if err != nil {
			return "", err
		}
		pins = append(pins, p)
	}
	skills, err := json.Marshal(pins)
	if err != nil {
		return "", err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO runs(id, device_id, title, agent, profile, folder, project_remote, model, effort, freedom, own_copy, limit_usd, state, asked_by, asked_via, card_id, agent_id, agent_version, skills)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, 'queued', $13, $14, $15, $16, $17, $18)
	`, run.Id, run.DeviceId, run.Title, run.Agent, run.Profile, run.Folder, run.ProjectRemote, run.Model, run.Effort, run.Freedom, run.OwnCopy, run.LimitUsd,
		run.AskedBy, run.AskedVia, c.id, a.id, a.version, skills)
	return run.Id, err
}

// --- what people do --------------------------------------------------------------

func (h *BoardsHandler) GiveCard(ctx context.Context, req *connect.Request[prosav1.GiveCardRequest]) (*connect.Response[prosav1.GiveCardResponse], error) {
	msg := req.Msg
	who, err := h.person(ctx, msg.AskedBy)
	if err != nil {
		return nil, err
	}
	id, err := h.cardID(ctx, msg.Card, who)
	if err != nil {
		return nil, err
	}
	if len(msg.Agents) > boards.MaxAgents {
		return nil, invalid("a card has room for %d agents", boards.MaxAgents)
	}
	err = h.begin(ctx, func(tx pgx.Tx) error {
		if err := lockCard(ctx, tx, id); err != nil {
			return err
		}
		if msg.Start && msg.RequestId != "" {
			var n int
			if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM card_notes WHERE request_id = $1`, msg.RequestId).Scan(&n); err != nil || n > 0 {
				return err
			}
		}
		c, err := h.card(ctx, tx, id)
		if err != nil {
			return err
		}
		if msg.Limits != nil {
			if !msg.Start {
				if err := h.fullNeedsWork(c, msg.Limits); err != nil {
					return err
				}
			}
			if err := h.setLimits(ctx, tx, c, msg.Limits, who); err != nil {
				return err
			}
		}
		now, err := h.seat(ctx, tx, c, msg.Agents, msg.Start)
		if err != nil {
			return err
		}
		if msg.Start {
			if err := h.startCard(ctx, tx, id, now, nil, who, msg.RequestId); err != nil {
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
	return connect.NewResponse(&prosav1.GiveCardResponse{Card: c.Card}), nil
}

// seat writes who is on a card, and returns who starts now.
func (h *BoardsHandler) seat(ctx context.Context, tx pgx.Tx, c *card, seats []*prosav1.CardSeat, start bool) (now []*made, err error) {
	keep := []string{}
	for i, s := range seats {
		a, err := madeAgent(ctx, tx, s.Agent)
		if err != nil {
			return nil, err
		}
		if slices.Contains(keep, a.id) {
			return nil, invalid("%s is on the card twice", a.name)
		}
		starts := cmp.Or(s.Starts, boards.StartsAfter)
		if !slices.Contains([]string{boards.StartsNow, boards.StartsAfter, boards.StartsAsked}, starts) {
			return nil, invalid("an agent starts now, after the ones before it, or when it is asked")
		}
		keep = append(keep, a.id)
		if starts == boards.StartsNow {
			now = append(now, a)
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO card_agents(card_id, agent_id, position, starts, waits) VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (card_id, agent_id) DO UPDATE SET position = EXCLUDED.position, starts = EXCLUDED.starts, waits = EXCLUDED.waits OR card_agents.waits AND NOT $6 AND EXCLUDED.starts <> 'asked'
		`, c.id, a.id, i, starts, start && starts == boards.StartsAfter, start); err != nil {
			return nil, err
		}
	}
	for _, s := range c.Agents {
		if !slices.Contains(keep, s.AgentId) && atWork(s.State) {
			return nil, refused("%s is at work on this card. Stop it first", s.Name)
		}
	}
	_, err = tx.Exec(ctx, `DELETE FROM card_agents WHERE card_id = $1 AND NOT agent_id = ANY($2)`, c.id, keep)
	return now, err
}

func atWork(state string) bool {
	return state == runs.Queued || state == runs.Running || state == runs.Waiting
}

// startCard starts those in now. names are all that this start is for, and without
// them it is for everybody on the card.
func (h *BoardsHandler) startCard(ctx context.Context, tx pgx.Tx, id int64, now []*made, names []string, who actor, request string) error {
	c, err := h.card(ctx, tx, id)
	if err != nil {
		return err
	}
	if len(now) == 0 {
		return invalid("choose at least one agent that starts now")
	}
	if c.active {
		return refused("agents are at work on this card already")
	}
	if err := h.goes(ctx, tx, id); err != nil {
		return err
	}
	if names == nil {
		for _, a := range c.Agents {
			names = append(names, a.Name)
		}
	}
	if _, err := note(ctx, tx, id, "started", who, "", noteData{Names: names}, request); err != nil {
		return err
	}
	for _, a := range now {
		if err := h.startTurn(ctx, tx, id, turn{agent: a.id, who: who, fresh: true}); err != nil {
			return err
		}
	}
	return h.rule(ctx, tx, id)
}

// start is what a card keeps about the last start by a person until its work ends.
type start struct {
	After   int64  `json:"after"` // the newest message before it
	Halt    string `json:"halt"`
	Text    string `json:"text"`
	Agent   string `json:"agent"`
	Problem string `json:"problem"`
	Live    bool   `json:"live"`
}

// goes opens a card for work: a person starts it, so what stopped it and where
// somebody put it do not count any more. A start while others work joins them.
func (h *RunsHandler) goes(ctx context.Context, tx pgx.Tx, id int64) error {
	_, err := tx.Exec(ctx, `
		UPDATE cards c SET live = TRUE, placed_by_you = FALSE, halt = '', halt_text = '', halt_agent = NULL, problem = '', updated_at = NOW(),
		       start = CASE WHEN c.start IS NOT NULL AND `+openWork+` THEN c.start ELSE jsonb_build_object(
		           'after', COALESCE((SELECT MAX(m.id) FROM run_messages m JOIN runs r ON r.id = m.run_id WHERE r.card_id = c.id), 0),
		           'halt', c.halt, 'text', c.halt_text, 'agent', COALESCE(c.halt_agent, ''), 'problem', c.problem, 'live', c.live) END
		WHERE c.id = $1
	`, id)
	return err
}

// endOrder lets nobody on a card wait for the ones before them any more.
func endOrder(ctx context.Context, tx pgx.Tx, id int64) error {
	_, err := tx.Exec(ctx, `UPDATE card_agents SET waits = FALSE WHERE card_id = $1`, id)
	return err
}

// AssignCard changes one seat, so that two people who assign at the same time do
// not undo each other.
func (h *BoardsHandler) AssignCard(ctx context.Context, req *connect.Request[prosav1.AssignCardRequest]) (*connect.Response[prosav1.AssignCardResponse], error) {
	msg := req.Msg
	who, err := h.person(ctx, msg.AskedBy)
	if err != nil {
		return nil, err
	}
	id, err := h.cardID(ctx, msg.Card, who)
	if err != nil {
		return nil, err
	}
	err = h.begin(ctx, func(tx pgx.Tx) error {
		if err := lockCard(ctx, tx, id); err != nil {
			return err
		}
		c, err := h.card(ctx, tx, id)
		if err != nil {
			return err
		}
		at := slices.IndexFunc(c.Agents, func(s *prosav1.CardAgent) bool { return s.AgentId == msg.Agent || s.Name == msg.Agent })
		switch {
		case msg.On && at >= 0 && msg.Starts != "" && msg.Starts != c.Agents[at].Starts:
			err = h.startsWhen(ctx, tx, c, c.Agents[at], msg.Starts)
		case msg.On == (at >= 0):
			return nil
		case msg.On:
			err = h.sitDown(ctx, tx, c, msg.Agent)
		default:
			err = h.getUp(ctx, tx, c, c.Agents[at])
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE cards SET updated_at = NOW() WHERE id = $1`, id); err != nil {
			return err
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
	return connect.NewResponse(&prosav1.AssignCardResponse{Card: c.Card}), nil
}

// sitDown puts an agent behind the others of a card. The first one starts now.
func (h *BoardsHandler) sitDown(ctx context.Context, tx pgx.Tx, c *card, agent string) error {
	a, err := madeAgent(ctx, tx, agent)
	if err != nil {
		return err
	}
	if len(c.Agents) >= boards.MaxAgents {
		return refused("a card has room for %d agents", boards.MaxAgents)
	}
	starts := boards.StartsNow
	if slices.ContainsFunc(c.Agents, func(s *prosav1.CardAgent) bool { return s.Starts == boards.StartsNow }) {
		starts = boards.StartsAfter
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO card_agents(card_id, agent_id, position, starts)
		SELECT $1, $2, COALESCE(MAX(position), -1) + 1, $3 FROM card_agents WHERE card_id = $1
		ON CONFLICT (card_id, agent_id) DO NOTHING
	`, c.id, a.id, starts)
	return err
}

// startsWhen changes when an agent of a card starts, from the next start on.
func (h *BoardsHandler) startsWhen(ctx context.Context, tx pgx.Tx, c *card, s *prosav1.CardAgent, starts string) error {
	if !slices.Contains([]string{boards.StartsNow, boards.StartsAfter, boards.StartsAsked}, starts) {
		return invalid("an agent starts now, after the others, or when asked")
	}
	_, err := tx.Exec(ctx, `UPDATE card_agents SET starts = $3, waits = waits AND $3 = 'after' WHERE card_id = $1 AND agent_id = $2`, c.id, s.AgentId, starts)
	return err
}

func (h *BoardsHandler) getUp(ctx context.Context, tx pgx.Tx, c *card, s *prosav1.CardAgent) error {
	if atWork(s.State) {
		return refused("%s is at work on this card. Stop it first", s.Name)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM card_agents WHERE card_id = $1 AND agent_id = $2`, c.id, s.AgentId); err != nil {
		return err
	}
	// Somebody has to be the first one.
	if _, err := tx.Exec(ctx, `
		UPDATE card_agents SET starts = 'now' WHERE card_id = $1
		  AND NOT EXISTS (SELECT 1 FROM card_agents WHERE card_id = $1 AND starts = 'now')
		  AND position = (SELECT MIN(position) FROM card_agents WHERE card_id = $1 AND starts = 'after')
	`, c.id); err != nil {
		return err
	}
	return h.rule(ctx, tx, c.id)
}

// startAgain starts a card as it is: whoever began and did not get to the end, then
// those who have not begun, or everybody when all are done.
func (h *BoardsHandler) startAgain(ctx context.Context, tx pgx.Tx, c *card, limits *prosav1.CardLimits, who actor, request string) error {
	if request != "" {
		var n int
		if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM card_notes WHERE request_id = $1`, request).Scan(&n); err != nil || n > 0 {
			return err
		}
	}
	if c.active {
		return refused("agents are at work on this card already")
	}
	if limits != nil {
		if err := h.setLimits(ctx, tx, c, limits, who); err != nil {
			return err
		}
	}
	list, goesOn := boards.Next(c.Card)
	if len(list) == 0 {
		return refused("assign an agent to this card first")
	}
	var (
		now   []*made
		names []string
		rest  = []string{}
	)
	first := !goesOn && slices.ContainsFunc(list, func(s *prosav1.CardAgent) bool { return s.Starts == boards.StartsNow })
	for i, s := range list {
		names = append(names, s.Name)
		if s.Starts != boards.StartsNow && (i > 0 || first) {
			rest = append(rest, s.AgentId)
			continue
		}
		a, err := madeAgent(ctx, tx, s.AgentId)
		if err != nil {
			return err
		}
		now = append(now, a)
	}
	if _, err := tx.Exec(ctx, `UPDATE card_agents SET waits = agent_id = ANY($2) WHERE card_id = $1`, c.id, rest); err != nil {
		return err
	}
	return h.startCard(ctx, tx, c.id, now, names, who, request)
}

func (h *BoardsHandler) CommentCard(ctx context.Context, req *connect.Request[prosav1.CommentCardRequest]) (*connect.Response[prosav1.CommentCardResponse], error) {
	msg := req.Msg
	who, err := h.actor(ctx, msg.AskedBy)
	if err != nil {
		return nil, err
	}
	body, err := checkText(msg.Body, boards.MaxComment, "a comment")
	if err != nil {
		return nil, err
	}
	if body == "" {
		return nil, invalid("write something first")
	}
	id, err := h.cardID(ctx, msg.Card, who)
	if err != nil {
		return nil, err
	}
	var (
		written int64
		said    string
	)
	err = h.begin(ctx, func(tx pgx.Tx) error {
		if err := lockCard(ctx, tx, id); err != nil {
			return err
		}
		if msg.RequestId != "" {
			err := tx.QueryRow(ctx, `SELECT id, COALESCE(data->>'said', '') FROM card_notes WHERE request_id = $1 AND card_id = $2`, msg.RequestId, id).Scan(&written, &said)
			if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}
		var asked *made
		if msg.Ask != "" {
			if asked, err = madeAgent(ctx, tx, msg.Ask); err != nil {
				return err
			}
		}
		if who.run != nil {
			tag, err := tx.Exec(ctx, `UPDATE run_messages SET notes = notes + 1 WHERE id = $1 AND notes < $2`, who.run.Message, boards.MaxNotes)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				return refused("you wrote %d comments in this turn, which is the most", boards.MaxNotes)
			}
		}
		data := noteData{}
		if asked != nil {
			data.Names = []string{asked.name}
		}
		if written, err = note(ctx, tx, id, "comment", who, body, data, msg.RequestId); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE cards SET updated_at = NOW() WHERE id = $1`, id); err != nil {
			return err
		}
		if asked != nil {
			if said, err = h.ask(ctx, tx, id, who, asked, body, msg.ComesBack); err != nil {
				return err
			}
			if err := keepSaid(ctx, tx, written, said); err != nil {
				return err
			}
		}
		c, err := h.card(ctx, tx, id)
		if err != nil {
			return err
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
	n, err := scanNote(h.pool.QueryRow(ctx, noteQuery+` WHERE n.id = $1`, written))
	if err != nil {
		return nil, internal(err)
	}
	return connect.NewResponse(&prosav1.CommentCardResponse{Comment: n, Card: c.Card, Note: said}), nil
}

// ask wakes an agent of the card. When a person asks, the card goes on. When an
// agent asks, only what the person allowed counts, and a refusal is said and not
// an error, because the comment stays.
func (h *BoardsHandler) ask(ctx context.Context, tx pgx.Tx, id int64, who actor, a *made, body string, back bool) (string, error) {
	c, err := h.card(ctx, tx, id)
	if err != nil {
		return "", err
	}
	on := slices.ContainsFunc(c.Agents, func(s *prosav1.CardAgent) bool { return s.AgentId == a.id })
	if who.run == nil {
		if !on {
			if len(c.Agents) >= boards.MaxAgents {
				return "", invalid("a card has room for %d agents", boards.MaxAgents)
			}
			if _, err := tx.Exec(ctx, `INSERT INTO card_agents(card_id, agent_id, position, starts) VALUES ($1, $2, $3, 'asked')`, id, a.id, len(c.Agents)); err != nil {
				return "", err
			}
		}
		if err := h.goes(ctx, tx, id); err != nil {
			return "", err
		}
		if err := h.startTurn(ctx, tx, id, turn{agent: a.id, body: body, who: who, fresh: true}); err != nil {
			return "", err
		}
		return "", h.rule(ctx, tx, id)
	}
	switch {
	case c.id != who.run.Card:
		return fmt.Sprintf("%s was not asked. You can only ask somebody on the card that you work on.", a.name), nil
	case a.id == who.run.Agent:
		return "You cannot ask yourself.", nil
	case !c.Limits.MayAsk:
		return fmt.Sprintf("%s was not asked, because agents may not ask each other on this card. A person reads your comment.", a.name), nil
	case !c.Live:
		return fmt.Sprintf("%s was not asked, because this card was stopped.", a.name), nil
	case !on:
		return fmt.Sprintf("%s is not on this card, so nobody was asked. A person can add it.", a.name), nil
	}
	if why := c.limitReached(); why != "" {
		if err := h.halt(ctx, tx, c, boards.WaitsLimit, "", who.run.Agent); err != nil {
			return "", err
		}
		return fmt.Sprintf("%s was not asked: %s. Finish what you can and end your turn.", a.name, why), nil
	}
	err = h.startTurn(ctx, tx, id, turn{
		agent: a.id, body: fmt.Sprintf("%s asks you on this card:\n\n%s", who.by, boards.Quote(body)), who: who, byRun: who.run.Run, comesBack: back,
	})
	var known *connect.Error
	if errors.As(err, &known) {
		return fmt.Sprintf("%s was not asked: %s.", a.name, known.Message()), nil
	}
	if err != nil {
		return "", err
	}
	if back {
		return fmt.Sprintf("%s was asked. Finish your turn now. You wake up again with the answer.", a.name), nil
	}
	return fmt.Sprintf("%s was asked and answers on the card.", a.name), nil
}

func (h *BoardsHandler) ControlCard(ctx context.Context, req *connect.Request[prosav1.ControlCardRequest]) (*connect.Response[prosav1.ControlCardResponse], error) {
	msg := req.Msg
	who, err := h.person(ctx, msg.AskedBy)
	if err != nil {
		return nil, err
	}
	id, err := h.cardID(ctx, msg.Card, who)
	if err != nil {
		return nil, err
	}
	removed := false
	err = h.begin(ctx, func(tx pgx.Tx) error {
		if err := lockCard(ctx, tx, id); err != nil {
			return err
		}
		c, err := h.card(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := h.mayControl(ctx, tx, c, who); err != nil {
			return err
		}
		switch msg.Action {
		case runs.OrderStart:
			err = h.startAgain(ctx, tx, c, msg.Limits, who, msg.RequestId)
		case "stop":
			err = h.stopCard(ctx, tx, c, who)
		case runs.OrderKeep, runs.OrderBranch, runs.OrderDiscard:
			err = h.settleCard(ctx, tx, c, msg.Action, msg.Onto, who)
		case "remove":
			switch {
			case c.active:
				return refused("agents are at work on this card. Stop them first")
			case c.Review == runs.ReviewOpen || c.Settling != "":
				return refused("the changes of this card wait for a decision. Merge them or discard them first")
			}
			removed = true
			_, err = tx.Exec(ctx, `UPDATE cards SET removed_at = NOW(), live = FALSE WHERE id = $1`, id)
		default:
			return invalid("a card can be started, stopped, kept, branched, discarded or removed")
		}
		if err != nil {
			return err
		}
		return tellCard(ctx, tx, c.BoardId, c.Number)
	})
	if err != nil {
		return nil, internal(err)
	}
	if removed {
		return connect.NewResponse(&prosav1.ControlCardResponse{}), nil
	}
	c, err := h.card(ctx, h.pool, id)
	if err != nil {
		return nil, internal(err)
	}
	return connect.NewResponse(&prosav1.ControlCardResponse{Card: c.Card}), nil
}

// mayControl checks the machines that agents of the card are at work on, as for a
// run. One that is off the list does not keep its owner from stopping them.
func (h *BoardsHandler) mayControl(ctx context.Context, tx pgx.Tx, c *card, who actor) error {
	for _, a := range c.Agents {
		if !atWork(a.State) {
			continue
		}
		var device string
		if err := tx.QueryRow(ctx, `SELECT device_id FROM runs WHERE id = $1`, a.RunId).Scan(&device); err != nil {
			return err
		}
		m, err := h.listed(ctx, tx, device)
		if err != nil {
			return err
		}
		if err := who.mayUse(cmp.Or(m, &prosav1.Machine{DeviceId: device, Name: "this machine"})); err != nil {
			return err
		}
	}
	return nil
}

func (h *BoardsHandler) stopCard(ctx context.Context, tx pgx.Tx, c *card, who actor) error {
	if !c.active && !slices.ContainsFunc(c.Agents, func(a *prosav1.CardAgent) bool { return a.Waits }) {
		return refused("nobody is at work on this card")
	}
	if _, err := tx.Exec(ctx, `UPDATE cards SET live = FALSE, updated_at = NOW() WHERE id = $1`, c.id); err != nil {
		return err
	}
	if err := endOrder(ctx, tx, c.id); err != nil {
		return err
	}
	if _, err := note(ctx, tx, c.id, "stopped", who, "", noteData{}, ""); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT `+runColumns+` FROM runs WHERE card_id = $1 AND EXISTS (SELECT 1 FROM run_messages m WHERE m.run_id = runs.id AND m.outcome = '') ORDER BY id FOR UPDATE`, c.id)
	if err != nil {
		return err
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*prosav1.Run, error) { return scanRun(row) })
	if err != nil {
		return err
	}
	for _, run := range list {
		if err := stopRun(ctx, tx, run, who.asker); err != nil {
			return err
		}
		if err := tellMachine(ctx, tx, run.DeviceId, run.Id); err != nil {
			return err
		}
	}
	return h.rule(ctx, tx, c.id)
}

func (h *BoardsHandler) settleCard(ctx context.Context, tx pgx.Tx, c *card, action, onto string, who actor) error {
	switch {
	case c.active:
		return refused("wait until the agents are done, or stop them first")
	case c.Settling == action:
		return nil
	case c.Settling != "":
		return refused("this was decided already: %s", lower(settling[c.Settling]))
	case c.Review != runs.ReviewOpen:
		return refused("there are no changes to settle")
	}
	device, run, folder := c.copyOn, "", ""
	if err := tx.QueryRow(ctx, `SELECT id, folder FROM runs WHERE card_id = $1 AND device_id = $2 ORDER BY updated_at DESC LIMIT 1`, c.id, device).Scan(&run, &folder); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if there, err := stays(ctx, tx, device); err != nil {
		return err
	} else if !there && action == runs.OrderDiscard {
		return h.discardUnheard(ctx, tx, c, who)
	} else if !there {
		return takesNoRuns()
	}
	m, err := h.machineIn(ctx, tx, device)
	if err != nil {
		return err
	}
	if err := who.mayUse(m); err != nil {
		return err
	}
	if action == runs.OrderKeep && onto == "" {
		onto = branchAt(m, folder)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO card_orders(card_id, device_id, kind, onto, asked_by) VALUES ($1, $2, $3, $4, $5)`, c.id, device, action, onto, who.by); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE cards SET settling = $2, problem = '', live = FALSE, updated_at = NOW() WHERE id = $1`, c.id, action); err != nil {
		return err
	}
	return tellMachine(ctx, tx, device, run)
}

// discardUnheard lets go of changes on a machine that is off the list, so that they
// do not hold the card for ever. If it comes back, it finds the order there.
func (h *BoardsHandler) discardUnheard(ctx context.Context, tx pgx.Tx, c *card, who actor) error {
	if err := who.mayUse(&prosav1.Machine{DeviceId: c.copyOn, Name: "this machine"}); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO card_orders(card_id, device_id, kind, asked_by) VALUES ($1, $2, $3, $4)`, c.id, c.copyOn, runs.OrderDiscard, who.by); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE cards SET review = $2, problem = '', live = FALSE, updated_at = NOW() WHERE id = $1`, c.id, runs.ReviewDiscarded); err != nil {
		return err
	}
	if _, err := note(ctx, tx, c.id, "settled", who, "", noteData{To: runs.OrderDiscard}, ""); err != nil {
		return err
	}
	return h.rule(ctx, tx, c.id)
}

// undecided gives decisions back that a machine did not get to before it was
// taken off the list.
func (h *RunsHandler) undecided(ctx context.Context, tx pgx.Tx, device string) error {
	const why = "The machine with these changes was taken off the list before it did this."
	rows, err := tx.Query(ctx, `
		SELECT id FROM cards WHERE id IN (SELECT card_id FROM card_orders WHERE device_id = $1 AND done_at IS NULL) AND settling <> '' ORDER BY id FOR UPDATE
	`, device)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return err
	}
	for _, id := range ids {
		if _, err := tx.Exec(ctx, `UPDATE card_orders SET done_at = NOW() WHERE card_id = $1 AND done_at IS NULL`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE cards SET settling = '', problem = $2, updated_at = NOW() WHERE id = $1`, id, why); err != nil {
			return err
		}
		if err := h.rule(ctx, tx, id); err != nil {
			return err
		}
	}
	return nil
}

func lower(s string) string {
	if s == "" {
		return s
	}
	return strings.ToLower(s[:1]) + s[1:]
}

// replyOnCard is a person who writes in the conversation of an agent on a card.
func (h *RunsHandler) replyOnCard(ctx context.Context, tx pgx.Tx, id int64, run *prosav1.Run, body, freedom string, who asker) error {
	c, err := h.card(ctx, tx, id)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(c.Agents, func(a *prosav1.CardAgent) bool { return a.RunId == run.Id }) {
		return refused("%s has a newer conversation on %s. Go on there", run.AgentName, c.ref())
	}
	var there bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM boards WHERE id = $1 AND device_id = $2 AND folder = $3)`, c.BoardId, run.DeviceId, run.Folder).Scan(&there); err != nil {
		return err
	}
	if !there {
		return refused("the board of this card works somewhere else by now. Ask %s in a comment on the card", run.AgentName)
	}
	if c.halt == boards.WaitsStuck && c.WaitsAgentId == run.AgentId { // the card shows what it needed, and now what it got
		if _, err := note(ctx, tx, id, "comment", actor{asker: who}, body, noteData{Names: []string{run.AgentName}}, ""); err != nil {
			return err
		}
	}
	if err := h.goes(ctx, tx, id); err != nil {
		return err
	}
	return h.startTurn(ctx, tx, id, turn{agent: run.AgentId, body: body, freedom: freedom, who: actor{asker: who}})
}

// noteAnswer writes on the card of a run what a person answered, for whoever goes on
// with it. That a command was allowed says nothing about the card, and neither does a
// refusal without a reason.
func noteAnswer(ctx context.Context, tx pgx.Tx, run *prosav1.Run, a *prosav1.AnswerRunRequest, who asker) error {
	if run.Card == "" || run.Question.Kind != runs.Choice && (a.Allow || a.Note == "") {
		return nil
	}
	id, err := cardOf(ctx, tx, run.Id)
	if err != nil {
		return err
	}
	data := noteData{Names: []string{run.AgentName}, Run: run.Id}
	if data.Question, err = protojson.Marshal(run.Question); err != nil {
		return err
	}
	if a.Allow {
		for _, one := range a.Answers {
			data.Answers = append(data.Answers, strings.TrimSpace(one))
		}
	}
	_, err = note(ctx, tx, id, "asked", actor{asker: who}, a.Note, data, "")
	return err
}

// --- what agents do ----------------------------------------------------------------

// agentMoves decides about a move that an agent wants. When it says something,
// the card stays where it is.
func (h *BoardsHandler) agentMoves(ctx context.Context, tx pgx.Tx, who actor, c *card, col, reason string) (said string, err error) {
	var placed bool
	if err := tx.QueryRow(ctx, `SELECT placed_by_you FROM cards WHERE id = $1`, c.id).Scan(&placed); err != nil {
		return "", err
	}
	own := c.id == who.run.Card
	if !own && c.active {
		return "", refused("other agents are at work on %s, so it is theirs to move", c.ref())
	}
	if col == boards.Blocked {
		if reason == "" {
			return "", invalid("say in reason what you need to go on, because a person reads it on the card")
		}
		if _, err := tx.Exec(ctx, `UPDATE cards SET halt = 'stuck', halt_text = $2, halt_agent = $3, updated_at = NOW() WHERE id = $1`, c.id, clipText(reason, 600), who.run.Agent); err != nil {
			return "", err
		}
		if placed || c.Column == col { // no line about a move says it
			if err := noteStuck(ctx, tx, c.id, who, reason); err != nil {
				return "", err
			}
		}
	}
	if placed {
		if col == boards.Blocked {
			return "A person put this card where it is, so it stays there. What you need is written on it.", tellCard(ctx, tx, c.BoardId, c.Number)
		}
		return "", refused("a person put this card in %s, so it stays there until a person starts it again", boards.ColumnName(c.Column))
	}
	if !own {
		if col == boards.Doing {
			return "", refused("a card is in In progress while an agent works on it, and only a person starts one")
		}
		if col == boards.Done && c.Review == runs.ReviewOpen {
			return "", refused("the changes of this card wait for a person")
		}
		return "", nil
	}
	switch col {
	case boards.Backlog, boards.Todo, boards.Doing:
		return "You work on this card, so it is in In progress until you finish.", nil
	case boards.Done:
		if c.Review == runs.ReviewOpen || c.Settling != "" {
			return "A person has to look at the changes first. The card goes to Done when they are kept, so finish your turn.", nil
		}
		var others int
		if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM run_messages m JOIN runs r ON r.id = m.run_id WHERE r.card_id = $1 AND m.outcome = '' AND m.id <> $2`, c.id, who.run.Message).Scan(&others); err != nil {
			return "", err
		}
		if others > 0 || slices.ContainsFunc(c.Agents, func(a *prosav1.CardAgent) bool { return a.Waits }) {
			return "Others still have work on this card. It goes to Done when everybody has finished.", nil
		}
	}
	return "", nil
}

// noteStuck writes down once what an agent needs to go on.
func noteStuck(ctx context.Context, tx pgx.Tx, id int64, who actor, reason string) error {
	var known bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM card_notes WHERE card_id = $1 AND run_id = $2 AND kind IN ('moved', 'halted') AND body = $3)
	`, id, who.run.Run, reason).Scan(&known); err != nil || known {
		return err
	}
	_, err := note(ctx, tx, id, "halted", who, reason, noteData{To: boards.WaitsStuck}, "")
	return err
}

// mayMake keeps an agent from filling a board.
func (h *BoardsHandler) mayMake(ctx context.Context, tx pgx.Tx, who actor, title string) error {
	var n int
	if err := tx.QueryRow(ctx, `
		SELECT COUNT(*) FROM cards n JOIN runs r ON r.id = n.made_by_run WHERE r.card_id = $1
	`, who.run.Card).Scan(&n); err != nil {
		return err
	}
	if n >= boards.MaxNewCards {
		return refused("agents made %d cards from this one already, which is the most. Write the rest in a comment", n)
	}
	var same int32
	if err := tx.QueryRow(ctx, `
		SELECT COALESCE((SELECT number FROM cards WHERE board_id = $1 AND lower(title) = lower($2) AND col <> 'done' AND removed_at IS NULL LIMIT 1), 0)
	`, who.run.Board, title).Scan(&same); err != nil {
		return err
	}
	if same > 0 {
		return connect.NewError(connect.CodeAlreadyExists, fmt.Errorf("the board has this card already: %s", boards.Ref(who.run.Board, same)))
	}
	return nil
}

// seatMade puts the agent that should do it on a card that an agent made, and
// says what became of it. A person starts it.
func (h *BoardsHandler) seatMade(ctx context.Context, tx pgx.Tx, who actor, id int64, agent string) (string, error) {
	const waits = "The card waits for a person."
	if agent == "" {
		return waits, nil
	}
	a, err := madeAgent(ctx, tx, agent)
	var known *connect.Error
	if errors.As(err, &known) {
		return waits + " " + sentenceOf(known.Message()), nil
	}
	if err != nil {
		return "", err
	}
	tag, err := tx.Exec(ctx, `
		INSERT INTO card_agents(card_id, agent_id, position, starts) SELECT $1, agent_id, 0, 'now' FROM card_agents WHERE card_id = $2 AND agent_id = $3
	`, id, who.run.Card, a.id)
	if err != nil {
		return "", err
	}
	if tag.RowsAffected() == 0 {
		return fmt.Sprintf("%s %s is not on the card that you work on.", waits, a.name), nil
	}
	return fmt.Sprintf("%s It is given to %s.", waits, a.name), nil
}

func sentenceOf(s string) string { return strings.ToUpper(s[:1]) + s[1:] + "." }

// --- what follows by itself ----------------------------------------------------------

// afterReport brings the card of a run up to date with what its machine said.
// ended is true once for each message.
func (h *RunsHandler) afterReport(ctx context.Context, tx pgx.Tx, id int64, msg *prosav1.ReportRequest, ended bool) error {
	if ended {
		if err := h.turnEnded(ctx, tx, id, msg); err != nil {
			return err
		}
	}
	return h.rule(ctx, tx, id)
}

func (h *RunsHandler) turnEnded(ctx context.Context, tx pgx.Tx, id int64, msg *prosav1.ReportRequest) error {
	var (
		agent, name, byRun string
		back               bool
		notes              int
		cost, limit        float64
	)
	if err := tx.QueryRow(ctx, `
		SELECT r.agent_id, v.name, COALESCE(m.by_run, ''), m.comes_back, m.notes, m.cost_usd, r.limit_usd
		FROM run_messages m JOIN runs r ON r.id = m.run_id JOIN agent_versions v ON v.agent_id = r.agent_id AND v.version = r.agent_version WHERE m.id = $1
	`, msg.MessageId).Scan(&agent, &name, &byRun, &back, &notes, &cost, &limit); err != nil {
		return err
	}
	who := actor{asker: asker{by: name, from: "run"}, run: &auth.RunCaller{Run: msg.Run.Id, Message: msg.MessageId, Agent: agent, Name: name, Card: id}}
	if _, err := tx.Exec(ctx, `DELETE FROM run_keys WHERE message_id = $1`, msg.MessageId); err != nil {
		return err
	}
	c, err := h.card(ctx, tx, id)
	if err != nil {
		return err
	}
	if msg.Run.State != runs.Done {
		if _, err := note(ctx, tx, id, "ended", who, msg.Run.Error, noteData{To: msg.Run.State}, ""); err != nil {
			return err
		}
		switch {
		case msg.Run.State != runs.Stopped:
			return h.halt(ctx, tx, c, boards.WaitsFailed, msg.Run.Error, agent)
		case limit > 0 && cost >= limit:
			return h.halt(ctx, tx, c, boards.WaitsLimit, "", agent)
		case msg.Run.Error != "":
			return h.halt(ctx, tx, c, boards.WaitsFailed, msg.Run.Error, agent)
		}
		return nil
	}
	// Every turn leaves a word on the card, also of an agent that has no way to
	// the board or forgot about it.
	if words := strings.TrimSpace(strings.ReplaceAll(msg.LastWords, "\x00", "")); notes == 0 && words != "" {
		if _, err := note(ctx, tx, id, "comment", who, clipText(words, boards.MaxComment), noteData{}, ""); err != nil {
			return err
		}
	}
	if !c.Live || c.halt != "" {
		return nil
	}
	if back && byRun != "" {
		return h.bringBack(ctx, tx, c, who, byRun, msg.MessageId)
	}
	return nil
}

// bringBack wakes the agent that asked, with the answer.
func (h *RunsHandler) bringBack(ctx context.Context, tx pgx.Tx, c *card, who actor, byRun string, message int64) error {
	at := slices.IndexFunc(c.Agents, func(a *prosav1.CardAgent) bool { return a.RunId == byRun })
	if at < 0 {
		return nil
	}
	var answer string
	if err := tx.QueryRow(ctx, `
		SELECT COALESCE((SELECT body FROM card_notes WHERE card_id = $1 AND run_id = $2 AND kind = 'comment'
			AND created_at >= (SELECT sent_at FROM run_messages WHERE id = $3) ORDER BY id DESC LIMIT 1), '')
	`, c.id, who.run.Run, message).Scan(&answer); err != nil {
		return err
	}
	body := fmt.Sprintf("%s answered you on this card:\n\n%s", who.by, boards.Quote(cmp.Or(answer, "(It ended without a comment.)")))
	return h.orHalt(ctx, tx, c, c.Agents[at].AgentId, h.startTurn(ctx, tx, c.id, turn{agent: c.Agents[at].AgentId, body: body, who: who, byRun: who.run.Run}))
}

// orHalt turns a start that was refused into a reason on the card, because
// nobody is there to read an error.
func (h *RunsHandler) orHalt(ctx context.Context, tx pgx.Tx, c *card, agent string, err error) error {
	var known *connect.Error
	if !errors.As(err, &known) {
		return err
	}
	if known.Code() == connect.CodeResourceExhausted {
		return h.halt(ctx, tx, c, boards.WaitsLimit, "", agent)
	}
	return h.halt(ctx, tx, c, boards.WaitsFailed, sentenceOf(known.Message()), agent)
}

// halt stops a card until a person looks at it. Who is at work finishes, and
// nobody else starts. Those who wait for the others keep their place for when
// somebody lets the card go on.
func (h *RunsHandler) halt(ctx context.Context, tx pgx.Tx, c *card, kind, text, agent string) error {
	if c.halt != "" && c.halt != boards.WaitsStuck {
		return nil // the first reason counts
	}
	if _, err := tx.Exec(ctx, `UPDATE cards SET halt = $2, halt_text = $3, halt_agent = NULLIF($4, ''), live = FALSE, updated_at = NOW() WHERE id = $1`, c.id, kind, clipText(text, 600), agent); err != nil {
		return err
	}
	c.halt = kind
	rows, err := tx.Query(ctx, `
		UPDATE run_messages m SET outcome = 'stopped', error = 'The card stopped before this began.', finished_at = NOW()
		FROM runs r WHERE r.id = m.run_id AND r.card_id = $1 AND m.outcome = '' AND m.sent_at IS NULL RETURNING r.id
	`, c.id)
	if err != nil {
		return err
	}
	list, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, run := range list {
		if err := asBefore(ctx, tx, run, ""); err != nil {
			return err
		}
	}
	_, err = note(ctx, tx, c.id, "halted", prosaItself, text, noteData{To: kind}, "")
	return err
}

// rule is what follows from what the agents of a card do, and the only place that
// decides it. It runs after every start, stop and report, and also when a machine
// says late what became of something. docs/architecture/boards.md has it as a table.
func (h *RunsHandler) rule(ctx context.Context, tx pgx.Tx, id int64) error {
	// A machine may still have to say something about a card that was deleted.
	if there, err := onBoard(ctx, tx, id); err != nil || !there {
		return err
	}
	c, err := h.card(ctx, tx, id)
	if err != nil {
		return err
	}
	ends := ""
	if c.start != nil && !c.active && c.halt == "" {
		if ends, err = h.workEnded(ctx, tx, c); err != nil {
			return err
		}
		if c, err = h.card(ctx, tx, id); err != nil {
			return err
		}
	}
	if err := fullEnds(ctx, tx, c); err != nil {
		return err
	}
	// An agent that is done may say so before its turn ends. An older Done does
	// not count when somebody works again.
	var placed, said bool
	if err := tx.QueryRow(ctx, `
		SELECT placed_by_you, EXISTS (SELECT 1 FROM card_notes n WHERE n.card_id = c.id AND n.kind = 'moved' AND n.run_id IS NOT NULL
			AND n.created_at >= (SELECT MIN(m.created_at) FROM run_messages m JOIN runs r ON r.id = m.run_id WHERE r.card_id = c.id AND m.outcome = ''))
		FROM cards c WHERE id = $1
	`, id).Scan(&placed, &said); err != nil {
		return err
	}
	col := c.Column
	at := slices.ContainsFunc(c.Agents, func(a *prosav1.CardAgent) bool { return a.State == runs.Running || a.State == runs.Waiting })
	switch {
	case placed:
	case c.WaitsFor == boards.WaitsQuestion:
		col = boards.Blocked
	case c.active:
		if at && c.halt == "" && (col != boards.Done || !said) {
			col = boards.Doing
		}
	case c.WaitsFor != "":
		col = boards.Blocked
	case c.Settling != "":
	case ends != "":
		col = ends
	case col == boards.Doing || col == boards.Blocked:
		if col = boards.Todo; c.Live || c.Review == runs.ReviewKept || c.Review == runs.ReviewBranched {
			col = boards.Done
		}
	}
	if col == c.Column {
		return tellCard(ctx, tx, c.BoardId, c.Number)
	}
	return h.moveTo(ctx, tx, c, col, 0, prosaItself, "")
}

// workEnded decides about a card when nobody works on it any more and nothing
// went wrong. It says where the card goes, or nothing when it stays or goes on.
func (h *RunsHandler) workEnded(ctx context.Context, tx pgx.Tx, c *card) (col string, err error) {
	var began, whole, placed bool
	if err := tx.QueryRow(ctx, `
		WITH since AS (
			SELECT m.id, r.agent_id, m.outcome, m.started_at FROM run_messages m JOIN runs r ON r.id = m.run_id WHERE r.card_id = $1 AND m.id > $2 AND m.outcome <> '')
		SELECT EXISTS (SELECT 1 FROM since WHERE started_at IS NOT NULL OR outcome = 'interrupted'),
			NOT EXISTS (SELECT 1 FROM (SELECT DISTINCT ON (agent_id) outcome FROM since ORDER BY agent_id, id DESC) last WHERE outcome <> 'done'),
			(SELECT placed_by_you FROM cards WHERE id = $1)
	`, c.id, c.start.After).Scan(&began, &whole, &placed); err != nil {
		return "", err
	}
	if !began { // back to how the start found it
		was := c.start
		if placed { // a person dealt with that in the meantime
			was = &start{}
		}
		if _, err := tx.Exec(ctx, `
			UPDATE cards SET start = NULL, live = $2, halt = $3, halt_text = $4, halt_agent = NULLIF($5, ''), problem = $6, updated_at = NOW() WHERE id = $1
		`, c.id, was.Live, was.Halt, was.Text, was.Agent, was.Problem); err != nil || was.Halt != "" {
			return "", err // who waited goes on waiting for the person
		}
		return "", endOrder(ctx, tx, c.id)
	}
	whole = whole && c.Live
	if at := slices.IndexFunc(c.Agents, func(a *prosav1.CardAgent) bool { return a.Waits }); whole && at >= 0 {
		return "", h.orHalt(ctx, tx, c, c.Agents[at].AgentId, h.startTurn(ctx, tx, c.id, turn{agent: c.Agents[at].AgentId, who: prosaItself, fresh: true}))
	}
	if _, err := tx.Exec(ctx, `UPDATE cards SET start = NULL, live = $2, updated_at = NOW() WHERE id = $1`, c.id, whole); err != nil {
		return "", err
	}
	if whole {
		return boards.Done, nil
	}
	return boards.Todo, endOrder(ctx, tx, c.id)
}

// fullEnds takes Full from a card when nothing that was started with it is left.
// Work that is being stopped does not count, so a request that comes after the
// stop finds Edit.
func fullEnds(ctx context.Context, tx pgx.Tx, c *card) error {
	if c.Limits.Freedom != runs.Full {
		return nil
	}
	tag, err := tx.Exec(ctx, `
		UPDATE cards SET freedom = 'edit' WHERE id = $1 AND NOT EXISTS (
			SELECT 1 FROM run_messages m JOIN runs r ON r.id = m.run_id WHERE r.card_id = $1 AND m.outcome = '' AND NOT m.held
				AND NOT EXISTS (SELECT 1 FROM run_orders o WHERE o.run_id = r.id AND o.kind = 'stop' AND o.done_at IS NULL))
	`, c.id)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	return noMoreThan(ctx, tx, c.id, runs.Edit)
}

// --- for the machine -------------------------------------------------------------------

// allowance is what a turn may spend: what is left on the card, less what the
// agents at work may still spend, shared by the starts that wait.
func (h *RunsHandler) allowance(ctx context.Context, tx pgx.Tx, id int64) (float64, error) {
	c, err := h.card(ctx, tx, id)
	if err != nil {
		return 0, err
	}
	var (
		held  float64
		waits int
	)
	if err := tx.QueryRow(ctx, `
		SELECT COALESCE(SUM(GREATEST(r.limit_usd - m.cost_usd, 0)) FILTER (WHERE m.sent_at IS NOT NULL), 0), COUNT(*) FILTER (WHERE m.sent_at IS NULL)
		FROM run_messages m JOIN runs r ON r.id = m.run_id WHERE m.outcome = '' AND r.card_id = $1
	`, id).Scan(&held, &waits); err != nil {
		return 0, err
	}
	_, usd := c.left()
	usd -= held
	// A share that is too small for anybody would leave all of them waiting.
	return max(usd/float64(max(1, waits)), min(usd, leastUSD)), nil
}

// mayStart gives a turn its share of the money, and keeps two agents of a card
// from writing at once when both became free in the same look.
func (h *RunsHandler) mayStart(ctx context.Context, tx pgx.Tx, id int64, run string, taken map[string]bool) (bool, error) {
	var freedom string
	err := tx.QueryRow(ctx, `SELECT freedom FROM run_messages WHERE run_id = $1 AND outcome = '' ORDER BY id LIMIT 1`, run).Scan(&freedom)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil // the card stopped while this poll looked at another agent of it
	}
	if err != nil {
		return false, err
	}
	// The limits can be lower than when this came into the queue.
	var over bool
	if err := tx.QueryRow(ctx, `
		SELECT COUNT(*) >= (SELECT max_turns FROM cards WHERE id = $1)
		FROM run_messages m JOIN runs r ON r.id = m.run_id
		WHERE r.card_id = $1 AND m.sent_at IS NOT NULL AND (m.outcome <> 'stopped' OR m.started_at IS NOT NULL)
	`, id).Scan(&over); err != nil {
		return false, err
	}
	if over {
		c, err := h.card(ctx, tx, id)
		if err != nil {
			return false, err
		}
		if err := h.halt(ctx, tx, c, boards.WaitsLimit, "", ""); err != nil {
			return false, err
		}
		return false, h.rule(ctx, tx, id)
	}
	writes := fmt.Sprintf("card %d", id)
	if freedom != runs.Look && taken[writes] {
		return false, nil
	}
	usd, err := h.allowance(ctx, tx, id)
	if err != nil {
		return false, err
	}
	if usd < leastUSD {
		c, err := h.card(ctx, tx, id)
		if err != nil {
			return false, err
		}
		if _, spent := c.left(); spent >= leastUSD {
			return false, nil // the ones at work may leave something
		}
		if err := h.halt(ctx, tx, c, boards.WaitsLimit, "", ""); err != nil {
			return false, err
		}
		return false, h.rule(ctx, tx, id)
	}
	taken[writes] = taken[writes] || freedom != runs.Look
	_, err = tx.Exec(ctx, `
		UPDATE runs SET limit_usd = LEAST($2::float8, COALESCE(NULLIF((SELECT (offer->>'maxCostRun')::float8 FROM runners WHERE device_id = runs.device_id), 0), $2)) WHERE id = $1
	`, run, usd)
	return err == nil, err
}

// kit is what the agent of a run brings, with a new key for its board.
func (h *RunsHandler) kit(ctx context.Context, tx pgx.Tx, run *prosav1.Run, message int64) (*prosav1.RunKit, error) {
	var (
		id   int64
		pins []byte
		kit  = &prosav1.RunKit{Key: auth.NewRunKey()}
	)
	if err := tx.QueryRow(ctx, `
		SELECT r.card_id, r.skills, v.prompt FROM runs r JOIN agent_versions v ON v.agent_id = r.agent_id AND v.version = r.agent_version WHERE r.id = $1
	`, run.Id).Scan(&id, &pins, &kit.Prompt); err != nil {
		return nil, err
	}
	var skills []struct {
		Name    string `json:"name"`
		Version int32  `json:"version"`
	}
	if err := json.Unmarshal(pins, &skills); err != nil {
		return nil, err
	}
	for _, s := range skills {
		full, err := readSkill(ctx, tx, s.Name, s.Version)
		if err != nil {
			return nil, err
		}
		kit.Skills = append(kit.Skills, &prosav1.KitSkill{Name: full.Name, Description: full.Description, Files: full.Files, Hash: full.Hash})
	}
	if _, err := tx.Exec(ctx, `INSERT INTO run_keys(hash, run_id, message_id) VALUES ($1, $2, $3)`, auth.HashBearer(kit.Key), run.Id, message); err != nil {
		return nil, err
	}
	var err error
	kit.Card, err = h.cardText(ctx, tx, id, run, message)
	return kit, err
}

// cardText is what an agent should know about its card besides the task: who is
// there, and what was said since its last turn. Each part says who wrote it, and
// what somebody wrote is quoted, so that it cannot pretend to be somebody else.
func (h *RunsHandler) cardText(ctx context.Context, tx pgx.Tx, id int64, run *prosav1.Run, message int64) (string, error) {
	c, err := h.card(ctx, tx, id)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "This is card %s, %q.\n", c.ref(), c.Title)
	if c.MadeBy.GetKind() == "agent" {
		fmt.Fprintf(&b, "%s, an agent, wrote its description.\n", c.MadeBy.Name)
	}
	var edited bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM card_notes WHERE card_id = $1 AND kind = 'edited' AND created_at > COALESCE(
			(SELECT MAX(sent_at) FROM run_messages WHERE run_id = $2 AND id < $3), (SELECT MIN(created_at) FROM run_messages WHERE run_id = $2)))
	`, id, run.Id, message).Scan(&edited); err != nil {
		return "", err
	}
	if edited {
		fmt.Fprintf(&b, "Its description changed in the meantime. This is what it says now:\n%s\n", boards.Quote(cmp.Or(c.Body, "(nothing)")))
	}
	var about string
	for _, a := range c.Agents {
		if err := tx.QueryRow(ctx, `SELECT about FROM agent_versions WHERE agent_id = $1 AND version = $2`, a.AgentId, a.AgentVersion).Scan(&about); err != nil {
			return "", err
		}
		switch {
		case a.AgentId == run.AgentId:
			fmt.Fprintf(&b, "You are %s.\n", a.Name)
		case about != "":
			fmt.Fprintf(&b, "%s is on this card too: %s\n", a.Name, strings.Join(strings.Fields(about), " "))
		default:
			fmt.Fprintf(&b, "%s is on this card too.\n", a.Name)
		}
	}
	if len(c.Agents) > 1 && !c.Limits.MayAsk {
		b.WriteString("Agents may not ask each other here.\n")
	}
	rows, err := tx.Query(ctx, noteQuery+`
		WHERE n.card_id = $1 AND n.run_id IS DISTINCT FROM $2 AND n.data->>'run' IS DISTINCT FROM $2
		  AND (n.kind IN ('comment', 'asked') OR n.by_kind = 'agent' AND n.body <> '' AND n.kind IN ('moved', 'halted') AND n.data->>'to' IN ('blocked', 'stuck'))
		  AND n.created_at > COALESCE((SELECT MAX(p.sent_at) FROM run_messages p WHERE p.run_id = $2 AND p.id < $3), '-infinity') ORDER BY n.id DESC LIMIT 60
	`, id, run.Id, message)
	if err != nil {
		return "", err
	}
	notes, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*prosav1.CardNote, error) { return scanNote(row) })
	if err != nil {
		return "", err
	}
	room := cardTextBytes
	var said []string
	for _, n := range notes {
		kind := "a person"
		if n.By.Kind == "agent" {
			kind = "an agent"
		}
		did, words := "", boards.Quote(n.Body)
		switch n.Kind {
		case "asked":
			did, words = ", "+boards.Answered(n), boards.AnswerText(n)
		case "moved", "halted":
			did = ", could not go on"
		}
		text := fmt.Sprintf("%s, %s, on %s%s:\n%s", n.By.Name, kind, n.CreatedAt.AsTime().UTC().Format("Jan 2 15:04"), did, words)
		if room -= len(text); room < 0 {
			said = append(said, "(There are older comments. Read them with read_card.)")
			break
		}
		said = append(said, text)
	}
	slices.Reverse(said)
	if len(said) > 0 {
		b.WriteString("\nComments:\n\n" + strings.Join(said, "\n\n"))
	}
	return strings.TrimSpace(b.String()), nil
}

// lateCards stops cards whose start waited this long for the machine. The time that
// the agents before it needed does not count.
func (h *RunsHandler) lateCards(ctx context.Context, tx pgx.Tx, device string, after time.Duration, why string) error {
	rows, err := tx.Query(ctx, `
		SELECT DISTINCT r.card_id FROM run_messages m JOIN runs r ON r.id = m.run_id
		WHERE r.device_id = $1 AND r.card_id IS NOT NULL AND r.state = 'queued' AND m.sent_at IS NULL AND m.outcome = ''
		  AND ($2 = 0 OR `+cardWaitsSince+` <= NOW() - make_interval(secs => $2))
		ORDER BY 1
	`, device, after.Seconds())
	if err != nil {
		return err
	}
	late, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return err
	}
	for _, id := range late {
		if err := h.haltFor(ctx, tx, id, why); err != nil {
			return err
		}
	}
	return nil
}

// haltFor stops a card over something that its machine did or did not do.
func (h *RunsHandler) haltFor(ctx context.Context, tx pgx.Tx, id int64, why string) error {
	if there, err := onBoard(ctx, tx, id); err != nil || !there {
		return err
	}
	c, err := h.card(ctx, tx, id)
	if err != nil {
		return err
	}
	if err := h.halt(ctx, tx, c, boards.WaitsFailed, why, ""); err != nil {
		return err
	}
	return h.rule(ctx, tx, id)
}

// ReportCard stores what the agents of a card changed together, and what became
// of it.
func (h *RunnerHandler) ReportCard(ctx context.Context, req *connect.Request[prosav1.ReportCardRequest]) (*connect.Response[prosav1.ReportCardResponse], error) {
	device, ok := auth.DeviceFromContext(ctx)
	if !ok {
		return nil, connect.NewError(connect.CodePermissionDenied, errors.New("only a machine reports its cards"))
	}
	w := req.Msg.Work
	board, number, ok := boards.ParseRef(w.GetCard())
	if !ok {
		return nil, invalid("missing card")
	}
	if !slices.Contains([]string{"", runs.ReviewOpen, runs.ReviewKept, runs.ReviewBranched, runs.ReviewDiscarded}, w.Review) {
		return nil, invalid("a machine cannot report the review %q", w.Review)
	}
	var changes []byte
	if req.Msg.HasChanges {
		var err error
		if changes, err = json.Marshal(req.Msg.Changes); err != nil {
			return nil, internal(err)
		}
	}
	err := h.begin(ctx, func(tx pgx.Tx) error {
		var id int64
		err := tx.QueryRow(ctx, `
			SELECT c.id FROM cards c WHERE c.board_id = $1 AND c.number = $2 AND EXISTS (SELECT 1 FROM runs r WHERE r.card_id = c.id AND r.device_id = $3)
		`, board, number, device).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // a card of another machine
		}
		if err != nil {
			return err
		}
		if err := lockCard(ctx, tx, id); err != nil {
			return err
		}
		var there bool
		if w.Review != runs.ReviewOpen {
			there, err = onBoard(ctx, tx, id)
		} else {
			there, err = h.backOnBoard(ctx, tx, id, nil)
		}
		if err != nil {
			return err
		}
		var holder, review, branch, decided string
		if err := tx.QueryRow(ctx, `SELECT COALESCE(copy_on, ''), review, branch, settling FROM cards WHERE id = $1`, id).Scan(&holder, &review, &branch, &decided); err != nil {
			return err
		}
		if holder != "" && holder != device {
			var newer bool // than who wrote on the other machine
			if err := tx.QueryRow(ctx, `
				SELECT COALESCE(MAX(m.id) FILTER (WHERE r.device_id = $2), 0) > COALESCE(MAX(m.id) FILTER (WHERE r.device_id = $3), 0)
				FROM runs r JOIN run_messages m ON m.run_id = r.id WHERE r.card_id = $1 AND m.sent_at IS NOT NULL AND m.freedom <> 'look'
			`, id, device, holder).Scan(&newer); err != nil {
				return err
			}
			if !newer {
				if w.Review != runs.ReviewOpen || !there {
					return nil
				}
				return h.changesElsewhere(ctx, tx, id, device, w.Branch)
			}
			if review == runs.ReviewOpen && there {
				if err := h.changesElsewhere(ctx, tx, id, holder, branch); err != nil {
					return err
				}
			}
		}
		tag, err := tx.Exec(ctx, `
			UPDATE cards SET branch = $2, review = $3, files_changed = $4, lines_added = $5, lines_removed = $6, problem = $7,
			       changes = CASE WHEN $8 THEN $9::jsonb ELSE changes END, seq = $10, copy_on = $11,
			       settling = CASE WHEN $7 <> '' OR $3 <> 'open' THEN '' ELSE settling END, updated_at = NOW()
			WHERE id = $1 AND (seq < $10 OR copy_on IS DISTINCT FROM $11) -- each machine has its own clock
		`, id, w.Branch, w.Review, w.FilesChanged, w.LinesAdded, w.LinesRemoved, w.Problem, req.Msg.HasChanges, changes, req.Msg.Seq, device)
		if err != nil || tag.RowsAffected() == 0 || !there {
			return err
		}
		if decided != "" && (w.Problem != "" || w.Review != runs.ReviewOpen) {
			if err := settled(ctx, tx, id, device, decided, w.Problem == ""); err != nil {
				return err
			}
		}
		return h.rule(ctx, tx, id)
	})
	if err != nil {
		return nil, internal(err)
	}
	return connect.NewResponse(&prosav1.ReportCardResponse{}), nil
}

// settled ends a decision about the changes of a card, so that a person can
// decide again. When the machine did it, the card says so, by who decided.
func settled(ctx context.Context, tx pgx.Tx, id int64, device, decided string, did bool) error {
	who := actor{asker: asker{owner: true}}
	err := tx.QueryRow(ctx, `
		UPDATE card_orders SET done_at = COALESCE(done_at, NOW())
		WHERE id = (SELECT MAX(id) FROM card_orders WHERE card_id = $1 AND device_id = $2 AND kind = $3) RETURNING asked_by
	`, id, device, decided).Scan(&who.by)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil || !did {
		return err
	}
	_, err = note(ctx, tx, id, "settled", who, "", noteData{To: decided}, "")
	return err
}

// changesElsewhere stops a card once over changes that an earlier machine turns
// out to have. A card has one review, and it is about those of the newest one.
func (h *RunnerHandler) changesElsewhere(ctx context.Context, tx pgx.Tx, id int64, device, branch string) error {
	var name string
	if err := tx.QueryRow(ctx, `SELECT COALESCE(NULLIF(friendly_name, ''), hostname) FROM devices WHERE id = $1`, device).Scan(&name); err != nil {
		return err
	}
	why := fmt.Sprintf("%s, which worked on this card before, has changes too, on the branch %s. They are not among the ones here.", name, branch)
	var known bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM card_notes WHERE card_id = $1 AND kind = 'halted' AND body = $2)`, id, why).Scan(&known); err != nil || known {
		return err
	}
	c, err := h.card(ctx, tx, id)
	if err != nil {
		return err
	}
	if c.halt == "" || c.halt == boards.WaitsStuck {
		return h.haltFor(ctx, tx, id, why)
	}
	if _, err := note(ctx, tx, id, "halted", prosaItself, why, noteData{To: boards.WaitsFailed}, ""); err != nil {
		return err
	}
	return tellCard(ctx, tx, c.BoardId, c.Number)
}

// cardControls are the decisions about cards that a machine has not done yet.
func (h *RunnerHandler) cardControls(ctx context.Context, tx pgx.Tx, device string, out *[]*prosav1.RunOrder) error {
	rows, err := tx.Query(ctx, `
		SELECT o.id, o.kind, o.onto, o.asked_by, c.board_id, c.number, c.title, c.branch FROM card_orders o JOIN cards c ON c.id = o.card_id
		WHERE o.device_id = $1 AND o.done_at IS NULL ORDER BY o.id
	`, device)
	if err != nil {
		return err
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*prosav1.RunOrder, error) {
		var (
			id     int64
			board  string
			number int32
			o      = &prosav1.RunOrder{Card: &prosav1.CardWork{}}
		)
		err := row.Scan(&id, &o.Kind, &o.Onto, &o.AskedBy, &board, &number, &o.Card.Title, &o.Card.Branch)
		o.Key, o.Card.Card = fmt.Sprintf("c%d", id), boards.Ref(board, number)
		return o, err
	})
	*out = append(*out, list...)
	return err
}

// lockWaitingCards takes every card that a poll may start something on, in the
// order that everybody uses.
func lockWaitingCards(ctx context.Context, tx pgx.Tx, device string) error {
	_, err := tx.Exec(ctx, `
		SELECT 1 FROM cards WHERE id IN (
			SELECT r.card_id FROM runs r JOIN run_messages m ON m.run_id = r.id
			WHERE r.device_id = $1 AND m.outcome = '' AND m.started_at IS NULL
		) ORDER BY id FOR UPDATE
	`, device)
	return err
}

func onBoard(ctx context.Context, tx pgx.Tx, id int64) (there bool, err error) {
	err = tx.QueryRow(ctx, `SELECT c.removed_at IS NULL AND b.removed_at IS NULL FROM cards c JOIN boards b ON b.id = c.board_id WHERE c.id = $1`, id).Scan(&there)
	return there, err
}

// backOnBoard brings a deleted card back when its machine turns out to have work
// that nobody knew about: one of these messages, or any without them. Its board
// comes along, unless the project has a new one. It says whether the card is there.
func (h *RunsHandler) backOnBoard(ctx context.Context, tx pgx.Tx, id int64, messages []int64) (bool, error) {
	there, err := onBoard(ctx, tx, id)
	if err != nil || there {
		return there, err
	}
	var unknown bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM run_messages m JOIN runs r ON r.id = m.run_id
			WHERE r.card_id = $1 AND m.outcome = 'interrupted' AND m.started_at IS NULL AND ($2::bigint[] IS NULL OR m.id = ANY($2)))
	`, id, messages).Scan(&unknown); err != nil || !unknown {
		return false, err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE boards b SET removed_at = NULL WHERE id = (SELECT board_id FROM cards WHERE id = $1) AND removed_at IS NOT NULL
			AND NOT EXISTS (SELECT 1 FROM boards o WHERE o.removed_at IS NULL AND (b.remote <> '' AND o.remote = b.remote OR b.remote = '' AND b.folder <> '' AND o.device_id = b.device_id AND o.folder = b.folder))
	`, id); err != nil {
		return false, err
	}
	tag, err := tx.Exec(ctx, `
		UPDATE cards SET removed_at = NULL, halt = '', halt_text = '', halt_agent = NULL, placed_by_you = FALSE
		WHERE id = $1 AND EXISTS (SELECT 1 FROM boards WHERE id = cards.board_id AND removed_at IS NULL)
	`, id)
	if err != nil || tag.RowsAffected() == 0 {
		return false, err
	}
	return true, h.haltFor(ctx, tx, id, "This card was deleted while nobody knew if an agent had started on it. It had, so the card is back.")
}

// lockCardsOf takes the cards of what a machine says that it has.
func lockCardsOf(ctx context.Context, tx pgx.Tx, device string, messages []int64) error {
	_, err := tx.Exec(ctx, `
		SELECT 1 FROM cards WHERE id IN (
			SELECT r.card_id FROM runs r JOIN run_messages m ON m.run_id = r.id
			WHERE r.device_id = $1 AND m.id = ANY($2)
		) ORDER BY id FOR UPDATE
	`, device, messages)
	return err
}

// cardOf is the card of a run, or 0, with the card locked.
func cardOf(ctx context.Context, tx pgx.Tx, run string) (int64, error) {
	var id int64
	err := tx.QueryRow(ctx, `SELECT COALESCE((SELECT card_id FROM runs WHERE id = $1), 0)`, run).Scan(&id)
	if err != nil || id == 0 {
		return 0, err
	}
	return id, lockCard(ctx, tx, id)
}
