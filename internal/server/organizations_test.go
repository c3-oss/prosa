package server

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/c3-oss/prosa/internal/server/auth"
)

const organizations = "/prosa.v1.OrganizationsService/"

func (w *world) can(as who, procedure, body string) string {
	w.t.Helper()
	status, answer := w.call(as, procedure, body)
	require.Equal(w.t, http.StatusOK, status, "%s %s: %s", procedure, body, answer)
	return answer
}

func (w *world) cannot(as who, procedure, body, why string) {
	w.t.Helper()
	status, answer := w.call(as, procedure, body)
	require.NotEqual(w.t, http.StatusOK, status, "%s %s", procedure, body)
	require.Contains(w.t, answer, why)
}

func (w *world) one(query string, args ...any) string {
	w.t.Helper()
	var out string
	require.NoError(w.t, w.pool.QueryRow(w.t.Context(), "SELECT ("+query+")::text", args...).Scan(&out))
	return out
}

// accept answers an invitation the way the panel does: with the terms it shows.
func (w *world) accept(as who, id string) (int, string) {
	w.t.Helper()
	var me struct{ Invitations []struct{ ID, Terms string } }
	require.NoError(w.t, json.Unmarshal([]byte(w.can(as, organizations+"Me", `{}`)), &me))
	terms := ""
	for _, i := range me.Invitations {
		if i.ID == id {
			terms = i.Terms
		}
	}
	return w.call(as, organizations+"AnswerInvitation", fmt.Sprintf(`{"id":%q,"accept":true,"terms":%q}`, id, terms))
}

func (w *world) joins(as who, id string) {
	w.t.Helper()
	status, answer := w.accept(as, id)
	require.Equal(w.t, http.StatusOK, status, answer)
}

// version is what a form about a person or a team of acme was drawn with.
func (w *world) version(id string) string {
	w.t.Helper()
	var got struct {
		People, Teams []struct{ ID, Version string }
	}
	require.NoError(w.t, json.Unmarshal([]byte(w.can(panel("bia", "acme"), organizations+"Get", `{}`)), &got))
	for _, one := range append(got.People, got.Teams...) {
		if one.ID == id {
			return one.Version
		}
	}
	return ""
}

func (w *world) updated(person, role string, teams ...string) string {
	w.t.Helper()
	ids, err := json.Marshal(append([]string{}, teams...))
	require.NoError(w.t, err)
	return fmt.Sprintf(`{"personId":%q,"role":%q,"teamIds":%s,"version":%q}`, person, role, ids, w.version(person))
}

func field(t *testing.T, answer, name string) string {
	t.Helper()
	var fields map[string]any
	require.NoError(t, json.Unmarshal([]byte(answer), &fields))
	return fmt.Sprint(fields[name])
}

func signIn(emails string) string { return `{"emails":[` + emails + `],"name":"Someone New"}` }

func TestRolesCannotRise(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ana, rui := panel("ana", "acme"), panel("rui", "acme")
	update := func(person, role string) string { return w.updated(person, role) }
	w.cannot(rui, organizations+"UpdatePerson", update("rui", "owner"), "Only an owner")
	w.cannot(rui, organizations+"UpdatePerson", update("bia", "owner"), "Only an owner")
	w.cannot(rui, organizations+"UpdatePerson", update("ana", "member"), "Only an owner")
	w.cannot(rui, organizations+"RemovePerson", `{"personId":"ana"}`, "Only an owner")
	w.cannot(rui, organizations+"Invite", `{"email":"x@example.com","role":"owner"}`, "Only an owner")
	w.cannot(rui, organizations+"UpdatePerson", update("bia", "king"), "Choose a role")
	w.can(rui, organizations+"UpdatePerson", update("bia", "admin"))

	w.can(ana, organizations+"Invite", `{"email":"x@example.com","role":"owner"}`)
	w.cannot(rui, organizations+"Invite", `{"email":"x@example.com","role":"member"}`, "Only an owner")
	w.cannot(rui, organizations+"WithdrawInvitation", `{"id":"`+w.one(`SELECT id FROM invitations`)+`"}`, "only an owner")

	// There is always an owner.
	w.cannot(ana, organizations+"UpdatePerson", update("ana", "member"), "needs an owner")
	w.cannot(ana, organizations+"Leave", `{}`, "needs an owner")
	w.can(ana, organizations+"UpdatePerson", update("rui", "owner"))
	w.can(ana, organizations+"Leave", `{}`)
	require.Equal(t, "nothing", w.told(ana, "bia"))
	require.Equal(t, "nothing", w.told(ana, "ana"))
	w.cannot(rui, organizations+"Leave", `{}`, "needs an owner")
}

