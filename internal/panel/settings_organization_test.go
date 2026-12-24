package panel

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/i18n"
)

var organizationPages = []string{"privacy", "general", "members", "teams", "access", "activity"}

// Each page is there for everybody in a shared organization. What changes something
// is only on it, and only answers, for those who may.
func TestSettingsOfAnOrganizationByRole(t *testing.T) {
	t.Parallel()
	_, p := newPeople(t)
	ana, bia := cookieIn(t, p, "ana", "acme"), cookieIn(t, p, "bia", "acme")
	changes := regexp.MustCompile(`(?:action|href)="(/settings/(?:general/rename|general/delete|members/[a-z-]+|teams/(?:new|remove|delete|[a-z]+/[a-z]+)|access))"`)
	for _, path := range append(organizationPages, "members/former", "teams/orders") {
		for _, who := range []string{"ana", "bia"} {
			page := visit(p, map[string]*http.Cookie{"ana": ana, "bia": bia}[who], "/settings/"+path)
			require.Equal(t, http.StatusOK, page.Code, path)
			for _, found := range changes.FindAllStringSubmatch(page.Body.String(), -1) {
				if found[1] != "/settings/members/former" && found[1] != "/settings/access" {
					require.Equal(t, "ana", who, "%s on %s", found[1], path)
				}
			}
		}
	}
	require.NotContains(t, visit(p, bia, "/settings/access").Body.String(), `name="set"`)
	for path, form := range map[string]url.Values{
		"members/invite": {"emails": {"x@example.com"}}, "members/role": {"id": {"caio"}, "role": {"owner"}}, "members/teams": {"id": {"caio"}},
		"teams/new": {"name": {"x"}}, "teams/orders/rename": {"name": {"x"}}, "teams/orders/add": {"person": {"caio"}}, "general/rename": {"name": {"x"}}, "access": {"set": {"docs d orders o none sessions"}},
	} {
		form.Set("csrf", p.tokenOf(bia))
		require.Equal(t, http.StatusNotFound, submit(p, bia, "/settings/"+path, form).Code, path)
		if path != "access" {
			require.Equal(t, http.StatusOK, visit(p, ana, "/settings/"+path+"?id=caio").Code, path)
		}
	}
	require.Equal(t, http.StatusNotFound, visit(p, ana, "/settings/members/role?id=leo").Code, "someone who left has none")

	alone := cookieIn(t, p, "ana", "other")
	for _, path := range []string{"privacy", "teams", "access", "activity"} {
		require.Equal(t, http.StatusNotFound, visit(p, alone, "/settings/"+path).Code, "nobody to share with: "+path)
	}
}

// What changes someone, a team or a rule goes with the version that was on the page.
func TestFormsSayWhatTheyWereDrawnFrom(t *testing.T) {
	t.Parallel()
	_, p := newPeople(t)
	ana := cookieIn(t, p, "ana", "acme")
	count := map[string]int{}
	for _, path := range []string{"members", "members/former", "members/role?id=bia", "members/teams?id=bia", "teams", "teams/orders", "teams/orders/add", "teams/orders/rename", "privacy"} {
		for _, form := range regexp.MustCompile(`(?s)<form.*?</form>`).FindAllString(visit(p, ana, "/settings/"+path).Body.String(), -1) {
			action := regexp.MustCompile(`action="([^"]*)"`).FindStringSubmatch(form)[1]
			switch {
			case strings.HasPrefix(action, "/settings/members/"), strings.HasPrefix(action, "/settings/teams/"):
				require.Regexp(t, `name="version" value="\w+-(now|gone)"`, form, action)
			case strings.Contains(form, `name="private" value="no"`):
				require.Contains(t, form, `name="audience" value="audience-now"`)
			}
			count[action]++
		}
	}
	require.Equal(t, 2, count["/settings/members/remove"], "not oneself")
	require.Equal(t, 1, count["/settings/members/delete-sessions"])
	require.Equal(t, 3, count["/settings/teams/delete"])
	require.Equal(t, 1, count["/settings/teams/remove"])
	require.Equal(t, 2, count["/settings/privacy/keep"])
	require.Contains(t, visit(p, ana, "/settings/access").Body.String(), `value="docs docs-now orders orders-now sessions none"`)
}

// Changing a role keeps the teams, and the other way round.
func TestRoleAndTeamsChangeApart(t *testing.T) {
	t.Parallel()
	s, p := newPeople(t)
	ana := cookieIn(t, p, "ana", "acme")
	send := func(path string, form url.Values) *prosav1.OrganizationsServiceUpdatePersonRequest {
		form.Set("csrf", p.tokenOf(ana))
		require.Equal(t, http.StatusSeeOther, submit(p, ana, path, form).Code)
		return s.last().(*prosav1.OrganizationsServiceUpdatePersonRequest)
	}
	role := send("/settings/members/role", url.Values{"id": {"bia"}, "version": {"bia-then"}, "role": {"admin"}})
	require.Equal(t, []string{"orders"}, role.TeamIds)
	require.Equal(t, "admin", role.Role)
	require.Equal(t, "bia-then", role.Version, "the server refuses when either half was another one")
	teams := send("/settings/members/teams", url.Values{"id": {"bia"}, "version": {"bia-then"}, "team": {"docs docs-then"}})
	require.Equal(t, "member", teams.Role)
	require.Equal(t, []string{"docs"}, teams.TeamIds)
	require.Equal(t, "docs-then", teams.TeamVersions["docs"])
	require.Empty(t, send("/settings/members/teams", url.Values{"id": {"bia"}, "version": {"bia-now"}}).TeamIds, "out of all of them")
}

