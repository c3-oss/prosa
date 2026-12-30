package panel

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"connectrpc.com/connect"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/i18n"
	"github.com/c3-oss/prosa/internal/panel/render"
	"github.com/c3-oss/prosa/internal/sessiontext"
)

// turnPageSize bounds how many turns the side panel renders per page.
// A transcript opens at the last turns or around a selected turn.
const turnPageSize = 200

// turnMargin is how many turns around a page are read with it, so that two
// pages give a session to the same call.
const turnMargin = 40

// handleSessionDetail handles HTMX swap requests like
// GET /sessions/<id>?turn=N fills #side-panel, and
// GET /sessions/<id>/turns?before=N or ?after=N adds the adjacent page.
func (p *Panel) handleSessionDetail(w http.ResponseWriter, r *http.Request) {
	sid := strings.TrimPrefix(r.URL.Path, "/sessions/")
	if rest, ok := strings.CutSuffix(sid, "/turns"); ok {
		p.handleTranscriptPage(w, r, rest)
		return
	}
	if sid == "" {
		http.NotFound(w, r)
		return
	}
	q := stripQuery(sessionListQuery(r), "turn")
	if anchor := r.URL.Query().Get("turn"); anchor != "" {
		q.Set("turn", anchor)
	}
	// The fragment has no styles of its own, so an address typed by hand opens
	// the session on its page.
	if r.Header.Get("Sec-Fetch-Dest") == "document" {
		http.Redirect(w, r, withQuery("/sessions", q, "session", sid), http.StatusFound)
		return
	}
	sp, err := p.loadSidePanel(r.Context(), langOf(r), sid, q)
	if err != nil {
		slog.Warn("side panel load failed", "id", sid, "err", err)
		p.unavailable(w, r, err)
		return
	}
	p.locate(r, &sp)
	p.render(w, r, "side_panel", map[string]any{
		"SidePanel": sp,
	})
}

// Each page replaces the button on the side it came from.
type transcriptPageData struct {
	TurnGroups []render.TurnGroup
	OlderURL   string
	OlderCount int64
	NewerURL   string
	NewerCount int64
}

// The boundary is the number of turns preceding the split. A page extends
// the transcript from there in one direction, with context on both sides.
func (p *Panel) handleTranscriptPage(w http.ResponseWriter, r *http.Request, sid string) {
	if sid == "" {
		http.NotFound(w, r)
		return
	}
	q := r.URL.Query()
	older := q.Has("before")
	boundary, err := strconv.ParseInt(cmp.Or(q.Get("before"), q.Get("after")), 10, 64)
	if older == q.Has("after") || err != nil || boundary <= 0 {
		http.Error(w, "invalid transcript offset", http.StatusBadRequest)
		return
	}
	offset, count := boundary, int64(turnPageSize)
	if older {
		count = min(boundary, count)
		offset -= count
	}
	from := max(offset-turnMargin, 0)
	getResp, err := p.clients.Sessions.Get(r.Context(), connect.NewRequest(&prosav1.GetRequest{
		Id:         sid,
		TurnLimit:  int32(offset - from + count + turnMargin),
		TurnOffset: from,
	}))
	if err != nil {
		slog.Warn("transcript page load failed", "id", sid, "err", err)
		p.unavailable(w, r, err)
		return
	}
	l := langOf(r)
	read := buildDisplayTurns(r.Context(), l, getResp.Msg.Turns, getResp.Msg.Session.GetProjectPath())
	if r.Context().Err() != nil {
		return
	}
	start := min(offset-from, int64(len(read)))
	end := min(start+count, int64(len(read)))
	turns := read[start:end]
	if getResp.Msg.Session != nil && hasAgents(turns) {
		sp := sidePanelData{listQuery: sessionListQuery(r)}
		cut := turnCut{before: from > 0, after: from+int64(len(read)) < getResp.Msg.TotalTurns}
		p.linkAgents(read, cut, p.relativesOf(r.Context(), getResp.Msg.Session), l, sp.RelatedURL)
	}
	data := transcriptPageData{TurnGroups: groupTurns(l, turns)}
	if older && len(turns) > 0 && end < int64(len(read)) {
		if d, ok := render.Divider(l, read[end-1], read[end]); ok {
			data.TurnGroups = append(data.TurnGroups, d)
		}
	}
	if !older && len(turns) > 0 && start > 0 {
		if d, ok := render.Divider(l, read[start-1], read[start]); ok {
			data.TurnGroups = append([]render.TurnGroup{d}, data.TurnGroups...)
		}
	}
	if older && offset > 0 && len(turns) > 0 {
		data.OlderCount = offset
		data.OlderURL = fmt.Sprintf("/sessions/%s/turns?before=%d", sid, offset)
	}
	if !older && len(turns) > 0 && from+end < getResp.Msg.TotalTurns {
		data.NewerCount = getResp.Msg.TotalTurns - (from + end)
		data.NewerURL = fmt.Sprintf("/sessions/%s/turns?after=%d", sid, from+end)
	}
	p.render(w, r, "transcript_page", data)
}