// An admin of one organization has no hold on the people and teams of another.
func TestOrganizationsDoNotReachEachOther(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	fay := panel("fay", "other")
	w.can(fay, organizations+"SaveTeam", `{"name":"Spies","personIds":["fay","bia"]}`)
	require.Equal(t, "fay", w.one(`SELECT string_agg(person_id, ',') FROM team_people WHERE organization_id = 'other'`), "bia is not theirs")
	spies := w.one(`SELECT id FROM teams WHERE name = 'Spies'`)
	w.can(panel("ana", "acme"), organizations+"Invite", `{"email":"x@example.com","role":"member"}`)
	invitation := w.one(`SELECT id FROM invitations`)

	for procedure, body := range map[string]string{
		"SetAccess":          `{"viewerTeam":"` + spies + `","seenTeam":"payments","level":"sessions"}`,
		"SaveTeam":           `{"id":"payments","name":"Ours","personIds":["fay"]}`,
		"DeleteTeam":         `{"id":"payments"}`,
		"UpdatePerson":       `{"personId":"bia","role":"admin"}`,
		"RemovePerson":       `{"personId":"bia"}`,
		"DeleteSessions":     `{"personId":"eva"}`,
		"WithdrawInvitation": `{"id":"` + invitation + `"}`,
		"Invite":             `{"email":"y@example.com","role":"member","teamIds":["payments"]}`,
	} {
		w.cannot(fay, organizations+procedure, body, "")
		w.cannot(panel("fay", "acme"), organizations+procedure, body, "not in this organization")
	}
	w.cannot(fay, organizations+"AnswerInvitation", `{"id":"`+invitation+`","accept":true}`, "gone")
	require.Equal(t, "nothing", w.told(fay, "bia"))
	answer := w.can(fay, organizations+"Get", `{}`) + w.can(fay, organizations+"Me", `{}`) + w.can(fay, organizations+"ListActivity", `{}`)
	require.NotContains(t, answer, "acme")
	require.NotContains(t, answer, "bia")
}

func TestInvitations(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ana := panel("ana", "acme")
	itself := who{"Authorization": "Admin " + adminToken}
	newcomer := func(org string) who {
		as := panel("new", org)
		return as
	}

	require.NotContains(t, w.can(itself, organizations+"SignIn", signIn(`"new@example.com"`)), "personId", "nobody invited them")
	w.can(ana, organizations+"Invite", `{"email":" New@Example.com ","role":"member","teamIds":["payments"]}`)
	require.Contains(t, w.can(itself, organizations+"SignIn", signIn(`"old@example.com","NEW@example.com"`)), `"email":"new@example.com"`)
	require.Equal(t, "nothing", w.told(newcomer("acme"), "bia"), "an invitation opens nothing by itself")

	me := w.can(newcomer(""), organizations+"Me", `{}`)
	require.Contains(t, me, `"readers":["davi"]`, "who will read them, before they say yes")
	require.NotContains(t, me, "eva", "who left reads nothing")
	id := w.one(`SELECT id FROM invitations`)
	w.cannot(panel("bia", "acme"), organizations+"AnswerInvitation", `{"id":"`+id+`","accept":true}`, "gone")
	// The rules change while the page is open.
	terms := func() string {
		return strings.Split(strings.Split(w.can(newcomer(""), organizations+"Me", `{}`), `"terms":"`)[1], `"`)[0]
	}
	read := terms()
	w.can(ana, organizations+"SetAccess", `{"viewerTeam":"support","seenTeam":"payments","level":"sessions"}`)
	w.cannot(newcomer(""), organizations+"AnswerInvitation", `{"id":"`+id+`","accept":true,"terms":"`+read+`"}`, "has just changed")
	w.can(ana, organizations+"SetAccess", `{"viewerTeam":"support","seenTeam":"payments","level":""}`)
	require.Equal(t, read, terms())
	w.joins(newcomer(""), id)
	w.cannot(newcomer(""), organizations+"AnswerInvitation", `{"id":"`+id+`","accept":true}`, "gone")
	require.Equal(t, "figures", w.told(newcomer("acme"), "bia"))
	require.Equal(t, "member", w.one(`SELECT role FROM organization_people op JOIN person_emails e USING (person_id) WHERE e.email = 'new@example.com'`))
	w.cannot(ana, organizations+"Invite", `{"email":"new@example.com","role":"member"}`, "already")

	// An owner invited as a member under another address stays the owner.
	w.can(panel("rui", "acme"), organizations+"Invite", `{"email":"ana@home.example","role":"member"}`)
	w.can(itself, organizations+"SignIn", signIn(`"ana@example.com","ana@home.example"`))
	w.joins(ana, w.one(`SELECT id FROM invitations`))
	require.Equal(t, "owner", w.one(`SELECT role FROM organization_people WHERE person_id = 'ana'`))
}

// Whoever goes loses every way in at once, and comes back with what the new
// invitation says.
func TestLeaving(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ana, davi := panel("ana", "acme"), panel("davi", "acme")
	w.can(ana, organizations+"RemovePerson", `{"personId":"davi"}`)
	for _, as := range []who{davi, device("davi"), app("davi")} {
		require.Equal(t, "nothing", w.told(as, "davi"))
		require.Equal(t, "nothing", w.told(as, "bia"))
	}
	require.Equal(t, "sessions", w.told(panel("hugo", "acme"), "davi"), "Support still reads Platform")
	w.cannot(ana, organizations+"DeleteSessions", `{"personId":"bia"}`, "still here")
	w.cannot(panel("rui", "acme"), organizations+"DeleteSessions", `{"personId":"davi"}`, "")

	w.can(ana, organizations+"Invite", `{"email":"davi@example.com","role":"member"}`)
	w.joins(panel("davi", ""), w.one(`SELECT id FROM invitations`))
	require.Equal(t, "sessions", w.told(davi, "davi"))
	require.Equal(t, "nothing", w.told(davi, "bia"), "in no team any more")
	for _, as := range []who{device("davi"), app("davi")} {
		require.Equal(t, "nothing", w.told(as, "davi"), "an old token does not come back")
	}

	require.Equal(t, "2", field(t, w.can(ana, organizations+"DeleteSessions", `{"personId":"eva"}`), "deleted"), "the private one is not told")
	require.Equal(t, "0", w.one(`SELECT COUNT(*) FROM sessions WHERE person_id = 'eva'`))
	require.Equal(t, "3", w.one(`SELECT COUNT(*) FROM sessions WHERE person_id = 'davi'`))
}

