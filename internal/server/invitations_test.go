package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

var itself = who{"Authorization": "Admin " + adminToken}

// invites invites one address to acme and returns the ID and the secret.
func (w *world) invites(as who, email, more string) (id, secret string) {
	w.t.Helper()
	w.can(as, organizations+"Invite", fmt.Sprintf(`{"emails":[%q],"role":"member"%s}`, email, more))
	return w.one(`SELECT id FROM invitations WHERE email = $1`, email), w.one(`SELECT secret FROM invitations WHERE email = $1`, email)
}

func (w *world) look(secret string) string {
	w.t.Helper()
	return w.can(itself, organizations+"LookAtInvitation", fmt.Sprintf(`{"secret":%q}`, secret))
}

func signUp(emails string) string {
	return `{"emails":[` + emails + `],"name":"Someone New","open":true}`
}

// The link of an invitation says what it is for, and is worth nothing to anybody
// but the person with that address.
func TestTheLinkOfAnInvitationOpensNothing(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ana, gil := panel("ana", "acme"), panel("gil", "other")
	id, secret := w.invites(ana, "nia@example.com", `,"teamIds":["payments"],`+w.in("payments"))
	require.JSONEq(t, `{"organizationName":"Acme","invitedBy":"ana","email":"nia@example.com"}`, w.look(secret), "and no more than that")

	for _, as := range []who{{}, device("gil"), app("gil"), {"Authorization": "Admin wrong"}} {
		w.cannot(as, organizations+"LookAtInvitation", fmt.Sprintf(`{"secret":%q}`, secret), "")
	}

	// Someone else with the link.
	require.NotContains(t, w.can(gil, organizations+"Me", `{}`), "nia@example.com")
	for _, guess := range []string{id, secret} {
		w.cannot(gil, organizations+"AnswerInvitation", fmt.Sprintf(`{"id":%q,"accept":true}`, guess), "gone")
		w.cannot(gil, organizations+"AnswerInvitation", fmt.Sprintf(`{"id":%q}`, guess), "gone")
	}
	require.Equal(t, "1", w.one(`SELECT COUNT(*) FROM invitations`), "nor can they decline it")

	// GitHub does not vouch for the address, so the panel does not send it.
	require.JSONEq(t, `{}`, w.can(itself, organizations+"SignIn", signIn(`"other@example.com"`)))
	require.Contains(t, w.can(itself, organizations+"SignIn", signUp(`"other@example.com"`)), "personId")
	other := panel("other", "")
	require.NotContains(t, w.can(other, organizations+"Me", `{}`), "invitations")
	w.cannot(other, organizations+"AnswerInvitation", fmt.Sprintf(`{"id":%q,"accept":true}`, id), "gone")
	require.Equal(t, "nothing", w.told(panel("other", "acme"), "bia"))

	// Only those who invite have the link.
	require.Contains(t, w.can(ana, organizations+"Get", `{}`), secret)
	require.NotContains(t, w.can(panel("bia", "acme"), organizations+"Get", `{}`), secret)
	require.NotContains(t, w.can(ana, organizations+"ListActivity", `{}`), secret)
}

func TestLinksThatLeadNowhere(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ana := panel("ana", "acme")
	id, withdrawn := w.invites(ana, "nia@example.com", "")
	for _, guess := range []string{"", "%", "_", id, withdrawn[:len(withdrawn)-1], withdrawn + " ", strings.ToUpper(withdrawn), "' OR TRUE --", "00000000-0000-0000-0000-000000000000"} {
		require.JSONEq(t, `{}`, w.look(guess), guess)
	}

	w.can(ana, organizations+"WithdrawInvitation", `{"id":"`+id+`"}`)
	require.JSONEq(t, `{}`, w.look(withdrawn))
	require.JSONEq(t, `{}`, w.can(itself, organizations+"SignIn", signIn(`"nia@example.com"`)))
	id, used := w.invites(ana, "nia@example.com", "")
	require.NotEqual(t, withdrawn, used)
	require.JSONEq(t, `{}`, w.look(withdrawn), "a new invitation does not open the old link")

	w.can(itself, organizations+"SignIn", signIn(`"nia@example.com"`))
	nia := panel("nia", "")
	w.joins(nia, id)
	require.JSONEq(t, `{}`, w.look(used))
	w.cannot(nia, organizations+"AnswerInvitation", fmt.Sprintf(`{"id":%q,"accept":true}`, id), "gone")
	require.JSONEq(t, `{}`, w.look(withdrawn))
}