// handleRawChunk paginates the raw transcript. URL:
// /raw/<id>?offset=N. Returns an HTML fragment that HTMX appends.
func (p *Panel) handleRawChunk(w http.ResponseWriter, r *http.Request) {
	sid := strings.TrimPrefix(r.URL.Path, "/raw/")
	if sid == "" {
		http.NotFound(w, r)
		return
	}
	offset, _ := strconv.ParseInt(r.URL.Query().Get("offset"), 10, 64)
	resp, err := p.clients.Sessions.GetRaw(r.Context(), connect.NewRequest(&prosav1.GetRawRequest{
		Id:     sid,
		Offset: offset,
		Limit:  65536,
	}))
	if err != nil {
		if away := troubleOf(err); away != nil {
			p.render(w, r, "raw_chunk", map[string]any{
				"RawTrouble": notDone(langOf(r), away),
				"NextURL":    fmt.Sprintf("/raw/%s?offset=%d", sid, offset),
			})
			return
		}
		slog.Warn("raw chunk failed", "id", sid, "err", err)
		p.unavailable(w, r, err)
		return
	}
	chunk := rawPageBytes(resp.Msg)
	progress := offset + int64(len(chunk))
	chunkText := string(chunk)
	eof := resp.Msg.Eof
	nextURL := fmt.Sprintf("/raw/%s?offset=%d", sid, progress)
	if isBinaryChunk(chunk) {
		chunkText = binaryPlaceholder(langOf(r), resp.Msg.TotalSize)
		eof = true
		nextURL = ""
	}
	p.render(w, r, "raw_chunk", map[string]any{
		"ID":       sid,
		"Chunk":    chunkText,
		"NextURL":  nextURL,
		"EOF":      eof,
		"Total":    resp.Msg.TotalSize,
		"Progress": progress,
	})
}

// sidePanelData bundles the metadata and the page of turns the side panel
// renders inline. TurnsCount/ToolsCount/DurationLabel feed the stats
// cluster at the top of the panel; TurnGroups is what the transcript
// section iterates over. Children is the (possibly empty) list of
// subagent sessions spawned from this one; the template renders a
// dedicated "Subagents" disclosure when it's non-empty. All derived in
// loadSidePanel so the template stays declarative.
type sidePanelData struct {
	listQuery     url.Values
	PlaceURL      string
	Session       *prosav1.Session
	Kinds         []string
	Project       projectDisplay
	TokensN       int64
	TokensIn      string
	TokensOut     string
	Cost          string // in full, with its caveat
	Spend         string
	Priced        bool
	Turns         []render.Turn
	TurnGroups    []render.TurnGroup
	Tools         []*prosav1.ToolUsage
	Children      []*prosav1.Session
	TurnsCount    int
	ToolsCount    int
	DurationLabel string
	RawProblem    string // what a check found

	Anchor     int64
	AnchorGone bool
	OlderURL   string
	OlderCount int64
	NewerURL   string
	NewerCount int64

	// Sibling navigation, populated only when this session is a subagent
	// (it has a parent). The detail panel renders a pager that steps
	// through the parent's children and a link back to the parent.
	// SiblingIndex is 1-based; the *Id fields are empty at the ends.
	ParentId      string
	SiblingIndex  int
	SiblingCount  int
	PrevSiblingId string
	NextSiblingId string

	Title      string
	Plain      bool
	DeviceName string
	Branches   branchMap

	// Filled by locate.
	Place      place
	PlaceName  string
	RegionName string
	Land       string
	RegionLand string
	Folder     string // when it is more than the name of the place

	// FolderInHead is set when the region and the name in the header make up
	// Folder. Phones leave the region out.
	FolderInHead bool
}

