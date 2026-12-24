package panel

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"net/url"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
	"github.com/c3-oss/prosa/internal/boards"
	"github.com/c3-oss/prosa/internal/i18n"
	"github.com/c3-oss/prosa/internal/runs"
)

// fakeCrew keeps every version, the newest first, as the server does.
type fakeCrew struct {
	prosav1connect.UnimplementedAgentsServiceHandler
	versions []*prosav1.Agent // of one agent, "a-1"
	skills   []*prosav1.Skill // versions of one skill
	refuse   error
	saved    *prosav1.SaveAgentRequest
	stored   *prosav1.SaveSkillRequest
	removed  []string
}

func (f *fakeCrew) ListAgents(context.Context, *connect.Request[prosav1.ListAgentsRequest]) (*connect.Response[prosav1.ListAgentsResponse], error) {
	out := &prosav1.ListAgentsResponse{}
	if len(f.versions) > 0 && !f.versions[0].Removed {
		out.Agents = f.versions[:1]
	}
	return connect.NewResponse(out), nil
}

func (f *fakeCrew) GetAgent(_ context.Context, req *connect.Request[prosav1.GetAgentRequest]) (*connect.Response[prosav1.GetAgentResponse], error) {
	for _, a := range f.versions {
		if a.Id == req.Msg.Id && (req.Msg.Version == 0 || req.Msg.Version == a.Version) {
			return connect.NewResponse(&prosav1.GetAgentResponse{Agent: a, Versions: f.versions}), nil
		}
	}
	return nil, connect.NewError(connect.CodeNotFound, errors.New("there is no such agent"))
}

func (f *fakeCrew) SaveAgent(_ context.Context, req *connect.Request[prosav1.SaveAgentRequest]) (*connect.Response[prosav1.SaveAgentResponse], error) {
	f.saved = req.Msg
	if f.refuse != nil {
		return nil, f.refuse
	}
	a := proto.CloneOf(req.Msg.Agent)
	a.Version++
	return connect.NewResponse(&prosav1.SaveAgentResponse{Agent: a}), nil
}

func (f *fakeCrew) RemoveAgent(_ context.Context, req *connect.Request[prosav1.RemoveAgentRequest]) (*connect.Response[prosav1.RemoveAgentResponse], error) {
	if f.refuse != nil {
		return nil, f.refuse
	}
	f.removed = append(f.removed, req.Msg.Id)
	return connect.NewResponse(&prosav1.RemoveAgentResponse{}), nil
}

func (f *fakeCrew) ListSkills(context.Context, *connect.Request[prosav1.ListSkillsRequest]) (*connect.Response[prosav1.ListSkillsResponse], error) {
	return connect.NewResponse(&prosav1.ListSkillsResponse{Skills: f.skills[:min(1, len(f.skills))]}), nil
}

func (f *fakeCrew) GetSkill(_ context.Context, req *connect.Request[prosav1.GetSkillRequest]) (*connect.Response[prosav1.GetSkillResponse], error) {
	for _, s := range f.skills {
		if s.Name == req.Msg.Name && (req.Msg.Version == 0 || req.Msg.Version == s.Version) {
			return connect.NewResponse(&prosav1.GetSkillResponse{Skill: s}), nil
		}
	}
	return nil, connect.NewError(connect.CodeNotFound, errors.New("there is no such skill"))
}

func (f *fakeCrew) SaveSkill(_ context.Context, req *connect.Request[prosav1.SaveSkillRequest]) (*connect.Response[prosav1.SaveSkillResponse], error) {
	f.stored = req.Msg
	if f.refuse != nil {
		return nil, f.refuse
	}
	s, err := boards.CheckSkill(req.Msg.Files)
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}
	s.Version = req.Msg.Version + 1
	return connect.NewResponse(&prosav1.SaveSkillResponse{Skill: s}), nil
}

func (f *fakeCrew) RemoveSkill(_ context.Context, req *connect.Request[prosav1.RemoveSkillRequest]) (*connect.Response[prosav1.RemoveSkillResponse], error) {
	f.removed = append(f.removed, req.Msg.Name)
	return connect.NewResponse(&prosav1.RemoveSkillResponse{}), f.refuse
}

