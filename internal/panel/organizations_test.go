package panel

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
	"github.com/c3-oss/prosa/internal/i18n"
	"github.com/c3-oss/prosa/internal/panel/session"
)

// people is a server with an organization of ana, its owner, and bia and caio,
// who are members. Bia reads Caio until told otherwise. Ana has a second one. Dora
// is in neither.
type people struct {
	prosav1connect.UnimplementedOrganizationsServiceHandler
	prosav1connect.UnimplementedAuthServiceHandler

	mu       sync.Mutex
	readers  []string // of caio, in the organization that invites him
	answered bool
	down     bool
	homeless bool // caio is in no organization yet
	apart    bool // bia no longer reads caio
	figures  bool // bia sees only the figures of caio
	refuse   connect.Code
	refusal  *prosav1.Refusal // what a refusal says, apart from its values
	changes  []proto.Message
	approved []string
	news     []*prosav1.NewViewer // of bia
	until    int64
}

func (s *people) set(change func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	change()
}

func (s *people) Me(_ context.Context, req *connect.Request[prosav1.OrganizationsServiceMeRequest]) (*connect.Response[prosav1.OrganizationsServiceMeResponse], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.down {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("down"))
	}
	name, _, _ := strings.Cut(req.Header().Get("Prosa-Email"), "@")
	acme := &prosav1.Organization{Id: "acme", Name: "Acme", Role: "member", People: 3, Shared: true}
	other := &prosav1.Organization{Id: "other", Name: "Other", Role: "owner", People: 1}
	me := &prosav1.OrganizationsServiceMeResponse{Person: &prosav1.Person{Id: name, Name: name, Role: "member"}, Organization: acme, Organizations: []*prosav1.Organization{acme}, Stamp: name}
	switch name {
	case "ana":
		acme.Role, me.Person.Role = "owner", "owner"
		me.Organizations = append(me.Organizations, other)
		if req.Header().Get("Prosa-Organization") == "other" {
			me.Organization = other
		}
	case "bia":
		me.NewViewers, me.NewViewersUntil = s.news, s.until
		if !s.apart {
			me.Stamp = "bia reads caio"
			me.People = []*prosav1.Person{{Id: "caio", Name: "caio", Level: "sessions"}}
			if s.figures {
				me.Stamp, me.People[0].Level = "bia sees figures", "figures"
			}
		}
	case "caio":
		if s.homeless {
			me.Organization, me.Organizations = nil, nil
		}
		me.Invitations = []*prosav1.Invitation{{Id: "i", OrganizationName: "Other", InvitedBy: "ana", Email: "caio@work.example", Role: "member", Readers: s.readers, Terms: "terms" + strings.Join(s.readers, "")}}
	default:
		return nil, connect.NewError(connect.CodeUnauthenticated, errors.New("no access"))
	}
	return connect.NewResponse(me), nil
}

func (s *people) SignIn(_ context.Context, req *connect.Request[prosav1.OrganizationsServiceSignInRequest]) (*connect.Response[prosav1.OrganizationsServiceSignInResponse], error) {
	out := &prosav1.OrganizationsServiceSignInResponse{}
	if known := []string{"ana@example.com", "bia@example.com", "caio@example.com"}; slices.Contains(known, req.Msg.Emails[0]) {
		out.Email = req.Msg.Emails[0]
	}
	return connect.NewResponse(out), nil
}

func (s *people) Get(ctx context.Context, req *connect.Request[prosav1.OrganizationsServiceGetRequest]) (*connect.Response[prosav1.OrganizationsServiceGetResponse], error) {
	r := connect.NewRequest(&prosav1.OrganizationsServiceMeRequest{})
	for k, v := range req.Header() {
		r.Header()[k] = v
	}
	me, err := s.Me(ctx, r)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&prosav1.OrganizationsServiceGetResponse{
		Organization: me.Msg.Organization,
		People: []*prosav1.Person{
			{Id: "ana", Name: "ana", Role: "owner", Version: "ana-now"},
			{Id: "bia", Name: "bia", Role: "member", TeamIds: []string{"orders"}, Version: "bia-now"},
			{Id: "caio", Name: "caio", Role: "member", Version: "caio-now"},
			{Id: "leo", Name: "leo", Role: "member", TeamIds: []string{"orders"}, Sessions: 2, LeftAt: timestamppb.Now(), Version: "leo-gone"},
		},
		OwnSessions: 5, PrivateSessions: 3, Audience: "audience-now",
		Teams:  []*prosav1.Team{{Id: "orders", Name: "Orders", PersonIds: []string{"bia"}, Version: "orders-now"}, {Id: "docs", Name: "Docs", Version: "docs-now"}},
		Access: []*prosav1.Access{{ViewerTeam: "docs", SeenTeam: "orders", Level: "sessions"}},
	}), nil
}

func (s *people) changed(m proto.Message) error {
	s.set(func() { s.changes = append(s.changes, m) })
	if s.refuse != 0 {
		err := connect.NewError(s.refuse, errors.New("refused by the server"))
		if s.refusal != nil {
			detail, _ := connect.NewErrorDetail(s.refusal)
			err.AddDetail(detail)
		}
		return err
	}
	return nil
}

