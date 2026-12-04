package opencode

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/c3-oss/prosa/internal/importers/importerutil"
	"github.com/c3-oss/prosa/internal/sessiontext"
	"github.com/c3-oss/prosa/pkg/session"
)

func projectSession(src sourceSession) (session.Session, []session.Turn, []session.ToolUsage, []json.RawMessage, session.UsageState, error) {
	var sess session.Session
	sess.ID = src.id
	if src.directory != "" {
		dir := src.directory
		sess.ProjectPath = &dir
	}
	if src.parent != "" {
		parent := src.parent
		sess.ParentSessionID = &parent
	}
	sess.StartedAt = msTime(src.created)
	sess.LastActivityAt = msTime(src.updated)

	modelID, _ := parseModel(src.model)
	requests, summed := collectRequests(src)
	rowPositive := src.row.positive()
	seenUsage := rowPositive || len(requests) > 0

	switch {
	case rowPositive && len(requests) > 0:
		usage := src.row.usage()
		sess.Usage = &usage
		sess.Requests = requests
		if usage == sumUsage(requests) {
			sess.RequestCoverage = session.RequestCoverageComplete
		} else {
			sess.RequestCoverage = session.RequestCoveragePartial
		}
	case len(requests) > 0:
		usage := sumUsage(requests)
		sess.Usage = &usage
		sess.Requests = requests
		sess.RequestCoverage = session.RequestCoverageComplete
	case rowPositive:
		usage := src.row.usage()
		sess.Usage = &usage
		sess.RequestCoverage = session.RequestCoverageNone
	default:
		sess.RequestCoverage = session.RequestCoverageNone
	}
	if modelID != "" {
		sess.Model = &modelID
	}

	var turns []session.Turn
	toolCounts := map[string]int{}
	firstPromptSet := false
	rowStarted := src.created > 0
	rowUpdated := src.updated > 0
	for _, msg := range src.messages {
		ts := msTime(msg.created)
		if ts.IsZero() {
			ts = timeFromData(msg.data)
		}
		if !ts.IsZero() {
			if !rowStarted && (sess.StartedAt.IsZero() || ts.Before(sess.StartedAt)) {
				sess.StartedAt = ts
			}
			if !rowUpdated && ts.After(sess.LastActivityAt) {
				sess.LastActivityAt = ts
			}
		}
		if sess.Model == nil && msg.typ == "assistant" {
			if id, _ := modelFromMessage(msg.data); id != "" {
				sess.Model = &id
			}
		}
		msgTurns, msgTools := projectMessage(msg, ts)
		for _, name := range msgTools {
			toolCounts[name]++
		}
		for _, turn := range msgTurns {
			if !firstPromptSet && turn.Role == "user" && turn.Kind == session.KindMessage {
				if prompt, ok := sessiontext.BuildFirstPrompt(turn.Content, importerutil.FirstPromptMaxRunes); ok {
					sess.FirstPrompt = &prompt
					firstPromptSet = true
				}
			}
			turns = append(turns, turn)
		}
	}
	if sess.LastActivityAt.IsZero() {
		sess.LastActivityAt = sess.StartedAt
	}

	tools := make([]session.ToolUsage, 0, len(toolCounts))
	for name, count := range toolCounts {
		tools = append(tools, session.ToolUsage{Name: name, Count: count})
	}

	usageForRaw := summed
	if rowPositive || src.row.Cost != 0 {
		usageForRaw = src.row
	}
	lines, err := projectionLines(src, usageForRaw, rowPositive || summed.positive() || src.row.Cost != 0)
	if err != nil {
		return session.Session{}, nil, nil, nil, session.UsageStateUnknown, err
	}
	return sess, turns, tools, lines, session.ClassifyUsage(seenUsage, sess.Usage), nil
}

func collectRequests(src sourceSession) ([]session.RequestUsage, tokenCounts) {
	var requests []session.RequestUsage
	var sum tokenCounts
	for _, msg := range src.messages {
		// A compaction record is a summarization call with its own tokens.
		if msg.typ != "assistant" && msg.typ != "compaction" {
			continue
		}
		ts := msTime(msg.created)
		if reqs, counts, ok := stepFinishForMessage(msg, ts); ok {
			sum = sum.add(counts)
			requests = append(requests, reqs...)
			continue
		}
		counts, ok := tokensFromJSON(msg.data)
		if !ok {
			continue
		}
		sum = sum.add(counts)
		requests = append(requests, requestFrom(msg.id, msg.data, ts, counts))
	}
	return requests, sum
}

