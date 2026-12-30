package server

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/server/auth"
	"github.com/c3-oss/prosa/internal/server/handlers"
	"github.com/c3-oss/prosa/internal/server/rawstore"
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
func (w *world) version(id string) string { return w.versionFor(panel("bia", "acme"), id) }

func (w *world) versionFor(as who, id string) string {
	w.t.Helper()
	var got struct {
		People, Teams []struct{ ID, Version string }
	}
	require.NoError(w.t, json.Unmarshal([]byte(w.can(as, organizations+"Get", `{}`)), &got))
	for _, one := range append(got.People, got.Teams...) {
		if one.ID == id {
			return one.Version
		}
	}
	return ""
}

// about asks something of a person as the caller sees them now.
func (w *world) about(as who, person string) string {
	w.t.Helper()
	return fmt.Sprintf(`{"personId":%q,"version":%q}`, person, w.versionFor(as, person))
}

const setPrivate = "/prosa.v1.SessionsService/SetPrivate"

// shared asks to share one session, or all of them, with those who are shown now.
func (w *world) shared(as who, id string) string {
	w.t.Helper()
	which := fmt.Sprintf(`"id":%q`, id)
	if id == "" {
		which = `"startedBefore":"2100-01-01T00:00:00Z"`
	}
	return fmt.Sprintf(`{%s,"audience":%q}`, which, field(w.t, w.can(as, organizations+"Get", `{}`), "audience"))
}

// in is what a form about acme sends of the teams that were chosen in it.
func (w *world) in(teams ...string) string {
	w.t.Helper()
	versions := map[string]string{}
	for _, id := range teams {
		versions[id] = w.version(id)
	}
	out, err := json.Marshal(versions)
	require.NoError(w.t, err)
	return `"teamVersions":` + string(out)
}

func (w *world) rule(viewer, seen, level, before string) string {
	w.t.Helper()
	return fmt.Sprintf(`{"viewerTeam":%q,"seenTeam":%q,"level":%q,"before":%q,%s}`, viewer, seen, level, before, w.in(viewer, seen))
}

func (w *world) updated(person, role string, teams ...string) string {
	w.t.Helper()
	ids, err := json.Marshal(append([]string{}, teams...))
	require.NoError(w.t, err)
	return fmt.Sprintf(`{"personId":%q,"role":%q,"teamIds":%s,"version":%q,%s}`, person, role, ids, w.version(person), w.in(teams...))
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
	w.cannot(rui, organizations+"RemovePerson", w.about(rui, "ana"), "Only an owner")
	w.cannot(rui, organizations+"Invite", `{"emails":["x@example.com"],"role":"owner"}`, "Only an owner")
	w.cannot(rui, organizations+"UpdatePerson", update("bia", "king"), "Choose a role")
	w.can(rui, organizations+"UpdatePerson", update("bia", "admin"))

	w.can(ana, organizations+"Invite", `{"emails":["x@example.com"],"role":"owner"}`)
	require.Contains(t, w.can(rui, organizations+"Invite", `{"emails":["x@example.com"],"role":"member"}`), `"state":"waiting"`)
	require.Equal(t, "owner", w.one(`SELECT role FROM invitations`), "nobody replaces what someone else decided")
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
	w.cannot(fay, organizations+"SaveTeam", `{"name":"Spies","personIds":["fay","bia"]}`, "not in the organization")
	w.can(fay, organizations+"SaveTeam", `{"name":"Spies","personIds":["fay"]}`)
	spies := w.one(`SELECT id FROM teams WHERE name = 'Spies'`)
	w.can(panel("ana", "acme"), organizations+"Invite", `{"emails":["x@example.com"],"role":"member"}`)
	invitation := w.one(`SELECT id FROM invitations`)

	for procedure, body := range map[string]string{
		"SetAccess":          `{"viewerTeam":"` + spies + `","seenTeam":"payments","level":"sessions"}`,
		"SaveTeam":           `{"id":"payments","name":"Ours","personIds":["fay"]}`,
		"DeleteTeam":         `{"id":"payments"}`,
		"UpdatePerson":       `{"personId":"bia","role":"admin"}`,
		"RemovePerson":       `{"personId":"bia"}`,
		"DeleteSessions":     `{"personId":"eva"}`,
		"WithdrawInvitation": `{"id":"` + invitation + `"}`,
		"Invite":             `{"emails":["y@example.com"],"role":"member","teamIds":["payments"]}`,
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
	w.can(ana, organizations+"Invite", `{"emails":[" New@Example.com "],"role":"member","teamIds":["payments"],`+w.in("payments")+`}`)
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
	w.can(ana, organizations+"SetAccess", w.rule("support", "payments", "sessions", ""))
	w.cannot(newcomer(""), organizations+"AnswerInvitation", `{"id":"`+id+`","accept":true,"terms":"`+read+`"}`, "has just changed")
	w.can(ana, organizations+"SetAccess", w.rule("support", "payments", "", "sessions"))
	require.Equal(t, read, terms())
	for _, table := range []string{"organizations", "teams"} {
		id := map[string]string{"organizations": "acme", "teams": "payments"}[table]
		name := w.one(`SELECT name FROM `+table+` WHERE id = $1`, id)
		w.exec(`UPDATE `+table+` SET name = 'Renamed' WHERE id = $1`, id)
		w.cannot(newcomer(""), organizations+"AnswerInvitation", `{"id":"`+w.one(`SELECT id FROM invitations`)+`","accept":true,"terms":"`+read+`"}`, "has just changed")
		w.exec(`UPDATE `+table+` SET name = $2 WHERE id = $1`, id, name)
	}
	w.joins(newcomer(""), id)
	w.cannot(newcomer(""), organizations+"AnswerInvitation", `{"id":"`+id+`","accept":true}`, "gone")
	require.Equal(t, "figures", w.told(newcomer("acme"), "bia"))
	require.Equal(t, "member", w.one(`SELECT role FROM organization_people op JOIN person_emails e USING (person_id) WHERE e.email = 'new@example.com'`))
	require.Contains(t, w.can(ana, organizations+"Invite", `{"emails":["new@example.com"],"role":"member"}`), `"state":"here"`)

	// An owner invited as a member under another address stays the owner.
	w.can(panel("rui", "acme"), organizations+"Invite", `{"emails":["ana@home.example"],"role":"member"}`)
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
	w.can(ana, organizations+"RemovePerson", w.about(ana, "davi"))
	for _, as := range []who{davi, device("davi"), app("davi")} {
		require.Equal(t, "nothing", w.told(as, "davi"))
		require.Equal(t, "nothing", w.told(as, "bia"))
	}
	require.Equal(t, "sessions", w.told(panel("hugo", "acme"), "davi"), "Support still reads Platform")
	w.cannot(ana, organizations+"DeleteSessions", `{"personId":"bia"}`, "still here")
	w.cannot(panel("rui", "acme"), organizations+"DeleteSessions", `{"personId":"davi"}`, "")

	w.can(ana, organizations+"Invite", `{"emails":["davi@example.com"],"role":"member"}`)
	w.joins(panel("davi", ""), w.one(`SELECT id FROM invitations`))
	require.Equal(t, "sessions", w.told(davi, "davi"))
	require.Equal(t, "nothing", w.told(davi, "bia"), "in no team any more")
	for _, as := range []who{device("davi"), app("davi")} {
		require.Equal(t, "nothing", w.told(as, "davi"), "an old token does not come back")
	}

	require.Equal(t, "2", field(t, w.can(ana, organizations+"DeleteSessions", w.about(ana, "eva")), "deleted"), "the private one is not told")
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
		w.can(ana, organizations+"Invite", `{"emails":["`+email+`"],"role":"`+role+`"}`)
		return w.one(`SELECT id FROM invitations WHERE email = $1`, email)
	}
	accept := func(id string) string { return `{"id":"` + id + `","accept":true}` }

	// An invitation that says something else is another one.
	first := invite("nia@example.com", "member")
	w.can(ana, organizations+"Invite", `{"emails":["nia@example.com"],"role":"owner"}`)
	require.Equal(t, "member", w.one(`SELECT role FROM invitations WHERE id = $1`, first))
	w.can(ana, organizations+"WithdrawInvitation", `{"id":"`+first+`"}`)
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
	w.can(ana, organizations+"RemovePerson", w.about(ana, person))
	w.cannot(nia, organizations+"AnswerInvitation", accept("late"), "")

	// The same for a login that was approved and not finished.
	verifier := "verifier-verifier-verifier-verifier-verifier"
	sum := sha256.Sum256([]byte(verifier))
	begun := w.can(who{}, "/prosa.v1.AuthService/BeginLogin", `{"hostname":"h","deviceFingerprint":"late","codeChallenge":"`+
		base64.RawURLEncoding.EncodeToString(sum[:])+`","redirectUri":"http://127.0.0.1:9/callback","clientState":"s"}`)
	approved := w.can(panel("gil", "acme"), "/prosa.v1.AuthService/ApproveLogin", fmt.Sprintf(`{"requestId":%q}`, field(t, begun, "requestId")))
	w.can(ana, organizations+"RemovePerson", w.about(ana, "gil"))
	w.joins(gil, invite("gil@example.com", "member"))
	w.cannot(who{}, "/prosa.v1.AuthService/ExchangeCode", `{"code":"`+field(t, approved, "code")+`","codeVerifier":"`+verifier+`","redirectUri":"http://127.0.0.1:9/callback"}`, "")
}