func (s *people) Invite(_ context.Context, req *connect.Request[prosav1.OrganizationsServiceInviteRequest]) (*connect.Response[prosav1.OrganizationsServiceInviteResponse], error) {
	return connect.NewResponse(&prosav1.OrganizationsServiceInviteResponse{}), s.changed(req.Msg)
}

func (s *people) Create(_ context.Context, req *connect.Request[prosav1.OrganizationsServiceCreateRequest]) (*connect.Response[prosav1.OrganizationsServiceCreateResponse], error) {
	return connect.NewResponse(&prosav1.OrganizationsServiceCreateResponse{}), s.changed(req.Msg)
}

func (s *people) ListAccounts(context.Context, *connect.Request[prosav1.OrganizationsServiceListAccountsRequest]) (*connect.Response[prosav1.OrganizationsServiceListAccountsResponse], error) {
	return connect.NewResponse(&prosav1.OrganizationsServiceListAccountsResponse{Accounts: []*prosav1.Account{
		{Email: "ana@example.com", Name: "ana", Places: []*prosav1.AccountPlace{{OrganizationId: "acme", Organization: "Acme", Role: "owner", People: 3}}},
		{Email: "new@example.com", Name: "new", Places: []*prosav1.AccountPlace{{OrganizationId: "acme", Organization: "Acme", Role: "member", Invited: true}}},
	}}), nil
}

func (s *people) UpdatePerson(_ context.Context, req *connect.Request[prosav1.OrganizationsServiceUpdatePersonRequest]) (*connect.Response[prosav1.OrganizationsServiceUpdatePersonResponse], error) {
	return connect.NewResponse(&prosav1.OrganizationsServiceUpdatePersonResponse{}), s.changed(req.Msg)
}

func (s *people) SaveTeam(_ context.Context, req *connect.Request[prosav1.OrganizationsServiceSaveTeamRequest]) (*connect.Response[prosav1.OrganizationsServiceSaveTeamResponse], error) {
	return connect.NewResponse(&prosav1.OrganizationsServiceSaveTeamResponse{}), s.changed(req.Msg)
}

func (s *people) PutAwayNewViewers(_ context.Context, req *connect.Request[prosav1.OrganizationsServicePutAwayNewViewersRequest]) (*connect.Response[prosav1.OrganizationsServicePutAwayNewViewersResponse], error) {
	s.set(func() { s.news = nil })
	return connect.NewResponse(&prosav1.OrganizationsServicePutAwayNewViewersResponse{}), s.changed(req.Msg)
}

func (s *people) SetAccess(_ context.Context, req *connect.Request[prosav1.OrganizationsServiceSetAccessRequest]) (*connect.Response[prosav1.OrganizationsServiceSetAccessResponse], error) {
	return connect.NewResponse(&prosav1.OrganizationsServiceSetAccessResponse{}), s.changed(req.Msg)
}

func (s *people) GetLoginRequest(context.Context, *connect.Request[prosav1.GetLoginRequestRequest]) (*connect.Response[prosav1.GetLoginRequestResponse], error) {
	return connect.NewResponse(&prosav1.GetLoginRequestResponse{Hostname: "laptop", State: "PENDING"}), nil
}

func (s *people) ApproveLogin(_ context.Context, req *connect.Request[prosav1.ApproveLoginRequest]) (*connect.Response[prosav1.ApproveLoginResponse], error) {
	s.set(func() { s.approved = append(s.approved, req.Header().Get("Prosa-Organization")) })
	return connect.NewResponse(&prosav1.ApproveLoginResponse{Code: "code", RedirectUri: "http://127.0.0.1:9/callback"}), nil
}

func (s *people) list(name string, asked []string) []*prosav1.Session {
	seen := []string{name}
	s.mu.Lock()
	if name == "bia" && !s.apart {
		seen = append(seen, "caio")
	}
	s.mu.Unlock()
	var out []*prosav1.Session
	for _, who := range seen {
		if len(asked) == 0 || slices.Contains(asked, who) {
			now := timestamppb.New(time.Now().Add(-time.Hour))
			one := &prosav1.Session{Id: "id-" + who, Agent: "codex", PersonId: who, FirstPrompt: "secret of " + who, ProjectPath: "/" + who, StartedAt: now, LastActivityAt: now}
			if s.figures && who != name {
				one.FirstPrompt, one.ProjectPath, one.FiguresOnly = "", "", true
			}
			out = append(out, one)
		}
	}
	return out
}

func (s *people) AnswerInvitation(_ context.Context, req *connect.Request[prosav1.OrganizationsServiceAnswerInvitationRequest]) (*connect.Response[prosav1.OrganizationsServiceAnswerInvitationResponse], error) {
	if req.Msg.Terms != "terms"+strings.Join(s.readers, "") {
		return nil, connect.NewError(connect.CodeAborted, errors.New("this has just changed"))
	}
	s.set(func() { s.answered = true })
	return connect.NewResponse(&prosav1.OrganizationsServiceAnswerInvitationResponse{OrganizationId: "other"}), nil
}