// Whoever was removed keeps an old link, a cookie of the panel and an account.
func TestComingBackTakesANewInvitation(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ana, nia := panel("ana", "acme"), panel("nia", "acme")
	id, secret := w.invites(ana, "nia@example.com", "")
	w.can(itself, organizations+"SignIn", signIn(`"nia@example.com"`))
	w.joins(nia, id)
	w.can(ana, organizations+"RemovePerson", w.about(ana, w.one(`SELECT person_id FROM person_emails WHERE email = 'nia@example.com'`)))

	require.JSONEq(t, `{}`, w.look(secret))
	require.JSONEq(t, `{}`, w.can(itself, organizations+"SignIn", signIn(`"nia@example.com"`)))
	w.cannot(nia, organizations+"Create", `{"name":"Back"}`, "by invitation")
	w.cannot(nia, organizations+"Get", `{}`, "not in this organization")

	// An open server has them as anybody else: with nothing of where they were.
	require.Contains(t, w.can(itself, organizations+"SignIn", signUp(`"nia@example.com"`)), "personId")
	require.NotContains(t, w.can(nia, organizations+"Me", `{}`), "Acme")
	w.can(nia, organizations+"Create", `{"name":"Back","open":true}`)
	require.Equal(t, "nothing", w.told(nia, "bia"))
	require.Equal(t, "2", w.one(`SELECT COUNT(*) FROM organization_people op JOIN person_emails e USING (person_id) WHERE e.email = 'nia@example.com'`))
}

// Somebody who invites a second address of theirs has no way back with it.
func TestAnInvitationLastsAsLongAsWhoMadeIt(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ana, rui := panel("ana", "acme"), panel("rui", "acme")
	waiting := func() string {
		return w.one(`SELECT COALESCE(string_agg(email, ' ' ORDER BY email), '') FROM invitations`)
	}
	role := func(person, role string) {
		about := strings.TrimSuffix(w.about(ana, person), "}")
		w.can(ana, organizations+"UpdatePerson", about+`,"role":"`+role+`"}`)
	}
	w.can(ana, organizations+"Invite", `{"emails":["kept@example.com"],"role":"admin"}`)

	id, secret := w.invites(rui, "rui@home.example", "")
	w.can(ana, organizations+"RemovePerson", w.about(ana, "rui"))
	require.Equal(t, "kept@example.com", waiting())
	require.JSONEq(t, `{}`, w.look(secret))
	require.JSONEq(t, `{}`, w.can(itself, organizations+"SignIn", signIn(`"rui@example.com","rui@home.example"`)))
	w.cannot(panel("rui", ""), organizations+"AnswerInvitation", fmt.Sprintf(`{"id":%q,"accept":true}`, id), "gone")
	require.Equal(t, "1", w.one(`SELECT COUNT(*) FROM organization_activity WHERE action = 'invitation.withdrawn' AND detail->>'email' = 'rui@home.example'`))

	// The same for a role that may not invite, or not to that role.
	role("bia", "owner")
	bia := panel("bia", "acme")
	w.can(bia, organizations+"Invite", `{"emails":["one@example.com"],"role":"owner"}`)
	w.can(bia, organizations+"Invite", `{"emails":["two@example.com"],"role":"admin"}`)
	role("bia", "admin")
	require.Equal(t, "kept@example.com two@example.com", waiting())
	role("bia", "member")
	require.Equal(t, "kept@example.com", waiting())
}

func TestSigningUp(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	for _, body := range []string{signIn(`"new@example.com"`), `{"open":true}`, `{"emails":[""," "],"open":true}`} {
		require.JSONEq(t, `{}`, w.can(itself, organizations+"SignIn", body))
	}
	for _, as := range []who{{}, device("bia"), app("bia")} {
		w.cannot(as, organizations+"SignIn", signUp(`"new@example.com"`), "")
	}
	require.Equal(t, "0", w.one(`SELECT COUNT(*) FROM person_emails WHERE email = 'new@example.com'`))

	var both sync.WaitGroup
	for range 8 {
		both.Go(func() { w.call(itself, organizations+"SignIn", signUp(`"new@example.com","second@example.com"`)) })
	}
	both.Wait()
	require.Equal(t, "1", w.one(`SELECT COUNT(*) FROM people WHERE name = 'Someone New'`))
	require.Equal(t, "new@example.com", w.one(`SELECT string_agg(email, ',') FROM person_emails JOIN people p ON p.id = person_id WHERE p.name = 'Someone New'`),
		"an address is noted when it is needed")

	fresh := panel("new", "")
	w.cannot(fresh, organizations+"Get", `{}`, "not in this organization")
	w.cannot(fresh, "/prosa.v1.SessionsService/List", `{`+window+`}`, "not in this organization")
	w.cannot(panel("new", "acme"), "/prosa.v1.SessionsService/List", `{`+window+`}`, "not in this organization")
	require.NotContains(t, w.can(fresh, organizations+"Me", `{}`), "acme")
	require.Contains(t, w.can(itself, organizations+"ListAccounts", `{}`), `"new@example.com"`)

	// Whoever is known by the second address is that person, and not a new one.
	require.Contains(t, w.can(itself, organizations+"SignIn", signUp(`"home@bia.example","bia@example.com"`)), `"personId":"bia"`)
}