// What somebody deletes is not shared by the next sync of a computer that has it.
func TestDeletedSessionsComeBackAsOnlyYou(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.exec(`UPDATE devices SET machine_id = 'machine-gil' WHERE id = 'device-gil-other'`)
	fay, gil := panel("fay", "other"), panel("gil", "acme")
	w.can(fay, organizations+"RemovePerson", w.about(fay, "gil"))
	w.can(fay, organizations+"DeleteSessions", w.about(fay, "gil"))
	status, answer := w.push("gil", "id-gil-other", "")
	require.Equal(t, http.StatusOK, status, answer)
	require.Equal(t, "acme true", w.one(`SELECT organization_id || ' ' || private FROM sessions WHERE id = 'id-gil-other'`))
	w.can(gil, setPrivate, w.shared(gil, "id-gil-other"))
	require.Equal(t, "false", w.one(`SELECT private FROM sessions WHERE id = 'id-gil-other'`), "sharing it is up to them")
}

// drain has the server work on its list of files to remove until none is due, and
// what is left is as expected.
func (w *world) drain(left string) {
	w.t.Helper()
	ctx, cancel := context.WithCancel(w.t.Context())
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		rawstore.Removals{Pool: w.pool, Files: w.raw}.Run(ctx)
	}()
	defer func() { cancel(); <-ended }()
	require.Eventually(w.t, func() bool {
		return w.one(`SELECT COALESCE(string_agg(uri, ' ' ORDER BY uri), '') || '|' || COUNT(*) FILTER (WHERE next_at <= NOW() AND starts_with(uri, $1)) FROM raw_removals`,
			w.place) == left+"|0"
	}, 20*time.Second, 20*time.Millisecond)
}