// sessionListQuery is the address of the list that a fragment is opened in.
func sessionListQuery(r *http.Request) url.Values {
	current, err := url.Parse(r.Header.Get("HX-Current-URL"))
	if err != nil || current.Path != "/sessions" {
		return nil
	}
	return current.Query()
}

// RefURL opens all sessions for this reference. Only a branch needs the
// current project, since each PR already identifies its own repository.
func (sp sidePanelData) RefURL(param, value string) string {
	q := url.Values{"last": {"all"}, "group_subagents": {"off"}}
	if param == "branch" && sp.Place.Slug != "" {
		q.Set("place", sp.Place.Slug)
	}
	return withQuery("/sessions", q, param, value)
}

func (sp sidePanelData) RelatedURL(id string) string {
	return "/sessions?" + appendKey(stripQuery(sp.listQuery, "turn"), "session", id)
}

func (p *Panel) loadSidePanel(ctx context.Context, l *i18n.Locale, id string, listQuery url.Values) (sidePanelData, error) {
	anchor, parseErr := strconv.ParseInt(listQuery.Get("turn"), 10, 64)
	var getResp *connect.Response[prosav1.GetResponse]
	var err error
	position := -1
	if parseErr == nil && anchor > 0 {
		getResp, err = p.clients.Sessions.Get(ctx, connect.NewRequest(&prosav1.GetRequest{
			Id: id, TurnId: anchor, TurnLimit: turnPageSize + 2*turnMargin,
		}))
		if err != nil && connect.CodeOf(err) != connect.CodeNotFound {
			return sidePanelData{}, err
		}
		if err == nil {
			position = slices.IndexFunc(getResp.Msg.Turns, func(t *prosav1.Turn) bool { return t.GetId() == anchor })
		}
	}
	// A fresh import may have replaced the turn. An older server may have
	// ignored the anchor. Both still have a readable transcript.
	if position < 0 {
		anchor = 0
		getResp, err = p.clients.Sessions.Get(ctx, connect.NewRequest(&prosav1.GetRequest{
			Id: id, TurnLimit: turnPageSize + turnMargin, TurnTail: true,
		}))
		if err != nil {
			return sidePanelData{}, err
		}
	}
	read := buildDisplayTurns(ctx, l, getResp.Msg.Turns, getResp.Msg.Session.GetProjectPath())
	if err := ctx.Err(); err != nil {
		return sidePanelData{}, err
	}
	total := getResp.Msg.TotalTurns
	from := max(total-int64(len(read)), 0)
	start, end := 0, len(read)
	if position >= 0 {
		from = getResp.Msg.TurnOffset
		start = max(0, position-turnPageSize/2)
		end = min(position+turnPageSize/2, len(read))
	} else if total > 0 {
		start = max(len(read)-turnPageSize, 0)
	}
	turns := read[start:end]
	rel := p.relativesOf(ctx, getResp.Msg.Session)
	sess, children := rel.self, rel.children
	// When this session is a subagent, resolve its position among its
	// siblings so the panel can offer a parent link + prev/next pager.
	parentID := sess.GetParentSessionId()
	var sibIndex int
	var prevSib, nextSib string
	family := children
	trunk := sess
	if sibs := rel.siblings; len(sibs) > 0 {
		if len(children) == 0 {
			family, trunk = sibs, nil
			if resp, err := p.clients.Sessions.Get(ctx, connect.NewRequest(&prosav1.GetRequest{Id: parentID, TurnLimit: 1})); err != nil {
				slog.Warn("side panel parent failed", "id", parentID, "err", err)
			} else {
				trunk = resp.Msg.Session
			}
		}
		if i := slices.IndexFunc(sibs, func(s *prosav1.Session) bool { return s.Id == id }); i >= 0 {
			sibIndex = i + 1
			if i > 0 {
				prevSib = sibs[i-1].Id
			}
			if i < len(sibs)-1 {
				nextSib = sibs[i+1].Id
			}
		}
	}
	usage := tokenUsageFromProto(sess.GetUsage())
	cost := sessionCostSummary(sess)
	// The "turns" KPI counts the whole session, not just the rendered
	// window. A server that predates turn windowing reports zero counts
	// (and returns every turn), so fall back to counting locally.
	turnsCount := int(getResp.Msg.MessageTurns)
	if getResp.Msg.TotalTurns == 0 {
		turnsCount = countMessageDisplayTurns(turns)
	}
	// windowStart is the chronological index of the first rendered
	// turn; anything before it stays server-side until the reader asks.
	windowStart, windowEnd := from+int64(start), from+int64(end)
	sp := sidePanelData{
		listQuery:     listQuery,
		Session:       sess,
		Kinds:         sess.GetKinds(),
		Project:       projectDisplayFromSession(sess),
		TokensN:       usage.TotalTokens,
		TokensIn:      l.Int(usage.InputTokens),
		TokensOut:     l.Int(usage.OutputTokens),
		Cost:          costSummaryLabel(l, cost),
		Spend:         spendLabel(l, cost),
		Priced:        cost.USD != nil,
		Turns:         turns,
		Tools:         getResp.Msg.Tools,
		Children:      children,
		TurnsCount:    turnsCount,
		ToolsCount:    sumToolCounts(getResp.Msg.Tools),
		DurationLabel: sessionDurationLabel(l, sess),
		Anchor:        anchor,
		AnchorGone:    anchor == 0 && listQuery.Get("turn") != "",
		OlderCount:    windowStart,
		NewerCount:    max(total-windowEnd, 0),
		ParentId:      parentID,
		SiblingIndex:  sibIndex,
		SiblingCount:  len(rel.siblings),
		PrevSiblingId: prevSib,
		NextSiblingId: nextSib,
		RawProblem:    rawProblem(l, getResp.Msg.RawProblem),
	}
	if sp.OlderCount > 0 {
		sp.OlderURL = fmt.Sprintf("/sessions/%s/turns?before=%d", id, windowStart)
	}
	if sp.NewerCount > 0 {
		sp.NewerURL = fmt.Sprintf("/sessions/%s/turns?after=%d", id, windowEnd)
	}
	p.linkAgents(read, turnCut{before: from > 0, after: from+int64(len(read)) < total}, rel, l, sp.RelatedURL)
	sp.TurnGroups = groupTurns(l, turns)
	sp.Title, sp.Plain = promptTitle(l, sess.GetFirstPrompt())
	sp.Branches = buildBranchMap(l, trunk, family, id, sp.RelatedURL)
	names, err := p.loadDeviceNames(ctx)
	if err != nil {
		slog.Warn("devices.list failed", "err", err)
	}
	sp.DeviceName = names.of(sess.GetDeviceId())
	return sp, nil
}

