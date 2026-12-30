package server

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"

	"github.com/c3-oss/prosa/internal/server/auth"
	"github.com/c3-oss/prosa/internal/server/rawstore"
	"github.com/c3-oss/prosa/internal/server/storage"
)

// world is a server with two organizations. In Acme, bia and caio are in
// Payments, davi and eva in Platform, and hugo and rui in Support. ana owns it and
// rui is an admin. gil has no team there, and is in Other too, which fay owns. eva
// has left. Everyone has a session, one with a subagent, and one Only for them.
type world struct {
	*httptest.Server
	t    *testing.T
	pool *pgxpool.Pool
	raw  *rawstore.Files

	files files
	fake  string // its address
	place string // how the URIs of its files begin

	asked sync.Once
	names []string // of the reports
}

// files is an object storage that knows which files it has.
type files struct {
	sync.Mutex
	have  map[string]bool // by "/bucket/key"
	stuck map[string]bool // it refuses to remove these
	down  bool            // it removes nothing
	slow  time.Duration   // for one removal
}

func (f *files) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.Lock()
	defer f.Unlock()
	name := r.URL.Path
	switch {
	case r.Method == http.MethodPut:
		f.have[name] = true
		w.Header().Set("ETag", `"etag"`)
	case r.Method == http.MethodDelete && (f.down || f.stuck[name]):
		w.WriteHeader(http.StatusForbidden)
	case r.Method == http.MethodDelete:
		time.Sleep(f.slow)
		delete(f.have, name)
		w.WriteHeader(http.StatusNoContent)
	case !f.have[name]:
		w.WriteHeader(http.StatusNotFound)
	default:
		w.Header().Set("ETag", `"etag"`)
		http.ServeContent(w, r, "", time.Unix(1, 0), strings.NewReader("raw text of "+name))
	}
}

func (f *files) set(change func()) {
	f.Lock()
	defer f.Unlock()
	change()
}

// has lists the files that are there, of those asked for.
func (f *files) has(names ...string) (out []string) {
	f.set(func() {
		for _, name := range names {
			if f.have[name] {
				out = append(out, name)
			}
		}
	})
	return out
}

// keepIn has the server keep its files in another bucket.
func (w *world) keepIn(bucket string) {
	w.t.Helper()
	raw, err := rawstore.Fixed(rawstore.Setting{Var: "PROSA_STORAGE", Address: "s3://" + bucket + "?compress=off&region=us-east-1&endpoint=" + w.fake, Key: "a", Secret: "b"})
	require.NoError(w.t, err)
	w.raw, w.place = raw, "s3://"+bucket+"/"
}

// serve starts the server with its raw files there.
func (w *world) serve(raw *rawstore.Files) {
	s := build(Config{AdminToken: adminToken}, w.pool, raw)
	w.Server = httptest.NewServer(s.mux)
	one := w.Server
	w.t.Cleanup(func() {
		s.events.Close()
		one.Close()
	})
}

// inFolder starts it with a folder that has the raw file of every session, and that
// the calls of the storage work on.
func (w *world) inFolder() string {
	w.t.Helper()
	dir := w.t.TempDir()
	raw, err := rawstore.Open(w.t.Context(), w.pool, []rawstore.Setting{{Name: "main", Var: "PROSA_STORAGE", Main: true, Address: "file://" + dir}})
	require.NoError(w.t, err)
	w.t.Cleanup(raw.Close)
	w.exec(`UPDATE sessions SET raw_uri = 'file://' || $1 || '/' || id, raw_hash = encode(sha256(convert_to(id, 'UTF8')), 'hex'), raw_size = length(id)`, dir)
	w.exec(`UPDATE sync_state SET last_hash = raw_hash FROM sessions WHERE id = session_id`)
	for id := range strings.FieldsSeq(w.one(`SELECT string_agg(id, ' ') FROM sessions`)) {
		require.NoError(w.t, os.WriteFile(filepath.Join(dir, id), []byte(id), 0o600))
	}
	w.serve(raw)
	return dir
}

const adminToken = "admin-token"

