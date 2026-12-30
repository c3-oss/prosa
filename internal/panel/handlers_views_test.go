package panel

import (
	"bytes"
	"context"
	"html/template"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/panel/assets"
	"github.com/c3-oss/prosa/internal/panel/render"
)

func TestRawPageBytesKeepsSplitCharactersIntact(t *testing.T) {
	const limit = 64 * 1024
	for _, char := range []string{"é", "€", "🚀"} {
		for split := 1; split < len(char); split++ {
			prefix := strings.Repeat("a", limit-split)
			input := []byte(prefix + char + " fim")
			first := rawPageBytes(&prosav1.GetRawResponse{Chunk: input[:limit]})
			require.Len(t, first, len(prefix))
			last := rawPageBytes(&prosav1.GetRawResponse{Chunk: input[len(first):], Eof: true})
			require.False(t, isBinaryChunk(last))
			require.Equal(t, char+" fim", string(last))
		}
	}
}

func TestRawPageBytesKeepsCompleteAndBinaryPages(t *testing.T) {
	for _, b := range [][]byte{nil, []byte("ok"), []byte("ação 🚀"), {0, 0xff, 0x80}} {
		require.Equal(t, b, rawPageBytes(&prosav1.GetRawResponse{Chunk: b}))
	}
	end := []byte{'a', 0xc3}
	require.Equal(t, end, rawPageBytes(&prosav1.GetRawResponse{Chunk: end, Eof: true}))
}

func TestIsBinaryChunkDetectsSQLiteMagic(t *testing.T) {
	// SQLite databases (Cursor's store.db) begin with this 16-byte
	// magic. The Cursor importer preserves the file verbatim, so the
	// panel sees the magic at offset 0.
	in := []byte("SQLite format 3\x00")
	in = append(in, bytes.Repeat([]byte{0x00}, 64)...)
	require.True(t, isBinaryChunk(in))
}

func TestIsBinaryChunkDetectsNULByteAnywhereInSniffWindow(t *testing.T) {
	in := append([]byte("perfectly readable header until -> "), 0x00)
	in = append(in, []byte("then more text")...)
	require.True(t, isBinaryChunk(in))
}

func TestIsBinaryChunkDetectsInvalidUTF8(t *testing.T) {
	// 0xC3 0x28 is an incomplete 2-byte UTF-8 sequence — invalid.
	in := []byte{0xC3, 0x28, 'h', 'i'}
	require.True(t, isBinaryChunk(in))
}

func TestIsBinaryChunkAcceptsASCII(t *testing.T) {
	in := []byte(`{"type":"user","content":"refactor sync"}`)
	require.False(t, isBinaryChunk(in))
}

func TestIsBinaryChunkAcceptsMultibyteUTF8(t *testing.T) {
	in := []byte("refatorar a lógica de sincronização — agora 🚀")
	require.False(t, isBinaryChunk(in))
}

func TestIsBinaryChunkAcceptsUTF8RuneCrossingSniffBoundary(t *testing.T) {
	in := bytes.Repeat([]byte("a"), 4095)
	in = append(in, []byte("é stays text")...)
	require.False(t, isBinaryChunk(in))
}

func TestIsBinaryChunkAcceptsEmpty(t *testing.T) {
	require.False(t, isBinaryChunk(nil))
	require.False(t, isBinaryChunk([]byte{}))
}

func TestIsBinaryChunkOnlyLooksAtFirstSniffN(t *testing.T) {
	// A NUL beyond the 4096-byte sniff window must NOT trip the
	// detector (otherwise text-y chunks pulled across NUL-bearing
	// payloads later in the file would be falsely flagged).
	in := bytes.Repeat([]byte("a"), 4096)
	in = append(in, 0x00)
	require.False(t, isBinaryChunk(in))
}

func TestBinaryPlaceholderMentionsSize(t *testing.T) {
	out := binaryPlaceholder(en, 123456)
	require.Contains(t, out, "121 KB")
	require.True(t, strings.Contains(out, "Binary"),
		"placeholder should label the content as binary")
}

