package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/pricing"
	"github.com/c3-oss/prosa/internal/server/auth"
	"github.com/c3-oss/prosa/pkg/session"
)

func domainSession(s *prosav1.Session) session.Session {
	out := session.Session{
		ID: s.Id, Agent: s.Agent, DeviceID: s.DeviceId, Profile: s.Profile,
		StartedAt: s.StartedAt.AsTime(), LastActivityAt: s.LastActivityAt.AsTime(),
		RequestCoverage: s.RequestCoverage, ProjectionVersion: int(s.ProjectionVersion),
	}
	if s.Model != "" {
		out.Model = &s.Model
	}
	if s.Usage != nil {
		u := domainUsage(s.Usage)
		out.Usage = &u
	}
	return out
}

func domainUsage(u *prosav1.TokenUsage) session.TokenUsage {
	return session.TokenUsage{
		TotalTokens: u.GetTotalTokens(), InputTokens: u.GetInputTokens(), OutputTokens: u.GetOutputTokens(),
		CachedTokens: u.GetCachedTokens(), CacheReadTokens: u.GetCacheReadTokens(), CacheCreationTokens: u.GetCacheCreationTokens(),
	}
}

func domainRequest(r *prosav1.RequestUsage) session.RequestUsage {
	out := session.RequestUsage{
		ID: r.Id, Model: r.Model, Usage: domainUsage(r.Usage), PromptTokens: r.PromptTokens,
		Provider: r.Provider, ServiceTier: r.ServiceTier, Speed: r.Speed, InferenceGeo: r.InferenceGeo,
		CacheCreation5mTokens: r.CacheCreation_5MTokens, CacheCreation1hTokens: r.CacheCreation_1HTokens,
	}
	if r.Timestamp != nil {
		t := r.Timestamp.AsTime()
		out.Timestamp = &t
	}
	return out
}

func validateRequests(s *prosav1.Session, requests []*prosav1.RequestUsage) error {
	var sum session.TokenUsage
	for i, request := range requests {
		if request == nil || request.Usage == nil {
			return fmt.Errorf("request %d has no usage", i)
		}
		if request.Timestamp != nil {
			if err := request.Timestamp.CheckValid(); err != nil {
				return fmt.Errorf("request %d timestamp: %w", i, err)
			}
		}
		u := domainUsage(request.Usage)
		for _, value := range []int64{u.InputTokens, u.OutputTokens, u.TotalTokens, u.CachedTokens, u.CacheReadTokens, u.CacheCreationTokens} {
			if value < 0 {
				return fmt.Errorf("request %d has negative tokens", i)
			}
		}
		for _, value := range []*int64{request.PromptTokens, request.CacheCreation_5MTokens, request.CacheCreation_1HTokens} {
			if value != nil && *value < 0 {
				return fmt.Errorf("request %d has negative billing tokens", i)
			}
		}
		sum.Add(u)
	}
	if s.RequestCoverage == session.RequestCoverageComplete && (len(requests) == 0 || s.Usage == nil || sum != domainUsage(s.Usage)) {
		return fmt.Errorf("complete request usage must match session usage")
	}
	if len(requests) > 0 && int(s.ProjectionVersion) < session.RequestProjectionVersion {
		return fmt.Errorf("request usage requires projection version %d or later", session.RequestProjectionVersion)
	}
	return nil
}

func replaceSessionRequests(ctx context.Context, tx pgx.Tx, id string, requests []*prosav1.RequestUsage) error {
	if _, err := tx.Exec(ctx, `DELETE FROM session_requests WHERE session_id = $1`, id); err != nil {
		return fmt.Errorf("clear session requests: %w", err)
	}
	rows := make([][]any, len(requests))
	for i, request := range requests {
		payload, err := json.Marshal(domainRequest(request))
		if err != nil {
			return fmt.Errorf("encode request %d: %w", i, err)
		}
		rows[i] = []any{id, i, payload}
	}
	if len(rows) > 0 {
		if _, err := tx.CopyFrom(ctx, pgx.Identifier{"session_requests"}, []string{"session_id", "ordinal", "payload"}, pgx.CopyFromRows(rows)); err != nil {
			return fmt.Errorf("copy session requests: %w", err)
		}
	}
	return nil
}

const requestFactsBatchSize = 500