// relatives is an open session, its subagents, and those its parent started,
// itself among them.
type relatives struct {
	self               *prosav1.Session
	children, siblings []*prosav1.Session
}

// relativesOf reads who a session is related to.
func (p *Panel) relativesOf(ctx context.Context, s *prosav1.Session) relatives {
	childrenOf := func(id string) []*prosav1.Session {
		resp, err := p.clients.Sessions.ListChildren(ctx, connect.NewRequest(&prosav1.ListChildrenRequest{ParentId: id}))
		if err != nil {
			slog.Warn("side panel list children failed", "id", id, "err", err)
			return nil
		}
		return resp.Msg.Sessions
	}
	rel := relatives{self: s, children: childrenOf(s.Id)}
	if s.ParentSessionId != "" {
		rel.siblings = childrenOf(s.ParentSessionId)
		if i := slices.IndexFunc(rel.siblings, func(one *prosav1.Session) bool { return one.Id == s.Id }); i >= 0 {
			rel.siblings[i] = s // the page shows it from one read
			slices.SortStableFunc(rel.siblings, func(a, b *prosav1.Session) int { return sessionStartedAt(a).Compare(sessionStartedAt(b)) })
		}
	}
	return rel
}

// countMessageDisplayTurns counts user + assistant message turns,
// skipping tool_result and operational rows. The stats cluster's
// "turns" KPI is meant to convey "how many exchanges did I have", not
// "how many DB rows projected".
func countMessageDisplayTurns(in []render.Turn) int {
	n := 0
	for _, t := range in {
		if t.Kind == "tool_result" || t.Kind == "operational" {
			continue
		}
		n++
	}
	return n
}