func newCrewPanel(t *testing.T, f *fakeCrew) *Panel {
	t.Helper()
	mux := http.NewServeMux()
	mux.Handle(prosav1connect.NewAgentsServiceHandler(f))
	mux.Handle(prosav1connect.NewRunsServiceHandler(&fakeRuns{machines: []*prosav1.Machine{testMachine()}}))
	mux.Handle(prosav1connect.NewBoardsServiceHandler(f.boards()))
	upstream := httptest.NewServer(mux)
	t.Cleanup(upstream.Close)
	p, err := New(Config{
		ServerURL: upstream.URL, AdminToken: "secret", ListenAddr: ":0", PublicBaseURL: "http://panel.test",
		CookieKey: strings.Repeat("0123456789abcdef", 4), OwnerEmails: []string{"owner@example.com"},
	})
	require.NoError(t, err)
	return p
}

// boards has one card that Marlow works on, and one that nobody has.
func (f *fakeCrew) boards() *fakeBoards {
	at := &prosav1.CardAgent{AgentId: "a-1", Name: "Marlow", RunId: "r1", State: runs.Running, Since: timestamppb.Now()}
	return &fakeBoards{boards: []*prosav1.Board{{Id: "sea", Name: "Sea"}}, cards: []*prosav1.Card{
		{BoardId: "sea", BoardName: "Sea", Number: 1, Title: "Count the tides", Column: boards.Doing, Agents: []*prosav1.CardAgent{at}},
		{BoardId: "sea", BoardName: "Sea", Number: 2, Title: "Name the wind", Column: boards.Todo},
	}}
}

func testCrew() *fakeCrew {
	first := &prosav1.Agent{
		Id: "a-1", Version: 1, Name: "Marlow", Face: "owl/1", RunsOn: "claude-code", Model: "haiku", Freedom: "look",
		About: "Reads tide tables.", Prompt: "Read it <b>twice</b>.", MadeBy: "robin@example.com", MadeVia: "cli", CreatedAt: timestamppb.Now(),
	}
	second := proto.CloneOf(first)
	second.Version, second.Prompt, second.MadeBy, second.MadeVia, second.Skills = 2, "Read it once.", "owner@example.com", "panel", []string{"tide-tables"}
	second.Runs, second.CostUsd, second.Working = 7, 8.89, 1
	return &fakeCrew{versions: []*prosav1.Agent{second, first}, skills: []*prosav1.Skill{testSkill(2, "Use it for tides."), testSkill(1, "Older.")}}
}

func testSkill(version int32, body string) *prosav1.Skill {
	files := []*prosav1.SkillFile{
		{Path: "SKILL.md", Content: []byte("---\nname: tide-tables\ndescription: >-\n  Reads tide\n  tables.\nlicense: MIT\n---\n\n" + body + "\n")},
		{Path: "read.sh", Content: []byte("#!/bin/sh\necho '<script>alert(1)</script>'\n"), Executable: true},
	}
	s, err := boards.CheckSkill(files)
	if err != nil {
		panic(err)
	}
	s.Files, s.Version, s.Agents, s.MadeBy, s.MadeVia, s.CreatedAt = files, version, []string{"Marlow"}, "owner@example.com", "panel", timestamppb.Now()
	return s
}