// A deleted file is on the list until the storage has removed it, and one that
// cannot be removed is in the way of no other.
func TestDeletedFilesAreRemovedLater(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ana, fay := panel("ana", "acme"), panel("fay", "other")
	deleted := []string{"/raw/file-child-eva", "/raw/file-eva", "/raw/file-hidden-eva", "/raw/file-child-fay", "/raw/file-fay", "/raw/file-hidden-fay"}
	w.files.set(func() { w.files.down = true })
	require.Equal(t, "3", field(t, w.can(ana, organizations+"DeleteSessions", w.about(ana, "eva")), "filesLeft"))
	w.can(fay, organizations+"Create", `{"name":"Third"}`)
	w.can(fay, organizations+"RemovePerson", w.about(fay, "gil"))
	require.Equal(t, "6", field(t, w.can(fay, organizations+"Delete", `{"name":"Other"}`), "filesLeft"))
	require.Equal(t, "9", w.one(`SELECT COUNT(*) FROM raw_removals WHERE tries = 1 AND next_at > NOW()`), "each was tried, and waits")
	require.Equal(t, deleted, w.files.has(deleted...))

	const stuck = "/raw/file-child-eva" // the first of them
	w.files.set(func() { w.files.down, w.files.stuck[stuck] = false, true })
	w.exec(`UPDATE raw_removals SET next_at = NOW()`)
	w.drain("s3:/" + stuck)
	require.Equal(t, []string{stuck}, w.files.has(deleted...))
	require.Equal(t, []string{"/raw/file-davi", "/raw/file-gil"}, w.files.has("/raw/file-davi", "/raw/file-gil"), "nobody deleted these")
	require.Equal(t, "2 true", w.one(`SELECT tries || ' ' || (next_at > NOW() + interval '90 seconds') FROM raw_removals`), "it waits longer each time")
	w.exec(`UPDATE raw_removals SET tries = 500, next_at = NOW()`)
	w.drain("s3:/" + stuck)
	require.Equal(t, "true", w.one(`SELECT next_at BETWEEN NOW() + interval '5 hours' AND NOW() + interval '6 hours' FROM raw_removals`), "and never for days")

	w.files.set(func() { delete(w.files.stuck, stuck) })
	w.exec(`UPDATE raw_removals SET next_at = NOW()`)
	w.drain("")
	require.Empty(t, w.files.has(deleted...))

	const old = "device-davi/codex/2026/06/id-davi.jsonl" // the same for every transcript of the session
	w.exec(`UPDATE sessions SET raw_uri = 's3://raw/' || $1 WHERE id = 'id-davi'`, old)
	w.files.set(func() { w.files.have["/raw/"+old] = true })
	w.exec(`UPDATE organization_people SET left_at = NOW() WHERE person_id = 'davi'`)
	require.NotContains(t, w.can(ana, organizations+"DeleteSessions", w.about(ana, "davi")), "filesLeft")
	require.Empty(t, w.files.has("/raw/"+old), "at once, when the storage answers")
	require.Equal(t, "0", w.one(`SELECT COUNT(*) FROM raw_removals`))
}

// A move leaves copies, which nobody would find once their session is gone.
func TestDeletingSessionsTakesTheirOldCopies(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.exec(`INSERT INTO storage_copies(uri, session_id, raw_hash, size) VALUES ('s3://raw/copy-eva', 'id-eva', 'hash-eva', 9), ('s3://raw/copy-bia', 'id-bia', 'hash-bia', 9)`)
	w.files.set(func() { w.files.have["/raw/copy-eva"], w.files.have["/raw/copy-bia"] = true, true })
	ana := panel("ana", "acme")
	w.can(ana, organizations+"DeleteSessions", w.about(ana, "eva"))
	require.Equal(t, []string{"/raw/copy-bia"}, w.files.has("/raw/copy-eva", "/raw/copy-bia", "/raw/file-eva"))
	require.Equal(t, "id-bia", w.one(`SELECT string_agg(session_id, ' ') FROM storage_copies`))
	require.Equal(t, "0", w.one(`SELECT COUNT(*) FROM raw_removals`))
}

// A server that has another bucket now cannot remove these files, and forgets none.
func TestFilesOfAnotherBucketStayOnTheList(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ana := panel("ana", "acme")
	w.exec(`UPDATE sessions SET raw_uri = 's3://before/file-eva' WHERE id = 'id-eva'`)
	w.files.set(func() { w.files.have["/before/file-eva"] = true })
	w.exec(`INSERT INTO raw_removals(uri) VALUES ('s3://raw/file-orphan'), ('odd')`)
	require.Equal(t, "1", field(t, w.can(ana, organizations+"DeleteSessions", w.about(ana, "eva")), "filesLeft"))
	w.drain("odd s3://before/file-eva")
	require.Equal(t, "0", w.one(`SELECT MAX(tries) FROM raw_removals`), "it can go as soon as the bucket is back")

	w.keepIn("before")
	w.exec(`UPDATE raw_removals SET next_at = NOW()`) // a minute later
	w.drain("odd")
	require.Empty(t, w.files.has("/before/file-eva"))
}

// Whoever deletes a lot does not wait for all of it.
func TestDeletingManyFilesTakesNoLonger(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ana := panel("ana", "acme")
	w.exec(`INSERT INTO sessions(id, agent, device_id, project_path, started_at, last_activity_at, raw_uri, raw_hash, raw_size, organization_id, person_id, request_coverage)
		SELECT 'many-' || n, 'codex', 'device-eva', '/work', NOW(), NOW(), 's3://raw/many-' || n, 'hash', 9, 'acme', 'eva', 'none' FROM generate_series(1, 60) n`)
	w.files.set(func() { w.files.slow = 100 * time.Millisecond })
	left, err := strconv.Atoi(field(t, w.can(ana, organizations+"DeleteSessions", w.about(ana, "eva")), "filesLeft"))
	require.NoError(t, err)
	require.Less(t, left, 63, "it began")
	require.GreaterOrEqual(t, left, 43, "and in two seconds no more than twenty fit")
	require.Equal(t, "true", w.one(`SELECT SUM(tries) <= 1 FROM raw_removals`), "only the one at the end of the time was tried")
	w.files.set(func() { w.files.slow = 0 })
	w.exec(`UPDATE raw_removals SET next_at = NOW()`)
	w.drain("")
}

func TestTeamsHaveOnlyWhoIsHere(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ana := panel("ana", "acme")
	for person, why := range map[string]string{"eva": "has left", "fay": "not in the organization"} {
		w.cannot(ana, organizations+"SaveTeam", `{"name":"New","level":"figures","personIds":["bia","`+person+`"]}`, why)
		w.cannot(ana, organizations+"SaveTeam", `{"id":"payments","name":"payments","version":"`+w.version("payments")+`","personIds":["bia","`+person+`"]}`, why)
	}
	require.Equal(t, "3", w.one(`SELECT COUNT(*) FROM teams`))
	require.Equal(t, "bia,caio", w.one(`SELECT string_agg(person_id, ',' ORDER BY person_id) FROM team_people WHERE team_id = 'payments'`))
}