func stepFinishForMessage(msg sourceMessage, ts time.Time) ([]session.RequestUsage, tokenCounts, bool) {
	var requests []session.RequestUsage
	var sum tokenCounts
	found := false
	for _, part := range msg.parts {
		if part.typ != "step-finish" {
			continue
		}
		counts, ok := tokensFromJSON(part.data)
		if !ok {
			continue
		}
		found = true
		sum = sum.add(counts)
		id := msg.id
		if part.ordinal > 0 {
			id = fmt.Sprintf("%s/%d", msg.id, part.ordinal)
		}
		requests = append(requests, requestFrom(id, msg.data, ts, counts))
	}
	if found {
		return requests, sum, true
	}
	for _, item := range contentItems(msg.data) {
		if item.Type != "step-finish" || item.Tokens == nil {
			continue
		}
		counts := item.Tokens.counts()
		found = true
		sum = sum.add(counts)
		requests = append(requests, requestFrom(msg.id, msg.data, ts, counts))
	}
	return requests, sum, found
}

func requestFrom(id string, data json.RawMessage, ts time.Time, counts tokenCounts) session.RequestUsage {
	model, provider := modelFromMessage(data)
	usage := counts.usage()
	prompt := usage.InputTokens
	req := session.RequestUsage{
		ID:           id,
		Model:        model,
		Usage:        usage,
		PromptTokens: &prompt,
	}
	if !ts.IsZero() {
		t := ts
		req.Timestamp = &t
	}
	if provider != "" {
		req.Provider = &provider
	}
	return req
}

func sumUsage(requests []session.RequestUsage) session.TokenUsage {
	var total session.TokenUsage
	for _, req := range requests {
		total.Add(req.Usage)
	}
	return total
}

func projectMessage(msg sourceMessage, ts time.Time) ([]session.Turn, []string) {
	if msg.typ == "shell" {
		return projectShell(msg.data, ts)
	}
	role := messageRole(msg.typ)
	if role == "" {
		return nil, nil
	}
	items := contentItems(msg.data)
	if len(items) == 0 {
		items = partItems(msg.parts)
	}
	if len(items) == 0 {
		if text := textField(msg.data); text != "" && role == "user" {
			return []session.Turn{{
				Role:      "user",
				Content:   text,
				Timestamp: ts,
				Kind:      session.KindMessage,
			}}, nil
		}
		return nil, nil
	}

	var turns []session.Turn
	var tools []string
	var textBuf []string
	var reasonBuf []string
	flushText := func() {
		if len(textBuf) == 0 {
			return
		}
		turns = append(turns, session.Turn{
			Role:      role,
			Content:   strings.Join(textBuf, "\n"),
			Timestamp: ts,
			Kind:      session.KindMessage,
		})
		textBuf = nil
	}
	flushReason := func() {
		if len(reasonBuf) == 0 {
			return
		}
		turns = append(turns, session.Turn{
			Role:      "assistant",
			Content:   importerutil.TruncatePreview(strings.Join(reasonBuf, "\n")),
			Timestamp: ts,
			Kind:      session.KindThinking,
		})
		reasonBuf = nil
	}
	for _, item := range items {
		switch item.Type {
		case "text", "":
			if item.Text == "" {
				continue
			}
			flushReason()
			textBuf = append(textBuf, item.Text)
		case "reasoning":
			if item.Text == "" {
				continue
			}
			flushText()
			reasonBuf = append(reasonBuf, item.Text)
		case "tool":
			flushText()
			flushReason()
			name := item.Name
			if name == "" {
				name = item.Tool
			}
			if name != "" {
				tools = append(tools, name)
			}
			if out := toolOutput(item); out != "" {
				turns = append(turns, session.Turn{
					Role:      "tool",
					Content:   importerutil.TruncatePreview(out),
					Timestamp: ts,
					Kind:      session.KindToolResult,
					ToolName:  name,
				})
			}
		default:
			flushText()
			flushReason()
		}
	}
	flushText()
	flushReason()
	return turns, tools
}

func projectShell(data json.RawMessage, ts time.Time) ([]session.Turn, []string) {
	var body struct {
		Command string          `json:"command"`
		Output  json.RawMessage `json:"output"`
	}
	if err := json.Unmarshal(data, &body); err != nil {
		return nil, nil
	}
	out := rawText(body.Output)
	if out == "" && body.Command == "" {
		return nil, nil
	}
	var turns []session.Turn
	if out != "" {
		turns = append(turns, session.Turn{
			Role:      "tool",
			Content:   importerutil.TruncatePreview(out),
			Timestamp: ts,
			Kind:      session.KindToolResult,
			ToolName:  "shell",
		})
	}
	return turns, []string{"shell"}
}