// Nothing that was begun before somebody was removed holds after it.
func TestNothingIsLeftToComeBackWith(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ana, gil := panel("ana", "acme"), panel("gil", "")
	itself := who{"Authorization": "Admin " + adminToken}
	invite := func(email, role string) string {
		w.can(ana, organizations+"Invite", `{"email":"`+email+`","role":"`+role+`"}`)
		return w.one(`SELECT id FROM invitations WHERE email = $1`, email)
	}
	accept := func(id string) string { return `{"id":"` + id + `","accept":true}` }

	// An invitation that says something else is another one.
	first := invite("nia@example.com", "member")
	second := invite("nia@example.com", "owner")
	home := invite("nia@home.example", "owner")
	w.can(itself, organizations+"SignIn", signIn(`"nia@example.com","nia@home.example"`))
	nia := who{"Authorization": "Admin " + adminToken, "Prosa-Email": "nia@example.com"}
	w.cannot(nia, organizations+"AnswerInvitation", accept(first), "has changed")
	w.joins(nia, second)
	w.cannot(nia, organizations+"AnswerInvitation", accept(home), "gone")

	// One that comes in before the removal goes with it.
	person := w.one(`SELECT person_id FROM person_emails WHERE email = 'nia@example.com'`)
	w.exec(`INSERT INTO invitations(id, organization_id, email, role, invited_by) VALUES ('late', 'acme', 'nia@home.example', 'owner', 'ana')`)
	w.can(ana, organizations+"RemovePerson", `{"personId":"`+person+`"}`)
	w.cannot(nia, organizations+"AnswerInvitation", accept("late"), "")

	// The same for a login that was approved and not finished.
	verifier := "verifier-verifier-verifier-verifier-verifier"
	sum := sha256.Sum256([]byte(verifier))
	begun := w.can(who{}, "/prosa.v1.AuthService/BeginLogin", `{"hostname":"h","deviceFingerprint":"late","codeChallenge":"`+
		base64.RawURLEncoding.EncodeToString(sum[:])+`","redirectUri":"http://127.0.0.1:9/callback","clientState":"s"}`)
	approved := w.can(panel("gil", "acme"), "/prosa.v1.AuthService/ApproveLogin", fmt.Sprintf(`{"requestId":%q}`, field(t, begun, "requestId")))
	w.can(ana, organizations+"RemovePerson", `{"personId":"gil"}`)
	w.joins(gil, invite("gil@example.com", "member"))
	w.cannot(who{}, "/prosa.v1.AuthService/ExchangeCode", `{"code":"`+field(t, approved, "code")+`","codeVerifier":"`+verifier+`","redirectUri":"http://127.0.0.1:9/callback"}`, "")
}

// What somebody deletes is not shared by the next sync of a computer that has it.
func TestDeletedSessionsComeBackAsOnlyYou(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.exec(`UPDATE devices SET machine_id = 'machine-gil' WHERE id = 'device-gil-other'`)
	w.can(panel("fay", "other"), organizations+"RemovePerson", `{"personId":"gil"}`)
	w.can(panel("fay", "other"), organizations+"DeleteSessions", `{"personId":"gil"}`)
	status, answer := w.push("gil", "id-gil-other", "")
	require.Equal(t, http.StatusOK, status, answer)
	require.Equal(t, "acme true", w.one(`SELECT organization_id || ' ' || private FROM sessions WHERE id = 'id-gil-other'`))
	w.can(panel("gil", "acme"), "/prosa.v1.SessionsService/SetPrivate", `{"id":"id-gil-other"}`)
	require.Equal(t, "false", w.one(`SELECT private FROM sessions WHERE id = 'id-gil-other'`), "sharing it is up to them")
}

// during starts a call that waits for a change to the organization, makes the
// change, and returns what the call says after it.
func (w *world) during(change string, call func() int) int {
	w.t.Helper()
	tx, err := w.pool.Begin(w.t.Context())
	require.NoError(w.t, err)
	defer func() { _ = tx.Rollback(context.Background()) }()
	_, err = tx.Exec(w.t.Context(), `SELECT pg_advisory_xact_lock(5, hashtext('acme'))`)
	require.NoError(w.t, err)

	out := make(chan int, 1)
	go func() { out <- call() }()
	require.Eventually(w.t, func() bool {
		return len(out) > 0 || w.one(`SELECT COUNT(*) FROM pg_locks WHERE locktype = 'advisory' AND classid = 5 AND NOT granted`) != "0"
	}, 10*time.Second, 10*time.Millisecond, "it waits for the change")
	_, err = tx.Exec(w.t.Context(), change)
	require.NoError(w.t, err)
	require.NoError(w.t, tx.Commit(w.t.Context()))
	return <-out
}