// A device says whose it is as soon as the server has had anyone else.
func TestWhoami(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	whoami := func(tag string) string { return w.can(device(tag), "/prosa.v1.AuthService/Whoami", `{}`) }
	require.Equal(t, "other", strings.ToLower(field(t, whoami("fay"), "organization")))
	require.Equal(t, "fay (fay@example.com)", field(t, whoami("fay"), "person"))
	w.exec(`UPDATE organization_people SET left_at = NOW() WHERE person_id = 'gil' AND organization_id = 'other'`)
	require.Equal(t, "fay (fay@example.com)", field(t, whoami("fay"), "person"), "alone in it, and not on the server")
}

// during starts a call that waits for a change to the organization, makes the
// change, and returns what the call says after it.
func (w *world) during(change string, call func() int) int {
	w.t.Helper()
	tx, err := w.pool.Begin(w.t.Context())
	require.NoError(w.t, err)
	defer func() { _ = tx.Rollback(context.Background()) }()
	var pid int
	require.NoError(w.t, tx.QueryRow(w.t.Context(), `SELECT pg_backend_pid() FROM (SELECT pg_advisory_xact_lock(5, hashtext('acme'))) AS held`).Scan(&pid))

	out := make(chan int, 1)
	go func() { out <- call() }()
	w.waits(pid)
	_, err = tx.Exec(w.t.Context(), change)
	require.NoError(w.t, err)
	require.NoError(w.t, tx.Commit(w.t.Context()))
	return <-out
}

// waits is until a call of this test waits for a transaction. Other tests have an
// acme too, and its lock is the same.
func (w *world) waits(pid int) {
	w.t.Helper()
	require.Eventually(w.t, func() bool {
		return w.one(`SELECT COUNT(*) FROM pg_stat_activity WHERE $1 = ANY(pg_blocking_pids(pid)) AND application_name = current_schema()`, pid) != "0"
	}, 10*time.Second, 10*time.Millisecond, "it waits for the change")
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
	require.NotEqual(t, http.StatusOK, w.during(gone, call("SessionsService/SetPrivate", w.shared(davi, "id-hidden-davi"))))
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

	// Two people whose families are in both organizations, the other way around.
	w.exec(`INSERT INTO organization_people(organization_id, person_id, email, role) VALUES ('other', 'bia', 'bia@example.com', 'member')`)
	w.exec(`INSERT INTO devices(id, hostname, machine_id, friendly_name, fingerprinted_at, organization_id, person_id) VALUES ('device-bia-other', 'h', 'machine-bia', 'h', NOW(), 'other', 'bia')`)
	w.exec(`INSERT INTO device_tokens(token_hash, device_id) VALUES ($1, 'device-bia-other')`, auth.HashBearer("bearer-bia-other"))
	for i := range 20 {
		id := func(name string) string { return fmt.Sprintf("%s-across-%d", name, i) }
		for _, s := range [][3]string{{"bia", "bia-top", ""}, {"bia-other", "bia-bottom", "bia-middle"}, {"gil-other", "gil-top", ""}, {"gil", "gil-bottom", "gil-middle"}} {
			parent := s[2]
			if parent != "" {
				parent = id(parent)
			}
			status, answer := w.push(s[0], id(s[1]), parent)
			require.Equal(t, http.StatusOK, status, answer)
		}
		w.exec(`UPDATE sessions SET private = TRUE WHERE id = ANY($1)`, []string{id("bia-top"), id("gil-top")})
		a, b := atOnce(
			func() int { status, _ := w.push("bia", id("bia-middle"), id("bia-top")); return status },
			func() int { status, _ := w.push("gil-other", id("gil-middle"), id("gil-top")); return status },
		)
		require.Equal(t, []int{http.StatusOK, http.StatusOK}, []int{a, b})
		require.Equal(t, "6", w.one(`SELECT COUNT(*) FROM sessions WHERE private AND id LIKE '%-across-' || $1::text`, fmt.Sprint(i)))
	}
	w.exec(`DELETE FROM sessions WHERE id LIKE '%-across-%'`)
	w.exec(`DELETE FROM devices WHERE id = 'device-bia-other'`)
	w.exec(`DELETE FROM organization_people WHERE organization_id = 'other' AND person_id = 'bia'`)

	// Both of the organizations of someone.
	fay := panel("fay", "other")
	w.can(fay, organizations+"RemovePerson", w.about(fay, "gil"))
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
	before := ""
	for _, level := range []string{"sessions", "", "sessions", ""} {
		w.can(ana, organizations+"SetAccess", w.rule("payments", "platform", level, before))
		before = level
		require.False(t, seen[stamp()], level)
		seen[stamp()] = true
	}
}

func TestDeletingAnOrganization(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	fay := panel("fay", "other")
	w.cannot(fay, organizations+"Delete", `{"name":"Other"}`, "still people")
	w.can(fay, organizations+"RemovePerson", w.about(fay, "gil"))
	w.cannot(fay, organizations+"Delete", `{"name":"Other"}`, "only organization")
	w.can(fay, organizations+"Create", `{"name":"Third"}`)
	w.cannot(fay, organizations+"Delete", `{"name":"Acme"}`, "Type the name")
	w.can(fay, organizations+"Delete", `{"name":"Other"}`)
	require.Equal(t, "0", w.one(`SELECT COUNT(*) FROM sessions WHERE organization_id = 'other'`))
	require.Equal(t, "24", w.one(`SELECT COUNT(*) FROM sessions WHERE organization_id = 'acme'`))
}