func TestInvitingSeveral(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ana, rui := panel("ana", "acme"), panel("rui", "acme")
	first, _ := w.invites(ana, "one@example.com", "")
	var got struct {
		Addresses []struct {
			Email, State string
			Invitation   struct{ ID, Role, Secret string }
		}
	}
	require.NoError(t, json.Unmarshal([]byte(w.can(rui, organizations+"Invite",
		`{"emails":["Two@example.com","one@example.com","bia@example.com","two@example.com "],"role":"admin"}`)), &got))
	require.Len(t, got.Addresses, 3, "one is there twice")
	states := map[string]string{}
	for _, a := range got.Addresses {
		states[a.Email] = a.State + " " + a.Invitation.Role
	}
	require.Equal(t, map[string]string{"two@example.com": "invited admin", "one@example.com": "waiting member", "bia@example.com": "here "}, states)
	require.Equal(t, first, got.Addresses[1].Invitation.ID)
	require.NotEmpty(t, got.Addresses[1].Invitation.Secret)

	// All of them or none.
	w.cannot(rui, organizations+"Invite", `{"emails":["three@example.com","four"],"role":"member"}`, "four is not an email address")
	w.cannot(rui, organizations+"Invite", `{"emails":["three@example.com"],"role":"owner"}`, "Only an owner")
	w.cannot(rui, organizations+"Invite", `{"emails":["three@example.com","`+strings.Repeat("a", 250)+`@example.com"],"role":"member"}`, "not an email address")
	w.cannot(rui, organizations+"Invite", `{"emails":[" "],"role":"member"}`, "Type an email address")
	require.Equal(t, "2", w.one(`SELECT COUNT(*) FROM invitations`))
}

// One account cannot fill an open server.
func TestLimits(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.can(itself, organizations+"SignIn", signUp(`"new@example.com"`))
	fresh := panel("new", "")
	w.exec(`INSERT INTO organizations(id, name, started_by) SELECT 'many-' || n, 'Many ' || n, person_id FROM generate_series(1, 18) n, person_emails WHERE email = 'new@example.com'`)
	var all sync.WaitGroup
	made := make(chan int, 6)
	for n := range 6 {
		all.Go(func() {
			status, _ := w.call(fresh, organizations+"Create", fmt.Sprintf(`{"name":"Late %d","open":true}`, n))
			made <- status
		})
	}
	all.Wait()
	close(made)
	count := map[int]int{}
	for status := range made {
		count[status]++
	}
	require.Equal(t, map[int]int{http.StatusOK: 2, http.StatusTooManyRequests: 4}, count, "also when they come at once")
	w.cannot(fresh, organizations+"Create", `{"name":"More","open":true}`, "that is the limit")
	w.exec(`DELETE FROM organizations WHERE id = 'many-1'`)
	w.can(fresh, organizations+"Create", `{"name":"More","open":true}`)

	ana := panel("ana", "acme")
	list := func(from, to int) string {
		var emails []string
		for n := from; n < to; n++ {
			emails = append(emails, fmt.Sprintf(`"p%d@example.com"`, n))
		}
		return `{"emails":[` + strings.Join(emails, ",") + `],"role":"member"}`
	}
	w.cannot(ana, organizations+"Invite", list(0, 101), "At most 100")
	w.can(ana, organizations+"Invite", list(0, 60))
	w.cannot(ana, organizations+"Invite", list(60, 101), "At most 100")
	require.Equal(t, "60", w.one(`SELECT COUNT(*) FROM invitations`))
	w.can(ana, organizations+"Invite", list(50, 100))
	require.Equal(t, "100", w.one(`SELECT COUNT(*) FROM invitations`))
}

// Two people change a team at once, and each says only whom they move.
func TestMovingPeopleOfATeam(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ana := panel("ana", "acme")
	inTeam := func() string {
		return w.one(`SELECT string_agg(person_id, ',' ORDER BY person_id) FROM team_people WHERE team_id = 'payments'`)
	}
	move := func(what string) string {
		return fmt.Sprintf(`{"id":"payments",%s,"version":%q}`, what, w.version("payments"))
	}
	before := move(`"personIds":["davi"]`)
	w.can(ana, organizations+"SaveTeam", before)
	require.Equal(t, "bia,caio,davi", inTeam())
	w.cannot(ana, organizations+"SaveTeam", before, "changed the team")
	w.can(ana, organizations+"SaveTeam", move(`"leavingIds":["caio"]`))
	require.Equal(t, "bia,davi", inTeam())
	require.Equal(t, "payments", w.one(`SELECT name FROM teams WHERE id = 'payments'`))
	w.cannot(ana, organizations+"SaveTeam", move(`"personIds":["fay"]`), "not in the organization")
	w.cannot(ana, organizations+"SaveTeam", move(`"leavingIds":["fay"]`), "not in the organization")
	require.Equal(t, "team.joined davi,team.left caio", w.one(`SELECT string_agg(action || ' ' || (detail->>'people'), ',' ORDER BY id) FROM organization_activity`))
}