// What a person began before they were removed ends in nothing.
func TestRemovalStopsWhatIsOnItsWay(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	const gone = `UPDATE organization_people SET left_at = NOW() WHERE organization_id = 'acme' AND person_id = 'davi'`
	back := func() { w.exec(`UPDATE organization_people SET left_at = NULL WHERE person_id = 'davi'`) }
	davi := panel("davi", "acme")
	call := func(procedure, body string) func() int {
		return func() int { status, _ := w.call(davi, "/prosa.v1."+procedure, body); return status }
	}
	push := func() int { status, _ := w.push("davi", "on-its-way", ""); return status }

	require.Equal(t, http.StatusUnauthorized, w.during(gone, push))
	require.Equal(t, "0", w.one(`SELECT COUNT(*) FROM sessions WHERE id = 'on-its-way'`))
	back()
	require.NotEqual(t, http.StatusOK, w.during(gone, call("SessionsService/SetPrivate", `{"id":"id-hidden-davi"}`)))
	require.Equal(t, "true", w.one(`SELECT private FROM sessions WHERE id = 'id-hidden-davi'`))
	back()
	require.NotEqual(t, http.StatusOK, w.during(gone, call("AppTokensService/Create", `{"name":"late"}`)))
	require.Equal(t, "0", w.one(`SELECT COUNT(*) FROM app_tokens WHERE name = 'late'`))
	back()
	begun := w.can(who{}, "/prosa.v1.AuthService/BeginLogin", `{"hostname":"h","deviceFingerprint":"late","codeChallenge":"c","redirectUri":"http://127.0.0.1:9/callback","clientState":"s"}`)
	require.NotEqual(t, http.StatusOK, w.during(gone, call("AuthService/ApproveLogin", fmt.Sprintf(`{"requestId":%q}`, field(t, begun, "requestId")))))
	require.Equal(t, "0", w.one(`SELECT COUNT(*) FROM auth_codes WHERE state = 'APPROVED'`))
	back()

	// The computer is logged out while it sends, and logs in again.
	w.exec(`INSERT INTO device_tokens(token_hash, device_id) VALUES ('new', 'device-davi')`)
	require.Equal(t, http.StatusUnauthorized, w.during(`UPDATE device_tokens SET revoked_at = NOW() WHERE device_id = 'device-davi' AND token_hash <> 'new'`, push))
}

// What a person does at the same time in two places goes one after the other.
func TestTwoThingsAtOnce(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	atOnce := func(first, second func() int) (int, int) {
		out := make(chan int, 1)
		go func() { out <- first() }()
		b := second()
		return <-out, b
	}

	// A subagent and the private one above its parent, which arrives last.
	for i := range 8 {
		id := func(name string) string { return fmt.Sprintf("%s-%d", name, i) }
		status, answer := w.push("bia", id("middle"), id("top"))
		require.Equal(t, http.StatusOK, status, answer)
		w.exec(`INSERT INTO deleted_sessions(id) VALUES ($1)`, id("top")) // so that it comes as Only you
		a, b := atOnce(
			func() int { status, _ := w.push("bia", id("top"), ""); return status },
			func() int { status, _ := w.push("bia", id("bottom"), id("middle")); return status },
		)
		require.Equal(t, []int{http.StatusOK, http.StatusOK}, []int{a, b})
		require.Equal(t, "3", w.one(`SELECT COUNT(*) FROM sessions WHERE private AND id = ANY($1)`, []string{id("top"), id("middle"), id("bottom")}))
	}

	// Both of the organizations of someone.
	fay := panel("fay", "other")
	w.can(fay, organizations+"RemovePerson", `{"personId":"gil"}`)
	for range 5 {
		w.can(fay, organizations+"Create", `{"name":"Second"}`)
		one := w.one(`SELECT organization_id FROM organization_people WHERE person_id = 'fay' AND organization_id <> $1`, fay[auth.OrganizationHeader])
		a, b := atOnce(
			func() int { status, _ := w.call(fay, organizations+"Delete", `{"name":"Other"}`); return status },
			func() int {
				status, _ := w.call(panel("fay", one), organizations+"Delete", `{"name":"Second"}`)
				return status
			},
		)
		require.NotEqual(t, a, b, "one of them stays")
		require.Equal(t, "1", w.one(`SELECT COUNT(*) FROM organization_people WHERE person_id = 'fay'`))
		w.exec(`UPDATE organizations SET name = 'Other' WHERE id IN (SELECT organization_id FROM organization_people WHERE person_id = 'fay')`)
		fay = panel("fay", w.one(`SELECT organization_id FROM organization_people WHERE person_id = 'fay'`))
	}
}

// What the panel remembers is from one version of the rules. Taking a change back
// must not bring that version back.
func TestStampNeverReturns(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ana := panel("ana", "acme")
	stamp := func() string { return field(t, w.can(panel("bia", "acme"), organizations+"Me", `{}`), "stamp") }
	seen := map[string]bool{stamp(): true}
	for _, level := range []string{"sessions", "", "sessions", ""} {
		w.can(ana, organizations+"SetAccess", `{"viewerTeam":"payments","seenTeam":"platform","level":"`+level+`"}`)
		require.False(t, seen[stamp()], level)
		seen[stamp()] = true
	}
}

func TestDeletingAnOrganization(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	fay := panel("fay", "other")
	w.cannot(fay, organizations+"Delete", `{"name":"Other"}`, "still people")
	w.can(fay, organizations+"RemovePerson", `{"personId":"gil"}`)
	w.cannot(fay, organizations+"Delete", `{"name":"Other"}`, "only organization")
	w.can(fay, organizations+"Create", `{"name":"Third"}`)
	w.cannot(fay, organizations+"Delete", `{"name":"Acme"}`, "Type the name")
	w.can(fay, organizations+"Delete", `{"name":"Other"}`)
	require.Equal(t, "0", w.one(`SELECT COUNT(*) FROM sessions WHERE organization_id = 'other'`))
	require.Equal(t, "24", w.one(`SELECT COUNT(*) FROM sessions WHERE organization_id = 'acme'`))
	w.cannot(panel("bia", "acme"), organizations+"Create", `{"name":"Mine"}`, "Only the owner")
}

