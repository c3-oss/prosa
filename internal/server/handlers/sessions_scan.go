package handlers

import (
	"slices"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
)

type scannable interface {
	Scan(dest ...any) error
}

// sessionColumns are what scanSessionRow reads, from sessions s and
// session_usage su.
const sessionColumns = `s.id, s.agent, s.device_id, s.project_path, s.project_remote, s.project_marker,
	s.started_at, s.last_activity_at, s.first_prompt, s.model,
	s.raw_uri, s.raw_hash, s.raw_size, s.parent_session_id, s.profile,
	s.person_id, s.private, s.readable,
	su.session_id, su.total_tokens, su.input_tokens, su.output_tokens,
	su.cached_tokens, su.cache_read_tokens, su.cache_creation_tokens`

// scanSessionRow reads sessionColumns, and into more what a query selects after
// them.
func scanSessionRow(r scannable, more ...any) (*prosav1.Session, error) {
	var (
		s                                                             prosav1.Session
		projectPath, projectRemote, projectMarker, firstPrompt, model *string
		parentSessionID                                               *string
		usageSession                                                  *string
		totalTokens, inputTokens, outputTokens                        *int64
		cachedTokens, cacheReadTokens, cacheCreationTokens            *int64
		started, lastAct                                              time.Time
		readable                                                      bool
	)
	if err := r.Scan(slices.Concat([]any{
		&s.Id, &s.Agent, &s.DeviceId,
		&projectPath, &projectRemote, &projectMarker,
		&started, &lastAct,
		&firstPrompt, &model,
		&s.RawUri, &s.RawHash, &s.RawSize,
		&parentSessionID, &s.Profile,
		&s.PersonId, &s.Private, &readable,
		&usageSession, &totalTokens, &inputTokens, &outputTokens,
		&cachedTokens, &cacheReadTokens, &cacheCreationTokens,
	}, more)...); err != nil {
		return nil, err
	}
	s.FiguresOnly = !readable
	s.ProjectPath = deref(projectPath)
	s.ProjectRemote = deref(projectRemote)
	s.ProjectMarker = deref(projectMarker)
	s.FirstPrompt = deref(firstPrompt)
	s.Model = deref(model)
	s.ParentSessionId = deref(parentSessionID)
	s.StartedAt = timestamppb.New(started)
	s.LastActivityAt = timestamppb.New(lastAct)
	if usageSession != nil {
		s.Usage = &prosav1.TokenUsage{
			TotalTokens:         deref(totalTokens),
			InputTokens:         deref(inputTokens),
			OutputTokens:        deref(outputTokens),
			CachedTokens:        deref(cachedTokens),
			CacheReadTokens:     deref(cacheReadTokens),
			CacheCreationTokens: deref(cacheCreationTokens),
		}
	}
	return &s, nil
}

func scanSearchHit(r scannable) (*prosav1.SearchHit, error) {
	hit := &prosav1.SearchHit{MatchField: "turn.content"}
	var (
		at       time.Time
		toolName *string
		err      error
	)
	hit.Session, err = scanSessionRow(r, &hit.TurnId, &at, &hit.Role, &hit.Kind, &toolName, &hit.Snippet, &hit.Rank)
	if err != nil {
		return nil, err
	}
	hit.TurnTs, hit.ToolName = timestamppb.New(at), deref(toolName)
	return hit, nil
}
