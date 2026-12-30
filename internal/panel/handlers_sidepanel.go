package panel

import (
	"bytes"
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
// The transcript opens on the tail (most recent window) and pages
// backwards via the "load earlier turns" HTMX button, so a session
// with hundreds of thousands of turns never lands in the DOM at once.
const turnPageSize = 200

// turnMargin is how many turns around a page are read with it, so that two
// pages give a session to the same call.
const turnMargin = 40

// handleSessionDetail handles HTMX swap requests like
// GET /sessions/<id> → partial fragment that fills #side-panel, and
// GET /sessions/<id>/turns?before=N → an earlier transcript page.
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
	// The fragment has no styles of its own, so an address typed by hand opens
	// the session on its page.
	if r.Header.Get("Sec-Fetch-Dest") == "document" {
		http.Redirect(w, r, withQuery("/sessions", url.Values{"session": {sid}}), http.StatusFound)
		return
	}
	sp, err := p.loadSidePanel(r.Context(), langOf(r), sid, sessionListQuery(r))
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

// transcriptPageData feeds the transcript_page partial: one page of
// turn groups plus the (possibly absent) button to the page before it.
// Field names match sidePanelData so the shared turn-group templates
// bind against either.
type transcriptPageData struct {
	TurnGroups []render.TurnGroup
	OlderURL   string
	OlderCount int64
}

// handleTranscriptPage serves GET /sessions/<id>/turns?before=N — the
// window of up to turnPageSize turns immediately preceding chronological
// index N. HTMX swaps the fragment in place of the "load earlier turns"
// button, so older pages stack above the already-rendered transcript.
func (p *Panel) handleTranscriptPage(w http.ResponseWriter, r *http.Request, sid string) {
	if sid == "" {
		http.NotFound(w, r)
		return
	}
	before, err := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
	if err != nil || before <= 0 {
		http.Error(w, "invalid before offset", http.StatusBadRequest)
		return
	}
	offset := max(before-turnPageSize, 0)
	from := max(offset-turnMargin, 0)
	getResp, err := p.clients.Sessions.Get(r.Context(), connect.NewRequest(&prosav1.GetRequest{
		Id:         sid,
		TurnLimit:  int32(before + turnMargin - from),
		TurnOffset: from,
	}))
	if err != nil {
		slog.Warn("transcript page load failed", "id", sid, "err", err)
		p.unavailable(w, r, err)
		return
	}
	l := langOf(r)
	read := buildDisplayTurns(l, getResp.Msg.Turns, getResp.Msg.Session.GetProjectPath())
	speakAs(r.Context(), l, getResp.Msg.Session, read)
	end := min(before-from, int64(len(read)))
	turns := read[min(offset-from, end):end]
	if getResp.Msg.Session != nil && hasAgents(turns) {
		sp := sidePanelData{listQuery: sessionListQuery(r)}
		cut := turnCut{before: from > 0, after: from+int64(len(read)) < getResp.Msg.TotalTurns}
		p.linkAgents(r.Context(), read, cut, p.relativesOf(r.Context(), getResp.Msg.Session), l, sp.RelatedURL)
	}
	data := transcriptPageData{
		TurnGroups: groupTurns(l, turns),
		OlderCount: offset,
	}
	if len(turns) > 0 && end < int64(len(read)) {
		if d, ok := render.Divider(l, read[end-1], read[end]); ok {
			data.TurnGroups = append(data.TurnGroups, d)
		}
	}
	if offset > 0 {
		data.OlderURL = fmt.Sprintf("/sessions/%s/turns?before=%d", sid, offset)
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

// sidePanelData bundles the metadata + first raw chunk the side panel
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
	Founder       bool    // runs the server, and can look at its storage
	RawTrouble    trouble // why the raw file cannot be read now
	RawProblem    string  // what a check found
	Chunk         string
	NextURL       string
	EOF           bool
	Total         int64
	Progress      int64

	// Transcript windowing: the panel renders only the last
	// turnPageSize turns up front. OlderURL (when non-empty) is the
	// HTMX endpoint for the page of turns preceding the rendered
	// window; OlderCount is how many turns that leaves unloaded.
	OlderURL   string
	OlderCount int64

	// Sibling navigation, populated only when this session is a subagent
	// (it has a parent). The detail panel renders a pager that steps
	// through the parent's children and a link back to the parent.
	// SiblingIndex is 1-based; the *Id fields are empty at the ends.
	ParentId      string
	SiblingIndex  int
	SiblingCount  int
	PrevSiblingId string
	NextSiblingId string

	Person  string // whose it is, "" for the viewer
	Own     bool   // the viewer can keep it to themselves
	Private bool
	Seen    string // who can read it, or could if it was shared, when it is the viewer's
	// SeenUnknown is when the server did not say who can.
	SeenUnknown bool
	Audience    string // goes with Seen, to share it with them only
	CSRF        string
	Back        string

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

func (sp sidePanelData) RelatedURL(id string) string {
	return "/sessions?" + appendKey(cloneValues(sp.listQuery), "session", id)
}

func (p *Panel) loadSidePanel(ctx context.Context, l *i18n.Locale, id string, listQuery url.Values) (sidePanelData, error) {
	getResp, err := p.clients.Sessions.Get(ctx, connect.NewRequest(&prosav1.GetRequest{
		Id:        id,
		TurnLimit: turnPageSize + turnMargin,
		TurnTail:  true,
	}))
	if err != nil {
		return sidePanelData{}, err
	}
	rawResp, err := p.clients.Sessions.GetRaw(ctx, connect.NewRequest(&prosav1.GetRawRequest{
		Id:     id,
		Offset: 0,
		Limit:  65536,
	}))
	var rawTrouble trouble
	if err != nil {
		away := troubleOf(err)
		if away == nil {
			return sidePanelData{}, err
		}
		if rawTrouble.Text = l.T(wordsFor(away.Kind).Wrong) + "."; viewerFrom(ctx).Founder {
			rawTrouble = notDone(l, away)
		}
		rawResp = connect.NewResponse(&prosav1.GetRawResponse{Eof: true})
	}
	chunk := rawPageBytes(rawResp.Msg)
	chunkText := string(chunk)
	eof := rawResp.Msg.Eof
	if isBinaryChunk(chunk) {
		chunkText = binaryPlaceholder(l, rawResp.Msg.TotalSize)
		eof = true
	}
	read := buildDisplayTurns(l, getResp.Msg.Turns, getResp.Msg.Session.GetProjectPath())
	speakAs(ctx, l, getResp.Msg.Session, read)
	turns := read
	if getResp.Msg.TotalTurns > 0 {
		turns = read[max(len(read)-turnPageSize, 0):]
	}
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
	windowStart := getResp.Msg.TotalTurns - int64(len(turns))
	olderURL := ""
	if windowStart > 0 {
		olderURL = fmt.Sprintf("/sessions/%s/turns?before=%d", id, windowStart)
	}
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
		OlderURL:      olderURL,
		OlderCount:    windowStart,
		ParentId:      parentID,
		SiblingIndex:  sibIndex,
		SiblingCount:  len(rel.siblings),
		PrevSiblingId: prevSib,
		NextSiblingId: nextSib,
		Founder:       viewerFrom(ctx).Founder,
		RawTrouble:    rawTrouble,
		RawProblem:    rawProblem(l, getResp.Msg.RawProblem),
		Chunk:         chunkText,
		EOF:           eof,
		Total:         rawResp.Msg.TotalSize,
		Progress:      int64(len(chunk)),
	}
	p.linkAgents(ctx, read, turnCut{before: getResp.Msg.TotalTurns > int64(len(read))}, rel, l, sp.RelatedURL)
	sp.TurnGroups = groupTurns(l, turns)
	p.sayWhose(ctx, l, &sp, getResp.Msg.ParentHere, getResp.Msg.BeginsFamily)
	sp.Title, sp.Plain = promptTitle(l, sess.GetFirstPrompt())
	sp.Branches = buildBranchMap(l, trunk, family, id, sp.RelatedURL)
	names, err := p.allDeviceNames(ctx)
	if err != nil {
		slog.Warn("devices.list failed", "err", err)
	}
	sp.DeviceName = names.of(sess.GetDeviceId())
	if !sp.EOF {
		sp.NextURL = fmt.Sprintf("/raw/%s?offset=%d", id, sp.Progress)
	}
	return sp, nil
}

// sayWhose tells whose session it is, or who else reads one of the viewer.
func (p *Panel) sayWhose(ctx context.Context, l *i18n.Locale, sp *sidePanelData, parentHere, begins bool) {
	v := viewerFrom(ctx)
	sp.Person = speaker(ctx, l, sp.Session)
	if !parentHere { // one whose parent is not here is on its own
		sp.ParentId = ""
	}
	// Alone there is nobody to keep it from, but it can be marked from before.
	if sp.Person != "" || !begins || (v.alone() && !sp.Session.GetPrivate()) {
		return
	}
	sp.Own, sp.Private = true, sp.Session.GetPrivate()
	o, err := p.loadRoster(ctx, l)
	if err != nil {
		slog.Warn("readers of a session failed", "err", err)
		sp.SeenUnknown = true
		return
	}
	var names []string
	for _, w := range o.watchers() {
		if w.Mark == levels[seeSessions] {
			names = append(names, w.Row.Name)
		}
	}
	sp.Seen, sp.Audience = naming(l, names, 3), o.Audience
}

// speaker is whose session it is, "" for one of the viewer.
func speaker(ctx context.Context, l *i18n.Locale, s *prosav1.Session) string {
	v := viewerFrom(ctx)
	if s.GetPersonId() == "" || s.GetPersonId() == v.Person.Id {
		return ""
	}
	if who := v.person(s.GetPersonId()); who != nil {
		return who.Name
	}
	return l.T("Someone else")
}

// speakAs puts the name of a person on their turns, where the viewer is not them.
func speakAs(ctx context.Context, l *i18n.Locale, s *prosav1.Session, turns []render.Turn) {
	name := speaker(ctx, l, s)
	if name == "" {
		return
	}
	for i := range turns {
		turns[i].Speaker = name
	}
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
func buildDisplayTurns(l *i18n.Locale, in []*prosav1.Turn, root string) []render.Turn {
	if len(in) == 0 {
		return nil
	}
	out := make([]render.Turn, 0, len(in))
	for _, t := range in {
		if t == nil {
			continue
		}
		ts := time.Time{}
		if t.Ts != nil {
			ts = t.Ts.AsTime()
		}
		dt := render.Turn{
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
