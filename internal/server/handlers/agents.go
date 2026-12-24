package handlers

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
	"github.com/c3-oss/prosa/internal/boards"
	"github.com/c3-oss/prosa/internal/runs"
	"github.com/c3-oss/prosa/internal/server/auth"
)

// AgentsHandler implements AgentsService: the agents that people made, and
// their skills.
type AgentsHandler struct {
	prosav1connect.UnimplementedAgentsServiceHandler
	*RunsHandler
}

func NewAgentsHandler(runs *RunsHandler) *AgentsHandler { return &AgentsHandler{RunsHandler: runs} }

func (h *AgentsHandler) person(ctx context.Context, named string) (asker, error) {
	if _, ok := auth.RunFromContext(ctx); ok {
		return asker{}, connect.NewError(connect.CodePermissionDenied, errors.New("an agent cannot do this"))
	}
	return h.asker(ctx, named)
}

const agentQuery = `
	SELECT a.id, v.version, v.name, v.face, v.runs_on, v.profile, v.model, v.effort, v.freedom, v.about, v.prompt, v.skills, v.made_by, v.made_via, v.created_at, a.removed_at IS NOT NULL,
	       u.runs, u.usd, u.working
	FROM agents a JOIN agent_versions v ON v.agent_id = a.id
	JOIN LATERAL (
		SELECT COUNT(DISTINCT r.id) AS runs, COALESCE(SUM(m.cost_usd), 0) AS usd, COUNT(DISTINCT r.card_id) FILTER (WHERE m.outcome = '') AS working
		FROM runs r JOIN run_messages m ON m.run_id = r.id WHERE r.agent_id = a.id
	) u ON TRUE`

func scanAgent(row pgx.Row) (*prosav1.Agent, error) {
	a := &prosav1.Agent{}
	var created time.Time
	err := row.Scan(&a.Id, &a.Version, &a.Name, &a.Face, &a.RunsOn, &a.Profile, &a.Model, &a.Effort, &a.Freedom, &a.About, &a.Prompt, &a.Skills, &a.MadeBy, &a.MadeVia, &created, &a.Removed,
		&a.Runs, &a.CostUsd, &a.Working)
	a.CreatedAt = timestamppb.New(created)
	return a, err
}

func (h *AgentsHandler) ListAgents(ctx context.Context, _ *connect.Request[prosav1.ListAgentsRequest]) (*connect.Response[prosav1.ListAgentsResponse], error) {
	if _, err := h.person(ctx, ""); err != nil {
		return nil, err
	}
	rows, err := h.pool.Query(ctx, agentQuery+` WHERE v.version = a.version AND a.removed_at IS NULL ORDER BY lower(v.name), a.id`)
	if err != nil {
		return nil, internal(err)
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*prosav1.Agent, error) { return scanAgent(row) })
	if err != nil {
		return nil, internal(err)
	}
	return connect.NewResponse(&prosav1.ListAgentsResponse{Agents: list}), nil
}

func (h *AgentsHandler) GetAgent(ctx context.Context, req *connect.Request[prosav1.GetAgentRequest]) (*connect.Response[prosav1.GetAgentResponse], error) {
	if _, err := h.person(ctx, ""); err != nil {
		return nil, err
	}
	out, err := h.agent(ctx, req.Msg.Id, req.Msg.Version)
	if err != nil {
		return nil, internal(err)
	}
	return connect.NewResponse(out), nil
}

// agent reads one with its versions, also when it was removed, because runs
// still name it.
func (h *AgentsHandler) agent(ctx context.Context, id string, version int32) (*prosav1.GetAgentResponse, error) {
	id = strings.TrimSpace(id)
	var found string
	err := h.pool.QueryRow(ctx, `
		SELECT a.id FROM agents a JOIN agent_versions v ON v.agent_id = a.id AND v.version = a.version
		WHERE a.id = $1 OR (lower(v.name) = lower($1) AND a.removed_at IS NULL) ORDER BY a.id = $1 DESC LIMIT 1
	`, id).Scan(&found)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("there is no agent called %s", id))
	}
	if err != nil {
		return nil, err
	}
	rows, err := h.pool.Query(ctx, agentQuery+` WHERE a.id = $1 ORDER BY v.version DESC`, found)
	if err != nil {
		return nil, err
	}
	out := &prosav1.GetAgentResponse{}
	if out.Versions, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (*prosav1.Agent, error) { return scanAgent(row) }); err != nil {
		return nil, err
	}
	for i, v := range out.Versions {
		if v.Version == version || version == 0 && i == 0 {
			out.Agent = v
		}
	}
	if out.Agent == nil {
		return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("%s has no version %d", id, version))
	}
	return out, nil
}