// A refused form keeps what was typed, so that sending it again does the same. When
// someone else was faster it shows what they made of it.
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
	page := send("/settings/members/invite", url.Values{"emails": {"x@example.com, y"}, "role": {"admin"}, "team": {"docs docs-then"}})
	require.Contains(t, page, "x@example.com, y</textarea>")
	require.True(t, checked(page, "role", "admin"))
	require.True(t, checked(page, "team", "docs docs-then"), "as it was when they chose it")
	require.Equal(t, []string{"x@example.com", "y"}, s.last().(*prosav1.OrganizationsServiceInviteRequest).Emails)

	page = send("/settings/teams/new", url.Values{"name": {"Pay"}, "person": {"caio"}, "level": {"sessions"}})
	require.Contains(t, page, `value="Pay"`)
	require.True(t, checked(page, "person", "caio"))
	require.True(t, checked(page, "level", "sessions"))

	teams := url.Values{"id": {"bia"}, "team": {"docs docs-now"}, "version": {"bia-then"}}
	page = send("/settings/members/teams", teams)
	require.Contains(t, page, `value="bia-then"`)
	require.True(t, checked(page, "team", "docs docs-now"))
	s.refuse = connect.CodeAborted
	page = send("/settings/members/teams", teams)
	require.Contains(t, page, `value="bia-now"`)
	require.True(t, checked(page, "team", "orders orders-now"), "as it is now")
	require.False(t, checked(page, "team", "docs docs-now"))

	page = send("/settings/access", url.Values{"set": {"docs docs-now orders orders-now sessions none"}})
	require.Contains(t, page, `aria-label="What Docs sees of Orders: Full sessions"`)
	last := s.last().(*prosav1.OrganizationsServiceSetAccessRequest)
	require.Equal(t, "sessions", last.GetBefore())
	require.Empty(t, last.Level)
	require.Equal(t, map[string]string{"docs": "docs-now", "orders": "orders-now"}, last.TeamVersions)

	send("/settings/members/remove", url.Values{"id": {"bia"}, "version": {"bia-then"}})
	send("/settings/teams/remove", url.Values{"id": {"orders"}, "person": {"bia"}, "version": {"orders-then"}})
	require.Equal(t, "orders-then", s.last().(*prosav1.OrganizationsServiceSaveTeamRequest).Version)
	require.Equal(t, []string{"bia"}, s.last().(*prosav1.OrganizationsServiceSaveTeamRequest).LeavingIds)
}

// A change in the grid can be taken back, from what there is now.
func TestAccessCanBeTakenBack(t *testing.T) {
	t.Parallel()
	_, p := newPeople(t)
	ana := cookieIn(t, p, "ana", "acme")
	set := url.Values{"csrf": {p.tokenOf(ana)}, "set": {"docs docs-now orders orders-now none sessions"}}
	after := submit(p, ana, "/settings/access", set).Header().Get("Location")
	page := visit(p, ana, after).Body.String()
	require.Contains(t, page, "<b>Docs</b> sees the full sessions of <b>Orders</b> now.")
	require.Contains(t, page, `name="set" value="docs docs-now orders orders-now sessions none">Undo</button>`)
	for _, nothing := range []string{
		"/settings/access", "/settings/access?viewer=docs&seen=orders&was=none", // a link that somebody wrote
		strings.Replace(after, "was=none", "was=figures", 1), strings.Replace(after, "viewer=docs", "viewer=orders", 1),
	} {
		require.NotContains(t, visit(p, ana, nothing).Body.String(), ">Undo</button>", nothing)
	}
	set.Set("set", "docs docs-now orders orders-now sessions sessions")
	require.NotContains(t, visit(p, ana, submit(p, ana, "/settings/access", set).Header().Get("Location")).Body.String(), ">Undo</button>", "nothing changed")
	require.NotContains(t, visit(p, cookieIn(t, p, "ana", "acme"), after).Body.String(), ">Undo</button>", "another session")
	// On the page of a team, a change comes back to it.
	set = url.Values{"csrf": {p.tokenOf(ana)}, "team": {"orders"}, "set": {"docs docs-now orders orders-now sessions figures"}}
	require.Regexp(t, `^/settings/teams/orders\?made=\w+&seen=orders&viewer=docs&was=sessions$`, submit(p, ana, "/settings/access", set).Header().Get("Location"))
	for _, broken := range []string{"", "docs", "docs docs-now orders orders-now sessions"} {
		set.Set("set", broken)
		require.Equal(t, http.StatusUnprocessableEntity, submit(p, ana, "/settings/access", set).Code)
	}
}