// sumToolCounts adds up every per-tool invocation count. The list is
// already aggregated server-side; this just collapses it to one number.
func sumToolCounts(in []*prosav1.ToolUsage) int {
	n := 0
	for _, u := range in {
		if u == nil {
			continue
		}
		n += int(u.Count)
	}
	return n
}

// sessionDurationLabel renders the session length: "—" when either timestamp is missing, otherwise the
// formatted gap.
func sessionDurationLabel(l *i18n.Locale, s *prosav1.Session) string {
	if s == nil || s.StartedAt == nil || s.LastActivityAt == nil {
		return "—"
	}
	return l.Duration(s.LastActivityAt.AsTime().Sub(s.StartedAt.AsTime()))
}

// buildDisplayTurns converts the connect Turn slice into the panel's
// render-ready render.Turn slice. Assistant content is rendered as
// markdown, or as fields when it is JSON; user and tool content is escaped
// plain text with newlines preserved, and what nobody typed becomes a notice.
// ANSI escapes and control characters are stripped first
// so terminal-leaked output stays readable.
//
// Returning fresh render.Turn structs means we never share the
// connect response's protobuf pointers — concurrent requests don't
// race on Content and the proto's embedded sync state stays untouched.
func buildDisplayTurns(ctx context.Context, l *i18n.Locale, in []*prosav1.Turn, root string) []render.Turn {
	if len(in) == 0 {
		return nil
	}
	out := make([]render.Turn, 0, len(in))
	for _, t := range in {
		if ctx.Err() != nil {
			return nil
		}
		if t == nil {
			continue
		}
		ts := time.Time{}
		if t.Ts != nil {
			ts = t.Ts.AsTime()
		}
		dt := render.Turn{
			ID:       t.Id,
			Role:     t.Role,
			Kind:     t.Kind,
			ToolName: t.ToolName,
			Ts:       ts,
		}
		switch t.Role {
		case "assistant":
			if text := sessiontext.SanitizeForDisplay(t.Content); t.Kind == "thinking" {
				dt.Body = render.Markdown(text)
			} else {
				dt.Body, dt.Source = render.Answer(l, text)
			}
		case "user":
			if n, ok := sessiontext.ParseNotice(t.Content); ok {
				describeNotice(l, &dt, n)
				break
			}
			if answers, ok := questionReplies(t.Content); ok {
				dt.Body = answers
				break
			}
			// Boilerplate (system-reminders, slash command wrappers,
			// env_context, …) gets peeled off so the bubble body shows
			// just the human-authored prompt; the wrappers attach as
			// UserExtras for the template to surface as chips/details.
			parsed := sessiontext.ParseUserMessage(t.Content)
			dt.Body = render.PlainText(parsed.Body)
			dt.UserExtras = userExtrasFromParsed(parsed)
		default:
			text := sessiontext.SanitizeForDisplay(t.Content)
			dt.Body = render.PlainText(text)
			if t.Role == "tool" {
				dt.Tool = describeTool(l, t.ToolName, text, root)
				if a := dt.Tool.Agent; a != nil && a.Report {
					dt.Body, dt.Source = render.Answer(l, agentReport(text))
				}
			}
		}
		out = append(out, dt)
	}
	return out
}