func newWorld(t *testing.T) *world {
	t.Helper()
	dbURL := os.Getenv("PROSA_TEST_PG_URL")
	if dbURL == "" {
		t.Skip("set PROSA_TEST_PG_URL to run the access tests")
	}
	ctx := t.Context()
	admin, err := pgxpool.New(ctx, dbURL)
	require.NoError(t, err)
	schema := "access_test_" + strings.ToLower(rand.Text())
	_, err = admin.Exec(ctx, "CREATE SCHEMA "+schema)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
		admin.Close()
	})
	pool, err := storage.OpenPG(ctx, func() string {
		u, err := url.Parse(dbURL)
		require.NoError(t, err)
		q := u.Query()
		q.Set("search_path", schema)
		q.Set("application_name", schema)
		u.RawQuery = q.Encode()
		return u.String()
	}())
	require.NoError(t, err)

	out := &world{t: t, pool: pool, files: files{have: map[string]bool{}, stuck: map[string]bool{}}}
	raw := httptest.NewServer(&out.files)
	t.Cleanup(raw.Close)
	out.fake = raw.URL
	out.keepIn("raw")
	t.Cleanup(pool.Close)
	w := out
	w.serve(out.raw)

	w.exec(`INSERT INTO organizations(id, name) VALUES ('acme', 'Acme'), ('other', 'Other')`)
	for _, name := range []string{"ana", "rui", "bia", "caio", "davi", "eva", "gil", "hugo", "fay"} {
		w.exec(`INSERT INTO people(id, name) VALUES ($1, $1)`, name)
		w.exec(`INSERT INTO person_emails(email, person_id) VALUES ($1 || '@example.com', $1)`, name)
		org := "acme"
		if name == "fay" {
			org = "other"
		}
		role := map[string]string{"ana": "owner", "fay": "owner", "rui": "admin"}[name]
		if role == "" {
			role = "member"
		}
		w.exec(`INSERT INTO organization_people(organization_id, person_id, email, role) VALUES ($1, $2, $2 || '@example.com', $3)`, org, name, role)
		w.person(org, name, name)
	}
	w.exec(`INSERT INTO organization_people(organization_id, person_id, email, role) VALUES ('other', 'gil', 'gil@example.com', 'member')`)
	w.person("other", "gil", "gil-other")
	for team, people := range map[string][]string{"payments": {"bia", "caio"}, "platform": {"davi", "eva"}, "support": {"hugo", "rui"}} {
		w.exec(`INSERT INTO teams(id, organization_id, name) VALUES ($1, 'acme', $1)`, team)
		w.exec(`INSERT INTO team_people(organization_id, team_id, person_id) SELECT 'acme', $1, unnest($2::text[])`, team, people)
	}
	for _, rule := range [][3]string{
		{"payments", "payments", "figures"},
		{"platform", "payments", "sessions"},
		{"platform", "support", "figures"},
		{"platform", "platform", "sessions"},
		{"support", "platform", "sessions"},
	} {
		w.exec(`INSERT INTO team_access(organization_id, viewer_team, seen_team, level) VALUES ('acme', $1, $2, $3)`, rule[0], rule[1], rule[2])
	}
	w.exec(`UPDATE organization_people SET left_at = NOW() WHERE person_id = 'eva'`)
	return w
}

func (w *world) exec(sql string, args ...any) {
	w.t.Helper()
	_, err := w.pool.Exec(w.t.Context(), sql, args...)
	require.NoError(w.t, err)
}

// person gives somebody a device, an app token and three sessions, whose every
// field has the tag in it.
func (w *world) person(org, name, tag string) {
	w.t.Helper()
	w.exec(`INSERT INTO devices(id, hostname, machine_id, friendly_name, fingerprinted_at, organization_id, person_id)
		VALUES ('device-' || $1, 'host-' || $1, 'machine-' || $1, 'laptop-' || $1, NOW(), $2, $3)`, tag, org, name)
	w.exec(`INSERT INTO device_tokens(token_hash, device_id) VALUES ($1, 'device-' || $2)`, auth.HashBearer("bearer-"+tag), tag)
	w.exec(`INSERT INTO app_tokens(id, name, token_hash, organization_id, person_id) VALUES ('app-' || $1, 'app-' || $1, $2, $3, $4)`,
		tag, auth.HashBearer("app-"+tag), org, name)
	for _, s := range []struct{ tag, parent string }{{tag, ""}, {"child-" + tag, tag}, {"hidden-" + tag, ""}} {
		w.exec(`INSERT INTO sessions(id, agent, device_id, project_path, project_remote, started_at, last_activity_at, first_prompt, model,
				raw_uri, raw_hash, raw_size, profile, organization_id, person_id, parent_session_id, private, request_coverage)
			VALUES ('id-' || $1, 'codex', 'device-' || $2, '/folder-' || $1, 'https://example.com/repo-' || $1, NOW() - interval '1 hour', NOW(), 'prompt-' || $1, 'model-' || $1,
				's3://raw/file-' || $1, 'hash-' || $1, 9, 'profile-' || $1, $3, $4, NULLIF('id-' || $5, 'id-'), $1 LIKE 'hidden-%', 'none')`, s.tag, tag, org, name, s.parent)
		w.files.set(func() { w.files.have["/raw/file-"+s.tag] = true })
		w.exec(`INSERT INTO turns(session_id, role, content, ts, kind) VALUES ('id-' || $1, 'assistant', 'needle error word-' || $1, NOW(), 'message')`, s.tag)
		w.exec(`INSERT INTO session_tools(session_id, name, count) VALUES ('id-' || $1, 'tool-' || $1, 1)`, s.tag)
		w.exec(`INSERT INTO session_kinds(session_id, kind) VALUES ('id-' || $1, 'kind-' || $1)`, s.tag)
		w.exec(`INSERT INTO session_usage(session_id, total_tokens, input_tokens) VALUES ('id-' || $1, 10, 10)`, s.tag)
		w.exec(`INSERT INTO sync_state(session_id, last_hash, last_synced_at) VALUES ('id-' || $1, 'hash-' || $1, NOW())`, s.tag)
	}
}