// session answers for one of ana in her second organization, which started one in
// the first.
func (s *people) session(_ context.Context, req *connect.Request[prosav1.GetRequest]) (*connect.Response[prosav1.GetResponse], error) {
	home := map[string]string{"top": "other", "below": "acme", "one": "acme", "two": "acme", "under": "acme"}[req.Msg.Id]
	if home == "" || req.Header().Get("Prosa-Organization") != home || req.Header().Get("Prosa-Email") != "ana@example.com" {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("no session"))
	}
	now := timestamppb.New(time.Now().Add(-time.Hour))
	one := &prosav1.Session{Id: req.Msg.Id, Agent: "codex", PersonId: "ana", StartedAt: now, LastActivityAt: now, Private: true}
	one.ParentSessionId = map[string]string{"below": "top", "one": "two", "two": "one", "under": "one"}[one.Id]
	return connect.NewResponse(&prosav1.GetResponse{Session: one, ParentHere: one.Id != "top" && one.Id != "below", BeginsFamily: one.Id != "under"}), nil
}

// newPeople is a panel in front of people, and a browser for each of them.
func newPeople(t *testing.T) (*people, *Panel) {
	t.Helper()
	s := &people{}
	mux := http.NewServeMux()
	mux.Handle(prosav1connect.NewOrganizationsServiceHandler(s))
	mux.Handle(prosav1connect.NewAuthServiceHandler(s))
	mux.HandleFunc(prosav1connect.SessionsServiceListProcedure, connect.NewUnaryHandler(prosav1connect.SessionsServiceListProcedure,
		func(_ context.Context, req *connect.Request[prosav1.ListRequest]) (*connect.Response[prosav1.ListResponse], error) {
			name, _, _ := strings.Cut(req.Header().Get("Prosa-Email"), "@")
			list := s.list(name, req.Msg.People)
			if req.Msg.Query != "" {
				list = nil
			}
			return connect.NewResponse(&prosav1.ListResponse{Sessions: list, TotalCount: int64(len(list))}), nil
		}).ServeHTTP)
	mux.HandleFunc(prosav1connect.SessionsServiceGetProcedure, connect.NewUnaryHandler(prosav1connect.SessionsServiceGetProcedure, s.session).ServeHTTP)
	mux.HandleFunc(prosav1connect.SessionsServiceGetRawProcedure, connect.NewUnaryHandler(prosav1connect.SessionsServiceGetRawProcedure,
		func(context.Context, *connect.Request[prosav1.GetRawRequest]) (*connect.Response[prosav1.GetRawResponse], error) {
			return connect.NewResponse(&prosav1.GetRawResponse{Eof: true}), nil
		}).ServeHTTP)
	mux.HandleFunc(prosav1connect.SessionsServiceSetPrivateProcedure, connect.NewUnaryHandler(prosav1connect.SessionsServiceSetPrivateProcedure,
		func(_ context.Context, req *connect.Request[prosav1.SetPrivateRequest]) (*connect.Response[prosav1.SetPrivateResponse], error) {
			if req.Msg.Audience != "audience-now" {
				return nil, connect.NewError(connect.CodeAborted, errors.New("look again"))
			}
			if req.Msg.Id == "" {
				return connect.NewResponse(&prosav1.SetPrivateResponse{Changed: 1, Kept: 2}), nil
			}
			return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("share that one"))
		}).ServeHTTP)
	mux.HandleFunc(prosav1connect.AnalyticsServiceGetReportProcedure, connect.NewUnaryHandler(prosav1connect.AnalyticsServiceGetReportProcedure,
		func(context.Context, *connect.Request[prosav1.GetReportRequest]) (*connect.Response[prosav1.GetReportResponse], error) {
			return connect.NewResponse(&prosav1.GetReportResponse{}), nil
		}).ServeHTTP)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	p, err := New(Config{
		ServerURL: server.URL, AdminToken: "secret", CookieKey: strings.Repeat("0123456789abcdef", 4), OwnerEmails: []string{"ana@example.com"},
		ListenAddr: ":0", PublicBaseURL: "http://panel.test", DevLoginEmail: "ana@example.com",
	})
	require.NoError(t, err)
	return s, p
}

func cookieIn(t *testing.T, p *Panel, name, organization string) *http.Cookie {
	t.Helper()
	rec := httptest.NewRecorder()
	require.NoError(t, p.cookie.Issue(rec, name+"@example.com", organization))
	return sessionCookie(t, rec)
}

func sessionCookie(t *testing.T, rec *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, c := range rec.Result().Cookies() {
		if c.Name == session.CookieName {
			return c
		}
	}
	t.Fatal("no session cookie")
	return nil
}

func visit(p *Panel, c *http.Cookie, path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.AddCookie(c)
	rec := httptest.NewRecorder()
	p.mux.ServeHTTP(rec, req)
	return rec
}

func submit(p *Panel, c *http.Cookie, path string, form url.Values) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(c)
	rec := httptest.NewRecorder()
	p.mux.ServeHTTP(rec, req)
	return rec
}

func (p *Panel) tokenOf(c *http.Cookie) string {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.AddCookie(c)
	return p.csrfFromRequest(req)
}