// Every change to who sees what is in the activity, for everyone to read.
func TestActivityTellsWhatChanged(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ana := panel("ana", "acme")
	w.can(ana, organizations+"SetAccess", w.rule("payments", "platform", "sessions", ""))
	w.can(ana, organizations+"SetAccess", w.rule("payments", "platform", "sessions", ""))
	require.Equal(t, "sessions", w.told(panel("bia", "acme"), "davi"))
	w.can(ana, organizations+"UpdatePerson", w.updated("gil", "member", "platform"))
	w.can(ana, organizations+"DeleteTeam", fmt.Sprintf(`{"id":"payments","version":%q}`, w.version("payments")))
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
	w.can(ana, organizations+"Invite", `{"emails":["x@example.com"],"role":"member"}`)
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
	w.can(panel("bia", "acme"), setPrivate, `{"id":"id-bia","private":true}`)
	require.Equal(t, "true", w.one(`SELECT private FROM sessions WHERE id = 'id-child-bia'`))
	w.exec(`DELETE FROM sessions WHERE id = 'fresh'`) // it names the same device
	require.Equal(t, "nothing", w.told(panel("davi", "acme"), "bia"))
	w.can(panel("bia", "acme"), setPrivate, w.shared(panel("bia", "acme"), "id-bia"))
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
	w.cannot(acme, setPrivate, w.shared(acme, "in-acme"), "Share that one")
	require.Equal(t, "1", field(t, w.can(acme, setPrivate, w.shared(acme, "")), "kept"), "they are told of in-acme")
	require.Empty(t, shared(), "nor with all the others")

	w.can(other, setPrivate, w.shared(other, "id-gil-other"))
	require.Equal(t, "id-gil-other", shared())
	w.can(acme, setPrivate, w.shared(acme, "in-acme"))
	require.Equal(t, "id-gil-other,in-acme", shared())
	w.can(other, setPrivate, w.shared(other, "back"))
	require.Equal(t, "back,id-gil-other,in-acme", shared())

	// The one above arrives last, as Only you.
	status, answer := w.push("gil", "early", "late")
	require.Equal(t, http.StatusOK, status, answer)
	w.exec(`INSERT INTO deleted_sessions(id) VALUES ('late')`)
	status, answer = w.push("gil-other", "late", "")
	require.Equal(t, http.StatusOK, status, answer)
	require.Equal(t, "true", w.one(`SELECT private FROM sessions WHERE id = 'early'`))
}

// Two sessions can name each other as the one that started them. Neither is the
// first, and Only you still covers them and what is below.
func TestOnlyYouCoversALoop(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	for _, s := range [][2]string{{"one", "two"}, {"two", "one"}, {"below", "two"}} {
		status, answer := w.push("bia", s[0], s[1])
		require.Equal(t, http.StatusOK, status, answer)
	}
	bia := panel("bia", "acme")
	open := func() string {
		return w.one(`SELECT COUNT(*) FROM sessions WHERE person_id = 'bia' AND NOT private`)
	}
	require.Equal(t, "5", open())
	w.can(bia, setPrivate, `{"startedBefore":"2100-01-01T00:00:00Z","private":true}`)
	require.Equal(t, "0", open())
	w.cannot(bia, setPrivate, w.shared(bia, "below"), "Share that one")
	w.can(bia, setPrivate, w.shared(bia, "one"))
	require.Equal(t, "3", open())
	w.can(bia, setPrivate, `{"id":"two","private":true}`)
	require.Equal(t, "0", open())
	require.NotContains(t, w.can(bia, setPrivate, w.shared(bia, "")), "kept")
	require.Equal(t, "6", open(), "also the one that was marked by itself")

	// What began later stays as it is, with all below it.
	w.exec(`UPDATE sessions SET private = TRUE, started_at = CASE id WHEN 'id-bia' THEN '2100-01-02' ELSE started_at END WHERE person_id = 'bia'`)
	require.Equal(t, "1", field(t, w.can(bia, setPrivate, strings.Replace(w.shared(bia, ""), "2100-01-01", "2099-01-01", 1)), "kept"))
	require.Equal(t, "id-bia,id-child-bia", w.one(`SELECT string_agg(id, ',' ORDER BY id) FROM sessions WHERE person_id = 'bia' AND private`))
}

// A loop can go through two organizations. Neither part is shared while the other is
// Only you, so nobody reads what a private session started.
func TestOnlyYouInALoopOfTwoOrganizations(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	acme, other := panel("gil", "acme"), panel("gil", "other")
	for _, s := range [][3]string{{"gil", "a", "b"}, {"gil-other", "b", "a"}} {
		status, answer := w.push(s[0], s[1], s[2])
		require.Equal(t, http.StatusOK, status, answer)
	}
	w.can(acme, setPrivate, `{"id":"a","private":true}`)
	w.cannot(acme, setPrivate, w.shared(acme, "a"), "Share that one")
	w.cannot(other, setPrivate, w.shared(other, "b"), "Share that one")
	require.Equal(t, "2", w.one(`SELECT COUNT(*) FROM sessions WHERE id IN ('a', 'b') AND private`))
}

// What the panel needs to know of a family comes with the session.
func TestSessionSaysWhereItsFamilyBegins(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	for i := range 30 {
		status, answer := w.push("bia", fmt.Sprint("loop-", i), fmt.Sprint("loop-", (i+1)%30))
		require.Equal(t, http.StatusOK, status, answer)
	}
	status, answer := w.push("bia", "under", "loop-0")
	require.Equal(t, http.StatusOK, status, answer)
	status, answer = w.push("bia", "lost", "nowhere")
	require.Equal(t, http.StatusOK, status, answer)
	for id, want := range map[string][2]bool{ // the parent is here, it begins a family
		"id-bia": {false, true}, "id-child-bia": {true, false}, "loop-7": {true, true}, "under": {true, false}, "lost": {false, true},
	} {
		var got struct{ ParentHere, BeginsFamily bool }
		require.NoError(t, json.Unmarshal([]byte(w.can(panel("bia", "acme"), "/prosa.v1.SessionsService/Get", `{"id":"`+id+`"}`)), &got))
		require.Equal(t, want, [2]bool{got.ParentHere, got.BeginsFamily}, id)
	}
}

