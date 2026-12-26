package gemini

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/c3-oss/prosa/internal/importers/importerutil"
	"github.com/c3-oss/prosa/internal/paths"
	"github.com/c3-oss/prosa/internal/sessiontext"
	"github.com/c3-oss/prosa/pkg/session"
)

// envelope is the legacy session-*.json shape.
type envelope struct {
	SessionID   string    `json:"sessionId"`
	ProjectHash string    `json:"projectHash"`
	StartTime   string    `json:"startTime"`
	LastUpdated string    `json:"lastUpdated"`
	Messages    []message `json:"messages"`
}

// message covers fields from both shapes; absent fields stay zero.
type message struct {
	ID        string          `json:"id"`
	MessageID int             `json:"messageId"` // live shape
	SessionID string          `json:"sessionId"` // live shape
	Timestamp string          `json:"timestamp"`
	Type      string          `json:"type"`
	Content   json.RawMessage `json:"content"` // legacy: string or array
	Message   string          `json:"message"` // live: plain string body
	Model     string          `json:"model"`
	Tokens    *geminiTokens   `json:"tokens"`
	ToolCalls []toolCall      `json:"toolCalls"`
}

type toolCall struct {
	Name string `json:"name"`
}

type geminiTokens struct {
	Cached  int64 `json:"cached"`
	Input   int64 `json:"input"`
	Output  int64 `json:"output"`
	Thought int64 `json:"thoughts"`
	Tool    int64 `json:"tool"`
	Total   int64 `json:"total"`
}

// peekSessionID extracts the sessionId without fully parsing the messages.
func peekSessionID(path string) (string, error) {
	data, err := paths.ReadRegular(path)
	if err != nil {
		return "", err
	}
	if id, _, ok := readEnvelopeID(data); ok {
		return id, nil
	}
	var rows []message
	if json.Unmarshal(data, &rows) == nil {
		if id := liveSessionID(rows); id != "" {
			return id, nil
		}
	}
	return strings.TrimSuffix(filepath.Base(path), ".json"), nil
}

func parseSession(ctx context.Context, path string) (session.Session, []session.Turn, []session.ToolUsage, session.UsageState, error) {
	data, err := paths.ReadRegular(path)
	if err != nil {
		return session.Session{}, nil, nil, session.UsageStateUnknown, err
	}

	if id, env, ok := readEnvelopeID(data); ok {
		sess, turns, tools, state, err := projectEnvelope(ctx, env)
		if last := lastPrompt(ctx, path, id); last.After(sess.LastActivityAt) {
			sess.LastActivityAt = last
		}
		return sess, turns, tools, state, err
	}

	var rows []message
	if err := json.Unmarshal(data, &rows); err != nil {
		return session.Session{}, nil, nil, session.UsageStateUnknown, fmt.Errorf("decode gemini json: %w", err)
	}
	return projectLiveArray(ctx, rows)
}