// Every change to who sees what is in the activity, for everyone to read.
func TestActivityTellsWhatChanged(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ana := panel("ana", "acme")
	w.can(ana, organizations+"SetAccess", `{"viewerTeam":"payments","seenTeam":"platform","level":"sessions"}`)
	w.can(ana, organizations+"SetAccess", `{"viewerTeam":"payments","seenTeam":"platform","level":"sessions"}`)
	require.Equal(t, "sessions", w.told(panel("bia", "acme"), "davi"))
	w.can(ana, organizations+"UpdatePerson", w.updated("gil", "member", "platform"))
	w.can(ana, organizations+"DeleteTeam", `{"id":"payments"}`)
	require.Equal(t, "nothing", w.told(panel("bia", "acme"), "davi"))
	require.Equal(t, "nothing", w.told(panel("bia", "acme"), "caio"))
	require.Equal(t, "access.changed,teams.changed,team.deleted", w.one(`SELECT string_agg(action, ',' ORDER BY id) FROM organization_activity`))
	require.Contains(t, w.can(panel("bia", "acme"), organizations+"ListActivity", `{}`), `"before":"nothing"`)

	// It keeps the name of who did it, and tells an invited address to few.
	w.exec(`UPDATE people SET name = '' WHERE id = 'rui'`)
	w.can(panel("rui", "acme"), organizations+"Rename", `{"name":"Acme Ltd"}`)
	require.Contains(t, w.can(panel("bia", "acme"), organizations+"ListActivity", `{}`), `"person":"rui"`)
	w.exec(`DELETE FROM organization_activity WHERE action = 'organization.renamed'`)
	w.can(ana, organizations+"SetName", `{"name":"Rui"}`)
	w.can(ana, organizations+"Invite", `{"email":"x@example.com","role":"member"}`)
	told := w.can(panel("bia", "acme"), organizations+"ListActivity", `{}`)
	require.Contains(t, told, "person.invited")
	require.NotContains(t, told, "x@example.com")
	require.NotContains(t, told, `"by"`)
	require.Contains(t, w.can(panel("rui", "acme"), organizations+"ListActivity", `{}`), "x@example.com")
	require.Equal(t, "3,1", w.one(`SELECT COUNT(*) FILTER (WHERE detail->>'by' <> 'Rui') || ',' || COUNT(*) FILTER (WHERE detail->>'by' = 'Rui') FROM organization_activity`))
	w.exec(`DELETE FROM organization_activity`)

	// Teams are told apart by who they are, not by what they are called.
	w.exec(`INSERT INTO teams(id, organization_id, name) VALUES ('both', 'acme', 'platform, support')`)
	w.can(ana, organizations+"UpdatePerson", w.updated("gil", "member", "platform", "support"))
	w.can(ana, organizations+"UpdatePerson", w.updated("gil", "member", "both"))
	require.Equal(t, "both", w.one(`SELECT string_agg(team_id, ',') FROM team_people WHERE person_id = 'gil' AND organization_id = 'acme'`))
}

// push sends a session with the token of a device.
func (w *world) push(tag, id, parent string) (int, string) {
	w.t.Helper()
	body := `{"session":{"id":"` + id + `","agent":"codex","deviceId":"device-ana","personId":"ana","projectPath":"/new","startedAt":"2026-01-01T00:00:00Z","lastActivityAt":"2026-01-01T00:00:00Z","parentSessionId":"` + parent + `",` +
		`"rawSize":"3","rawHash":"` + fmt.Sprintf("%x", sha256.Sum256([]byte("raw"))) + `"},"raw":"` + base64.StdEncoding.EncodeToString([]byte("raw")) + `"}`
	return w.call(device(tag), "/prosa.v1.SessionsService/Push", body)
}

// A device writes only what is its person's.
func TestPushStaysWithItsPerson(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	owner := func(id string) string {
		return w.one(`SELECT organization_id || ' ' || person_id || ' ' || device_id || ' ' || private FROM sessions WHERE id = $1`, id)
	}
	status, answer := w.push("bia", "id-davi", "")
	require.NotEqual(t, http.StatusOK, status)
	require.NotContains(t, answer, "davi@")
	require.NotContains(t, answer, "missing")
	require.Equal(t, "acme davi device-davi false", owner("id-davi"))
	require.Equal(t, "/folder-davi", w.one(`SELECT project_path FROM sessions WHERE id = 'id-davi'`))

	status, answer = w.push("bia", "fresh", "")
	require.Equal(t, http.StatusOK, status, answer)
	require.Equal(t, "acme bia device-bia false", owner("fresh"), "whatever the device says of itself")
	status, answer = w.push("gil-other", "elsewhere", "")
	require.Equal(t, http.StatusOK, status, answer)
	require.Equal(t, "other gil device-gil-other false", owner("elsewhere"))

	// A subagent of a session that is Only you is too, and later ones as well.
	status, answer = w.push("bia", "deep", "id-hidden-bia")
	require.Equal(t, http.StatusOK, status, answer)
	require.Equal(t, "acme bia device-bia true", owner("deep"))
	w.can(panel("bia", "acme"), "/prosa.v1.SessionsService/SetPrivate", `{"id":"id-bia","private":true}`)
	require.Equal(t, "true", w.one(`SELECT private FROM sessions WHERE id = 'id-child-bia'`))
	w.exec(`DELETE FROM sessions WHERE id = 'fresh'`) // it names the same device
	require.Equal(t, "nothing", w.told(panel("davi", "acme"), "bia"))
	w.can(panel("bia", "acme"), "/prosa.v1.SessionsService/SetPrivate", `{"id":"id-bia"}`)
	require.Equal(t, "sessions", w.told(panel("davi", "acme"), "bia"))
}