var face = regexp.MustCompile(`^[a-z]{1,20}/[0-9]{1,2}$`)

func (h *AgentsHandler) checkAgent(ctx context.Context, a *prosav1.Agent) error {
	var err error
	if a.Name, err = checkLine(a.Name, 40, "the name"); err != nil {
		return err
	}
	if strings.EqualFold(a.Name, "prosa") || strings.HasPrefix(a.Name, "@") {
		return invalid("an agent cannot be called %s", a.Name)
	}
	if strings.TrimSpace(a.About) != "" {
		if a.About, err = checkLine(a.About, 200, "what it is for"); err != nil {
			return err
		}
	} else {
		a.About = ""
	}
	if a.Prompt, err = checkText(a.Prompt, boards.MaxPrompt, "the prompt"); err != nil {
		return err
	}
	a.Model, a.Freedom = strings.TrimSpace(a.Model), cmp.Or(a.Freedom, runs.Look)
	switch {
	case !slices.Contains([]string{"claude-code", "codex", "grok-build"}, a.RunsOn):
		return invalid("an agent runs on claude-code, codex or grok-build")
	case !runs.ValidFreedom(a.Freedom):
		return invalid("freedom is look, edit or full")
	case !runs.ValidModel(a.Model):
		return invalid("%q does not look like the name of a model", a.Model)
	case !runs.ValidModel(a.Effort) || !runs.ValidModel(a.Profile):
		return invalid("the effort or the profile has characters that cannot be used")
	case !face.MatchString(a.Face):
		return invalid("the face is a drawing and a color, such as owl/3")
	case len(a.Skills) > 20:
		return invalid("an agent has up to 20 skills")
	}
	slices.Sort(a.Skills)
	a.Skills = slices.Compact(a.Skills)
	var there int
	if err := h.pool.QueryRow(ctx, `SELECT COUNT(*) FROM skills WHERE id = ANY($1) AND removed_at IS NULL`, nonNil(a.Skills)).Scan(&there); err != nil {
		return internal(err)
	}
	if there != len(a.Skills) {
		return invalid("one of these skills is not there: %s", strings.Join(a.Skills, ", "))
	}
	return nil
}

func (h *AgentsHandler) SaveAgent(ctx context.Context, req *connect.Request[prosav1.SaveAgentRequest]) (*connect.Response[prosav1.SaveAgentResponse], error) {
	who, err := h.person(ctx, req.Msg.AskedBy)
	if err != nil {
		return nil, err
	}
	a := req.Msg.Agent
	if a == nil {
		return nil, invalid("missing agent")
	}
	if err := h.checkAgent(ctx, a); err != nil {
		return nil, err
	}
	err = h.begin(ctx, func(tx pgx.Tx) error {
		// One name means one agent, also for two people who save at once.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('agents', 0))`); err != nil {
			return err
		}
		var other string
		if err := tx.QueryRow(ctx, `
			SELECT COALESCE((SELECT a.id FROM agents a JOIN agent_versions v ON v.agent_id = a.id AND v.version = a.version WHERE a.removed_at IS NULL AND lower(v.name) = lower($1) AND a.id <> $2 LIMIT 1), '')
		`, a.Name, a.Id).Scan(&other); err != nil {
			return err
		}
		if a.Id == "" {
			if other != "" {
				return connect.NewError(connect.CodeAlreadyExists, fmt.Errorf("there is an agent called %s already", a.Name))
			}
			a.Id, a.Version = newRunID(), 1
			if _, err := tx.Exec(ctx, `INSERT INTO agents(id, version) VALUES ($1, 1)`, a.Id); err != nil {
				return err
			}
		} else {
			if other != "" {
				return connect.NewError(connect.CodeAlreadyExists, fmt.Errorf("there is an agent called %s already", a.Name))
			}
			var version int32
			err := tx.QueryRow(ctx, `SELECT version FROM agents WHERE id = $1 AND removed_at IS NULL FOR UPDATE`, a.Id).Scan(&version)
			if errors.Is(err, pgx.ErrNoRows) {
				return connect.NewError(connect.CodeNotFound, errors.New("this agent is not there any more"))
			}
			if err != nil {
				return err
			}
			if version != a.Version {
				return connect.NewError(connect.CodeAborted, errors.New("somebody changed this agent in the meantime. Look at it again before you save"))
			}
			a.Version++
			if _, err := tx.Exec(ctx, `UPDATE agents SET version = $2 WHERE id = $1`, a.Id, a.Version); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, `
			INSERT INTO agent_versions(agent_id, version, name, face, runs_on, profile, model, effort, freedom, about, prompt, skills, made_by, made_via)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
		`, a.Id, a.Version, a.Name, a.Face, a.RunsOn, a.Profile, a.Model, a.Effort, a.Freedom, a.About, a.Prompt, nonNil(a.Skills), who.by, who.from)
		return err
	})
	if err != nil {
		return nil, internal(err)
	}
	out, err := h.agent(ctx, a.Id, 0)
	if err != nil {
		return nil, internal(err)
	}
	return connect.NewResponse(&prosav1.SaveAgentResponse{Agent: out.Agent}), nil
}