// lastPrompt is the time of the last prompt in the logs.json of a chat. It can be
// later than the chat, which has no slash commands.
func lastPrompt(ctx context.Context, chat, id string) time.Time {
	var last time.Time
	f, err := paths.OpenRegular(filepath.Join(filepath.Dir(filepath.Dir(chat)), "logs.json"))
	if err != nil {
		return last
	}
	defer func() { _ = f.Close() }()
	dec := json.NewDecoder(f)
	if tok, err := dec.Token(); err != nil || tok != json.Delim('[') {
		return time.Time{}
	}
	for dec.More() {
		if ctx.Err() != nil {
			return time.Time{}
		}
		var r message
		if err := dec.Decode(&r); err != nil {
			return time.Time{}
		}
		if ts, ok := importerutil.ParseRFC3339(r.Timestamp); ok && r.SessionID == id && ts.After(last) {
			last = ts
		}
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim(']') {
		return time.Time{}
	}
	if _, err := dec.Token(); err != io.EOF {
		return time.Time{}
	}
	return last
}

func readEnvelopeID(data []byte) (string, envelope, bool) {
	if len(data) == 0 || data[0] != '{' {
		return "", envelope{}, false
	}
	var env envelope
	if err := json.Unmarshal(data, &env); err != nil {
		return "", envelope{}, false
	}
	if env.SessionID == "" {
		return "", envelope{}, false
	}
	return env.SessionID, env, true
}

func projectEnvelope(ctx context.Context, env envelope) (session.Session, []session.Turn, []session.ToolUsage, session.UsageState, error) {
	var sess session.Session
	sess.ID = env.SessionID
	if t, ok := importerutil.ParseRFC3339(env.StartTime); ok {
		sess.StartedAt = t
	}
	if t, ok := importerutil.ParseRFC3339(env.LastUpdated); ok {
		sess.LastActivityAt = t
	}

	var (
		turns          []session.Turn
		toolCounts     = map[string]int{}
		usage          session.TokenUsage
		usageSeen      = map[string]struct{}{}
		usageSet       bool
		seenUsageEvent bool
		firstPromptSet bool
	)
	for i, m := range env.Messages {
		if err := ctx.Err(); err != nil {
			return session.Session{}, nil, nil, session.UsageStateUnknown, err
		}
		if m.Type == "gemini" && m.Tokens != nil {
			// Track every assistant message that carried a `tokens`
			// block — including all-zero ones — so the tri-state
			// classifier can tell explicit-zero from no-event.
			seenUsageEvent = true
		}
		if m.Type == "gemini" && collectGeminiUsage(m, i, usageSeen, &usage, &sess.Requests) {
			usageSet = true
		}
		ts, _ := importerutil.ParseRFC3339(m.Timestamp)
		if sess.StartedAt.IsZero() && !ts.IsZero() {
			sess.StartedAt = ts
		}
		if ts.After(sess.LastActivityAt) {
			sess.LastActivityAt = ts
		}

		text := extractText(m.Content)
		for _, tc := range m.ToolCalls {
			if tc.Name != "" {
				toolCounts[tc.Name]++
			}
		}

		role := mapType(m.Type)
		if role == "" || text == "" {
			if sess.Model == nil && m.Type == "gemini" && m.Model != "" {
				mm := m.Model
				sess.Model = &mm
			}
			continue
		}
		if role == "user" && !firstPromptSet {
			if prompt, ok := sessiontext.BuildFirstPrompt(text, importerutil.FirstPromptMaxRunes); ok {
				sess.FirstPrompt = &prompt
				firstPromptSet = true
			}
		}
		if sess.Model == nil && role == "assistant" && m.Model != "" {
			mm := m.Model
			sess.Model = &mm
		}
		turns = append(turns, session.Turn{Role: role, Content: text, Timestamp: ts})
	}

	tools := make([]session.ToolUsage, 0, len(toolCounts))
	for name, count := range toolCounts {
		tools = append(tools, session.ToolUsage{Name: name, Count: count})
	}
	if usageSet {
		sess.Usage = &usage
	}
	sess.RequestCoverage = session.RequestCoverageNone
	if len(sess.Requests) > 0 {
		sess.RequestCoverage = session.RequestCoverageComplete
	}
	state := session.ClassifyUsage(seenUsageEvent, sess.Usage)
	return sess, turns, tools, state, nil
}

// liveSessionID is the session with the most records, and the first of them when
// several have as many.
func liveSessionID(rows []message) string {
	count := map[string]int{}
	for _, r := range rows {
		if r.SessionID != "" {
			count[r.SessionID]++
		}
	}
	best := ""
	for _, r := range rows {
		if count[r.SessionID] > count[best] {
			best = r.SessionID
		}
	}
	return best
}

// projectLiveArray projects the records of liveSessionID. The legacy bundle never hits this path; live
// logs.json may contain multiple sessions interleaved.
func projectLiveArray(ctx context.Context, rows []message) (session.Session, []session.Turn, []session.ToolUsage, session.UsageState, error) {
	if len(rows) == 0 {
		return session.Session{}, nil, nil, session.UsageStateUnknown, fmt.Errorf("empty gemini logs.json array")
	}
	bestID := liveSessionID(rows)
	if bestID == "" {
		return session.Session{}, nil, nil, session.UsageStateUnknown, fmt.Errorf("no sessionId found in logs.json")
	}

	var (
		sess           session.Session
		turns          []session.Turn
		usage          session.TokenUsage
		usageSeen      = map[string]struct{}{}
		usageSet       bool
		seenUsageEvent bool
		firstPromptSet bool
	)
	sess.ID = bestID
	for i, m := range slices.DeleteFunc(slices.Clone(rows), func(m message) bool { return m.SessionID != bestID }) {
		if err := ctx.Err(); err != nil {
			return session.Session{}, nil, nil, session.UsageStateUnknown, err
		}
		if m.Type == "gemini" && m.Tokens != nil {
			seenUsageEvent = true
		}
		if m.Type == "gemini" && collectGeminiUsage(m, i, usageSeen, &usage, &sess.Requests) {
			usageSet = true
		}
		ts, _ := importerutil.ParseRFC3339(m.Timestamp)
		if sess.StartedAt.IsZero() || ts.Before(sess.StartedAt) {
			if !ts.IsZero() {
				sess.StartedAt = ts
			}
		}
		if ts.After(sess.LastActivityAt) {
			sess.LastActivityAt = ts
		}

		role := mapType(m.Type)
		if role == "" {
			continue
		}
		text := m.Message
		if text == "" {
			text = extractText(m.Content)
		}
		if text == "" {
			continue
		}
		if role == "user" && !firstPromptSet {
			if prompt, ok := sessiontext.BuildFirstPrompt(text, importerutil.FirstPromptMaxRunes); ok {
				sess.FirstPrompt = &prompt
				firstPromptSet = true
			}
		}
		if sess.Model == nil && role == "assistant" && m.Model != "" {
			mm := m.Model
			sess.Model = &mm
		}
		turns = append(turns, session.Turn{Role: role, Content: text, Timestamp: ts})
	}
	if usageSet {
		sess.Usage = &usage
	}
	sess.RequestCoverage = session.RequestCoverageNone
	if len(sess.Requests) > 0 {
		sess.RequestCoverage = session.RequestCoverageComplete
	}
	state := session.ClassifyUsage(seenUsageEvent, sess.Usage)
	return sess, turns, nil, state, nil
}

func collectGeminiUsage(m message, idx int, seen map[string]struct{}, out *session.TokenUsage, requests *[]session.RequestUsage) bool {
	if m.Tokens == nil {
		return false
	}
	key := m.ID
	if key == "" && m.MessageID != 0 {
		key = fmt.Sprintf("message:%d", m.MessageID)
	}
	if key == "" {
		key = fmt.Sprintf("index:%d", idx)
	}
	if _, ok := seen[key]; ok {
		return false
	}
	seen[key] = struct{}{}
	total := m.Tokens.Total
	if total == 0 {
		total = m.Tokens.Input + m.Tokens.Output + m.Tokens.Thought + m.Tokens.Tool
	}
	input := m.Tokens.Input + m.Tokens.Tool
	req := session.RequestUsage{
		ID: key, Model: m.Model, PromptTokens: &input,
		Usage: session.TokenUsage{
			TotalTokens: total, InputTokens: input,
			OutputTokens: m.Tokens.Output + m.Tokens.Thought, CachedTokens: m.Tokens.Cached,
			CacheReadTokens: m.Tokens.Cached,
		},
	}
	if ts, ok := importerutil.ParseRFC3339(m.Timestamp); ok {
		req.Timestamp = &ts
	}
	*requests = append(*requests, req)
	out.Add(req.Usage)
	return true
}

func mapType(t string) string {
	switch t {
	case "user":
		return "user"
	case "gemini":
		return "assistant"
	}
	return ""
}

// extractText handles both string and array shapes of `content`. The
// array variant may carry typed items; the importer keeps every
// non-empty `text` field and joins with newlines.
func extractText(content json.RawMessage) string {
	if len(content) == 0 {
		return ""
	}
	var asString string
	if err := json.Unmarshal(content, &asString); err == nil {
		return asString
	}
	var items []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(content, &items); err != nil {
		return ""
	}
	var parts []string
	for _, it := range items {
		if it.Text != "" {
			parts = append(parts, it.Text)
		}
	}
	return strings.Join(parts, "\n")
}