// What the panel remembers of one person is not what it shows to the next.
func TestNobodySeesTheMemoryOfAnother(t *testing.T) {
	t.Parallel()
	s, p := newPeople(t)
	bia, caio, ana := cookieIn(t, p, "bia", "acme"), cookieIn(t, p, "caio", "acme"), cookieIn(t, p, "ana", "acme")
	secrets := func(c *http.Cookie, path string) string {
		rec := visit(p, c, path)
		require.Equal(t, http.StatusOK, rec.Code, path)
		found := regexp.MustCompile(`secret of (\w+)`).FindAllStringSubmatch(rec.Body.String(), -1)
		var names []string
		for _, f := range found {
			names = append(names, f[1])
		}
		slices.Sort(names)
		return strings.Join(slices.Compact(names), " ")
	}
	for range 2 {
		require.Equal(t, "caio", secrets(caio, "/sessions"))
		require.Equal(t, "bia", secrets(bia, "/sessions"), "her own, until she asks for others")
		require.Equal(t, "bia caio", secrets(bia, "/sessions?who=everyone"))
		require.Equal(t, "caio", secrets(bia, "/sessions?who=caio"))
		require.Equal(t, "ana", secrets(ana, "/sessions?who=everyone"))
		require.Empty(t, secrets(ana, "/sessions?who=caio"), "not someone she sees")
		require.Empty(t, secrets(caio, "/sessions?who=nobody"), "an unknown person is not everyone")
	}

	s.set(func() { s.apart = true })
	require.Equal(t, "bia", secrets(bia, "/sessions?who=everyone"), "at once")
	require.Empty(t, secrets(bia, "/sessions?who=caio"))
	s.set(func() { s.apart = false })
	require.Equal(t, "bia caio", secrets(bia, "/sessions?who=everyone"))

	// While the server does not say who may see what, memory is not an answer.
	alone := cookieIn(t, p, "ana", "other")
	require.Equal(t, "ana", secrets(alone, "/sessions"))
	s.set(func() { s.down = true })
	for _, c := range []*http.Cookie{bia, caio} { // even their own: someone may have removed them
		rec := visit(p, c, "/sessions")
		require.GreaterOrEqual(t, rec.Code, 500)
		require.NotContains(t, rec.Body.String(), "secret of")
	}
	require.Equal(t, "ana", secrets(alone, "/sessions"), "nobody can remove who is alone")
}

// An invitation is said in the bar, for someone who already has a place here.
func TestInvitationShowsInTheBar(t *testing.T) {
	t.Parallel()
	_, p := newPeople(t)
	require.Contains(t, visit(p, cookieIn(t, p, "caio", "acme"), "/sessions").Body.String(), "Organization: Acme, 1 invitation")
	require.Contains(t, visit(p, cookieIn(t, p, "caio", "acme"), "/sessions").Body.String(), "Invitation to Other")
	require.NotContains(t, visit(p, cookieIn(t, p, "ana", "acme"), "/sessions").Body.String(), "nvitation")
	require.Contains(t, visit(p, cookieIn(t, p, "caio", "acme"), "/join").Body.String(), "invited caio@work.example as")
}

// Nobody joins on what the page said before the rules changed.
func TestJoiningIsWithWhatWasRead(t *testing.T) {
	t.Parallel()
	s, p := newPeople(t)
	caio := cookieIn(t, p, "caio", "acme")
	answer := func() *httptest.ResponseRecorder {
		terms := regexp.MustCompile(`name="terms" value="(\w+)"`).FindStringSubmatch(visit(p, caio, "/join").Body.String())
		require.Len(t, terms, 2)
		if !s.answered && len(s.readers) == 0 {
			s.set(func() { s.readers = []string{"dora"} })
		}
		return submit(p, caio, "/join/answer", url.Values{"csrf": {p.tokenOf(caio)}, "id": {"i"}, "answer": {"yes"}, "terms": {terms[1]}})
	}
	rec := answer()
	require.Equal(t, http.StatusUnprocessableEntity, rec.Code)
	require.Contains(t, rec.Body.String(), "has just changed")
	require.Contains(t, rec.Body.String(), "dora")
	require.False(t, s.answered)
	require.Equal(t, http.StatusSeeOther, answer().Code)
	require.True(t, s.answered)
}

// A form belongs to the organization of the page it was on.
func TestSwitchingOrganization(t *testing.T) {
	t.Parallel()
	_, p := newPeople(t)
	ana := cookieIn(t, p, "ana", "acme")
	old := p.tokenOf(ana)
	rec := submit(p, ana, "/organization", url.Values{"csrf": {old}, "organization": {"nowhere"}})
	require.Equal(t, http.StatusNotFound, rec.Code)
	rec = submit(p, ana, "/organization", url.Values{"csrf": {old}, "organization": {"other"}})
	require.Equal(t, http.StatusSeeOther, rec.Code)
	there := sessionCookie(t, rec)
	require.NotEqual(t, old, p.tokenOf(there))
	require.NotContains(t, visit(p, there, "/people").Body.String(), "caio")

	rec = submit(p, there, "/people/remove", url.Values{"csrf": {old}, "id": {"caio"}})
	require.Equal(t, http.StatusForbidden, rec.Code)
	require.Contains(t, rec.Body.String(), "out of date")

	bia := cookieIn(t, p, "bia", "acme")
	rec = submit(p, bia, "/organization", url.Values{"csrf": {p.tokenOf(bia)}, "organization": {"other"}})
	require.Equal(t, http.StatusNotFound, rec.Code)
}