// Someone in two organizations on one computer: what is in one stays there, and
// the device learns only that it need not send it.
func TestOneComputerInTwoOrganizations(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.exec(`UPDATE devices SET machine_id = 'machine-gil' WHERE id = 'device-gil-other'`)
	var manifest struct {
		Entries []struct {
			ID, RawHash, LastSyncedAt string
			Elsewhere                 bool
		}
	}
	require.NoError(t, json.Unmarshal([]byte(w.can(device("gil"), "/prosa.v1.SessionsService/Manifest", `{}`)), &manifest))
	require.Len(t, manifest.Entries, 6)
	for _, e := range manifest.Entries {
		require.Equal(t, strings.HasSuffix(e.ID, "-other"), e.Elsewhere, e.ID)
		require.Equal(t, e.Elsewhere, e.RawHash == "", e.ID)
	}
	before := w.one(`SELECT last_synced_at FROM sync_state WHERE session_id = 'id-bia'`)
	_, _ = w.push("gil", "moved", "id-bia")
	w.exec(`UPDATE sync_state SET last_hash = 'old' WHERE session_id = 'moved'`)
	_, _ = w.push("gil", "moved", "")
	require.Equal(t, before, w.one(`SELECT last_synced_at FROM sync_state WHERE session_id = 'id-bia'`), "naming the session of someone else as the parent does not touch it")
	status, answer := w.push("gil", "id-gil-other", "")
	require.Equal(t, http.StatusConflict, status, answer)
	require.Equal(t, "/folder-gil-other", w.one(`SELECT project_path FROM sessions WHERE id = 'id-gil-other'`))

	// Only you follows a family into the other organization. That one is told
	// nothing else of it.
	status, answer = w.push("gil", "here", "id-hidden-gil-other")
	require.Equal(t, http.StatusOK, status, answer)
	require.Equal(t, "acme true", w.one(`SELECT organization_id || ' ' || private FROM sessions WHERE id = 'here'`))
	require.Equal(t, "0", w.one(`SELECT COUNT(*) FROM session_kinds WHERE session_id = 'id-hidden-gil-other' AND kind = 'orchestrator'`))
}

// A family can be in both organizations of its person. Only you covers all of it,
// and sharing is for the organization it is done in.
func TestOnlyYouCoversBothOrganizations(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	const setPrivate = "/prosa.v1.SessionsService/SetPrivate"
	acme, other := panel("gil", "acme"), panel("gil", "other")
	w.exec(`UPDATE devices SET machine_id = 'machine-gil' WHERE id = 'device-gil-other'`)
	for _, s := range [][3]string{{"gil", "in-acme", "id-gil-other"}, {"gil-other", "back", "in-acme"}} {
		status, answer := w.push(s[0], s[1], s[2])
		require.Equal(t, http.StatusOK, status, answer)
	}
	shared := func() string {
		return w.one(`SELECT COALESCE(string_agg(id, ',' ORDER BY id), '') FROM sessions WHERE id IN ('id-gil-other', 'in-acme', 'back') AND NOT private`)
	}
	stamp := func() string { return field(t, w.can(panel("ana", "acme"), organizations+"Me", `{}`), "stamp") }
	require.Equal(t, "back,id-gil-other,in-acme", shared())

	before := stamp()
	w.can(other, setPrivate, `{"id":"id-gil-other","private":true}`)
	require.Empty(t, shared())
	require.NotEqual(t, before, stamp(), "the panel forgets what it has of acme")
	w.cannot(acme, setPrivate, `{"id":"in-acme"}`, "Share that one")
	w.can(acme, setPrivate, `{"startedBefore":"2100-01-01T00:00:00Z"}`)
	require.Empty(t, shared(), "nor with all the others")

	w.can(other, setPrivate, `{"id":"id-gil-other"}`)
	require.Equal(t, "id-gil-other", shared())
	w.can(acme, setPrivate, `{"id":"in-acme"}`)
	require.Equal(t, "id-gil-other,in-acme", shared())
	w.can(other, setPrivate, `{"id":"back"}`)
	require.Equal(t, "back,id-gil-other,in-acme", shared())

	// The one above arrives last, as Only you.
	status, answer := w.push("gil", "early", "late")
	require.Equal(t, http.StatusOK, status, answer)
	w.exec(`INSERT INTO deleted_sessions(id) VALUES ('late')`)
	status, answer = w.push("gil-other", "late", "")
	require.Equal(t, http.StatusOK, status, answer)
	require.Equal(t, "true", w.one(`SELECT private FROM sessions WHERE id = 'early'`))
}

// A computer that two people use: the second one's sync leaves what the first one
// sent, and learns nothing about sessions of other computers.
func TestOneComputerOfTwoPeople(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.exec(`UPDATE devices SET machine_id = 'machine-bia' WHERE id = 'device-davi'`)
	status, answer := w.push("davi", "id-bia", "")
	require.Equal(t, http.StatusConflict, status, answer)
	ask := `{"askIds":["id-bia","id-hidden-bia","id-davi","id-caio","new"]}`
	require.JSONEq(t, `{"entries":[{"id":"id-bia","elsewhere":true},{"id":"id-hidden-bia","elsewhere":true}]}`, w.can(device("davi"), "/prosa.v1.SessionsService/Manifest", ask))
	require.JSONEq(t, `{}`, w.can(device("caio"), "/prosa.v1.SessionsService/Manifest", `{"askIds":["id-bia"]}`))
}