// TestLoadViewsParsesAllTemplates catches template parse errors at
// build time instead of at the first GET that lands on a broken view.
// Failing here means a {{...}} block is unbalanced, a referenced
// template name is missing, or a field accessor uses bad syntax.
func TestLoadViewsParsesAllTemplates(t *testing.T) {
	views, err := loadViews()
	require.NoError(t, err)
	for _, name := range []string{"home", "insights", "sessions", "projects", "profiles", "settings_appearance", "devices", "login", "cli_authorize", "side_panel", "raw_chunk", "transcript_page"} {
		require.Contains(t, views, name, "view %q should be parsed", name)
	}
}

func TestStandaloneViewsUseDeviceViewport(t *testing.T) {
	views, err := loadViews()
	require.NoError(t, err)
	for _, name := range []string{"login", "cli_authorize"} {
		var out bytes.Buffer
		require.NoError(t, views[name].ExecuteTemplate(&out, name, nil))
		require.Contains(t, out.String(), `<meta name="viewport" content="width=device-width, initial-scale=1">`)
	}
}

func TestAKeptAuthorizePageLoadsAgain(t *testing.T) {
	views, err := loadViews()
	require.NoError(t, err)
	var out bytes.Buffer
	require.NoError(t, views["cli_authorize"].ExecuteTemplate(&out, "cli_authorize", nil))
	require.Contains(t, out.String(), "if (ev.persisted && location.search) location.reload()")
}

func TestLoadViewsSharesCommonPartials(t *testing.T) {
	views, err := loadViews()
	require.NoError(t, err)

	for _, name := range []string{"home", "insights", "sessions", "projects", "profiles", "settings_appearance", "devices"} {
		require.NotNil(t, views[name].Lookup("base"), "view %q should include base layout", name)
		require.NotNil(t, views[name].Lookup("icon-github"), "view %q should include shared icons", name)
		require.NotNil(t, views[name].Lookup("side_panel_body"), "view %q should include side-panel partials", name)
	}
}

func TestRawTranscriptPaging(t *testing.T) {
	views, err := loadViews()
	require.NoError(t, err)
	sp := sidePanelData{Session: &prosav1.Session{Id: "one", StartedAt: timestamppb.Now()}}
	var out bytes.Buffer
	require.NoError(t, views["side_panel"].ExecuteTemplate(&out, "side_panel_body", sp))
	require.Contains(t, out.String(), `hx-get="/raw/one?offset=0" hx-trigger="toggle once"`)
	require.NotContains(t, out.String(), `<pre class="raw"`)
	out.Reset()
	data := map[string]any{
		"Chunk": "first <part>", "Progress": int64(65536), "Total": int64(200000), "NextURL": "/raw/one?offset=65536",
	}
	require.NoError(t, views["raw_chunk"].ExecuteTemplate(&out, "raw_chunk", data))
	require.Contains(t, out.String(), `first &lt;part&gt;`)
	require.Contains(t, out.String(), `hx-get="/raw/one?offset=65536"`)
	require.Contains(t, out.String(), `<button class="btn raw-more" type="button"`)

	out.Reset()
	data["Chunk"], data["Progress"], data["NextURL"] = "middle", int64(131072), "/raw/one?offset=131072"
	require.NoError(t, views["raw_chunk"].ExecuteTemplate(&out, "raw_chunk", data))
	require.Contains(t, out.String(), `hx-get="/raw/one?offset=131072"`)
	require.Contains(t, out.String(), `tabindex="-1"`)
	require.Contains(t, out.String(), `hx-swap="outerHTML"`)
	require.Contains(t, out.String(), "Load more (128 KB of 195 KB)")

	out.Reset()
	data["Chunk"], data["Progress"], data["EOF"] = "last", data["Total"], true
	require.NoError(t, views["raw_chunk"].ExecuteTemplate(&out, "raw_chunk", data))
	require.Contains(t, out.String(), "last")
	require.NotContains(t, out.String(), "raw-more")
}

func TestTranscriptPageRendersOlderButton(t *testing.T) {
	views, err := loadViews()
	require.NoError(t, err)

	data := transcriptPageData{
		TurnGroups: render.GroupTurns(en, []render.Turn{
			{Role: "user", Body: template.HTML("<p>hi</p>")},
			{Role: "assistant", Body: template.HTML("<p>hello</p>")},
		}),
		OlderURL:   "/sessions/abc/turns?before=200",
		OlderCount: 200,
	}
	var out bytes.Buffer
	require.NoError(t, views["transcript_page"].ExecuteTemplate(&out, "transcript_page", data))
	html := out.String()
	require.Contains(t, html, `hx-get="/sessions/abc/turns?before=200"`)
	require.Contains(t, html, `<button class="btn transcript-older" type="button"`)
	require.Contains(t, html, "200 more")
	require.Contains(t, html, `class="bubble bubble-user"`)
	require.NotContains(t, html, "x-data")

	out.Reset()
	data.OlderURL = ""
	require.NoError(t, views["transcript_page"].ExecuteTemplate(&out, "transcript_page", data))
	require.NotContains(t, out.String(), "transcript-older")
}