func TestSharingAgain(t *testing.T) {
	t.Parallel()
	_, p := newPeople(t)
	ana := cookieIn(t, p, "ana", "acme")
	form := url.Values{"csrf": {p.tokenOf(ana)}, "private": {"no"}, "audience": {"audience-then"}}
	require.Contains(t, submit(p, ana, "/settings/privacy/keep", form).Body.String(), "look again")
	form.Set("id", "below")
	require.Contains(t, submit(p, ana, "/private", form).Body.String(), "look again")

	form.Set("audience", "audience-now")
	form.Del("id")
	done := submit(p, ana, "/settings/privacy/keep", form)
	require.Equal(t, http.StatusSeeOther, done.Code)
	page := visit(p, ana, done.Header().Get("Location")).Body.String()
	require.Contains(t, page, "Done, except for 2 sessions.")
	require.Contains(t, visit(p, ana, "/sessions?session=below").Body.String(), "bia can read it")
}

// The sessions of someone who left are still seen through their team.
func TestATeamNamesWhoLeft(t *testing.T) {
	t.Parallel()
	_, p := newPeople(t)
	ana := cookieIn(t, p, "ana", "acme")
	require.Contains(t, visit(p, ana, "/settings/teams/orders").Body.String(), "Left, with their sessions still in this team: leo")
	require.Contains(t, visit(p, ana, "/settings/members").Body.String(), "1 former member")
}

// Many invitations do not push the people down.
func TestWaitingInvitationsFold(t *testing.T) {
	t.Parallel()
	s, p := newPeople(t)
	ana := cookieIn(t, p, "ana", "acme")
	waiting := func(path string) int {
		return strings.Count(visit(p, ana, path).Body.String(), "http://panel.test/join/secret")
	}
	for invited, shown := range map[int]int{3: 3, 4: 4, 9: 3} { // one more takes no more room than the link to it
		s.set(func() { s.invited = invited })
		require.Equal(t, shown, waiting("/settings/members"))
		require.Equal(t, invited, waiting("/settings/members?invitations=all"))
	}
	s.set(func() { s.invited = 9 })
	require.Contains(t, visit(p, ana, "/settings/members").Body.String(), "6 more invitations")
	bia := visit(p, cookieIn(t, p, "bia", "acme"), "/settings/members").Body.String()
	require.NotContains(t, bia, "/join/secret", "only who may invite has the links")
}

// General has what the server would let someone do, also when others have left.
func TestWhatGeneralOffers(t *testing.T) {
	t.Parallel()
	one := func(role string, all, here int, name string) *generalPage {
		v := &viewer{Person: &prosav1.Person{Id: "a", Role: role}, All: make([]*prosav1.Organization, all)}
		o := &roster{OrganizationsServiceGetResponse: &prosav1.OrganizationsServiceGetResponse{Organization: &prosav1.Organization{Name: name}}, viewer: v, lang: i18n.English}
		for range here {
			o.People = append(o.People, &prosav1.Person{Role: role})
		}
		return newGeneralPage(i18n.English, v, o)
	}
	require.Empty(t, one("owner", 2, 1, "A").KeepBecause, "others were here")
	require.Equal(t, "Remove the other 2 members first.", one("owner", 2, 3, "A").KeepBecause)
	require.Equal(t, "This is your only organization.", one("owner", 1, 1, "A").KeepBecause)
	require.Equal(t, "Name it first.", one("owner", 2, 1, "").KeepBecause, "it has to be typed")
	require.False(t, one("admin", 2, 2, "A").Owns)
	require.False(t, one("owner", 2, 1, "A").CanLeave, "nobody would be left")
	require.Empty(t, one("owner", 2, 2, "A").StayBecause, "another one is there")
}

// The menu of organizations says which is open, and what waits for an answer.
func TestInvitationShowsInTheBar(t *testing.T) {
	t.Parallel()
	_, p := newPeople(t)
	caio := visit(p, cookieIn(t, p, "caio", "acme"), "/sessions").Body.String()
	require.Contains(t, caio, "Organization: Acme, 1 invitation")
	require.Contains(t, caio, `href="/join/for-caio"`)
	require.NotContains(t, visit(p, cookieIn(t, p, "ana", "acme"), "/sessions").Body.String(), "nvitation")
}

// The addresses from before the pages of Settings still lead there.
func TestOldAddressesOfPeople(t *testing.T) {
	t.Parallel()
	_, p := newPeople(t)
	for old, now := range map[string]string{"/people": "members", "/people/access": "access", "/people/you": "privacy", "/people/activity": "activity", "/people/former": "members"} {
		require.Equal(t, "/settings/"+now, visit(p, cookieIn(t, p, "ana", "acme"), old).Header().Get("Location"), old)
	}
}