// who are the credentials of a call.
type who map[string]string

func panel(name, org string) who {
	return who{"Authorization": "Admin " + adminToken, auth.EmailHeader: name + "@example.com", auth.OrganizationHeader: org}
}
func device(tag string) who { return who{"Authorization": "Bearer bearer-" + tag} }
func app(tag string) who    { return who{"Authorization": "App app-" + tag} }

func (w *world) call(as who, procedure, body string) (int, string) {
	w.t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, w.URL+procedure, strings.NewReader(body))
	require.NoError(w.t, err)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range as {
		req.Header.Set(k, v)
	}
	resp, err := w.Client().Do(req)
	require.NoError(w.t, err)
	defer func() { _ = resp.Body.Close() }()
	out, err := io.ReadAll(resp.Body)
	require.NoError(w.t, err)
	return resp.StatusCode, string(out)
}

const window = `"since":"2000-01-01T00:00:00Z","until":"2100-01-01T00:00:00Z"`

// reports are the names that the server knows.
func (w *world) reports() []string {
	w.asked.Do(func() {
		_, unknown := w.call(panel("bia", "acme"), "/prosa.v1.AnalyticsService/GetReport", `{`+window+`,"report":"?"}`)
		w.names = strings.Split(regexp.MustCompile(`want ([a-z_|]+)`).FindStringSubmatch(unknown)[1], "|")
	})
	require.Greater(w.t, len(w.names), 20)
	return w.names
}

// reads are the calls that answer with something of sessions, asking as directly
// as possible for those of one person. The tag is theirs.
func (w *world) reads(tag string) map[string][]string {
	person := strings.TrimSuffix(tag, "-other")
	hidden := strings.TrimPrefix(tag, "hidden-")
	person = strings.TrimPrefix(person, "hidden-")
	people := fmt.Sprintf(`,"people":[%q]`, person)
	lists := []string{
		`{` + window + `}`, `{` + window + people + `}`, `{` + window + `,"topLevelOnly":true,"includeChildCosts":true}`,
		`{` + window + `,"projectPath":"/folder-` + tag + `"}`, `{` + window + `,"projectMatch":"-` + tag + `"}`,
		`{` + window + `,"profile":"profile-` + tag + `"}`, `{` + window + `,"deviceName":"laptop-` + hidden + `"}`,
		`{` + window + `,"deviceNames":["device-` + hidden + `"]}`, `{` + window + `,"projectRemote":"https://example.com/repo-` + tag + `"}`,
	}
	reports := []string{}
	for _, report := range w.reports() {
		reports = append(reports, `{`+window+`,"report":"`+report+`"}`, `{`+window+people+`,"report":"`+report+`"}`,
			`{`+window+`,"report":"`+report+`","profile":"profile-`+tag+`"}`, `{`+window+`,"report":"`+report+`","deviceName":"laptop-`+hidden+`"}`,
			`{`+window+`,"report":"`+report+`","projectMatches":["folder-`+tag+`"]}`)
	}
	id := `{"id":"id-` + tag + `"}`
	return map[string][]string{
		"/prosa.v1.SessionsService/List": append(lists,
			`{`+window+`,"query":"needle"}`, `{`+window+`,"query":"needle","sortBy":"device"}`, `{`+window+`,"kinds":["kind-`+tag+`"]}`,
			`{`+window+`,"syncedSince":"2000-01-01T00:00:00Z"}`, `{`+window+`,"sortBy":"project"}`),
		"/prosa.v1.SessionsService/Search": {
			`{` + window + `,"query":"needle","limit":200}`, `{` + window + `,"query":"word-` + tag + `"` + people + `}`,
			`{` + window + `,"query":"needle","profile":"profile-` + tag + `"}`,
		},
		"/prosa.v1.SessionsService/Get":          {id},
		"/prosa.v1.SessionsService/GetRaw":       {id},
		"/prosa.v1.SessionsService/ListChildren": {`{"parentId":"id-` + tag + `"}`},
		"/prosa.v1.AnalyticsService/GetReport":   reports,
		"/prosa.v1.DevicesService/List":          {`{}`},
	}
}

// told is what the answers say of one tag: nothing, figures or sessions.
func (w *world) told(as who, tag string) string {
	w.t.Helper()
	level := "nothing"
	for procedure := range w.reads(tag) {
		switch one, _ := w.toldBy(as, tag, procedure); one {
		case "sessions":
			return one
		case "figures":
			level = one
		}
	}
	return level
}

