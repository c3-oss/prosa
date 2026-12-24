package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/c3-oss/codexcw"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/runs"
)

// Every agent has to be told to stay within the freedom, the first time and
// when it goes on.
func TestFreedomReachesEveryAgent(t *testing.T) {
	const id = "0f8fad5b-d9cb-469f-a165-70867728950e"
	dir := t.TempDir()
	exe, said := filepath.Join(dir, "agent"), filepath.Join(dir, "args")
	require.NoError(t, os.WriteFile(exe, []byte("#!/bin/sh\nprintf '%s ' \"$@\" > "+said+"\n"), 0o700)) // #nosec G306
	want := map[string]map[string]string{
		claude: {runs.Look: "--permission-mode manual", runs.Edit: "--permission-mode acceptEdits", runs.Full: "--permission-mode bypassPermissions"},
		codex:  {runs.Look: "read-only", runs.Edit: "workspace-write", runs.Full: "--dangerously-bypass-approvals-and-sandbox"},
		grok:   {runs.Look: "--sandbox read-only --permission-mode dontAsk", runs.Edit: "--sandbox workspace", runs.Full: "--permission-mode bypassPermissions"},
	}
	for _, k := range kinds {
		for freedom, flag := range want[k.name] {
			for _, resume := range []bool{false, true} {
				p, err := k.planFor(&prosav1.Run{Model: "m"}, freedom, "Hello", id, resume, "", nil)
				require.NoError(t, err)
				if p.talks {
					p.request.Stdin = strings.NewReader("")
				}
				cw := codexcw.New(codexcw.WithAgent(k.wrap), codexcw.WithExecutable(exe))
				agent, err := cw.Start(context.Background(), p.request)
				require.NoError(t, err, "%s %s", k.name, freedom)
				for range agent.Events() { //nolint:revive // Wait needs them read
				}
				_, _ = agent.Wait()
				args, err := os.ReadFile(said)
				require.NoError(t, err)
				require.Contains(t, string(args), flag)
				require.NotContains(t, string(args), "--ephemeral")
				require.Equal(t, resume, strings.Contains(string(args), id))
				for other, flag := range want[k.name] {
					require.True(t, other == freedom || !strings.Contains(string(args), flag), "%s %s: %s", k.name, freedom, args)
				}
			}
		}
	}
}

// A file with another name in that folder counts as the session above it, so an
// import would put it in place of the conversation.
func TestOnlyHelpersComeAlongWithASession(t *testing.T) {
	const id = "0f8fad5b-d9cb-469f-a165-70867728950e"
	home := filepath.Join(t.TempDir(), "[work] *")
	dir := filepath.Join(home, "projects", "x")
	own, helper := filepath.Join(dir, id+".jsonl"), filepath.Join(dir, id, "subagents", "agent-a1b2c3d4e5f60718.jsonl")
	require.NoError(t, os.MkdirAll(filepath.Dir(helper), 0o700))
	for _, file := range []string{own, helper, filepath.Join(filepath.Dir(helper), "agent-acompact-a1b2c3d4e5f60718.jsonl")} {
		require.NoError(t, os.WriteFile(file, nil, 0o600))
	}
	k, _ := kindOf(claude)
	require.Equal(t, []string{own, helper}, k.files(home, id))
}
