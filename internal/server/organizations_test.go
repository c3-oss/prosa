package server

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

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
	update := func(person, role string) string {
		return `{"personId":"` + person + `","role":"` + role + `"}`
	}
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
	w.can(newcomer(""), organizations+"AnswerInvitation", `{"id":"`+id+`","accept":true}`)
	w.cannot(newcomer(""), organizations+"AnswerInvitation", `{"id":"`+id+`","accept":true}`, "gone")
	require.Equal(t, "figures", w.told(newcomer("acme"), "bia"))
	require.Equal(t, "member", w.one(`SELECT role FROM organization_people op JOIN person_emails e USING (person_id) WHERE email = 'new@example.com'`))
	w.cannot(ana, organizations+"Invite", `{"email":"new@example.com","role":"member"}`, "already")

	// An owner invited as a member under another address stays the owner.
	w.can(panel("rui", "acme"), organizations+"Invite", `{"email":"ana@home.example","role":"member"}`)
	w.can(itself, organizations+"SignIn", signIn(`"ana@example.com","ana@home.example"`))
	w.can(ana, organizations+"AnswerInvitation", `{"id":"`+w.one(`SELECT id FROM invitations`)+`","accept":true}`)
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
	w.can(panel("davi", ""), organizations+"AnswerInvitation", `{"id":"`+w.one(`SELECT id FROM invitations`)+`","accept":true}`)
	require.Equal(t, "sessions", w.told(davi, "davi"))
	require.Equal(t, "nothing", w.told(davi, "bia"), "in no team any more")
	for _, as := range []who{device("davi"), app("davi")} {
		require.Equal(t, "nothing", w.told(as, "davi"), "an old token does not come back")
	}

	require.Equal(t, "2", field(t, w.can(ana, organizations+"DeleteSessions", `{"personId":"eva"}`), "deleted"), "the private one is not told")
	require.Equal(t, "0", w.one(`SELECT COUNT(*) FROM sessions WHERE person_id = 'eva'`))
	require.Equal(t, "3", w.one(`SELECT COUNT(*) FROM sessions WHERE person_id = 'davi'`))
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
	w.can(ana, organizations+"UpdatePerson", `{"personId":"gil","role":"member","teamIds":["platform"]}`)
	w.can(ana, organizations+"DeleteTeam", `{"id":"payments"}`)
	require.Equal(t, "nothing", w.told(panel("bia", "acme"), "davi"))
	require.Equal(t, "nothing", w.told(panel("bia", "acme"), "caio"))
	require.Equal(t, "access.changed,teams.changed,team.deleted", w.one(`SELECT string_agg(action, ',' ORDER BY id) FROM organization_activity`))
	require.Contains(t, w.can(panel("bia", "acme"), organizations+"ListActivity", `{}`), `"before":"nothing"`)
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

func TestManifestIsOnlyOfItsPerson(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	answer := w.can(device("gil"), "/prosa.v1.SessionsService/Manifest", `{}`)
	require.Contains(t, answer, "id-gil")
	require.NotContains(t, answer, "id-bia")
	require.NotContains(t, answer, "id-gil-other")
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