// toldBy is what one procedure says of a tag, and every status it answered with.
func (w *world) toldBy(as who, tag, procedure string) (level string, statuses []int) {
	w.t.Helper()
	level = "nothing"
	for _, body := range w.reads(tag)[procedure] {
		status, answer := w.call(as, procedure, body)
		if !slices.Contains(statuses, status) {
			statuses = append(statuses, status)
		}
		if status != http.StatusOK {
			continue
		}
		if strings.HasSuffix(procedure, "GetRaw") {
			var raw struct{ Chunk []byte }
			require.NoError(w.t, json.Unmarshal([]byte(answer), &raw))
			answer = string(raw.Chunk)
		}
		for _, field := range []string{"prompt-", "folder-", "tool-", "kind-", "word-", "profile-", "device-", "laptop-", "hash-", "file-"} {
			if says(answer, field+tag) {
				level = "sessions"
			}
		}
		for _, field := range []string{"id-", "model-", "repo-", "child-"} {
			if level == "nothing" && says(answer, field+tag) {
				level = "figures"
			}
		}
	}
	return level, statuses
}

// expected is what one way in has to say of a session that somebody sees at a
// level, and the status it answers with. So one that fails does not pass for one
// that hides.
func (l look) expected(procedure, level string) (string, int) {
	_, isApp := strings.CutPrefix(l.as["Authorization"], "App ")
	service, name, _ := strings.Cut(strings.TrimPrefix(procedure, "/prosa.v1."), "/")
	switch {
	case isApp && service != "AnalyticsService":
		return "nothing", http.StatusForbidden
	case strings.Contains(fmt.Sprint(l.as), "eva"): // has left
		if l.as[auth.EmailHeader] == "" {
			return "nothing", http.StatusUnauthorized
		}
		return "nothing", http.StatusBadRequest
	case maps.Equal(l.as, panel("fay", "acme")): // was never there
		return "nothing", http.StatusBadRequest
	case name == "Get" || name == "GetRaw":
		if level != "sessions" {
			return "nothing", http.StatusNotFound
		}
	case name == "Search" && level == "figures":
		return "nothing", http.StatusOK
	case name == "ListChildren": // only those with a plain tag started one
		if strings.HasPrefix(l.tag, "child-") || strings.HasPrefix(l.tag, "hidden-") {
			return "nothing", http.StatusOK
		}
	case service == "DevicesService": // it has the tag of its first session
		if level != "sessions" || strings.HasPrefix(l.tag, "child-") || strings.HasPrefix(l.tag, "hidden-") {
			return "nothing", http.StatusOK
		}
	}
	return level, http.StatusOK
}

func says(answer, word string) bool {
	return regexp.MustCompile(regexp.QuoteMeta(word) + `([^a-z-]|$)`).MatchString(answer)
}

type look struct {
	as  who
	tag string
}

// The table in the documentation is what the server does.
func TestWhoSeesWhat(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	acme := func(name string) who { return panel(name, "acme") }
	looks := map[string][]look{
		"Anyone | their own": {{acme("bia"), "bia"}, {acme("bia"), "hidden-bia"}, {acme("ana"), "ana"}, {panel("gil", "other"), "gil-other"}},
		"Someone in a team | a person of that team, with a rule for usage only":    {{acme("bia"), "caio"}, {acme("bia"), "child-caio"}},
		"Someone in a team | a person of that team, with no rule":                  {{acme("hugo"), "rui"}, {acme("hugo"), "child-rui"}},
		"Someone in a team | a person of that team, with a rule for full sessions": {{acme("davi"), "eva"}},
		"Someone in a team | a person of a team they can see the usage of":         {{acme("davi"), "hugo"}, {acme("davi"), "rui"}},
		"Someone in a team | a person of a team they can see the sessions of":      {{acme("davi"), "bia"}, {acme("davi"), "child-bia"}, {acme("hugo"), "davi"}},
		"Someone in a team | a person of a team that can see theirs":               {{acme("bia"), "davi"}, {acme("caio"), "davi"}},
		"A member | an owner":                                                    {{acme("davi"), "ana"}},
		"Someone in no team | anyone else":                                       {{acme("gil"), "bia"}, {acme("gil"), "ana"}},
		"An owner | anyone else in the organization":                             {{acme("ana"), "bia"}, {acme("ana"), "child-bia"}, {acme("ana"), "gil"}, {acme("ana"), "eva"}},
		"An admin | anyone else in the organization":                             {{acme("rui"), "bia"}, {acme("rui"), "ana"}, {acme("rui"), "hugo"}},
		"An admin in a team | a person of a team they can see the sessions of":   {{acme("rui"), "davi"}},
		"Anyone who may see sessions | a private one":                            {{acme("davi"), "hidden-bia"}, {acme("davi"), "hidden-eva"}},
		"An owner | a private one":                                               {{acme("ana"), "hidden-bia"}},
		"Someone who left | anyone, themselves included":                         {{acme("eva"), "davi"}, {acme("eva"), "eva"}, {device("eva"), "eva"}, {app("eva"), "eva"}},
		"Anyone who saw their sessions | a person who left":                      {{acme("davi"), "eva"}},
		"An owner | anyone in another organization":                              {{acme("ana"), "fay"}, {acme("ana"), "gil-other"}, {panel("fay", "other"), "bia"}, {panel("fay", "acme"), "bia"}},
		"A person in two organizations | their own, from the other organization": {{acme("gil"), "gil-other"}, {panel("gil", "other"), "gil"}, {device("gil"), "gil-other"}},
		"A device | another person, whatever the rules":                          {{device("davi"), "bia"}, {device("ana"), "bia"}},
		"A device | its own person":                                              {{device("davi"), "davi"}, {device("davi"), "hidden-davi"}},
		"An app token | another person, whatever the rules":                      {{app("davi"), "bia"}, {app("ana"), "bia"}},
	}
	// An address of no one, and the panel without a person.
	for _, as := range []who{panel("nobody", "acme"), {"Authorization": "Admin " + adminToken}, {}, {"Authorization": "Bearer nope"}, {"Authorization": "Admin nope", auth.EmailHeader: "ana@example.com"}} {
		require.Equal(t, "nothing", w.told(as, "bia"), "%v", as)
	}

	doc, err := os.ReadFile("../../docs/architecture/access.md")
	require.NoError(t, err)
	_, table, found := strings.Cut(string(doc), "| Who looks | At whose session | They see |\n|---|---|---|\n")
	require.True(t, found)
	levels := map[string]string{"none": "nothing", "usage only": "figures", "full sessions": "sessions"}
	rows := 0
	for line := range strings.Lines(table) {
		cells := strings.Split(strings.Trim(line, "| \n"), " | ")
		if len(cells) != 3 {
			break
		}
		rows++
		row := cells[0] + " | " + cells[1]
		require.NotEmpty(t, looks[row], "no example of: %s", row)
		for _, l := range looks[row] {
			t.Run(row, func(t *testing.T) {
				t.Parallel()
				seen := "nothing"
				for procedure := range w.reads(l.tag) {
					told, statuses := w.toldBy(l.as, l.tag, procedure)
					if told != "nothing" && seen != "sessions" {
						seen = told
					}
					want, status := l.expected(procedure, levels[cells[2]])
					require.Equal(t, want, told, "%s: %v at %s", procedure, l.as, l.tag)
					require.Equal(t, []int{status}, statuses, "%s: %v at %s", procedure, l.as, l.tag)
				}
				require.Equal(t, levels[cells[2]], seen, "%v at %s", l.as, l.tag)
			})
		}
	}
	require.Len(t, looks, rows, "an example has no row in the table")
}