type contentItem struct {
	Type   string     `json:"type"`
	Text   string     `json:"text"`
	Name   string     `json:"name"`
	Tool   string     `json:"tool"`
	Tokens *tokenJSON `json:"tokens"`
	State  *toolState `json:"state"`
}

type toolState struct {
	Output any `json:"output"`
	Error  any `json:"error"`
}

type tokenJSON struct {
	Input     int64 `json:"input"`
	Output    int64 `json:"output"`
	Reasoning int64 `json:"reasoning"`
	Total     int64 `json:"total"`
	Cache     struct {
		Read  int64 `json:"read"`
		Write int64 `json:"write"`
	} `json:"cache"`
}

func (t tokenJSON) counts() tokenCounts {
	return tokenCounts{
		Input:      t.Input,
		Output:     t.Output,
		Reasoning:  t.Reasoning,
		CacheRead:  t.Cache.Read,
		CacheWrite: t.Cache.Write,
		Total:      t.Total,
	}
}

func contentItems(data json.RawMessage) []contentItem {
	var body struct {
		Content json.RawMessage `json:"content"`
	}
	if err := json.Unmarshal(data, &body); err != nil || len(body.Content) == 0 {
		return nil
	}
	if body.Content[0] != '[' {
		return nil
	}
	var items []contentItem
	if err := json.Unmarshal(body.Content, &items); err != nil {
		return nil
	}
	return items
}

func partItems(parts []sourcePart) []contentItem {
	items := make([]contentItem, 0, len(parts))
	for _, part := range parts {
		var item contentItem
		if err := json.Unmarshal(part.data, &item); err != nil {
			continue
		}
		if item.Type == "" {
			item.Type = part.typ
		}
		items = append(items, item)
	}
	return items
}

func textField(data json.RawMessage) string {
	var body struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(data, &body); err != nil {
		return ""
	}
	return body.Text
}

func toolOutput(item contentItem) string {
	if item.State == nil {
		return ""
	}
	if s, ok := item.State.Output.(string); ok && s != "" {
		return s
	}
	if s, ok := item.State.Error.(string); ok {
		return s
	}
	return ""
}

func messageRole(typ string) string {
	switch typ {
	case "user", "assistant":
		return typ
	default:
		return ""
	}
}

func roleOf(data json.RawMessage) string {
	var body struct {
		Role string `json:"role"`
	}
	if err := json.Unmarshal(data, &body); err != nil {
		return ""
	}
	return strings.TrimSpace(body.Role)
}

func typeOf(data json.RawMessage) string {
	var body struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(data, &body); err != nil {
		return ""
	}
	return strings.TrimSpace(body.Type)
}

func tokensFromJSON(data json.RawMessage) (tokenCounts, bool) {
	var body struct {
		Tokens *tokenJSON `json:"tokens"`
	}
	if err := json.Unmarshal(data, &body); err != nil || body.Tokens == nil {
		return tokenCounts{}, false
	}
	return body.Tokens.counts(), true
}

func parseModel(raw string) (string, string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", ""
	}
	if !strings.HasPrefix(raw, "{") {
		return raw, ""
	}
	return modelFromMessage(json.RawMessage(raw))
}

func modelFromMessage(data json.RawMessage) (string, string) {
	var body struct {
		ModelID    string `json:"modelID"`
		ProviderID string `json:"providerID"`
		Model      struct {
			ID         string `json:"id"`
			ProviderID string `json:"providerID"`
		} `json:"model"`
		ID string `json:"id"`
	}
	if err := json.Unmarshal(data, &body); err != nil {
		return "", ""
	}
	id := body.Model.ID
	provider := body.Model.ProviderID
	if id == "" {
		id = body.ModelID
	}
	if provider == "" {
		provider = body.ProviderID
	}
	if id == "" && body.ModelID == "" && body.Model.ID == "" {
		id = body.ID
	}
	return id, provider
}

func timeFromData(data json.RawMessage) time.Time {
	var body struct {
		Time struct {
			Created int64 `json:"created"`
		} `json:"time"`
	}
	if err := json.Unmarshal(data, &body); err != nil {
		return time.Time{}
	}
	return msTime(body.Time.Created)
}