func loadRequestFacts(ctx context.Context, db auth.Reader, sessions []session.Session) error {
	for batch := range slices.Chunk(sessions, requestFactsBatchSize) {
		ids := make([]string, len(batch))
		byID := make(map[string]int, len(batch))
		for i := range batch {
			ids[i] = batch[i].ID
			byID[batch[i].ID] = i
		}
		rows, err := db.Query(ctx, `SELECT s.id, s.request_coverage, s.projection_version, r.payload
			FROM sessions s LEFT JOIN session_requests r ON r.session_id = s.id
			WHERE s.id = ANY($1) ORDER BY s.id, r.ordinal`, ids)
		if err != nil {
			return fmt.Errorf("load request facts: %w", err)
		}
		for rows.Next() {
			var id, coverage string
			var version int
			var payload []byte
			if err := rows.Scan(&id, &coverage, &version, &payload); err != nil {
				rows.Close()
				return fmt.Errorf("scan request facts: %w", err)
			}
			s := &batch[byID[id]]
			s.RequestCoverage, s.ProjectionVersion = coverage, version
			if payload != nil {
				var request session.RequestUsage
				if err := json.Unmarshal(payload, &request); err != nil {
					rows.Close()
					return fmt.Errorf("decode request facts: %w", err)
				}
				s.Requests = append(s.Requests, request)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return fmt.Errorf("read request facts: %w", err)
		}
	}
	return nil
}

// attachSessionCosts holds the requests of one batch at a time: a session can have
// thousands.
func attachSessionCosts(ctx context.Context, db auth.Reader, list []*prosav1.Session) error {
	for batch := range slices.Chunk(list, requestFactsBatchSize) {
		facts := make([]session.Session, len(batch))
		for i, s := range batch {
			facts[i] = domainSession(s)
		}
		if err := loadRequestFacts(ctx, db, facts); err != nil {
			return err
		}
		for i, s := range batch {
			s.ProjectionVersion = int32(facts[i].ProjectionVersion)
			s.RequestCoverage = facts[i].RequestCoverage
			s.Cost = protoCost(pricing.SessionCost(facts[i]))
		}
	}
	return nil
}

func protoCost(cost session.CostSummary) *prosav1.CostSummary {
	return &prosav1.CostSummary{Usd: cost.USD, Status: cost.Status, PricedTokens: cost.PricedTokens, UnpricedTokens: cost.UnpricedTokens}
}

func attachGroupedCosts(ctx context.Context, db auth.Reader, parents []*prosav1.Session) error {
	var ids []string
	costs := make(map[string][]session.CostSummary)
	for _, parent := range parents {
		if parent.ChildCount == 0 {
			continue
		}
		ids = append(ids, parent.Id)
		c := parent.Cost
		costs[parent.Id] = []session.CostSummary{{USD: c.Usd, Status: c.Status, PricedTokens: c.PricedTokens, UnpricedTokens: c.UnpricedTokens}}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := db.Query(ctx, `
		SELECT s.id, s.parent_session_id, s.model, s.started_at, su.session_id,
		       COALESCE(su.total_tokens, 0), COALESCE(su.input_tokens, 0), COALESCE(su.output_tokens, 0),
		       COALESCE(su.cached_tokens, 0), COALESCE(su.cache_read_tokens, 0), COALESCE(su.cache_creation_tokens, 0)
		FROM sessions s
		JOIN sessions p ON p.id = s.parent_session_id AND p.person_id = s.person_id
		LEFT JOIN session_usage su ON su.session_id = s.id
		WHERE p.id = ANY($1)
		ORDER BY s.started_at, s.id`, ids)
	if err != nil {
		return fmt.Errorf("list subagent usage: %w", err)
	}
	var children []session.Session
	for rows.Next() {
		var child session.Session
		var usageID *string
		var usage session.TokenUsage
		if err := rows.Scan(&child.ID, &child.ParentSessionID, &child.Model, &child.StartedAt, &usageID,
			&usage.TotalTokens, &usage.InputTokens, &usage.OutputTokens, &usage.CachedTokens, &usage.CacheReadTokens, &usage.CacheCreationTokens); err != nil {
			rows.Close()
			return err
		}
		if usageID != nil {
			child.Usage = &usage
		}
		children = append(children, child)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for batch := range slices.Chunk(children, requestFactsBatchSize) {
		if err := loadRequestFacts(ctx, db, batch); err != nil {
			return err
		}
		for _, child := range batch {
			id := *child.ParentSessionID
			costs[id] = append(costs[id], pricing.SessionCost(child))
		}
		clear(batch)
	}
	for _, parent := range parents {
		if group := costs[parent.Id]; len(group) > 0 {
			parent.GroupedCost = protoCost(pricing.CombineCosts(group...))
		}
	}
	return nil
}