// A number says something too.
func TestTotalsLeaveOutWhatIsNotSeen(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	count := func(as who, people string) int {
		_, answer := w.call(as, "/prosa.v1.SessionsService/List", `{`+window+`,"limit":1,"people":[`+people+`]}`)
		var list struct{ TotalCount string }
		require.NoError(t, json.Unmarshal([]byte(answer), &list))
		n := 0
		_, _ = fmt.Sscan(list.TotalCount, &n)
		_, answer = w.call(as, "/prosa.v1.AnalyticsService/GetReport", `{`+window+`,"report":"models","people":[`+people+`]}`)
		require.Equal(t, n, strings.Count(answer, "model-"), answer)
		return n
	}
	require.Equal(t, 3, count(panel("bia", "acme"), `"bia"`))
	require.Equal(t, 2, count(panel("bia", "acme"), `"caio"`), "without the private one")
	require.Equal(t, 5, count(panel("bia", "acme"), ``))
	require.Zero(t, count(panel("bia", "acme"), `"davi"`))
	require.Zero(t, count(panel("bia", "acme"), `"nobody"`), "an unknown person is not everyone")
	require.Equal(t, 2, count(panel("ana", "acme"), `"bia"`))
	require.Equal(t, 3, count(device("davi"), ``))
}

// What is not there and what may not be seen look the same.
func TestRefusalTellsNothing(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	for _, procedure := range []string{"Get", "GetRaw", "SetPrivate"} {
		for _, id := range []string{"id-davi", "id-hidden-davi", "id-fay"} {
			status, answer := w.call(panel("bia", "acme"), "/prosa.v1.SessionsService/"+procedure, `{"id":"`+id+`","private":true}`)
			missing, other := w.call(panel("bia", "acme"), "/prosa.v1.SessionsService/"+procedure, `{"id":"id-none","private":true}`)
			require.Equal(t, http.StatusNotFound, missing)
			require.Equal(t, missing, status)
			require.Equal(t, other, strings.ReplaceAll(answer, id, "id-none"))
		}
	}
	// Figures do not open a session either.
	status, _ := w.call(panel("ana", "acme"), "/prosa.v1.SessionsService/Get", `{"id":"id-bia"}`)
	require.Equal(t, http.StatusNotFound, status)
	for _, procedure := range []string{"Rename", "Revoke"} {
		status, answer := w.call(panel("davi", "acme"), "/prosa.v1.DevicesService/"+procedure, `{"id":"device-bia","friendlyName":"mine"}`)
		missing, other := w.call(panel("davi", "acme"), "/prosa.v1.DevicesService/"+procedure, `{"id":"device-none","friendlyName":"mine"}`)
		require.Equal(t, http.StatusNotFound, status)
		require.Equal(t, missing, status)
		require.Equal(t, other, strings.ReplaceAll(answer, "device-bia", "device-none"))
	}
	var name string
	require.NoError(t, w.pool.QueryRow(t.Context(), `SELECT friendly_name FROM devices WHERE id = 'device-bia' AND revoked_at IS NULL`).Scan(&name))
	require.Equal(t, "laptop-bia", name)
}