func (h *AgentsHandler) RemoveAgent(ctx context.Context, req *connect.Request[prosav1.RemoveAgentRequest]) (*connect.Response[prosav1.RemoveAgentResponse], error) {
	if _, err := h.person(ctx, ""); err != nil {
		return nil, err
	}
	err := h.begin(ctx, func(tx pgx.Tx) error {
		var working int
		if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM runs r JOIN run_messages m ON m.run_id = r.id WHERE r.agent_id = $1 AND m.outcome = ''`, req.Msg.Id).Scan(&working); err != nil {
			return err
		}
		if working > 0 {
			return refused("this agent is at work on a card. Stop it there first")
		}
		tag, err := tx.Exec(ctx, `UPDATE agents SET removed_at = NOW() WHERE id = $1 AND removed_at IS NULL`, req.Msg.Id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return connect.NewError(connect.CodeNotFound, errors.New("this agent is not there any more"))
		}
		// It stays on the cards where it worked, because they tell what happened.
		if _, err = tx.Exec(ctx, `DELETE FROM card_agents WHERE agent_id = $1 AND run_id IS NULL`, req.Msg.Id); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE card_agents SET waits = FALSE WHERE agent_id = $1`, req.Msg.Id)
		return err
	})
	if err != nil {
		return nil, internal(err)
	}
	return connect.NewResponse(&prosav1.RemoveAgentResponse{}), nil
}

// --- skills --------------------------------------------------------------------

const skillQuery = `
	SELECT s.id, v.version, v.description, v.files, v.hash, v.scripts, v.made_by, v.made_via, v.created_at,
	       ARRAY(SELECT x.name FROM agents a JOIN agent_versions x ON x.agent_id = a.id AND x.version = a.version WHERE a.removed_at IS NULL AND s.id = ANY(x.skills) ORDER BY lower(x.name))
	FROM skills s JOIN skill_versions v ON v.skill_id = s.id`

func scanSkill(row pgx.Row) (*prosav1.Skill, error) {
	s := &prosav1.Skill{}
	var (
		files   []byte
		created time.Time
	)
	if err := row.Scan(&s.Name, &s.Version, &s.Description, &files, &s.Hash, &s.Scripts, &s.MadeBy, &s.MadeVia, &created, &s.Agents); err != nil {
		return nil, err
	}
	s.CreatedAt = timestamppb.New(created)
	if err := json.Unmarshal(files, &s.Files); err != nil {
		return nil, err
	}
	for _, f := range s.Files {
		s.Size += int64(len(f.Content))
	}
	return s, nil
}

// readSkill returns one version of a skill, or the newest with 0. A deleted one
// has no newest version, and what used it can still read its own.
func readSkill(ctx context.Context, q querier, name string, version int32) (*prosav1.Skill, error) {
	s, err := scanSkill(q.QueryRow(ctx, skillQuery+` WHERE s.id = $1 AND v.version = CASE WHEN $2 = 0 THEN s.version ELSE $2 END AND ($2 > 0 OR s.removed_at IS NULL)`, name, version))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("there is no skill called %s", name))
	}
	return s, err
}