// A device goes where its person said, or nowhere.
func TestDeviceGoesToTheChosenOrganization(t *testing.T) {
	t.Parallel()
	s, p := newPeople(t)
	for _, one := range []struct{ name, organization, approved string }{
		{"ana", "other", "other"},
		{"ana", "acme", "acme"},
		{"bia", "other", ""},
	} {
		s.set(func() { s.approved = nil })
		c := cookieIn(t, p, one.name, "acme")
		rec := submit(p, c, "/cli/authorize/approve", url.Values{"csrf": {p.tokenOf(c)}, "request_id": {"r"}, "organization": {one.organization}})
		require.Equal(t, one.approved, strings.Join(s.approved, ","), one.name)
		if one.approved == "" {
			require.Contains(t, rec.Header().Get("Location"), "approve_error")
		}
	}
}

// The browser may be signed in as someone else who uses the computer.
func TestApprovalSaysWhoIsSignedIn(t *testing.T) {
	t.Parallel()
	_, p := newPeople(t)
	bia := cookieIn(t, p, "bia", "acme")
	page := visit(p, bia, "/cli/authorize?request_id=r").Body.String()
	require.Contains(t, page, "bia, bia@example.com")
	require.Contains(t, page, "<dt>Its sessions go to</dt><dd>Acme</dd>")
	require.Contains(t, page, `name="next" value="/cli/authorize?request_id=r"`)
	rec := submit(p, bia, "/logout", url.Values{"csrf": {p.tokenOf(bia)}, "next": {"/cli/authorize?request_id=r"}})
	require.Equal(t, "/login?next=%2Fcli%2Fauthorize%3Frequest_id%3Dr", rec.Header().Get("Location"))
	rec = submit(p, bia, "/logout", url.Values{"csrf": {p.tokenOf(bia)}, "next": {"//evil.example"}})
	require.Equal(t, "/login", rec.Header().Get("Location"))
}

// A session of theirs in the other organization is one press away, and nobody else
// is told that it exists.
func TestSessionInTheOtherOrganization(t *testing.T) {
	t.Parallel()
	_, p := newPeople(t)
	ana := cookieIn(t, p, "ana", "acme")
	page := visit(p, ana, "/sessions?session=top").Body.String()
	require.Contains(t, page, "is in Other, your other organization")
	require.Contains(t, page, `name="next" value="/sessions?session=top"`)
	rec := submit(p, ana, "/organization", url.Values{"csrf": {p.tokenOf(ana)}, "organization": {"other"}, "next": {"/sessions?session=top"}})
	require.Equal(t, "/sessions?session=top", rec.Header().Get("Location"))
	rec = submit(p, ana, "/organization", url.Values{"csrf": {p.tokenOf(ana)}, "organization": {"other"}, "next": {"//evil.example"}})
	require.Equal(t, "/", rec.Header().Get("Location"))
	for _, name := range []string{"bia", "ana"} {
		id := map[string]string{"bia": "top", "ana": "nowhere"}[name]
		page = visit(p, cookieIn(t, p, name, "acme"), "/sessions?session="+id).Body.String()
		require.Contains(t, page, "was not found")
		require.NotContains(t, page, "Go to Other</button></form></div>")
	}

	// One that it started here says who reads it, and why it cannot be shared.
	require.Contains(t, visit(p, ana, "/sessions?session=below").Body.String(), "see this session.")
	rec = submit(p, ana, "/private", url.Values{"csrf": {p.tokenOf(ana)}, "id": {"below"}, "private": {"no"}, "audience": {"audience-now"}})
	require.Contains(t, rec.Body.String(), "It is in Other. Share it there first.")
}

// Where only figures show, a page does not say that there is nothing.
func TestWhatIsNotKnownIsNotNothing(t *testing.T) {
	t.Parallel()
	s, p := newPeople(t)
	bia := cookieIn(t, p, "bia", "acme")
	none := regexp.MustCompile(`No session mentions|No tool calls in this window|No special sessions in this window|Nothing flagged in this window|No tool calls recorded`)
	pages := []string{"/insights?who=", "/insights/issues?who=", "/insights/tools?who=", "/sessions?q=boom&who="}
	for _, path := range pages {
		require.Regexp(t, none, visit(p, bia, path+"caio").Body.String(), path+", when she reads his")
	}
	s.set(func() { s.figures = true })
	for _, path := range pages {
		for _, who := range []string{"caio", "everyone"} {
			page := visit(p, bia, path+who)
			require.Equal(t, http.StatusOK, page.Code)
			require.NotRegexp(t, none, page.Body.String(), path+who)
		}
	}
	require.Contains(t, visit(p, bia, "/insights/issues?who=caio").Body.String(), "You see only figures here, and those do not say")
	require.Contains(t, visit(p, bia, "/insights/issues?who=everyone").Body.String(), "No session that you can read mentions an error")
	require.Contains(t, visit(p, bia, "/sessions?kind=goal&who=caio").Body.String(), "Figures do not say the kind")
	require.Contains(t, visit(p, bia, "/insights/issues").Body.String(), "No session mentions an error", "of herself she knows all")
}