// callers are one of each kind. Those of the panel are in the order of what it
// knows of them.
var callers = []struct {
	kind string
	as   who
}{
	{"panel", who{"Authorization": "Admin " + adminToken}},
	{"person", panel("alone", "")},
	{"member", panel("bia", "acme")},
	{"admin", panel("rui", "acme")},
	{"owner", panel("ana", "acme")},
	{"founder", panel("founder", "org-1")},
	{"device", device("bia")},
	{"app", app("bia")},
	{"nobody", who{}},
}

// saysNoSession are the procedures whose answer has nothing of a session. Those of
// the storage name the IDs of files that are not well, and are only for who runs the
// server. ConfirmRaw has a test of its own.
var saysNoSession = strings.Fields(`
	/prosa.v1.HealthService/Check
	/prosa.v1.AuthService/BeginLogin /prosa.v1.AuthService/ExchangeCode /prosa.v1.AuthService/GetLoginRequest
	/prosa.v1.AuthService/ApproveLogin /prosa.v1.AuthService/Whoami
	/prosa.v1.SessionsService/SetPrivate /prosa.v1.SessionsService/Push /prosa.v1.SessionsService/PushChunk /prosa.v1.SessionsService/Manifest
	/prosa.v1.DevicesService/Rename /prosa.v1.DevicesService/Revoke
	/prosa.v1.AppTokensService/Create /prosa.v1.AppTokensService/List /prosa.v1.AppTokensService/Revoke
	/prosa.v1.PreferencesService/Get /prosa.v1.PreferencesService/Set /prosa.v1.PreferencesService/Delete
	/prosa.v1.OrganizationsService/SignIn /prosa.v1.OrganizationsService/ListAccounts /prosa.v1.OrganizationsService/Me
	/prosa.v1.OrganizationsService/LookAtInvitation
	/prosa.v1.OrganizationsService/SetName /prosa.v1.OrganizationsService/AnswerInvitation /prosa.v1.OrganizationsService/Get
	/prosa.v1.OrganizationsService/ListActivity /prosa.v1.OrganizationsService/Leave /prosa.v1.OrganizationsService/Rename
	/prosa.v1.OrganizationsService/PutAwayNewViewers
	/prosa.v1.OrganizationsService/Invite /prosa.v1.OrganizationsService/WithdrawInvitation /prosa.v1.OrganizationsService/UpdatePerson
	/prosa.v1.OrganizationsService/RemovePerson /prosa.v1.OrganizationsService/SaveTeam /prosa.v1.OrganizationsService/DeleteTeam
	/prosa.v1.OrganizationsService/SetAccess /prosa.v1.OrganizationsService/Create /prosa.v1.OrganizationsService/DeleteSessions
	/prosa.v1.OrganizationsService/Delete /sse/events
	/prosa.v1.SessionsService/ConfirmRaw
	/prosa.v1.StorageService/GetStorage /prosa.v1.StorageService/GetStorageJob /prosa.v1.StorageService/TestStoragePlace
	/prosa.v1.StorageService/PlanStorageMove /prosa.v1.StorageService/ChooseStoragePlace /prosa.v1.StorageService/AcceptStoragePlace
	/prosa.v1.StorageService/StartStorageJob /prosa.v1.StorageService/SetStorageJobState /prosa.v1.StorageService/SetStorageRoutine
	/prosa.v1.StorageService/AcceptStorageLoss`)