func msTime(ms int64) time.Time {
	if ms <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}

func asInt64(v any) int64 {
	switch n := v.(type) {
	case int64:
		return n
	case int:
		return int64(n)
	case float64:
		return int64(n)
	case []byte:
		return parseIntString(string(n))
	case string:
		return parseIntString(n)
	default:
		return 0
	}
}

func parseIntString(s string) int64 {
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil {
		return 0
	}
	return n
}

type sessionLine struct {
	Type string      `json:"type"`
	Data sessionMeta `json:"data"`
}

type sessionMeta struct {
	ID          string          `json:"id"`
	ParentID    string          `json:"parent_id,omitempty"`
	Directory   string          `json:"directory,omitempty"`
	Model       json.RawMessage `json:"model,omitempty"`
	TimeCreated int64           `json:"time_created,omitempty"`
	TimeUpdated int64           `json:"time_updated,omitempty"`
}

type usageLine struct {
	Type string    `json:"type"`
	Data usageData `json:"data"`
}

type usageData struct {
	TokensInput      int64   `json:"tokens_input"`
	TokensOutput     int64   `json:"tokens_output"`
	TokensReasoning  int64   `json:"tokens_reasoning"`
	TokensCacheRead  int64   `json:"tokens_cache_read"`
	TokensCacheWrite int64   `json:"tokens_cache_write"`
	Cost             float64 `json:"cost,omitempty"`
}

type messageLine struct {
	ID          string          `json:"id"`
	Type        string          `json:"type"`
	Seq         int64           `json:"seq"`
	TimeCreated int64           `json:"time_created"`
	Data        json.RawMessage `json:"data"`
}

type partLine struct {
	MessageID string          `json:"message_id"`
	Ordinal   int64           `json:"ordinal"`
	Type      string          `json:"type"`
	Data      json.RawMessage `json:"data"`
}

func projectionLines(src sourceSession, usage tokenCounts, includeUsage bool) ([]json.RawMessage, error) {
	lines := make([]json.RawMessage, 0, 2+len(src.messages))
	header, err := marshalLine(sessionLine{
		Type: "session",
		Data: sessionMeta{
			ID:          src.id,
			ParentID:    src.parent,
			Directory:   src.directory,
			Model:       modelRaw(src.model),
			TimeCreated: src.created,
			TimeUpdated: src.updated,
		},
	})
	if err != nil {
		return nil, err
	}
	lines = append(lines, header)
	if includeUsage {
		line, err := marshalLine(usageLine{
			Type: "session_usage",
			Data: usageData{
				TokensInput:      usage.Input,
				TokensOutput:     usage.Output,
				TokensReasoning:  usage.Reasoning,
				TokensCacheRead:  usage.CacheRead,
				TokensCacheWrite: usage.CacheWrite,
				Cost:             usage.Cost,
			},
		})
		if err != nil {
			return nil, err
		}
		lines = append(lines, line)
	}
	for _, msg := range src.messages {
		line, err := marshalLine(messageLine{
			ID:          msg.id,
			Type:        msg.typ,
			Seq:         msg.seq,
			TimeCreated: msg.created,
			Data:        msg.data,
		})
		if err != nil {
			return nil, fmt.Errorf("marshal message %s: %w", msg.id, err)
		}
		lines = append(lines, line)
		for _, part := range msg.parts {
			pline, err := marshalLine(partLine{
				MessageID: msg.id,
				Ordinal:   part.ordinal,
				Type:      part.typ,
				Data:      part.data,
			})
			if err != nil {
				return nil, fmt.Errorf("marshal part %s: %w", msg.id, err)
			}
			lines = append(lines, pline)
		}
	}
	return lines, nil
}

func modelRaw(raw string) json.RawMessage {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	if json.Valid([]byte(raw)) && (raw[0] == '{' || raw[0] == '[') {
		return json.RawMessage(raw)
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return nil
	}
	return encoded
}

func marshalLine(v any) (json.RawMessage, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	out := buf.Bytes()
	if n := len(out); n > 0 && out[n-1] == '\n' {
		out = out[:n-1]
	}
	line := make(json.RawMessage, len(out))
	copy(line, out)
	return line, nil
}

func rawText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		return ""
	}
	for _, key := range []string{"stdout", "text", "output"} {
		if s, ok := obj[key].(string); ok && s != "" {
			return s
		}
	}
	return ""
}