// Two people manage at once. A form that was open meanwhile does not give back
// what the other one took away.
func TestAnOldFormTakesNothingBack(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ana, rui := panel("ana", "acme"), panel("rui", "acme")
	rename := func(version, people string) string {
		return fmt.Sprintf(`{"id":"support","name":"Help","personIds":[%s],"version":%q}`, people, version)
	}
	form, hugo := w.version("support"), w.updated("hugo", "admin", "support")
	w.can(ana, organizations+"UpdatePerson", w.updated("hugo", "member"))
	w.cannot(rui, organizations+"SaveTeam", rename(form, `"hugo","rui"`), "changed the team support")
	w.cannot(rui, organizations+"SaveTeam", rename("", `"hugo","rui"`), "changed the team support")
	w.cannot(rui, organizations+"UpdatePerson", hugo, "the teams of hugo")
	require.Equal(t, "rui", w.one(`SELECT string_agg(person_id, ',') FROM team_people WHERE team_id = 'support'`))
	require.Equal(t, "member", w.one(`SELECT role FROM organization_people WHERE person_id = 'hugo'`))
	w.can(rui, organizations+"SaveTeam", rename(w.version("support"), `"rui"`))

	// What the panel translates comes apart from the values in it.
	w.cannot(rui, organizations+"SaveTeam", rename("", `"rui"`), `"prosa.v1.Refusal"`)
	w.cannot(rui, organizations+"SaveTeam", rename("", `"rui"`), `changed the team {team}`)

	// A rule that was taken away does not come back as a smaller one.
	w.can(ana, organizations+"SetAccess", `{"viewerTeam":"platform","seenTeam":"payments","level":"","before":"sessions"}`)
	w.cannot(rui, organizations+"SetAccess", `{"viewerTeam":"platform","seenTeam":"payments","level":"figures","before":"sessions"}`, "changed this rule")
	require.Equal(t, "nothing", w.told(panel("davi", "acme"), "bia"))
	w.can(rui, organizations+"SetAccess", `{"viewerTeam":"platform","seenTeam":"payments","level":"figures"}`)
}

// An organization knows a person by the address it invited, and by no other.
func TestEachOrganizationKnowsOneAddress(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	itself := who{"Authorization": "Admin " + adminToken}
	w.exec(`UPDATE people SET name = '' WHERE id = 'bia'`)
	w.exec(`INSERT INTO team_people(organization_id, team_id, person_id) VALUES ('acme', 'platform', 'caio')`)
	fay := panel("fay", "other")
	w.can(fay, organizations+"Invite", `{"email":"work@bia.example","role":"admin"}`)
	require.Contains(t, w.can(itself, organizations+"SignIn", signIn(`"bia@example.com","work@bia.example"`)), `"personId":"bia"`)
	bia := panel("bia", "other")
	w.joins(bia, w.one(`SELECT id FROM invitations`))
	w.exec(`UPDATE people SET name = '' WHERE id = 'bia'`)
	w.can(bia, organizations+"Invite", `{"email":"next@example.com","role":"member"}`)
	w.can(itself, organizations+"SignIn", signIn(`"next@example.com"`))
	for name, answer := range map[string]string{
		"people":     w.can(fay, organizations+"Get", `{}`),
		"activity":   w.can(fay, organizations+"ListActivity", `{}`),
		"invitation": w.can(who{"Authorization": "Admin " + adminToken, auth.EmailHeader: "next@example.com"}, organizations+"Me", `{}`),
	} {
		require.Contains(t, answer, "work", name)
		require.NotContains(t, answer, "bia@", name)
		require.NotContains(t, answer, `"name":"bia"`, name)
	}
	require.Contains(t, w.can(panel("ana", "acme"), organizations+"Get", `{}`), "bia@example.com")

	// Nor is another address of someone here told to who tries it.
	w.can(panel("rui", "acme"), organizations+"Invite", `{"email":"work@bia.example","role":"member"}`)
}

// The owner of the server is invited under an address that is not theirs there.
func TestTheOwnerOfTheServerIsInvited(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	itself := who{"Authorization": "Admin " + adminToken}
	w.can(panel("fay", "other"), organizations+"Invite", `{"email":"owner@work.example","role":"member"}`)
	in := `{"emails":["owner@work.example","owner@home.example"],"ownerEmails":["owner@home.example"]}`
	require.Contains(t, w.can(itself, organizations+"SignIn", in), `"email":"owner@home.example"`)
	founder := who{"Authorization": "Admin " + adminToken, auth.EmailHeader: "owner@home.example"}
	w.joins(founder, w.one(`SELECT id FROM invitations`))
	require.Equal(t, "owner@work.example", w.one(`SELECT email FROM organization_people WHERE organization_id = 'other' AND person_id = 'person-1'`))
}

// The development login offers someone until they answer.
func TestAccountsHaveWhoIsInvited(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	itself := who{"Authorization": "Admin " + adminToken}
	w.can(panel("ana", "acme"), organizations+"Invite", `{"email":"new@example.com","role":"member"}`)
	listed := func() string { return w.can(itself, organizations+"ListAccounts", `{}`) }
	require.Contains(t, listed(), "new@example.com")
	w.can(itself, organizations+"SignIn", signIn(`"new@example.com"`))
	require.Contains(t, listed(), "new@example.com")
	w.joins(panel("new", ""), w.one(`SELECT id FROM invitations`))
	require.Equal(t, 1, strings.Count(listed(), "new@example.com"))
}

