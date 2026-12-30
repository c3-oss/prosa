package panel

import (
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/panel/session"
)

func opened(cfg *Config) { cfg.SignUpOpen = true }

func stranger(p *Panel, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	p.mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

// become signs in on the development login, as its page does.
func become(p *Panel, form url.Values) *httptest.ResponseRecorder {
	form.Set("csrf", "x")
	req := httptest.NewRequest(http.MethodPost, "/dev-login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: loginCSRFName, Value: "x"})
	rec := httptest.NewRecorder()
	p.mux.ServeHTTP(rec, req)
	return rec
}

// Whoever has the link of an invitation learns what it is for, and nothing with it.
// A used, a withdrawn and a guessed one look the same.
func TestLinkOfAnInvitation(t *testing.T) {
	t.Parallel()
	s, p := newPeople(t)
	link := stranger(p, "/join/for-caio?next=%2Fcli%2Fauthorize%3Frequest_id%3Dr")
	require.Equal(t, http.StatusFound, link.Code)
	login := link.Header().Get("Location")
	require.Equal(t, "/login?next=%2Fjoin%2Ffor-caio%3Fnext%3D%252Fcli%252Fauthorize%253Frequest_id%253Dr", login)
	page := stranger(p, login).Body.String()
	require.Contains(t, page, "ana invited you to Other")
	require.Contains(t, page, "caio@work.example")

	other := visit(p, cookieIn(t, p, "bia", "acme"), "/join/for-caio")
	require.Equal(t, http.StatusForbidden, other.Code)
	require.Contains(t, other.Body.String(), "This invitation is for someone else")
	require.NotContains(t, other.Body.String(), `name="answer"`)
	require.NotContains(t, other.Body.String(), "terms", "what it would open is for whom it is for")

	caio := cookieIn(t, p, "caio", "acme")
	require.Contains(t, visit(p, caio, "/join/for-caio").Body.String(), `name="answer" value="yes"`)

	guessed := stranger(p, "/join/guessed")
	s.set(func() { s.answered = true })
	used := stranger(p, "/join/for-caio")
	for _, dead := range []*httptest.ResponseRecorder{guessed, used, visit(p, cookieIn(t, p, "bia", "acme"), "/join/guessed")} {
		require.Equal(t, http.StatusNotFound, dead.Code)
		require.Contains(t, dead.Body.String(), "This link does not work any more")
		require.NotContains(t, dead.Body.String(), "ana")
	}
	require.Equal(t, guessed.Body.String(), used.Body.String())
}

// An address of the panel after "next" is not one of another site.
func TestLinkOfAnInvitationStaysHere(t *testing.T) {
	t.Parallel()
	_, p := newPeople(t)
	caio := cookieIn(t, p, "caio", "acme")
	for _, away := range []string{"//evil.example", `/\evil.example`, "/\t/evil.example", "https://evil.example", `/./\evil.example`, `/x/../\evil.example`, `/x\evil.example`} {
		page := visit(p, caio, "/join/for-caio?next="+url.QueryEscape(away)).Body.String()
		require.NotContains(t, page, "evil.example", away)
		yes := url.Values{"csrf": {p.tokenOf(caio)}, "id": {"i"}, "answer": {"yes"}, "terms": {"terms"}, "next": {away}}
		require.Equal(t, "/", submit(p, caio, "/join/answer", yes).Header().Get("Location"), away)
	}
}

// Someone new who came to approve a computer gets back to it after they join.
func TestJoiningGoesOn(t *testing.T) {
	t.Parallel()
	s, p := newPeople(t)
	s.set(func() { s.homeless = true })
	const approval = "/cli/authorize?request_id=r"
	caio := cookieIn(t, p, "caio", "")
	at := visit(p, caio, approval).Header().Get("Location")
	require.Equal(t, "/welcome?next=%2Fcli%2Fauthorize%3Frequest_id%3Dr", at)
	at = visit(p, caio, at).Header().Get("Location")
	require.Equal(t, "/join/for-caio?next=%2Fcli%2Fauthorize%3Frequest_id%3Dr", at, "the invitation comes first")
	page := visit(p, caio, at).Body.String()
	require.Contains(t, page, `name="next" value="`+approval+`"`)
	require.Contains(t, page, "make an organization of your own")
	require.Contains(t, visit(p, caio, "/welcome?own=1").Body.String(), "Name your organization")

	yes := url.Values{"csrf": {p.tokenOf(caio)}, "id": {"i"}, "answer": {"yes"}, "terms": {"terms"}, "next": {approval}}
	joined := submit(p, caio, "/join/answer", yes)
	require.Equal(t, approval, joined.Header().Get("Location"))
	require.NotEqual(t, caio.Value, sessionCookie(t, joined).Value, "into the organization of the invitation")
	yes.Set("answer", "no")
	require.Equal(t, "/welcome?next=%2Fcli%2Fauthorize%3Frequest_id%3Dr", submit(p, caio, "/join/answer", yes).Header().Get("Location"))
}

// Who is new goes through the steps, and on a server by invitation there are none.
func TestSigningUp(t *testing.T) {
	t.Parallel()
	someone := url.Values{"name": {"Noa"}, "email": {"Noa@Example.com"}}
	s, p := newPeopleWith(t, opened)
	s.set(func() { s.open = true })
	require.Contains(t, stranger(p, "/login").Body.String(), "The first time, this makes your account.")

	in := become(p, someone)
	require.Equal(t, http.StatusFound, in.Code)
	noa := sessionCookie(t, in)
	require.Equal(t, "/welcome", visit(p, noa, "/").Header().Get("Location"))
	require.Equal(t, "/welcome?next=%2Fsettings%2Fmembers", visit(p, noa, "/settings/members").Header().Get("Location"))
	require.Contains(t, visit(p, noa, "/welcome").Body.String(), "Name your organization")
	for next, at := range map[string]string{"": "/welcome/people", "/": "/welcome/people", "/sessions": "/welcome/people", "/cli/authorize?request_id=r": "/cli/authorize?request_id=r"} {
		made := submit(p, noa, "/welcome", url.Values{"csrf": {p.tokenOf(noa)}, "name": {"Fieldnote"}, "next": {next}})
		require.Equal(t, at, made.Header().Get("Location"), "the steps go on, unless a terminal waits")
	}
	created := s.last().(*prosav1.OrganizationsServiceCreateRequest)
	require.Equal(t, "Fieldnote", created.Name)
	require.True(t, created.Open)

	s.set(func() { s.refuse = connect.CodeResourceExhausted })
	full := submit(p, noa, "/welcome", url.Values{"csrf": {p.tokenOf(noa)}, "name": {"One more"}})
	require.Equal(t, http.StatusUnprocessableEntity, full.Code)
	require.Contains(t, full.Body.String(), "refused by the server")
	require.Contains(t, full.Body.String(), `value="One more"`)

	// The server says who is known. The panel does not ask it to let others in.
	s, p = newPeople(t)
	s.set(func() { s.open = true })
	require.Contains(t, stranger(p, "/login").Body.String(), "The first time, you need an invitation.")
	out := become(p, someone)
	require.Equal(t, http.StatusUnprocessableEntity, out.Code)
	require.Contains(t, out.Body.String(), "this server is by invitation")
	require.Contains(t, out.Body.String(), `value="noa@example.com"`)
	left := visit(p, cookieIn(t, p, "noa", ""), "/welcome")
	require.Equal(t, http.StatusForbidden, left.Code, "someone who is in no organization any more")
	require.Contains(t, left.Body.String(), "You need an invitation")
	require.Empty(t, sessionCookie(t, left).Value)
}

func TestSomeoneNewIsTypedRight(t *testing.T) {
	t.Parallel()
	s, p := newPeopleWith(t, opened)
	s.set(func() { s.open = true })
	for _, one := range []struct{ name, email, says string }{
		{"", "noa@example.com", "Type a name."},
		{"Noa", "", "Type an email address"},
		{"Noa", "noa", "Type an email address"},
		{"Noa", "Noa <noa@example.com>", "Type an email address"},
		{"Noa", "noa@example.com acme", "Type an email address"},
	} {
		rec := become(p, url.Values{"name": {one.name}, "email": {one.email}})
		require.Equal(t, http.StatusUnprocessableEntity, rec.Code, one)
		require.Contains(t, rec.Body.String(), one.says)
	}
}

// GitHub offers an account to whoever may come in without one.
func TestWhoGitHubOffersAnAccount(t *testing.T) {
	t.Parallel()
	const link = "/login?next=%2Fjoin%2Ffor-caio"
	offers := func(page *httptest.ResponseRecorder) string {
		t.Helper()
		href := regexp.MustCompile(`href="(https://github\.com/login/oauth/authorize[^"]*)"`).FindStringSubmatch(page.Body.String())
		require.NotNil(t, href)
		to, err := url.Parse(html.UnescapeString(href[1]))
		require.NoError(t, err)
		return to.Query().Get("allow_signup")
	}
	for _, open := range []bool{true, false} {
		s, p := newPeopleWith(t, func(cfg *Config) {
			cfg.DevLoginEmail, cfg.OAuthGHClientID, cfg.OAuthGHSecret, cfg.SignUpOpen = "", "id", "secret", open
		})
		require.Equal(t, "true", offers(stranger(p, link)))
		next := findCookie(stranger(p, link).Result().Cookies(), nextCookieName)
		require.Equal(t, "true", offers(visit(p, next, "/login?error=denied")), "the link is remembered")
		for _, other := range []string{"/login", "/login?next=%2Fsessions", "/login?next=%2Fjoin%2Fguessed", "/login?next=%2Fjoin%2F"} {
			require.Equal(t, strconv.FormatBool(open), offers(stranger(p, other)), other)
		}
		s.set(func() { s.answered = true })
		require.Equal(t, strconv.FormatBool(open), offers(stranger(p, link)), "used or cancelled")
	}
}

// The first people are invited with a link for each.
func TestInvitingFirstPeople(t *testing.T) {
	t.Parallel()
	s, p := newPeople(t)
	ana := cookieIn(t, p, "ana", "acme")
	require.Contains(t, visit(p, ana, "/welcome/people").Body.String(), "Who works with you?")
	page := submit(p, ana, "/welcome/people", url.Values{"csrf": {p.tokenOf(ana)}, "emails": {"lee@example.com, noa@example.com\nlee@example.com"}}).Body.String()
	require.Contains(t, page, "http://panel.test/join/for-lee@example.com")
	require.Contains(t, page, "http://panel.test/join/for-noa@example.com")
	require.Equal(t, "member", s.last().(*prosav1.OrganizationsServiceInviteRequest).Role)
	require.Equal(t, computerPath, visit(p, cookieIn(t, p, "bia", "acme"), "/welcome/people").Header().Get("Location"), "a member invites nobody")
}

// A language chosen on the way to become someone else stays on that way.
func TestLanguageKeepsTheSwitchOfPerson(t *testing.T) {
	t.Parallel()
	_, p := newPeople(t)
	ana := cookieIn(t, p, "ana", "acme")
	page := visit(p, ana, chooserPath).Body.String()
	require.Contains(t, page, `href="/login?lang=pt-BR&amp;switch=1"`)
	require.Contains(t, page, `value="new@example.com "`, "invited, and not in it yet")
	require.Equal(t, chooserPath, visit(p, ana, "/login?lang=pt-BR&switch=1").Header().Get("Location"))
	require.Contains(t, stranger(p, "/login").Body.String(), `href="`+chooserPath+`"`, "what stands in for GitHub")

	_, q := newPeopleWith(t, func(cfg *Config) { cfg.DevLoginEmail, cfg.OAuthGHClientID, cfg.OAuthGHSecret = "", "id", "secret" })
	page = stranger(q, chooserPath).Body.String()
	require.NotContains(t, page, "ana@example.com")
	require.Contains(t, page, "https://github.com/login/oauth/authorize")
	require.NotContains(t, become(q, url.Values{"as": {"ana@example.com acme"}}).Header().Get("Set-Cookie"), session.CookieName)
}