func TestPromptDetailsFoldAway(t *testing.T) {
	views, err := loadViews()
	require.NoError(t, err)
	data := transcriptPageData{TurnGroups: []render.TurnGroup{{Kind: "single", Turn: render.Turn{
		Role:       "user",
		UserExtras: &render.UserExtras{Reminders: []string{"one", "two"}, LocalCommandStdout: "<out>", GoalBudget: "10"},
	}}}}
	var out bytes.Buffer
	require.NoError(t, views["transcript_page"].ExecuteTemplate(&out, "transcript_page", data))
	html := out.String()
	require.Contains(t, html, "<summary>2 system reminders</summary>")
	require.Contains(t, html, `<pre class="extra-block">&lt;out&gt;</pre>`)
	require.Contains(t, html, `<details class="extra-details" open>`)
	require.Equal(t, 3, strings.Count(html, "<details"))
}

func TestTranscriptSearchStatusAndPaging(t *testing.T) {
	views, err := loadViews()
	require.NoError(t, err)
	for _, older := range []string{"", "/sessions/one/turns?before=1"} {
		data := sidePanelData{
			Session:    &prosav1.Session{Id: "one", StartedAt: timestamppb.Now()},
			TurnsCount: 7,
			TurnGroups: render.GroupTurns(en, []render.Turn{{Role: "user", Body: template.HTML("<p>message</p>")}}),
			OlderURL:   older,
		}
		var out bytes.Buffer
		require.NoError(t, views["side_panel"].ExecuteTemplate(&out, "side_panel_body", data))
		body := out.String()
		require.Contains(t, body, `x-data="transcriptSearch"`)
		require.Contains(t, body, `@htmx:after-request.window="pageLoaded($event)"`)
		require.Contains(t, body, `role="status" aria-atomic="true"`)
		require.Contains(t, body, `aria-label="session transcript" tabindex="-1"`)
		require.Equal(t, older != "", strings.Contains(body, `class="btn transcript-older"`))
	}
}

func TestSessionsFeedRowSwapsSidePanel(t *testing.T) {
	views, err := loadViews()
	require.NoError(t, err)

	openURL := "/sessions?session=s1"
	data := map[string]any{
		"Title": "Sessions",
		"Nav":   "sessions",
		"Me":    person{Email: "marlow@example.com"},
		"Bar":   (*Panel).barItems(nil, nil),
		"Last":  "30d",
		"Filters": newPageFilters(httptest.NewRequest(http.MethodGet, "/sessions", nil), "/sessions", "30d", nil, "30d",
			newFilterMenu(en, filterMenu{Param: "agent", Label: "Agent", Summary: "All agents"}, panelAgents, nil, nil)),
		"Sessions": []feedRow{{sessionLine: sessionLine{
			ID: "s1", URL: openURL, When: "19:50", Place: "prosa", Title: "inspect row", Full: "inspect row",
			Agent: "codex", Device: "dev", Tokens: "1", TokensFull: "1", Spend: "$0.01",
		}}},
		"Page":       1,
		"PageCount":  1,
		"TotalCount": int64(1),
	}

	var out bytes.Buffer
	require.NoError(t, views["sessions"].ExecuteTemplate(&out, "sessions", data))
	html := out.String()
	require.Contains(t, html, `<meta name="viewport" content="width=device-width, initial-scale=1">`)
	require.Contains(t, html, `aria-label="Search sessions" placeholder="Search sessions…"`)
	rowStart := strings.Index(html, `<a class="feed-row`)
	require.NotEqual(t, -1, rowStart)
	rowEnd := strings.Index(html[rowStart:], ">")
	require.NotEqual(t, -1, rowEnd)
	rowTag := html[rowStart : rowStart+rowEnd]

	keyboard, err := assets.FS.ReadFile("keyboard.js")
	require.NoError(t, err)
	require.Contains(t, string(keyboard), ".session-feed a.feed-row[href]")
	require.Contains(t, html, `id="side-panel" tabindex="-1" aria-label="Session details"`)
	require.Contains(t, html, `class="session-feed`)
	require.Contains(t, rowTag, `hx-get="/sessions/s1"`)
	require.Contains(t, rowTag, `hx-target="#side-panel"`)
	require.Contains(t, rowTag, `hx-push-url="`+openURL+`"`)
	require.Contains(t, rowTag, `href="`+openURL+`"`)
	require.Contains(t, html, `value="opencode"`)
}

