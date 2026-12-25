package storage

import (
	"context"
	"crypto/rand"
	"io/fs"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	migrations "github.com/c3-oss/prosa/migrations/server"
)

// An installation with data moves to organizations by itself, keeps everything,
// takes nothing more from a server from before, and can go back.
func TestOrganizationsMigrationKeepsEverything(t *testing.T) {
	dbURL := os.Getenv("PROSA_TEST_PG_URL")
	if dbURL == "" {
		t.Skip("set PROSA_TEST_PG_URL to run Postgres migration integration tests")
	}
	ctx := t.Context()
	admin, err := pgxpool.New(ctx, dbURL)
	require.NoError(t, err)
	schema := "migration_test_" + strings.ToLower(rand.Text())
	_, err = admin.Exec(ctx, "CREATE SCHEMA "+schema)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
		admin.Close()
	})
	cfg, err := pgxpool.ParseConfig(dbURL)
	require.NoError(t, err)
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	exec := func(sql string) {
		t.Helper()
		_, err := pool.Exec(ctx, sql)
		require.NoError(t, err)
	}
	// What the older server knows of, whatever else is in the row.
	all := func() (out string) {
		t.Helper()
		require.NoError(t, pool.QueryRow(ctx, `SELECT concat_ws(' / ',
			(SELECT string_agg(to_jsonb(s)::text, ',' ORDER BY id) FROM (SELECT id, agent, device_id, project_path, started_at, first_prompt, raw_uri, raw_hash, parent_session_id FROM sessions) s),
			(SELECT string_agg(to_jsonb(d)::text, ',' ORDER BY id) FROM (SELECT id, hostname, machine_id, friendly_name, revoked_at FROM devices) d),
			(SELECT string_agg(to_jsonb(a)::text, ',' ORDER BY id) FROM (SELECT id, name, token_hash, revoked_at FROM app_tokens) a),
			(SELECT COUNT(*) FROM turns), (SELECT COUNT(*) FROM device_tokens), (SELECT string_agg(pref_value, ',') FROM panel_preferences))`).Scan(&out))
		return out
	}

	var up, down string
	for _, pair := range serverMigrationPairs(t) {
		if pair.version == 30 {
			up, down = pair.up, pair.down
			break
		}
		applyServerMigration(t, ctx, pool, pair.up)
		recordServerMigration(t, ctx, pool, pair.version)
	}
	require.NotEmpty(t, up)
	session := func(id string) string {
		return `INSERT INTO sessions(id, agent, device_id, project_path, started_at, last_activity_at, first_prompt, raw_uri, raw_hash, raw_size, request_coverage)
			VALUES ('` + id + `', 'codex', 'laptop', '/work', NOW(), NOW(), 'Fix the build', 's3://raw/` + id + `', 'hash', 4, 'none')`
	}
	exec(`INSERT INTO devices(id, hostname, machine_id, friendly_name, fingerprinted_at) VALUES ('laptop', 'laptop', 'laptop', 'Laptop', NOW())`)
	exec(`INSERT INTO device_tokens(token_hash, device_id) VALUES ('token', 'laptop')`)
	exec(`INSERT INTO app_tokens(id, name, token_hash) VALUES ('app', 'Bar', 'app')`)
	exec(session("one"))
	exec(session("two"))
	exec(`INSERT INTO turns(session_id, role, content, ts, kind) VALUES ('one', 'user', 'Fix the build', NOW(), 'message')`)
	before := all()

	applyServerMigration(t, ctx, pool, up)
	require.Equal(t, before, all())
	for _, id := range []string{"late", "one"} { // from a server that has not been replaced
		_, err = pool.Exec(ctx, session(id)+` ON CONFLICT (id) DO UPDATE SET raw_hash = EXCLUDED.raw_hash`)
		require.ErrorContains(t, err, "organization_id")
	}
	require.Equal(t, before, all())
	var owners string
	require.NoError(t, pool.QueryRow(ctx, `SELECT string_agg(DISTINCT organization_id || ' ' || person_id || ' ' || private, ',') FROM sessions`).Scan(&owners))
	require.Equal(t, "org-1 person-1 false", owners)

	body, err := fs.ReadFile(migrations.FS, down)
	require.NoError(t, err)

	// One private session of the only person there is enough to stop it.
	exec(`UPDATE sessions SET private = TRUE WHERE id = 'two'`)
	_, err = pool.Exec(ctx, string(body))
	require.ErrorContains(t, err, "shows the sessions of everyone")
	var private bool
	require.NoError(t, pool.QueryRow(ctx, `SELECT private FROM sessions WHERE id = 'two'`).Scan(&private))
	require.True(t, private)
	exec(`UPDATE sessions SET private = FALSE WHERE id = 'two'`)

	// Nothing but the list knows of a file that still has to go, whatever is meant.
	exec(`INSERT INTO raw_removals(uri) VALUES ('s3://raw/old')`)
	_, err = pool.Exec(ctx, string(body))
	require.ErrorContains(t, err, "wait to be removed")
	exec(`SET prosa.show_everything = 'yes'`)
	_, err = pool.Exec(ctx, string(body))
	require.ErrorContains(t, err, "wait to be removed")
	exec(`RESET prosa.show_everything; DELETE FROM raw_removals`)

	exec(`INSERT INTO people(id, name) VALUES ('bia', 'Bia')`)
	exec(`INSERT INTO organization_people(organization_id, person_id, role) VALUES ('org-1', 'bia', 'member')`)
	exec(`UPDATE sessions SET person_id = 'bia', private = TRUE WHERE id = 'two'`)
	exec(`INSERT INTO app_tokens(id, name, token_hash, organization_id, person_id) VALUES ('hers', 'Hers', 'hers', 'org-1', 'bia')`)

	// It does not show what Bia has by accident, nor leave her a way in.
	_, err = pool.Exec(ctx, string(body))
	require.ErrorContains(t, err, "shows the sessions of everyone")
	exec(`SET prosa.show_everything = 'yes'; ` + string(body))
	require.Equal(t, before, all())
	exec(session("back"))
	applyServerMigration(t, ctx, pool, up)
	require.NoError(t, pool.QueryRow(ctx, `SELECT string_agg(DISTINCT organization_id || ' ' || person_id || ' ' || private, ',') FROM sessions`).Scan(&owners))
	require.Equal(t, "org-1 person-1 false", owners)

	// A computer may still send what was deleted here.
	exec(`INSERT INTO deleted_sessions(id) VALUES ('gone')`)
	exec(`RESET prosa.show_everything`)
	_, err = pool.Exec(ctx, string(body))
	require.ErrorContains(t, err, "shows the sessions of everyone")
}
