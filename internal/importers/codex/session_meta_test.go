package codex

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The records are the ones that Codex 0.121 writes, cut to what the parser reads.
func TestSessionMetaDescribesItsSession(t *testing.T) {
	t.Parallel()
	const (
		id     = "01a2c8c9-63b8-7003-a612-3f2068c89d13"
		other  = "01a2c8c9-62bc-75b1-833a-7caea5f23a5b"
		parent = "01a2c8c9-6100-7000-8000-000000000001"
		spawn  = `{"subagent":{"thread_spawn":{"parent_thread_id":"` + parent + `","depth":1}}}`
	)
	meta := func(id, provider, cwd, source string) string {
		return `{"type":"session_meta","payload":{"id":"` + id + `","cwd":"` + cwd + `","model_provider":"` + provider + `","source":` + source + `}}`
	}
	settings := `{"type":"event_msg","payload":{"type":"thread_settings_applied","thread_settings":{"model_provider_id":"openai"}}}`

	for _, tc := range []struct {
		name     string
		head     []string
		parent   string
		provider string
	}{
		{"string", []string{meta(id, "mock", "/own", `"vscode"`)}, "", "mock"},
		{"null", []string{meta(id, "mock", "/own", `null`)}, "", "mock"},
		{"thread spawn", []string{meta(id, "mock", "/own", spawn)}, parent, "mock"},
		{"subagent that no thread spawned", []string{meta(id, "mock", "/own", `{"subagent":"review"}`)}, "", "mock"},
		{"fork of an ordinary session", []string{
			meta(id, "mock", "/own", `"vscode"`), meta(other, "openai", "/other", `"vscode"`),
		}, "", "mock"},
		{"fork of a subagent", []string{
			meta(id, "mock", "/own", `"vscode"`), meta(other, "openai", "/other", spawn),
		}, "", "mock"},
		{"subagent with the history of its parent", []string{
			meta(id, "mock", "/own", spawn), meta(parent, "openai", "/other", `"cli"`),
		}, parent, "mock"},
		{"written again after the provider changed", []string{
			meta(id, "mock", "/own", `"vscode"`), settings, meta(id, "mock", "/own", `"vscode"`),
		}, "", "openai"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			lines := append(
				tc.head,
				`{"type":"turn_context","payload":{"turn_id":"01a2c8c9-63f1-7ab2-9d63-7fa20c2907dd","model":"gpt-5.5","cwd":"/turn"}}`,
				`{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":1000,"output_tokens":100,"total_tokens":1100},"last_token_usage":{"input_tokens":1000,"output_tokens":100,"total_tokens":1100}}}}`,
			)
			// Without the id in the name, which would hide a session_meta that was not read.
			path := filepath.Join(t.TempDir(), "session.jsonl")
			require.NoError(t, os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600))

			peeked, err := peekSessionID(path)
			require.NoError(t, err)
			require.Equal(t, id, peeked)

			sess, _, _, _, err := parseSession(context.Background(), path, slog.Default())
			require.NoError(t, err)
			require.Equal(t, id, sess.ID)
			require.Equal(t, "/own", *sess.ProjectPath)
			if tc.parent == "" {
				require.Nil(t, sess.ParentSessionID)
			} else {
				require.Equal(t, tc.parent, *sess.ParentSessionID)
			}
			require.Len(t, sess.Requests, 1)
			require.Equal(t, tc.provider, *sess.Requests[0].Provider)
		})
	}
}