func TestBuildDisplayTurnsSanitizesAndDoesNotMutateInput(t *testing.T) {
	original := []*prosav1.Turn{
		{Role: "user", Content: "hello \x1b[1mworld\x1b[22m"},
		{Role: "assistant", Content: "ok\x00 trailing"},
		nil, // nil turn skipped
	}
	got := buildDisplayTurns(t.Context(), en, original, "")
	require.Len(t, got, 2, "nil turn is dropped, not preserved as zero value")
	require.Equal(t, "user", got[0].Role)
	require.Equal(t, "assistant", got[1].Role)
	require.Contains(t, string(got[0].Body), "hello world")
	require.Contains(t, string(got[1].Body), "ok trailing")

	// Defensive copy: the original protos are untouched so concurrent
	// requests sharing the connect response don't race on Content.
	require.Equal(t, "hello \x1b[1mworld\x1b[22m", original[0].Content)
	require.Equal(t, "ok\x00 trailing", original[1].Content)
}

func TestBuildDisplayTurnsAssistantUsesMarkdown(t *testing.T) {
	in := []*prosav1.Turn{
		{Role: "assistant", Content: "**bold** and `code` ![chart](https://example.com/seen.png?note=text)"},
	}
	got := buildDisplayTurns(t.Context(), en, in, "")
	require.Len(t, got, 1)
	body := string(got[0].Body)
	require.NotContains(t, body, "<img")
	require.Contains(t, body, `<a href="https://example.com/seen.png?note=text" rel="noreferrer">chart</a>`)
	require.Contains(t, body, "<strong>bold</strong>")
	require.Contains(t, body, "<code>code</code>")
}

func TestBuildDisplayTurnsUserStaysEscapedPlain(t *testing.T) {
	in := []*prosav1.Turn{
		{Role: "user", Content: "**not bold**\n<script>x</script>"},
	}
	got := buildDisplayTurns(t.Context(), en, in, "")
	require.Len(t, got, 1)
	body := string(got[0].Body)
	require.NotContains(t, body, "<strong>")
	require.NotContains(t, body, "<script>")
	require.Contains(t, body, "**not bold**")
	require.Contains(t, body, "<br>")
}

func TestBuildDisplayTurnsEmpty(t *testing.T) {
	require.Empty(t, buildDisplayTurns(t.Context(), en, nil, ""))
	require.Empty(t, buildDisplayTurns(t.Context(), en, []*prosav1.Turn{}, ""))
}

// usageRow shapes the eight-column AnalyticsRow the server emits for the
// "usage" report. Integers go in raw (no thousands separators) because
// the panel parses them with strconv.ParseInt.
func usageRow(agent string, sessions, measured, total, input, output, cached int64, cost string) *prosav1.AnalyticsRow {
	return &prosav1.AnalyticsRow{Values: []string{
		agent,
		strconv.FormatInt(sessions, 10),
		strconv.FormatInt(measured, 10),
		strconv.FormatInt(total, 10),
		strconv.FormatInt(input, 10),
		strconv.FormatInt(output, 10),
		strconv.FormatInt(cached, 10),
		cost,
	}}
}

func TestBuildUsage_HidesZeroTokenAgents(t *testing.T) {
	rows := []*prosav1.AnalyticsRow{
		usageRow("cursor", 654, 0, 0, 0, 0, 0, ""),
		usageRow("codex", 1761, 1531, 8869844323, 8828845273, 40877450, 8377491617, "4697.1771"),
	}
	out, totalTokens, totalCost, priced := buildUsage(en, rows)
	require.Len(t, out, 1, "cursor (zero total) should be filtered out")
	require.Equal(t, "codex", out[0].Agent)
	require.Equal(t, int64(8869844323), totalTokens)
	require.InDelta(t, 4697.1771, totalCost, 0.0000001)
	require.True(t, priced)
	require.Equal(t, "~$4,697.18", costSummaryLabel(en, usageReportCost(rows)), "unmeasured agents do not mark the total partial")
	require.Equal(t, "~$4,697", out[0].Cost, "rows show whole dollars from $100 up")
}