func (h *AgentsHandler) ListSkills(ctx context.Context, _ *connect.Request[prosav1.ListSkillsRequest]) (*connect.Response[prosav1.ListSkillsResponse], error) {
	if _, err := h.person(ctx, ""); err != nil {
		return nil, err
	}
	rows, err := h.pool.Query(ctx, skillQuery+` WHERE v.version = s.version AND s.removed_at IS NULL ORDER BY s.id`)
	if err != nil {
		return nil, internal(err)
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*prosav1.Skill, error) { return scanSkill(row) })
	if err != nil {
		return nil, internal(err)
	}
	for _, s := range list {
		for _, f := range s.Files {
			f.Content = nil
		}
	}
	return connect.NewResponse(&prosav1.ListSkillsResponse{Skills: list}), nil
}

func (h *AgentsHandler) GetSkill(ctx context.Context, req *connect.Request[prosav1.GetSkillRequest]) (*connect.Response[prosav1.GetSkillResponse], error) {
	if _, err := h.person(ctx, ""); err != nil {
		return nil, err
	}
	s, err := readSkill(ctx, h.pool, req.Msg.Name, req.Msg.Version)
	if err != nil {
		return nil, internal(err)
	}
	return connect.NewResponse(&prosav1.GetSkillResponse{Skill: s}), nil
}

func (h *AgentsHandler) SaveSkill(ctx context.Context, req *connect.Request[prosav1.SaveSkillRequest]) (*connect.Response[prosav1.SaveSkillResponse], error) {
	who, err := h.person(ctx, req.Msg.AskedBy)
	if err != nil {
		return nil, err
	}
	s, err := boards.CheckSkill(req.Msg.Files)
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}
	files, err := json.Marshal(s.Files)
	if err != nil {
		return nil, internal(err)
	}
	err = h.begin(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('skills', 0))`); err != nil {
			return err
		}
		var (
			version int32
			removed bool
			hash    string
		)
		err := tx.QueryRow(ctx, `SELECT s.version, s.removed_at IS NOT NULL, v.hash FROM skills s JOIN skill_versions v ON v.skill_id = s.id AND v.version = s.version WHERE s.id = $1`, s.Name).Scan(&version, &removed, &hash)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		switch {
		case version > 0 && !removed && hash == s.Hash:
			return nil // the same content again
		case version > 0 && !removed && req.Msg.Version == 0:
			return connect.NewError(connect.CodeAlreadyExists, fmt.Errorf("there is a skill called %s already. Change that one, or use another name", s.Name))
		case version > 0 && !removed && req.Msg.Version != version:
			return connect.NewError(connect.CodeAborted, errors.New("somebody changed this skill in the meantime. Look at it again before you save"))
		case removed && req.Msg.Version > 0:
			return connect.NewError(connect.CodeAborted, fmt.Errorf("somebody deleted the skill %s in the meantime. If you still want it, make a new one", s.Name))
		case version == 0 && req.Msg.Version > 0:
			return invalid("the name of a skill does not change. Make a new one with the name %s", s.Name)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO skills(id, version) VALUES ($1, $2) ON CONFLICT (id) DO UPDATE SET version = EXCLUDED.version, removed_at = NULL`, s.Name, version+1); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO skill_versions(skill_id, version, description, files, hash, scripts, made_by, made_via) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
			s.Name, version+1, s.Description, files, s.Hash, s.Scripts, who.by, who.from)
		return err
	})
	if err != nil {
		return nil, internal(err)
	}
	if s, err = readSkill(ctx, h.pool, s.Name, 0); err != nil {
		return nil, internal(err)
	}
	return connect.NewResponse(&prosav1.SaveSkillResponse{Skill: s}), nil
}

func (h *AgentsHandler) RemoveSkill(ctx context.Context, req *connect.Request[prosav1.RemoveSkillRequest]) (*connect.Response[prosav1.RemoveSkillResponse], error) {
	if _, err := h.person(ctx, ""); err != nil {
		return nil, err
	}
	s, err := readSkill(ctx, h.pool, req.Msg.Name, 0)
	if err != nil {
		return nil, internal(err)
	}
	if len(s.Agents) > 0 {
		return nil, refused("%s has this skill. Take it away there first", strings.Join(s.Agents, ", "))
	}
	if _, err := h.pool.Exec(ctx, `UPDATE skills SET removed_at = NOW() WHERE id = $1`, s.Name); err != nil {
		return nil, internal(err)
	}
	return connect.NewResponse(&prosav1.RemoveSkillResponse{}), nil
}