// A computer that two people use: the second one's sync leaves what the first one
// sent. The same goes for what someone sent from another computer.
func TestOneComputerOfTwoPeople(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.exec(`UPDATE devices SET machine_id = 'machine-bia' WHERE id = 'device-davi'`)
	status, answer := w.push("davi", "id-bia", "")
	require.Equal(t, http.StatusConflict, status, answer)
	ask := `{"askIds":["id-bia","id-davi","id-caio","new"]}`
	require.JSONEq(t, `{"entries":[{"id":"id-bia","elsewhere":true},{"id":"id-caio","elsewhere":true}]}`, w.can(device("davi"), "/prosa.v1.SessionsService/Manifest", ask))
	require.JSONEq(t, `{"entries":[{"id":"id-gil-other","elsewhere":true}]}`, w.can(device("gil"), "/prosa.v1.SessionsService/Manifest", `{"askIds":["id-gil","id-gil-other"]}`))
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
	w.cannot(rui, organizations+"UpdatePerson", hugo, "about hugo")
	require.Equal(t, "rui", w.one(`SELECT string_agg(person_id, ',') FROM team_people WHERE team_id = 'support'`))
	require.Equal(t, "member", w.one(`SELECT role FROM organization_people WHERE person_id = 'hugo'`))
	w.can(rui, organizations+"SaveTeam", rename(w.version("support"), `"rui"`))
	require.Equal(t, "rui", w.one(`SELECT string_agg(person_id, ',') FROM team_people WHERE team_id = 'support'`))

	// What the panel translates comes apart from the values in it.
	w.cannot(rui, organizations+"SaveTeam", rename("", `"rui"`), `"prosa.v1.Refusal"`)
	w.cannot(rui, organizations+"SaveTeam", rename("", `"rui"`), `changed the team {team}`)

	// A rule that was taken away does not come back as a smaller one.
	w.can(ana, organizations+"SetAccess", w.rule("platform", "payments", "", "sessions"))
	w.cannot(rui, organizations+"SetAccess", w.rule("platform", "payments", "figures", "sessions"), "has just changed what")
	require.Equal(t, "nothing", w.told(panel("davi", "acme"), "bia"))
	w.can(rui, organizations+"SetAccess", w.rule("platform", "payments", "figures", ""))
	// Nor does a new one replace what was decided meanwhile.
	w.cannot(ana, organizations+"SetAccess", w.rule("platform", "payments", "sessions", ""), "has just changed what")
	require.Equal(t, "figures", w.told(panel("davi", "acme"), "bia"))

	// A team that is deleted is the one that was read, with its rules.
	remove := func(version string) string { return fmt.Sprintf(`{"id":"payments","version":%q}`, version) }
	form = w.version("payments")
	w.can(ana, organizations+"SetAccess", w.rule("support", "payments", "figures", ""))
	w.cannot(rui, organizations+"DeleteTeam", remove(form), "changed the team payments")
	w.can(rui, organizations+"DeleteTeam", remove(w.version("payments")))
}

// A team in a form is the one that the page showed, by its name, people and rules.
func TestAnOldFormMissesAnotherTeam(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ana, rui := panel("ana", "acme"), panel("rui", "acme")
	more := w.rule("support", "platform", "", "sessions")
	add := w.rule("platform", "support", "sessions", "figures")
	put := w.updated("gil", "member", "support")
	invite := `{"emails":["x@example.com"],"role":"member","teamIds":["support"],` + w.in("support") + `}`
	w.can(ana, organizations+"SaveTeam", fmt.Sprintf(`{"id":"support","name":"Contractors","personIds":["caio"],"version":%q}`, w.version("support")))
	for procedure, form := range map[string]string{"SetAccess": add, "UpdatePerson": put, "Invite": invite} {
		w.cannot(rui, organizations+procedure, form, "changed the team Contractors")
	}
	w.cannot(rui, organizations+"SetAccess", more, "changed the team Contractors")
	w.can(rui, organizations+"UpdatePerson", w.updated("gil", "member", "support"))
	// Teams that someone was in already are not asked about.
	kept := w.updated("gil", "admin", "support")
	w.can(ana, organizations+"SaveTeam", fmt.Sprintf(`{"id":"support","name":"Help","leavingIds":["caio"],"version":%q}`, w.version("support")))
	w.can(rui, organizations+"UpdatePerson", kept)
}

// What was asked about someone's stay holds for that stay only.
func TestAnOldFormMissesWhoCameBack(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ana, rui := panel("ana", "acme"), panel("rui", "acme")
	again := func() {
		w.can(rui, organizations+"Invite", `{"emails":["davi@example.com"],"role":"member","teamIds":["platform"],`+w.in("platform")+`}`)
		w.joins(panel("davi", ""), w.one(`SELECT id FROM invitations`))
	}
	here := w.about(ana, "davi")
	w.can(rui, organizations+"RemovePerson", here)
	gone := w.about(ana, "davi")
	again()
	w.cannot(ana, organizations+"RemovePerson", here, "about davi")
	require.Equal(t, "sessions", w.told(panel("davi", "acme"), "davi"))

	w.can(rui, organizations+"RemovePerson", w.about(rui, "davi"))
	w.cannot(ana, organizations+"DeleteSessions", gone, "about davi")
	require.Equal(t, "3", w.one(`SELECT COUNT(*) FROM sessions WHERE person_id = 'davi'`))
	w.can(ana, organizations+"DeleteSessions", w.about(ana, "davi"))
}

// The page of an organization is of one moment, also when somebody joins while it
// is read. Otherwise its form for a team would take them out again.
func TestOrganizationIsReadAtOnce(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	tx, err := w.pool.Begin(t.Context())
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(context.Background()) }()
	var pid int
	_, err = tx.Exec(t.Context(), `LOCK TABLE teams IN ACCESS EXCLUSIVE MODE`)
	require.NoError(t, err)
	require.NoError(t, tx.QueryRow(t.Context(), `SELECT pg_backend_pid()`).Scan(&pid))
	page := make(chan string, 1)
	go func() {
		_, answer := w.call(panel("ana", "acme"), organizations+"Get", `{}`)
		page <- answer
	}()
	w.waits(pid)
	_, err = tx.Exec(t.Context(), `INSERT INTO organization_people(organization_id, person_id, email, role) VALUES ('acme', 'fay', 'fay@example.com', 'member')`)
	require.NoError(t, err)
	_, err = tx.Exec(t.Context(), `INSERT INTO team_people(organization_id, team_id, person_id) VALUES ('acme', 'payments', 'fay')`)
	require.NoError(t, err)
	require.NoError(t, tx.Commit(t.Context()))
	require.NotContains(t, <-page, `"fay"`)
	require.Contains(t, w.can(panel("ana", "acme"), organizations+"Get", `{}`), `"fay"`)
}