// Nothing below a session that is Only you can be shared by itself.
func TestOnlyYouHoldsForTheFamily(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	bia, private := panel("bia", "acme"), "/prosa.v1.SessionsService/SetPrivate"
	shared := func() string {
		return w.one(`SELECT string_agg(id, ',' ORDER BY id) FROM sessions WHERE person_id = 'bia' AND NOT private`)
	}
	w.can(bia, private, `{"id":"id-bia","private":true}`)
	w.cannot(bia, private, `{"id":"id-child-bia"}`, "Share that one")
	require.Equal(t, "", w.one(`SELECT COALESCE(string_agg(id, ','), '') FROM sessions WHERE person_id = 'bia' AND NOT private`))
	w.can(bia, private, `{"id":"id-bia"}`)
	require.Equal(t, "id-bia,id-child-bia", shared())

	// A subagent that began after the moment goes with the session it is of.
	w.exec(`UPDATE sessions SET started_at = '2026-01-01' WHERE id = 'id-bia'`)
	w.exec(`UPDATE sessions SET started_at = '2026-03-01' WHERE id = 'id-child-bia'`)
	w.can(bia, private, `{"startedBefore":"2026-02-01T00:00:00Z","private":true}`)
	require.Equal(t, "nothing", w.told(panel("davi", "acme"), "bia"))
	w.can(bia, private, `{"startedBefore":"2026-02-01T00:00:00Z"}`)
	require.Equal(t, "id-bia,id-child-bia", shared())
}

// Figures say which repository, not what else is in its address.
func TestFiguresCleanTheRepository(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	for remote, seen := range map[string]string{
		"https://bia:s3cret@example.com/acme/shop.git":      `"https://example.com/acme/shop.git"`,
		"https://s3cret@example.com/acme/shop?token=s3cret": `"https://example.com/acme/shop"`,
		"ssh://git@example.com:22/acme/shop.git":            `"ssh://example.com:22/acme/shop.git"`,
		"git@example.com:acme/shop.git":                     `"git@example.com:acme/shop.git"`,
		"/home/s3cret/shop.git":                             "",
		"file:///home/s3cret/shop.git":                      "",
		"../s3cret":                                         "",
		`C:\s3cret\shop`:                                    "",
	} {
		w.exec(`UPDATE sessions SET project_remote = $1 WHERE id = 'id-bia'`, remote)
		answer := w.can(panel("ana", "acme"), "/prosa.v1.SessionsService/List", `{`+window+`,"people":["bia"]}`) +
			w.can(panel("ana", "acme"), "/prosa.v1.AnalyticsService/GetReport", `{`+window+`,"people":["bia"],"report":"projects"}`)
		require.NotContains(t, answer, "s3cret", remote)
		require.NotContains(t, w.can(panel("ana", "acme"), "/prosa.v1.SessionsService/List", `{`+window+`,"projectMatch":"s3cret"}`), "id-bia", remote)
		require.Contains(t, answer, seen)
		require.Contains(t, w.can(panel("davi", "acme"), "/prosa.v1.SessionsService/Get", `{"id":"id-bia"}`), "id-bia")
	}
}

// The same computer serves two people, and one person in two organizations,
// without one taking what the other has.
func TestLoginOfADevice(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	login := func(as who, keep bool) (token, id string) {
		verifier := "verifier-verifier-verifier-verifier-verifier"
		sum := sha256.Sum256([]byte(verifier))
		begun := w.can(who{}, "/prosa.v1.AuthService/BeginLogin", `{"hostname":"shared","deviceFingerprint":"machine-bia","codeChallenge":"`+
			base64.RawURLEncoding.EncodeToString(sum[:])+`","redirectUri":"http://127.0.0.1:9/callback","clientState":"s"}`)
		approved := w.can(as, "/prosa.v1.AuthService/ApproveLogin", fmt.Sprintf(`{"requestId":%q,"keepEarlier":%v}`, field(t, begun, "requestId"), keep))
		done := w.can(who{}, "/prosa.v1.AuthService/ExchangeCode", `{"code":"`+field(t, approved, "code")+`","codeVerifier":"`+verifier+`","redirectUri":"http://127.0.0.1:9/callback"}`)
		return field(t, done, "token"), field(t, done, "deviceId")
	}
	_, same := login(panel("bia", "acme"), false)
	require.Equal(t, "device-bia", same)
	token, other := login(panel("davi", "acme"), true)
	require.NotEqual(t, same, other)
	require.Equal(t, "bia", w.one(`SELECT person_id FROM devices WHERE id = 'device-bia'`))
	as := who{"Authorization": "Bearer " + token}
	require.Equal(t, "sessions", w.told(as, "davi"))
	require.Equal(t, "nothing", w.told(as, "bia"))

	// What it did before the login stays with its person when they ask so.
	w.exec(`INSERT INTO device_tokens(token_hash, device_id) VALUES ($1, $2)`, auth.HashBearer("bearer-again"), other)
	status, answer := w.push("again", "earlier", "")
	require.Equal(t, http.StatusOK, status, answer)
	require.Equal(t, "davi true", w.one(`SELECT person_id || ' ' || private FROM sessions WHERE id = 'earlier'`))

	_, first := login(panel("gil", "acme"), false)
	_, second := login(panel("gil", "other"), false)
	require.NotEqual(t, first, second)
	require.True(t, strings.Contains(w.one(`SELECT string_agg(organization_id, ',' ORDER BY organization_id) FROM devices WHERE hostname = 'shared' AND person_id = 'gil'`), "acme,other"))
}