// mayCall has the least that the panel must know of a person for each procedure,
// and the tokens that open it. It is written apart from auth.Rules on purpose.
var mayCall = map[string]string{
	"HealthService/Check":      "public",
	"AuthService/BeginLogin":   "public",
	"AuthService/ExchangeCode": "public",

	"AuthService/GetLoginRequest": "member",
	"AuthService/ApproveLogin":    "member",
	"AuthService/Whoami":          "device",

	"SessionsService/List":         "member device",
	"SessionsService/Search":       "member device",
	"SessionsService/Get":          "member device",
	"SessionsService/GetRaw":       "member device",
	"SessionsService/ListChildren": "member device",
	"SessionsService/SetPrivate":   "member",
	"SessionsService/Push":         "device",
	"SessionsService/PushChunk":    "device",
	"SessionsService/Manifest":     "device",
	"SessionsService/ConfirmRaw":   "device",

	"AnalyticsService/GetReport": "member device app",

	"DevicesService/List":   "member device",
	"DevicesService/Rename": "member device",
	"DevicesService/Revoke": "member device",

	"AppTokensService/Create": "member",
	"AppTokensService/List":   "member",
	"AppTokensService/Revoke": "member",

	"PreferencesService/Get":    "person",
	"PreferencesService/Set":    "person",
	"PreferencesService/Delete": "person",

	"OrganizationsService/SignIn":             "panel",
	"OrganizationsService/ListAccounts":       "panel",
	"OrganizationsService/LookAtInvitation":   "panel",
	"OrganizationsService/Me":                 "person",
	"OrganizationsService/SetName":            "person",
	"OrganizationsService/AnswerInvitation":   "person",
	"OrganizationsService/Create":             "person",
	"OrganizationsService/Get":                "member",
	"OrganizationsService/ListActivity":       "member",
	"OrganizationsService/Leave":              "member",
	"OrganizationsService/PutAwayNewViewers":  "member",
	"OrganizationsService/Rename":             "admin",
	"OrganizationsService/Invite":             "admin",
	"OrganizationsService/WithdrawInvitation": "admin",
	"OrganizationsService/UpdatePerson":       "admin",
	"OrganizationsService/RemovePerson":       "admin",
	"OrganizationsService/SaveTeam":           "admin",
	"OrganizationsService/DeleteTeam":         "admin",
	"OrganizationsService/SetAccess":          "admin",
	"OrganizationsService/DeleteSessions":     "owner",
	"OrganizationsService/Delete":             "owner",

	"StorageService/GetStorage":         "founder",
	"StorageService/GetStorageJob":      "founder",
	"StorageService/TestStoragePlace":   "founder",
	"StorageService/PlanStorageMove":    "founder",
	"StorageService/ChooseStoragePlace": "founder",
	"StorageService/AcceptStoragePlace": "founder",
	"StorageService/StartStorageJob":    "founder",
	"StorageService/SetStorageJobState": "founder",
	"StorageService/SetStorageRoutine":  "founder",
	"StorageService/AcceptStorageLoss":  "founder",
}

// Every procedure has a rule, and it holds for every kind of caller.
func TestEveryProcedureHasARule(t *testing.T) {
	t.Parallel()
	var procedures []string
	protoregistry.GlobalFiles.RangeFilesByPackage("prosa.v1", func(f protoreflect.FileDescriptor) bool {
		for i := range f.Services().Len() {
			service := f.Services().Get(i)
			for j := range service.Methods().Len() {
				procedures = append(procedures, fmt.Sprintf("/%s/%s", service.FullName(), service.Methods().Get(j).Name()))
			}
		}
		return true
	})
	require.Greater(t, len(procedures), 40)
	source, err := os.ReadFile("server.go")
	require.NoError(t, err)
	for _, route := range regexp.MustCompile(`mux\.Handle(?:Func)?\("([^"]+)"`).FindAllStringSubmatch(string(source), -1) {
		if route[1] != "GET /healthz" { // says ok to anyone, and nothing else
			procedures = append(procedures, route[1])
		}
	}
	for _, p := range procedures {
		require.Contains(t, auth.Rules, p, "give it a rule")
	}
	require.Len(t, auth.Rules, len(procedures), "a rule has no procedure")

	w := newWorld(t)
	w.inFolder()
	reads := w.reads("bia")
	for _, p := range procedures {
		_, read := reads[p]
		require.True(t, read != slices.Contains(saysNoSession, p), "%s: put it in reads, so that every row of the table is tried on it, or in saysNoSession", p)
	}
	w.exec(`INSERT INTO people(id, name) VALUES ('alone', 'alone')`)
	w.exec(`INSERT INTO person_emails(email, person_id) VALUES ('alone@example.com', 'alone'), ('founder@example.com', 'person-1')`)
	// The last, since a device ends its own access, and then people leave.
	last := []string{"/prosa.v1.DevicesService/Revoke", "/prosa.v1.OrganizationsService/Leave"}
	procedures = append(slices.DeleteFunc(procedures, func(p string) bool { return slices.Contains(last, p) }), last...)
	for _, p := range procedures {
		if p == "/sse/events" {
			continue // TestLiveEventsAreOnlyOfWhatIsRead
		}
		name := strings.TrimPrefix(p, "/prosa.v1.")
		need := strings.Fields(mayCall[name])
		require.NotEmpty(t, need, "%s: say in mayCall who may call it", p)
		reached := false // the least of the panel that is enough
		for _, one := range callers {
			allowed := need[0] == "public" || slices.Contains(need, one.kind)
			if one.as[auth.EmailHeader] != "" || one.kind == "panel" {
				reached = reached || allowed
				allowed = reached
			}
			status, answer := w.call(one.as, p, `{}`)
			refused := status == http.StatusUnauthorized || status == http.StatusForbidden || strings.Contains(answer, "not in this organization")
			require.Equal(t, allowed, !refused, "%s as %s: %d %s", p, one.kind, status, answer)
			require.NotEqual(t, http.StatusInternalServerError, status, "%s as %s: %s", p, one.kind, answer)
		}
	}
	require.Len(t, mayCall, len(procedures)-1, "all but the live events")
}