// A refused form keeps what was chosen, so that sending it again does the same.
// When someone else was faster it shows what they made of it.
func TestRefusedFormKeepsItsChoices(t *testing.T) {
	t.Parallel()
	s, p := newPeople(t)
	ana := cookieIn(t, p, "ana", "acme")
	send := func(path string, form url.Values) string {
		form.Set("csrf", p.tokenOf(ana))
		rec := submit(p, ana, path, form)
		require.Equal(t, http.StatusUnprocessableEntity, rec.Code)
		require.Contains(t, rec.Body.String(), "refused by the server")
		return rec.Body.String()
	}
	checked := func(page, name, value string) bool {
		return regexp.MustCompile(`name="` + name + `" value="` + value + `" checked`).MatchString(page)
	}
	s.refuse = connect.CodeAlreadyExists
	page := send("/people/invite", url.Values{"from": {"/people"}, "email": {"x@example.com"}, "role": {"admin"}, "team": {"docs docs-then"}})
	require.Contains(t, page, `value="x@example.com"`)
	invite, rest, _ := strings.Cut(page, `<ul class="people">`)
	require.True(t, checked(invite, "role", "admin"))
	require.True(t, checked(invite, "team", "docs docs-then"), "as it was when they chose it")
	require.False(t, checked(rest, "team", "docs docs-now"), "only in the form that was sent")

	page = send("/people/team", url.Values{"from": {"/people/access"}, "name": {"Pay"}, "person": {"caio"}, "level": {"sessions"}})
	_, page, _ = strings.Cut(page, "New team")
	require.Contains(t, page, `value="Pay"`)
	require.True(t, checked(page, "person", "caio"))
	require.True(t, checked(page, "level", "sessions"))

	person := url.Values{"from": {"/people"}, "id": {"bia"}, "role": {"admin"}, "team": {"docs docs-now"}, "version": {"bia-then"}}
	page = send("/people/update", person)
	require.Contains(t, page, `<details class="person-change" open>`)
	require.Contains(t, page, `value="bia-then"`)
	require.True(t, checked(page, "team", "docs docs-now"))

	s.refuse = connect.CodeAborted
	page = send("/people/update", person)
	require.Contains(t, page, `<details class="person-change" open>`)
	require.Contains(t, page, `value="bia-now"`)
	require.True(t, checked(page, "team", "orders orders-now"), "as it is now")
	require.False(t, checked(page, "team", "docs docs-now"))
	page = send("/people/rule", url.Values{"from": {"/people/access"}, "viewer": {"docs"}, "seen": {"orders"}, "level": {""}, "before": {"sessions"}})
	require.Contains(t, page, `<b>Docs</b> can see the <b>sessions</b> of <b>Orders</b></span>`)
	last := s.changes[len(s.changes)-1].(*prosav1.OrganizationsServiceSetAccessRequest)
	require.Equal(t, "sessions", last.GetBefore())

	// A team goes with the version that the page showed.
	send("/people/invite", url.Values{"from": {"/people"}, "email": {"x@example.com"}, "team": {"docs docs-then"}})
	invited := s.changes[len(s.changes)-1].(*prosav1.OrganizationsServiceInviteRequest)
	require.Equal(t, []string{"docs"}, invited.TeamIds)
	require.Equal(t, "docs-then", invited.TeamVersions["docs"])
}

// What changes someone or a team, or shares, goes with what the page was drawn
// from.
func TestFormsSayWhatTheyWereDrawnFrom(t *testing.T) {
	t.Parallel()
	_, p := newPeople(t)
	ana := cookieIn(t, p, "ana", "acme")
	count := map[string]int{}
	for _, path := range []string{"/people", "/people/access", "/people/you"} {
		for _, form := range regexp.MustCompile(`(?s)<form.*?</form>`).FindAllString(visit(p, ana, path).Body.String(), -1) {
			action := regexp.MustCompile(`action="([^"]*)"`).FindStringSubmatch(form)[1]
			id := regexp.MustCompile(`name="id" value="([^"]*)"`).FindStringSubmatch(form)
			switch {
			case strings.HasPrefix(action, "/people/") && id != nil:
				require.Regexp(t, `name="version" value="`+id[1]+`-(now|gone)"`, form, action)
			case strings.Contains(form, `name="private" value="no"`):
				require.Contains(t, form, `name="audience" value="audience-now"`)
			case strings.Contains(form, `name="seen" value=`):
				require.Contains(t, form, `name="before" value="sessions"`)
				require.Contains(t, form, `name="viewer" value="docs docs-now"`)
				require.Contains(t, form, `name="seen" value="orders orders-now"`)
			}
			count[action]++
		}
	}
	require.Equal(t, 3, count["/people/update"])
	require.Equal(t, 2, count["/people/remove"])
	require.Equal(t, 1, count["/people/delete-sessions"])
	require.Equal(t, 2, count["/people/team/delete"])
	require.Equal(t, 2, count["/people/keep"])
}