func openPage(t *testing.T, p *Panel, path string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.AddCookie(cookieFor(t, p, "owner@example.com"))
	rec := httptest.NewRecorder()
	p.mux.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

// settingsForm is what a browser sends for the settings of the test agent.
func settingsForm(change map[string]string) url.Values {
	form := url.Values{
		"version": {"2"}, "name": {"Marlow"}, "about": {"Reads tide tables."}, "drawing": {"owl"}, "color": {"1"},
		"runs_on": {"claude-code"}, "drawn_for": {"claude-code"}, "model": {"haiku"}, "freedom": {"look"},
	}
	for k, v := range change {
		form.Set(k, v)
	}
	return form
}

func TestNobodyIsMadeBeforeYouSave(t *testing.T) {
	f := &fakeCrew{}
	p := newCrewPanel(t, f)
	_, list := openPage(t, p, "/agents")
	require.Contains(t, list, "No agents yet")
	_, page := openPage(t, p, "/agents/new")
	for _, s := range starters {
		require.Contains(t, page, "/agents/new?from="+s.id)
		code, form := openPage(t, p, "/agents/new?from="+s.id)
		require.Equal(t, http.StatusOK, code)
		require.Contains(t, form, `value="`+s.name+`"`)
		require.Contains(t, html.UnescapeString(form), s.prompt)
	}
	require.Nil(t, f.saved)
	code, _ := openPage(t, p, "/agents/new?from=nobody")
	require.Equal(t, http.StatusNotFound, code)
}

func TestACopyIsAnAgentOfItsOwn(t *testing.T) {
	f := testCrew()
	_, form := openPage(t, newCrewPanel(t, f), "/agents/new?copy=a-1")
	require.Contains(t, form, `value="Marlow 2"`)
	require.Contains(t, form, `action="/agents/new"`)
	require.Regexp(t, `name="skill" value="tide-tables"[^>]*checked`, form)
	require.Nil(t, f.saved)
}

func TestTheListSaysWhoIsAtWork(t *testing.T) {
	_, list := openPage(t, newCrewPanel(t, testCrew()), "/agents")
	for _, want := range []string{"Marlow", "Reads tide tables.", "Working for", "/boards/sea/1", "Count the tides", "/agents/skills/tide-tables", "#mark-claude-code"} {
		require.Contains(t, list, want)
	}
	require.NotContains(t, list, "$8.89", "money is on the page of the agent")
}

func TestThePageOfAnAgent(t *testing.T) {
	p := newCrewPanel(t, testCrew())
	_, body := openPage(t, p, "/agents/a-1")
	for _, want := range []string{"Count the tides", "Assign a card", "$8.89", "in 7 runs", "Can read"} {
		require.Contains(t, body, want)
	}
	for _, path := range []string{"/agents/a-2", "/agents/a-1/nothing", "/agents/a-1/instructions?version=9", "/agents/a-1/instructions?version=x"} {
		code, _ := openPage(t, p, path)
		require.Equal(t, http.StatusNotFound, code, path)
	}
}

func TestAssigningACardFromTheAgent(t *testing.T) {
	f := testCrew()
	p := newCrewPanel(t, f)
	_, body := openPage(t, p, "/agents/a-1/assign")
	require.Contains(t, body, `value="sea/2"`)
	require.NotContains(t, body, `value="sea/1"`, "it is on that one already")
	require.Equal(t, "/boards/sea/2", postForm(t, p, "/agents/a-1/assign", url.Values{"card": {"sea/2"}}, false).Header().Get("Location"))
	require.Equal(t, http.StatusUnprocessableEntity, postForm(t, p, "/agents/a-1/assign", url.Values{}, false).Code)
}

func TestSavingAnAgent(t *testing.T) {
	f := testCrew()
	p := newCrewPanel(t, f)
	require.Equal(t, http.StatusForbidden, postForm(t, p, "/agents/a-1/settings", url.Values{"csrf": {"stolen"}}, false).Code)
	require.Nil(t, f.saved)

	require.Equal(t, http.StatusSeeOther, postForm(t, p, "/agents/a-1/settings", settingsForm(nil), false).Code)
	require.Equal(t, http.StatusSeeOther, postForm(t, p, "/agents/a-1/instructions", url.Values{"version": {"2"}, "prompt": {"Read it once."}}, false).Code)
	require.Nil(t, f.saved, "the same again is no new version")

	rec := postForm(t, p, "/agents/a-1/settings", settingsForm(map[string]string{"about": "Reads tide\r\ntables, twice.", "color": "4"}), false)
	require.Equal(t, "/agents/a-1", rec.Header().Get("Location"))
	require.Equal(t, "owner@example.com", f.saved.AskedBy)
	require.EqualValues(t, 2, f.saved.Agent.Version)
	require.Equal(t, "Reads tide tables, twice.", f.saved.Agent.About, "it is one line")
	require.Equal(t, "owl/4", f.saved.Agent.Face)
	require.Equal(t, "Read it once.", f.saved.Agent.Prompt, "the other tabs stay as they are")
	require.Equal(t, []string{"tide-tables"}, f.saved.Agent.Skills)

	postForm(t, p, "/agents/a-1/instructions", url.Values{"version": {"2"}, "prompt": {"Read\r\nit."}}, false)
	require.Equal(t, "Read\nit.", f.saved.Agent.Prompt)
	require.Equal(t, "Marlow", f.saved.Agent.Name)

	form := settingsForm(map[string]string{"name": "Ines", "prompt": "Look."})
	require.Equal(t, http.StatusSeeOther, postForm(t, p, "/agents/new", form, false).Code)
	require.Empty(t, f.saved.Agent.Id)
	require.Equal(t, "Look.", f.saved.Agent.Prompt)
}

func TestASkillGoesOnAndOff(t *testing.T) {
	f := testCrew()
	p := newCrewPanel(t, f)
	_, body := openPage(t, p, "/agents/a-1/skills")
	require.Regexp(t, `role="switch"[^>]*checked`, body)
	require.Contains(t, body, "1 of 1 on")

	press := func(skill, on string) int {
		return postForm(t, p, "/agents/a-1/skills", url.Values{"skill": {skill}, "on": {on}}, true).Code
	}
	require.Equal(t, http.StatusNoContent, press("tide-tables", "yes"))
	require.Nil(t, f.saved, "it is on already")
	require.Equal(t, http.StatusNoContent, press("tide-tables", ""))
	require.Empty(t, f.saved.Agent.Skills)
	require.Equal(t, "Read it once.", f.saved.Agent.Prompt)
	require.Equal(t, http.StatusNoContent, press("moon-tables", "yes"))
	require.Equal(t, []string{"moon-tables", "tide-tables"}, f.saved.Agent.Skills)

	f.refuse = connect.NewError(connect.CodeInvalidArgument, errors.New("there is no skill called moon-tables"))
	require.Equal(t, http.StatusConflict, press("moon-tables", "yes"), "and the script puts the switch back")
}

func TestARefusedAgentKeepsWhatWasTyped(t *testing.T) {
	f := testCrew()
	f.refuse = connect.NewError(connect.CodeInvalidArgument, errors.New("the prompt is too long. It has room for 32 KB"))
	form := settingsForm(map[string]string{"name": "Ines", "prompt": "A </textarea> of mine", "color": "7", "skill": "tide-tables", "from": "reviewer"})
	rec := postForm(t, newCrewPanel(t, f), "/agents/new", form, false)
	require.Equal(t, http.StatusUnprocessableEntity, rec.Code)
	body := rec.Body.String()
	require.Contains(t, body, "The prompt is too long. It has room for 32 KB.")
	require.Contains(t, body, `value="Ines"`)
	require.Contains(t, body, "A &lt;/textarea&gt; of mine")
	require.Regexp(t, `name="color" value="7"[^>]*checked`, body)
	require.Regexp(t, `name="skill" value="tide-tables"[^>]*checked`, body)
}

func TestSomebodyElseSavedFirst(t *testing.T) {
	f := testCrew()
	p := newCrewPanel(t, f)
	// Version 1 had other instructions, so these two do not go together.
	rec := postForm(t, p, "/agents/a-1/instructions", url.Values{"version": {"1"}, "prompt": {"Mine."}}, false)
	require.Equal(t, http.StatusUnprocessableEntity, rec.Code)
	body := rec.Body.String()
	require.Contains(t, body, "while you were writing: owner, from the panel")
	require.Contains(t, body, "Read it once.", "their text can be read")
	require.Contains(t, body, "\nMine.</textarea>")
	require.Contains(t, body, `name="version" value="2"`, "saving again replaces theirs")
	require.Nil(t, f.saved)

	// Nobody touched the settings since version 1, so nothing is lost.
	rec = postForm(t, p, "/agents/a-1/settings", settingsForm(map[string]string{"version": "1", "about": "Reads the moon."}), false)
	require.Equal(t, http.StatusSeeOther, rec.Code)
	require.Equal(t, "Read it once.", f.saved.Agent.Prompt)
	require.EqualValues(t, 2, f.saved.Agent.Version)

	f.versions[1].Name = "Marlowe"
	body = postForm(t, p, "/agents/a-1/settings", settingsForm(map[string]string{"version": "1", "name": "Marla"}), false).Body.String()
	require.Contains(t, body, "They changed: ")
	require.Contains(t, body, `value="Marla"`)

	f.refuse = connect.NewError(connect.CodeNotFound, errors.New("this agent is not there any more"))
	require.Equal(t, http.StatusNotFound, postForm(t, p, "/agents/a-1/instructions", url.Values{"version": {"2"}, "prompt": {"Mine."}}, false).Code)
}

func TestChoicesBelongToWhatItRunsOn(t *testing.T) {
	f := testCrew()
	p := newCrewPanel(t, f)
	_, how := openPage(t, p, "/agents/new/how?runs_on=codex&drawn_for=claude-code&model=haiku&effort=high&freedom=edit")
	require.NotContains(t, how, `value="haiku"`)
	require.NotContains(t, how, `value="high"`)
	require.Contains(t, how, `name="drawn_for" value="codex"`)
	require.Regexp(t, `value="edit"[^>]*checked`, how)

	// A model that no machine names now stays, as long as nothing else was chosen.
	_, how = openPage(t, p, "/agents/new/how?runs_on=claude-code&drawn_for=claude-code&model=older")
	require.Regexp(t, `value="older"[^>]*selected`, how)

	rec := postForm(t, p, "/agents/a-1/settings", settingsForm(map[string]string{"runs_on": "codex", "about": "Mine."}), false)
	require.Equal(t, http.StatusUnprocessableEntity, rec.Code)
	require.Nil(t, f.saved, "a model of Claude Code never goes to Codex")
	require.Contains(t, rec.Body.String(), `value="Mine."`)
}

func TestAnEarlierVersionOfTheInstructions(t *testing.T) {
	p := newCrewPanel(t, testCrew())
	code, body := openPage(t, p, "/agents/a-1/instructions?version=1")
	require.Equal(t, http.StatusOK, code)
	require.Contains(t, body, "These are the instructions of version 1.")
	require.Contains(t, body, "Read it &lt;b&gt;twice&lt;/b&gt;.")
	require.Contains(t, body, `name="version" value="2"`, "saving puts it on top of the newest")
	require.Contains(t, body, `title="robin, `, "who saved it")
}

func TestRemovingAnAgent(t *testing.T) {
	f := testCrew()
	p := newCrewPanel(t, f)
	f.refuse = connect.NewError(connect.CodeFailedPrecondition, errors.New("this agent is at work on a card. Stop it there first"))
	rec := postForm(t, p, "/agents/a-1/remove", url.Values{}, true)
	require.Equal(t, http.StatusConflict, rec.Code)
	require.Contains(t, rec.Body.String(), "This agent is at work on a card. Stop it there first.")

	f.refuse = nil
	rec = postForm(t, p, "/agents/a-1/remove", url.Values{}, true)
	require.Equal(t, "/agents", rec.Header().Get("HX-Redirect"))
	require.Equal(t, []string{"a-1"}, f.removed)

	f.versions[0].Removed = true
	_, body := openPage(t, p, "/agents/a-1")
	require.Contains(t, body, "This agent was deleted.")
	require.NotContains(t, body, "Assign a card")
}

func TestRefusalsAboutAgentsAreTranslated(t *testing.T) {
	for text, want := range map[string]string{
		"the prompt is too long. It has room for 32 KB": "O prompt",
		"the name is missing":                           "O nome",
	} {
		require.Contains(t, refusalIn(i18n.Find("pt-BR"), inWords(text)), want)
	}
}

// --- skills ------------------------------------------------------------------------

func TestASkillIsShownAsText(t *testing.T) {
	p := newCrewPanel(t, testCrew())
	_, list := openPage(t, p, "/agents/skills")
	require.Contains(t, list, "Has a script")
	require.Contains(t, list, "Marlow")
	_, body := openPage(t, p, "/agents/skills/tide-tables")
	require.Contains(t, body, "prosa runner skills allow tide-tables")
	require.NotContains(t, body, "<script>alert(1)")
	require.Contains(t, body, "&lt;script&gt;alert(1)")
	require.Contains(t, body, "Reads tide tables.")
	_, old := openPage(t, p, "/agents/skills/tide-tables?version=1")
	require.Contains(t, old, "Older.")
	require.Contains(t, old, "This is version 1.")
	require.NotContains(t, old, "/tide-tables/edit", "an earlier version is only for reading")
}

func TestWritingASkill(t *testing.T) {
	f := testCrew()
	p := newCrewPanel(t, f)
	rec := postForm(t, p, "/agents/skills/new", url.Values{"name": {"Release Notes"}, "about": {`Writes "notes": all`}, "body": {"Read the log."}}, false)
	require.Equal(t, "/agents/skills/release-notes", rec.Header().Get("Location"))
	require.Equal(t, "owner@example.com", f.stored.AskedBy)
	s, err := boards.CheckSkill(f.stored.Files)
	require.NoError(t, err)
	require.Equal(t, `Writes "notes": all`, s.Description)

	rec = postForm(t, p, "/agents/skills/new", url.Values{"name": {"new"}, "about": {"Makes new things."}, "body": {"Do."}}, false)
	require.Equal(t, "/agents/skills/New", rec.Header().Get("Location"), "its address is not the one of the form")

	f.refuse = connect.NewError(connect.CodeAlreadyExists, errors.New("there is a skill called notes already. Change that one, or use another name"))
	rec = postForm(t, p, "/agents/skills/new", url.Values{"name": {"notes"}, "about": {"Mine too"}, "body": {"My text."}}, false)
	require.Equal(t, http.StatusUnprocessableEntity, rec.Code)
	for _, want := range []string{"There is a skill called notes already.", "Mine too", "My text."} {
		require.Contains(t, rec.Body.String(), want)
	}
}

func TestChangingTheTextOfASkillKeepsTheRest(t *testing.T) {
	f := testCrew()
	p := newCrewPanel(t, f)
	rec := postForm(t, p, "/agents/skills/tide-tables/edit", url.Values{"version": {"2"}, "about": {"Reads tides."}, "body": {"Changed."}}, false)
	require.Equal(t, "/agents/skills/tide-tables", rec.Header().Get("Location"))
	require.EqualValues(t, 2, f.stored.Version)
	require.Equal(t, "---\nname: tide-tables\ndescription: \"Reads tides.\"\nlicense: MIT\n---\n\nChanged.\n", string(f.stored.Files[0].Content))
	require.True(t, proto.Equal(f.skills[0].Files[1], f.stored.Files[1]))

	f.refuse = connect.NewError(connect.CodeAborted, errors.New("somebody changed this skill in the meantime. Look at it again before you save"))
	body := postForm(t, p, "/agents/skills/tide-tables/edit", url.Values{"version": {"1"}, "about": {"Reads tides."}, "body": {"Mine."}}, false).Body.String()
	require.Contains(t, body, "\nMine.</textarea>")
	require.Contains(t, body, "Use it for tides.")
	require.Contains(t, body, `name="version" value="2"`)
}

func TestPuttingASkillBack(t *testing.T) {
	f := testCrew()
	rec := postForm(t, newCrewPanel(t, f), "/agents/skills/tide-tables/back", url.Values{"old": {"1"}, "version": {"2"}}, false)
	require.Equal(t, http.StatusSeeOther, rec.Code)
	require.EqualValues(t, 2, f.stored.Version)
	require.Contains(t, string(f.stored.Files[0].Content), "Older.")
}

// bring sends files as a browser does. Each is a path and its content.
func bring(t *testing.T, p *Panel, path string, csrf bool, files ...[2]string) *httptest.ResponseRecorder {
	t.Helper()
	cookie := cookieFor(t, p, "owner@example.com")
	probe := httptest.NewRequest(http.MethodGet, "/", nil)
	probe.AddCookie(cookie)
	var sent bytes.Buffer
	form := multipart.NewWriter(&sent)
	if csrf {
		require.NoError(t, form.WriteField("csrf", p.csrfFromRequest(probe)))
	}
	require.NoError(t, form.WriteField("version", "2"))
	for _, file := range files {
		part, err := form.CreatePart(textproto.MIMEHeader{"Content-Disposition": {fmt.Sprintf(`form-data; name="files"; filename=%q`, file[0])}})
		require.NoError(t, err)
		_, err = part.Write([]byte(file[1]))
		require.NoError(t, err)
	}
	require.NoError(t, form.Close())
	req := httptest.NewRequest(http.MethodPost, path, &sent)
	req.Header.Set("Content-Type", form.FormDataContentType())
	req.Header.Set("HX-Request", "true")
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	p.mux.ServeHTTP(rec, req)
	return rec
}

func TestBringingAFolder(t *testing.T) {
	const main = "---\nname: tide-tables\ndescription: Reads tides.\n---\n\nRead.\n"
	f := testCrew()
	p := newCrewPanel(t, f)
	require.Equal(t, http.StatusForbidden, bring(t, p, "/agents/skills/new/files", false, [2]string{"a/SKILL.md", main}).Code)
	require.Nil(t, f.stored)

	rec := bring(t, p, "/agents/skills/tide-tables/files", true,
		[2]string{"up/tides/SKILL.md", main}, [2]string{"up/tides/bin/read", "#!/bin/sh\n"}, [2]string{"up/tides/ref/SKILL.md", "deeper"},
		[2]string{"up/tides/.git/config", "x"}, [2]string{"up/notes.txt", "beside it"})
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	require.Equal(t, "/agents/skills/tide-tables", rec.Header().Get("HX-Redirect"))
	var paths []string
	for _, file := range f.stored.Files {
		paths = append(paths, file.Path)
		require.Equal(t, file.Path == "bin/read", file.Executable, file.Path)
	}
	slices.Sort(paths)
	require.Equal(t, []string{"SKILL.md", "bin/read", "ref/SKILL.md"}, paths)

	rec = bring(t, p, "/agents/skills/new/files", true, [2]string{"tides.md", main})
	require.Equal(t, http.StatusNoContent, rec.Code, "one text alone is the skill")
	require.Equal(t, "SKILL.md", f.stored.Files[0].Path)

	f.stored = nil
	other := strings.Replace(main, "tide-tables", "moon-tables", 1)
	for name, c := range map[string]struct {
		want  string
		files [][2]string
	}{
		"nothing":      {"Choose a folder first.", nil},
		"no main file": {"A skill needs a file SKILL.md in its folder.", [][2]string{{"a/x.txt", "x"}, {"a/y.txt", "y"}}},
		"two skills":   {"There are several skills in this folder.", [][2]string{{"up/a/SKILL.md", main}, {"up/b/SKILL.md", other}}},
		"another one":  {"This folder has the skill moon-tables", [][2]string{{"a/SKILL.md", other}}},
		"over 1 MB":    {"A skill has up to 1 MB.", [][2]string{{"a/SKILL.md", main}, {"a/x", strings.Repeat("x", 1<<20)}}},
		"far over it":  {"This is more than a skill can hold.", [][2]string{{"a/SKILL.md", main}, {"a/x", strings.Repeat("x", mostUpload)}}},
		"a way out":    {"A skill cannot have a file called", [][2]string{{"a/SKILL.md", main}, {"a/../../x", "x"}}},
	} {
		rec := bring(t, p, "/agents/skills/tide-tables/files", true, c.files...)
		require.Equal(t, http.StatusConflict, rec.Code, name)
		require.Contains(t, rec.Body.String(), c.want, name)
	}
	require.Nil(t, f.stored)
}
