package cli

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"

	"github.com/c3-oss/prosa/internal/device"
	"github.com/c3-oss/prosa/internal/paths"
	"github.com/c3-oss/prosa/internal/store"
)

// T3 Code can switch native sessions within a thread. Attempts retain earlier
// IDs and prove that an imported thread was actually resumed. Read just the
// associations on demand so a change in T3 never affects sync or usage totals.
func filterT3(ctx context.Context, f *store.SessionFilter) error {
	path, err := paths.T3Database()
	if err != nil {
		return err
	}
	file, err := paths.OpenRegular(path)
	if err != nil {
		return fmt.Errorf("open T3 Code history (check T3CODE_HOME): %w", err)
	}
	_ = file.Close()
	u := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(2000)"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return fmt.Errorf("open T3 Code history: %w", err)
	}
	defer db.Close()
	const query = `WITH threads AS (
		SELECT COALESCE(driver,provider) AS agent, payload_json AS data
		FROM orchestration_v2_projection_provider_threads
		WHERE COALESCE(thread_id,'') NOT LIKE 'import:%'
			AND COALESCE(thread_id,'') NOT LIKE 'thread:import:%'
	), native(agent,id) AS (
		SELECT agent, json_extract(data,'$.nativeThreadRef.nativeId') FROM threads
		UNION ALL
		SELECT agent, json_extract(data,'$.nativeConversationHeadRef.nativeId') FROM threads
		UNION ALL
		SELECT COALESCE(p.driver,a.provider), json_extract(a.payload_json,'$.nativeThreadId')
		FROM orchestration_v2_projection_run_attempts a
		LEFT JOIN orchestration_v2_projection_provider_threads p USING(provider_thread_id)
	)
	SELECT json_group_object(id,agent) FROM (
		SELECT id, CASE min(agent) WHEN 'claudeAgent' THEN 'claude-code' ELSE min(agent) END AS agent
		FROM native WHERE typeof(id)='text' AND id <> ''
		GROUP BY id HAVING count(DISTINCT agent)=1 AND min(agent) IN ('codex','claudeAgent','opencode')
	)`
	if err := db.QueryRowContext(ctx, query).Scan(&f.NativeSessions); err != nil {
		return fmt.Errorf("read T3 Code v2 session references: %w", err)
	}
	f.NativeDevice = device.IDOnce()
	return nil
}