func TestSharingAgain(t *testing.T) {
	t.Parallel()
	_, p := newPeople(t)
	ana := cookieIn(t, p, "ana", "acme")
	form := url.Values{"csrf": {p.tokenOf(ana)}, "from": {"/people/you"}, "private": {"no"}, "audience": {"audience-then"}}
	require.Contains(t, submit(p, ana, "/people/keep", form).Body.String(), "look again")
	form.Set("id", "below")
	require.Contains(t, submit(p, ana, "/private", form).Body.String(), "look again")

	form.Set("audience", "audience-now")
	form.Del("id")
	done := submit(p, ana, "/people/keep", form)
	require.Equal(t, http.StatusSeeOther, done.Code)
	page := visit(p, ana, done.Header().Get("Location")).Body.String()
	require.Contains(t, page, "Done, except for 2 sessions.")
	require.Contains(t, visit(p, ana, "/sessions?session=below").Body.String(), "nobody else reads it for now")
}

// The sessions of someone who left are still seen through their team.
func TestATeamNamesWhoLeft(t *testing.T) {
	t.Parallel()
	_, p := newPeople(t)
	page := visit(p, cookieIn(t, p, "ana", "acme"), "/people/access").Body.String()
	require.Contains(t, page, "Includes people who left: leo")
	require.Contains(t, page, "Left, with their sessions still here: leo")
}

// A computer may be logged in for someone else. Setup alone would keep that.
func TestConnectingLogsIn(t *testing.T) {
	t.Parallel()
	require.NotContains(t, (&viewer{OnlyPerson: true, All: make([]*prosav1.Organization, 1)}).setup("x"), "prosa login")
	require.Contains(t, (&viewer{OnlyPerson: true, All: make([]*prosav1.Organization, 2)}).setup("x"), "prosa login --server x")
	require.Contains(t, (&viewer{Founder: true, All: make([]*prosav1.Organization, 1)}).setup("x"), "prosa login --server x")
}

// Each of two sessions that name each other can be kept to oneself. What they
// started follows them.
func TestOnlyYouInALoop(t *testing.T) {
	t.Parallel()
	_, p := newPeople(t)
	ana := cookieIn(t, p, "ana", "acme")
	for id, own := range map[string]bool{"one": true, "two": true, "below": true, "under": false} {
		require.Equal(t, own, strings.Contains(visit(p, ana, "/sessions?session="+id).Body.String(), `action="/private"`), id)
	}
}

// Whoever chooses between two organizations with one name can tell which is which.
func TestOneNameForTwoOrganizations(t *testing.T) {
	t.Parallel()
	called := func(all ...*prosav1.Organization) (out []string) {
		for _, o := range all {
			out = append(out, (&viewer{All: all}).nameOf(i18n.English, o))
		}
		return out
	}
	a := &prosav1.Organization{Id: "a", Name: "Engineering", Owner: "ana@example.com"}
	b := &prosav1.Organization{Id: "b", Name: "engineering", Owner: "bia@example.com"}
	c := &prosav1.Organization{Id: "c", Name: "Engineering", Owner: "ana@example.com"}
	other := &prosav1.Organization{Id: "d", Name: "Other", Owner: "ana@example.com"}
	require.Equal(t, []string{"Engineering", "Other"}, called(a, other))
	posing := &prosav1.Organization{Id: "e", Name: "Engineering (ana@example.com)", Owner: "eve@example.com"}
	require.Equal(t, []string{"Engineering (ana@example.com)", "engineering (bia@example.com)", "Engineering (ana@example.com) (eve@example.com)"}, called(a, b, posing))
	require.Equal(t, []string{"Engineering (ana@example.com)", "engineering (bia@example.com)", "Other"}, called(a, b, other))
	require.Equal(t, []string{"Engineering (ana@example.com) (1)", "engineering (bia@example.com)", "Engineering (ana@example.com) (2)"}, called(a, b, c))
}

// Someone new who came to approve a computer gets back to it after they join.
func TestJoiningGoesOn(t *testing.T) {
	t.Parallel()
	s, p := newPeople(t)
	s.set(func() { s.homeless = true })
	const approval = "/cli/authorize?request_id=r"
	caio := cookieIn(t, p, "caio", "")
	rec := visit(p, caio, approval)
	require.Equal(t, "/join?next=%2Fcli%2Fauthorize%3Frequest_id%3Dr", rec.Header().Get("Location"))
	require.Contains(t, visit(p, caio, rec.Header().Get("Location")).Body.String(), `name="next" value="`+approval+`"`)
	require.Equal(t, "/join", visit(p, caio, "/").Header().Get("Location"))
	require.Contains(t, visit(p, caio, "/login?switch=1").Body.String(), `value="new@example.com "`, "the development login says that they are not in it yet")
	yes := url.Values{"csrf": {p.tokenOf(caio)}, "id": {"i"}, "answer": {"yes"}, "terms": {"terms"}, "next": {approval}}
	require.Equal(t, approval, submit(p, caio, "/join/answer", yes).Header().Get("Location"))
	yes.Set("next", "//evil.example")
	require.Contains(t, submit(p, caio, "/join/answer", yes).Header().Get("Location"), "/people/you")
}