// Someone may lose their role after a call came in. What it reads is for who they
// are when it does.
func TestReadsAreForWhoOneIsNow(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.exec(`INSERT INTO invitations(id, organization_id, email, role, team_ids, invited_by) VALUES ('i', 'acme', 'new@example.com', 'member', '{}', 'ana')`)
	h := handlers.NewOrganizationsHandler(w.pool, nil)
	get := func() (*connect.Response[prosav1.OrganizationsServiceGetResponse], error) {
		ctx := auth.WithCaller(t.Context(), auth.Caller{Email: "rui@example.com", Person: "rui", Organization: "acme", Role: auth.RoleAdmin})
		return h.Get(ctx, connect.NewRequest(&prosav1.OrganizationsServiceGetRequest{}))
	}
	before, err := get()
	require.NoError(t, err)
	require.Len(t, before.Msg.Invitations, 1)
	w.exec(`UPDATE organization_people SET role = 'member' WHERE person_id = 'rui'`)
	after, err := get()
	require.NoError(t, err)
	require.Empty(t, after.Msg.Invitations)
	w.exec(`UPDATE organization_people SET left_at = NOW() WHERE person_id = 'rui'`)
	_, err = get()
	require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
}

// Who gives access picks a name, so two people never go by the same one.
func TestOneNameForTwoPeople(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ana := panel("ana", "acme")
	names := func() string { return strings.Join(namesOf(t, w.can(ana, organizations+"Get", `{}`)), ",") }
	w.exec(`UPDATE people SET name = 'Alex Silva' WHERE id IN ('bia', 'fay')`)
	require.Contains(t, names(), "Alex Silva,", "the other one is not in this organization")
	w.exec(`UPDATE people SET name = 'alex silva' WHERE id = 'caio'`)
	require.Contains(t, names(), "Alex Silva (bia@example.com),alex silva (caio@example.com),")
	w.exec(`UPDATE people SET name = 'Alex Silva (bia@example.com)' WHERE id = 'davi'`)
	require.Contains(t, names(), "Alex Silva (bia@example.com) (davi@example.com),", "nor by the name of the other with their address")
	w.can(ana, organizations+"RemovePerson", w.about(ana, "bia"))
	require.Contains(t, w.can(ana, organizations+"ListActivity", `{}`), "Alex Silva (bia@example.com)")

	// Nor do two organizations of one person.
	w.cannot(ana, organizations+"Create", `{"name":"ACME"}`, "Choose another name")
	w.can(ana, organizations+"Create", `{"name":"Labs"}`)
	w.cannot(ana, organizations+"Rename", `{"name":"labs"}`, "Choose another name")
	made := make(chan int, 4)
	for range cap(made) {
		go func() {
			status, _ := w.call(ana, organizations+"Create", `{"name":"Twice"}`)
			made <- status
		}()
	}
	for range cap(made) {
		<-made
	}
	require.Equal(t, "1", w.one(`SELECT COUNT(*) FROM organizations WHERE name = 'Twice'`))
	require.Contains(t, w.can(ana, organizations+"Me", `{}`), `"ana@example.com"`)
}

func namesOf(t *testing.T, answer string) (out []string) {
	t.Helper()
	var got struct{ People []struct{ Name string } }
	require.NoError(t, json.Unmarshal([]byte(answer), &got))
	for _, one := range got.People {
		out = append(out, one.Name)
	}
	return out
}

// The first invitation also names the organization, or does nothing.
func TestInvitationThatNames(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	fay := panel("fay", "other")
	w.exec(`UPDATE organizations SET name = '' WHERE id = 'other'`)
	w.cannot(fay, organizations+"Invite", `{"emails":["new@example.com","nobody"],"role":"member","organizationName":"New name"}`, "nobody is not an email address")
	require.Empty(t, w.one(`SELECT name FROM organizations WHERE id = 'other'`))
	w.can(fay, organizations+"Invite", `{"emails":["new@example.com"],"role":"member","organizationName":"New name"}`)
	require.Equal(t, "New name", w.one(`SELECT name FROM organizations WHERE id = 'other'`))
	w.cannot(fay, organizations+"Invite", `{"emails":["next@example.com"],"role":"member","organizationName":"Studio"}`, "called New name by now")
	require.Equal(t, "1", w.one(`SELECT COUNT(*) FROM invitations`))
}

// Who shares was told with whom.
func TestSharingNamesItsReaders(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ana, gil := panel("ana", "acme"), panel("gil", "acme")
	one, all := w.shared(gil, "id-hidden-gil"), w.shared(gil, "")
	w.can(ana, organizations+"SaveTeam", fmt.Sprintf(`{"id":"payments","name":"payments","personIds":["bia","caio","gil"],"version":%q}`, w.version("payments")))
	for _, stale := range []string{one, all, `{"id":"id-hidden-gil"}`} {
		w.cannot(gil, setPrivate, stale, "Who sees your sessions has just changed")
	}
	require.Equal(t, "true", w.one(`SELECT private FROM sessions WHERE id = 'id-hidden-gil'`))
	w.can(gil, setPrivate, w.shared(gil, "id-hidden-gil"))
	w.can(gil, setPrivate, `{"id":"id-hidden-gil","private":true}`)
}