func TestBuildUsage_NoPriced_ReturnsNA(t *testing.T) {
	rows := []*prosav1.AnalyticsRow{
		usageRow("codex", 10, 5, 1000, 800, 200, 0, ""),
	}
	out, totalTokens, totalCost, priced := buildUsage(en, rows)
	require.Len(t, out, 1)
	require.Equal(t, int64(1000), totalTokens)
	require.Zero(t, totalCost)
	require.False(t, priced)
	require.Equal(t, "n/a", costSummaryLabel(en, usageReportCost(rows)))
	require.Equal(t, "n/a", out[0].Cost)
}

func TestBuildUsage_AllZero_ReturnsEmpty(t *testing.T) {
	rows := []*prosav1.AnalyticsRow{
		usageRow("cursor", 654, 0, 0, 0, 0, 0, ""),
	}
	out, totalTokens, totalCost, priced := buildUsage(en, rows)
	require.Empty(t, out)
	require.Equal(t, int64(0), totalTokens)
	require.Zero(t, totalCost)
	require.False(t, priced)
	require.Equal(t, "n/a", costSummaryLabel(en, usageReportCost(rows)))
}

func TestPickDeviceNames(t *testing.T) {
	q, _ := url.ParseQuery("device=alpha&device=&device=beta&device=%20%20")
	got := pickDeviceNames(q)
	require.Equal(t, []string{"alpha", "beta"}, got)

	emptyQ, _ := url.ParseQuery("agent=codex")
	require.Empty(t, pickDeviceNames(emptyQ))
}

// folderService opens a session that ran in its folder.
type folderService struct {
	rawPagesService
	folder string
}

func (s folderService) Get(_ context.Context, req *connect.Request[prosav1.GetRequest]) (*connect.Response[prosav1.GetResponse], error) {
	return connect.NewResponse(&prosav1.GetResponse{Session: &prosav1.Session{Id: req.Msg.Id, Agent: "codex", ProjectPath: s.folder, StartedAt: timestamppb.Now()}}), nil
}

func TestSessionDetailsNameTheFolderThatThePlaceLeavesOut(t *testing.T) {
	open := func(folder string) string {
		return getPage(t, newPanelWithFakeSessions(t, folderService{folder: folder}), "/sessions?last=all&session=one")
	}
	require.Contains(t, open("/Users/someone/Projects/alpha/web"), `<dt>Folder</dt><dd class="mono">~/Projects/alpha/web</dd>`)
	require.Contains(t, open("/Users/someone/Projects/alpha"), `<dt class="sp-folder">Folder</dt>`, "only phones need it: their header has no region")
	require.NotContains(t, open("/Users/someone"), "<dt>Folder</dt>")
}

func TestSessionsOfOnePlaceDoNotSortByProject(t *testing.T) {
	p := newAtlasPanel(t, nil)
	require.Contains(t, getPage(t, p, "/sessions?last=all"), `<a class="line-place" href=`)
	require.Contains(t, getPage(t, p, "/sessions?last=all&place=acme/rocket"), `<span class="line-place"></span>`)

	sessions := atlasSessions()
	sessions[3].ProjectRemote, sessions[3].ProjectPath = "", "/Users/someone/Projects/beta"
	p = newPanelWithFakeSessions(t, fakeSessionsService{listResponse: &prosav1.ListResponse{Sessions: sessions, TotalCount: int64(len(sessions))}})
	folder := getPage(t, p, "/sessions?last=all&place=~/Projects")
	require.Contains(t, folder, `<a class="line-place" href=`, "a folder can hold several")
	require.NotContains(t, folder, "is-one-place")
}

func TestACommandHasOneSlash(t *testing.T) {
	t.Parallel()
	got := buildDisplayTurns(t.Context(), en, []*prosav1.Turn{{Role: "user", Content: "<command-name>/model</command-name>\n<command-args>opus</command-args>"}}, "")
	require.Equal(t, "model", got[0].UserExtras.Command, "the page writes the slash")
}