// A name that is refused can be typed again where it was.
func TestStartingAgainWhereItWas(t *testing.T) {
	t.Parallel()
	s, p := newPeople(t)
	s.set(func() { s.refuse = connect.CodeInvalidArgument })
	ana := cookieIn(t, p, "ana", "other") // alone there
	for from, shows := range map[string]string{"/people": "Invite someone", "": "Reset"} {
		page := submit(p, ana, "/organization/start", url.Values{"csrf": {p.tokenOf(ana)}, "from": {from}, "name": {" x "}}).Body.String()
		require.Contains(t, page, "refused by the server")
		require.Contains(t, page, shows)
		if from != "" {
			require.Contains(t, page, `name="name" value=" x "`)
		}
	}
}

// Settings has what the server would let someone do, also when others have left.
func TestWhatSettingsOffers(t *testing.T) {
	t.Parallel()
	l := i18n.English
	one := func(role string, all int, o *prosav1.Organization) *organizationView {
		o.Id = "a"
		return organizationSetting(l, &viewer{Person: &prosav1.Person{Role: role}, Organization: o, All: make([]*prosav1.Organization, all)})
	}
	require.True(t, one("owner", 2, &prosav1.Organization{Name: "A", People: 1, Shared: true}).CanDelete, "others were here")
	require.False(t, one("owner", 2, &prosav1.Organization{Name: "A", People: 2, Shared: true}).CanDelete)
	require.False(t, one("owner", 1, &prosav1.Organization{Name: "A", People: 1}).CanDelete)
	require.False(t, one("admin", 2, &prosav1.Organization{Name: "A", People: 1}).CanDelete)
	require.False(t, one("owner", 2, &prosav1.Organization{People: 1}).Named, "it has to be typed")
}

// The server refuses in English. The panel says it in the language of the reader,
// with a name in it as text.
func TestRefusalInTheLanguageOfTheReader(t *testing.T) {
	t.Parallel()
	s, p := newPeople(t)
	s.refuse = connect.CodeAlreadyExists
	s.refusal = &prosav1.Refusal{Text: "There is already a team called {team}.", Values: []string{"team", "<b>Pay</b>"}}
	ana := cookieIn(t, p, "ana", "acme")
	form := url.Values{"csrf": {p.tokenOf(ana)}, "from": {"/people/access"}, "name": {"Pay"}}
	for tag, want := range map[string]string{
		"en-US": "There is already a team called &lt;b&gt;Pay&lt;/b&gt;.",
		"pt-BR": "Já existe uma equipe chamada &lt;b&gt;Pay&lt;/b&gt;.",
		"es-ES": "Ya hay un equipo llamado &lt;b&gt;Pay&lt;/b&gt;.",
	} {
		req := httptest.NewRequest(http.MethodPost, "/people/team", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Accept-Language", tag)
		req.AddCookie(ana)
		rec := httptest.NewRecorder()
		p.mux.ServeHTTP(rec, req)
		require.Equal(t, http.StatusUnprocessableEntity, rec.Code)
		require.Contains(t, rec.Body.String(), want, tag)
		require.NotContains(t, rec.Body.String(), "refused by the server", tag)
	}
}

// A language chosen on the way to become someone else stays on that way.
func TestLanguageKeepsTheSwitchOfPerson(t *testing.T) {
	t.Parallel()
	_, p := newPeople(t)
	ana := cookieIn(t, p, "ana", "acme")
	require.Contains(t, visit(p, ana, "/login?switch=1").Body.String(), `href="/login?lang=pt-BR&amp;switch=1"`)
	require.Equal(t, "/login?switch=1", visit(p, ana, "/login?lang=pt-BR&switch=1").Header().Get("Location"))
}

// Those who cannot change anything see no form for it.
func TestPeoplePageByRole(t *testing.T) {
	t.Parallel()
	_, p := newPeople(t)
	for path, actions := range map[string][]string{
		"/people":        {"invite", "remove", "update", "delete-sessions", "rename"},
		"/people/access": {"team", "team/delete", "rule", "rename"},
	} {
		for name, may := range map[string]bool{"ana": true, "bia": false} {
			page := visit(p, cookieIn(t, p, name, "acme"), path)
			require.Equal(t, http.StatusOK, page.Code)
			for _, action := range actions {
				require.Equal(t, may, strings.Contains(page.Body.String(), `action="/people/`+action+`"`), "%s: %s", name, action)
			}
		}
	}
}

func TestSomeoneWithoutAccessLearnsNothing(t *testing.T) {
	t.Parallel()
	_, p := newPeople(t)
	for _, path := range []string{"/", "/people", "/sessions?session=id-bia", "/projects/acme"} {
		rec := visit(p, cookieIn(t, p, "dora", "acme"), path)
		require.Equal(t, http.StatusForbidden, rec.Code)
		require.NotRegexp(t, `(?i)acme|bia|caio`, rec.Body.String())
	}
	dora := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/dev-login", strings.NewReader(url.Values{"csrf": {"x"}, "as": {"dora@example.com acme"}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: loginCSRFName, Value: "x"})
	p.mux.ServeHTTP(dora, req)
	require.Contains(t, dora.Header().Get("Location"), "/login?error=")

	// The development login is only there when it was asked for.
	q := newPanelWithOwners(t, "ana@example.com")
	rec := submit(q, cookieFor(t, q, "ana@example.com"), "/dev-login", url.Values{"as": {"bia@example.com acme"}})
	require.NotContains(t, rec.Header().Get("Set-Cookie"), session.CookieName)
}