// userExtrasFromParsed lifts the wrapper-derived fields out of a
// sessiontext.UserMessage into render.UserExtras. Returns nil when
// the message had no boilerplate — the template uses that to skip
// the chip/details rendering entirely.
func userExtrasFromParsed(p sessiontext.UserMessage) *render.UserExtras {
	if !p.HasExtras() {
		return nil
	}
	return &render.UserExtras{
		Command:                 strings.TrimPrefix(p.Command, "/"),
		CommandArgs:             p.CommandArgs,
		CommandMessage:          p.CommandMessage,
		Reminders:               p.Reminders,
		EnvContext:              p.EnvContext,
		Instructions:            p.Instructions,
		CollaborationMode:       p.CollaborationMode,
		PermissionsInstructions: p.PermissionsInstructions,
		LocalCommandCaveat:      p.LocalCommandCaveat,
		LocalCommandStdout:      p.LocalCommandStdout,
		LocalCommandStderr:      p.LocalCommandStderr,
		GoalBudget:              p.GoalBudget,
		GoalScaffold:            p.GoalScaffold,
	}
}

func rawPageBytes(msg *prosav1.GetRawResponse) []byte {
	b := msg.Chunk
	if msg.Eof {
		return b
	}
	// Start the next request at a trailing partial rune.
	for i := len(b) - 1; i > 0 && len(b)-i < utf8.UTFMax; i-- {
		if !utf8.RuneStart(b[i]) {
			continue
		}
		if !utf8.FullRune(b[i:]) {
			return b[:i]
		}
		break
	}
	return b
}

// isBinaryChunk reports whether b looks like binary content unfit for a
// <pre>. True when b starts with the SQLite magic header, contains a
// NUL byte in the first sniffN bytes, or has invalid UTF-8 in the same
// head. Empty input returns false — nothing to display, nothing to flag.
func isBinaryChunk(b []byte) bool {
	if len(b) == 0 {
		return false
	}
	const sqliteMagic = "SQLite format 3\x00"
	if bytes.HasPrefix(b, []byte(sqliteMagic)) {
		return true
	}
	const sniffN = 4096
	head := b
	if len(head) > sniffN {
		head = head[:sniffN]
	}
	if bytes.IndexByte(head, 0x00) >= 0 {
		return true
	}
	if !validUTF8Sniff(head) {
		return true
	}
	return false
}

func validUTF8Sniff(head []byte) bool {
	for len(head) > 0 {
		r, size := utf8.DecodeRune(head)
		if r == utf8.RuneError && size == 1 {
			need := utf8SequenceLen(head[0])
			if need == 0 || need <= len(head) {
				return false
			}
			// The sniff window can end in the middle of a valid text rune.
			// Treat that as text; the next raw chunk/page owns the remainder.
			return true
		}
		head = head[size:]
	}
	return true
}

func utf8SequenceLen(b byte) int {
	switch {
	case b < utf8.RuneSelf:
		return 1
	case b >= 0xC2 && b <= 0xDF:
		return 2
	case b >= 0xE0 && b <= 0xEF:
		return 3
	case b >= 0xF0 && b <= 0xF4:
		return 4
	default:
		return 0
	}
}

// binaryPlaceholder is the human-readable message shown in the side
// panel in place of binary raw transcripts (e.g. Cursor store.db files
// that the importer preserves verbatim for re-import audit).
func binaryPlaceholder(l *i18n.Locale, total int64) string {
	return l.T("Binary content ({size}, kept as it is). It cannot be shown as text.", "size", l.Size(total))
}