// An organization knows a person by the address it invited, and by no other.
func TestEachOrganizationKnowsOneAddress(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	itself := who{"Authorization": "Admin " + adminToken}
	w.exec(`UPDATE people SET name = '' WHERE id = 'bia'`)
	w.exec(`INSERT INTO team_people(organization_id, team_id, person_id) VALUES ('acme', 'platform', 'caio')`)
	fay := panel("fay", "other")
	w.can(fay, organizations+"Invite", `{"emails":["work@bia.example"],"role":"admin"}`)
	require.Contains(t, w.can(itself, organizations+"SignIn", signIn(`"bia@example.com","work@bia.example"`)), `"personId":"bia"`)
	bia := panel("bia", "other")
	w.joins(bia, w.one(`SELECT id FROM invitations`))
	w.exec(`UPDATE people SET name = '' WHERE id = 'bia'`)
	w.can(bia, organizations+"Invite", `{"emails":["next@example.com"],"role":"member"}`)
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

	// Who says no is only the address that was invited.
	w.can(fay, organizations+"Invite", `{"emails":["caio@work.example"],"role":"member"}`)
	w.can(itself, organizations+"SignIn", signIn(`"caio@example.com","caio@work.example"`))
	w.can(panel("caio", ""), organizations+"AnswerInvitation", `{"id":"`+w.one(`SELECT id FROM invitations WHERE email = 'caio@work.example'`)+`"}`)
	require.Equal(t, `{"email": "caio@work.example"} true`, w.one(`SELECT detail::text || ' ' || (person_id IS NULL) FROM organization_activity WHERE action = 'invitation.declined'`))

	// Nor is another address of someone here told to who tries it.
	w.can(panel("rui", "acme"), organizations+"Invite", `{"emails":["work@bia.example"],"role":"member"}`)
}

// The owner of the server is invited under an address that is not theirs there.
func TestTheOwnerOfTheServerIsInvited(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	itself := who{"Authorization": "Admin " + adminToken}
	w.can(panel("fay", "other"), organizations+"Invite", `{"emails":["owner@work.example"],"role":"member"}`)
	in := `{"emails":["owner@work.example","owner@home.example"],"ownerEmails":["owner@home.example"]}`
	require.Contains(t, w.can(itself, organizations+"SignIn", in), `"email":"owner@home.example"`)
	founder := who{"Authorization": "Admin " + adminToken, auth.EmailHeader: "owner@home.example"}
	w.joins(founder, w.one(`SELECT id FROM invitations`))
	require.Equal(t, "owner@work.example", w.one(`SELECT email FROM organization_people WHERE organization_id = 'other' AND person_id = 'person-1'`))
	require.Equal(t, "owner@home.example", w.one(`SELECT email FROM organization_people WHERE organization_id = 'org-1' AND person_id = 'person-1'`))
}

// The development login offers someone until they answer.
func TestAccountsHaveWhoIsInvited(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	itself := who{"Authorization": "Admin " + adminToken}
	w.can(panel("ana", "acme"), organizations+"Invite", `{"emails":["new@example.com"],"role":"member"}`)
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
	bia := panel("bia", "acme")
	shared := func() string {
		return w.one(`SELECT string_agg(id, ',' ORDER BY id) FROM sessions WHERE person_id = 'bia' AND NOT private`)
	}
	w.can(bia, setPrivate, `{"id":"id-bia","private":true}`)
	w.cannot(bia, setPrivate, w.shared(bia, "id-child-bia"), "Share that one")
	require.Equal(t, "", w.one(`SELECT COALESCE(string_agg(id, ','), '') FROM sessions WHERE person_id = 'bia' AND NOT private`))
	w.can(bia, setPrivate, w.shared(bia, "id-bia"))
	require.Equal(t, "id-bia,id-child-bia", shared())

	// A subagent that began after the moment goes with the session it is of.
	w.exec(`UPDATE sessions SET started_at = '2026-01-01' WHERE id = 'id-bia'`)
	w.exec(`UPDATE sessions SET started_at = '2026-03-01' WHERE id = 'id-child-bia'`)
	w.can(bia, setPrivate, `{"startedBefore":"2026-02-01T00:00:00Z","private":true}`)
	require.Equal(t, "nothing", w.told(panel("davi", "acme"), "bia"))
	w.can(bia, setPrivate, strings.Replace(w.shared(bia, ""), "2100-01-01", "2026-02-01", 1))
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
	login := func(as who, earlier string) (token, id string) {
		verifier := "verifier-verifier-verifier-verifier-verifier"
		sum := sha256.Sum256([]byte(verifier))
		begun := w.can(who{}, "/prosa.v1.AuthService/BeginLogin", `{"hostname":"shared","deviceFingerprint":"machine-bia","codeChallenge":"`+
			base64.RawURLEncoding.EncodeToString(sum[:])+`","redirectUri":"http://127.0.0.1:9/callback","clientState":"s"}`)
		approved := w.can(as, "/prosa.v1.AuthService/ApproveLogin", fmt.Sprintf(`{"requestId":%q,"earlier":%q}`, field(t, begun, "requestId"), earlier))
		done := w.can(who{}, "/prosa.v1.AuthService/ExchangeCode", `{"code":"`+field(t, approved, "code")+`","codeVerifier":"`+verifier+`","redirectUri":"http://127.0.0.1:9/callback"}`)
		return field(t, done, "token"), field(t, done, "deviceId")
	}
	_, same := login(panel("bia", "acme"), "share")
	require.Equal(t, "device-bia", same)
	token, other := login(panel("davi", "acme"), "keep")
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

	_, first := login(panel("gil", "acme"), "share")
	_, second := login(panel("gil", "other"), "share")
	require.NotEqual(t, first, second)
	require.True(t, strings.Contains(w.one(`SELECT string_agg(organization_id, ',' ORDER BY organization_id) FROM devices WHERE hostname = 'shared' AND person_id = 'gil'`), "acme,other"))

	// A page from when nobody else was there did not ask. Now it matters.
	kept := func() string {
		return w.one(`SELECT private_before IS NOT NULL FROM auth_codes ORDER BY approved_at DESC LIMIT 1`)
	}
	login(panel("bia", "acme"), "")
	require.Equal(t, "true", kept())
	w.can(panel("ana", "acme"), organizations+"Create", `{"name":"Alone"}`)
	alone := w.one(`SELECT id FROM organizations WHERE name = 'Alone'`)
	login(panel("ana", alone), "")
	require.Equal(t, "false", kept())
	login(panel("bia", "acme"), "share")
	require.Equal(t, "false", kept())
}
