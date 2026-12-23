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
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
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
	apart    bool // bia no longer reads caio
	approved []string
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
		if !s.apart {
			me.Stamp = "bia reads caio"
			me.People = []*prosav1.Person{{Id: "caio", Name: "caio", Level: "sessions"}}
		}
	case "caio":
		me.Invitations = []*prosav1.Invitation{{Id: "i", OrganizationName: "Other", InvitedBy: "ana", Role: "member", Readers: s.readers, Terms: "terms" + strings.Join(s.readers, "")}}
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
		People:       []*prosav1.Person{{Id: "ana", Name: "ana", Role: "owner"}, {Id: "bia", Name: "bia", Role: "member"}, {Id: "caio", Name: "caio", Role: "member"}},
	}), nil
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
			out = append(out, &prosav1.Session{Id: "id-" + who, Agent: "codex", PersonId: who, FirstPrompt: "secret of " + who, ProjectPath: "/" + who, StartedAt: now, LastActivityAt: now})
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
			return connect.NewResponse(&prosav1.ListResponse{Sessions: list, TotalCount: int64(len(list))}), nil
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
	s.set(func() { s.down = true })
	rec := visit(p, bia, "/sessions?who=everyone")
	require.GreaterOrEqual(t, rec.Code, 500)
	require.NotContains(t, rec.Body.String(), "secret of")
	require.Equal(t, "caio", secrets(caio, "/sessions"), "who sees only their own goes on")
}

// An invitation is said in the bar, for someone who already has a place here.
func TestInvitationShowsInTheBar(t *testing.T) {
	t.Parallel()
	_, p := newPeople(t)
	require.Contains(t, visit(p, cookieIn(t, p, "caio", "acme"), "/sessions").Body.String(), "Organization: Acme, 1 invitation")
	require.Contains(t, visit(p, cookieIn(t, p, "caio", "acme"), "/sessions").Body.String(), "Invitation to Other")
	require.NotContains(t, visit(p, cookieIn(t, p, "ana", "acme"), "/sessions").Body.String(), "nvitation")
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

// Those who cannot change anything see no form for it.
func TestPeoplePageByRole(t *testing.T) {
	t.Parallel()
	_, p := newPeople(t)
	forms := func(name string) string {
		page := visit(p, cookieIn(t, p, name, "acme"), "/people")
		require.Equal(t, http.StatusOK, page.Code)
		require.Contains(t, page.Body.String(), "caio")
		return page.Body.String()
	}
	require.Contains(t, forms("ana"), `action="/people/invite"`)
	for _, action := range []string{"invite", "remove", "update", "team"} {
		require.NotContains(t, forms("bia"), `action="/people/`+action+`"`)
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