// A device asks before it deletes its own copy, and learns nothing about sessions of
// others, also when it knows their hash.
func TestADeviceConfirmsOnlyWhatItReads(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.inFolder()
	held := func(as who, tag string) bool {
		_, answer := w.call(as, "/prosa.v1.SessionsService/ConfirmRaw", `{"id":"id-`+tag+`","rawHash":"`+w.one(`SELECT raw_hash FROM sessions WHERE id = 'id-' || $1`, tag)+`"}`)
		return strings.Contains(answer, `"held":true`)
	}
	for _, tag := range []string{"bia", "child-bia", "hidden-bia"} {
		require.True(t, held(device("bia"), tag), tag)
		for _, other := range []string{"davi", "ana", "fay"} { // reads bia in the panel, owns the organization, is in another
			require.False(t, held(device(other), tag), "%s as %s", tag, other)
		}
	}
	require.False(t, held(device("gil"), "gil-other"), "in the other organization")
}

// Where the raw files are concerns only who runs the server, also when one cannot be
// read or a push cannot be stored.
func TestOnlyWhoRunsTheServerHearsWhereTheFilesAre(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.exec(`INSERT INTO person_emails(email, person_id) VALUES ('founder@example.com', 'person-1')`)
	w.person("org-1", "person-1", "mine")
	dir := w.inFolder()
	w.exec(`INSERT INTO storage_problems(session_id, kind, uri, detail) SELECT id, 'unreadable', raw_uri, 'detail of ' || id FROM sessions`)
	require.NoError(t, os.RemoveAll(dir))
	founder := panel("founder", "org-1")
	for _, one := range []struct {
		as   who
		tag  string
		told bool
	}{{founder, "mine", true}, {panel("bia", "acme"), "bia", false}, {device("bia"), "bia", false}, {panel("ana", "acme"), "ana", false}} {
		status, answer := w.call(one.as, "/prosa.v1.SessionsService/GetRaw", `{"id":"id-`+one.tag+`"}`)
		require.Equal(t, http.StatusServiceUnavailable, status, answer)
		require.Equal(t, one.told, strings.Contains(answer, dir), "%v: %s", one.as, answer)
		status, answer = w.call(one.as, "/prosa.v1.SessionsService/Get", `{"id":"id-`+one.tag+`"}`)
		require.Equal(t, http.StatusOK, status, answer)
		require.Contains(t, answer, `"kind":"unreadable"`)
		require.Equal(t, one.told, strings.Contains(answer, dir), "%v: %s", one.as, answer)
		require.Equal(t, one.told, strings.Contains(answer, "detail of"))
		for call, body := range map[string]string{"List": `{` + window + `}`, "Search": `{` + window + `,"query":"needle"}`, "ListChildren": `{"parentId":"id-` + one.tag + `"}`} {
			status, answer = w.call(one.as, "/prosa.v1.SessionsService/"+call, body)
			require.Equal(t, http.StatusOK, status, answer)
			require.Contains(t, answer, "id-child-"+one.tag)
			require.Equal(t, one.told, strings.Contains(answer, dir), "%v: %s", one.as, answer)
		}
	}
	status, answer := w.push("bia", "id-bia", "")
	require.Equal(t, http.StatusServiceUnavailable, status, answer)
	require.NotContains(t, answer, dir)
}

// Someone is woken only by sessions they may read, and stops being so with the
// rule that let them.
func TestLiveEventsAreOnlyOfWhatIsRead(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, w.URL+"/sse/events", nil)
	require.NoError(t, err)
	for _, as := range []who{{}, device("bia"), app("bia"), panel("nobody", "acme"), panel("bia", "other"), panel("eva", "acme")} {
		req.Header = http.Header{}
		for k, v := range as {
			req.Header.Set(k, v)
		}
		resp, err := w.Client().Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusUnauthorized, resp.StatusCode, "%v", as)
	}
	for k, v := range panel("davi", "acme") {
		req.Header.Set(k, v)
	}
	resp, err := w.Client().Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	lines := bufio.NewScanner(resp.Body)
	var text bytes.Buffer
	until := func(id string) string {
		for lines.Scan() {
			text.WriteString(lines.Text() + "\n")
			if lines.Text() == id {
				break
			}
		}
		require.NoError(t, lines.Err())
		defer text.Reset()
		return text.String()
	}
	until("")
	touch := func(ids ...string) {
		w.exec(`WITH touched AS (UPDATE sync_state SET last_synced_at = NOW() WHERE session_id = ANY($1))
			UPDATE sessions SET raw_hash = raw_hash || '+' WHERE id = ANY($1)`, ids)
	}
	touch("id-hugo", "id-ana", "id-fay", "id-hidden-bia") // figures, nothing, elsewhere, private
	touch("id-bia")
	got := until("data: id-bia")
	require.Equal(t, 1, strings.Count(got, "data: id-"), got)
	w.exec(`DELETE FROM team_access WHERE viewer_team = 'platform'`)
	touch("id-bia")
	touch("id-davi")
	got = until("data: id-davi")
	require.Equal(t, 1, strings.Count(got, "data: id-"), got)
}
