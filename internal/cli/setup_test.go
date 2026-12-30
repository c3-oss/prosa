package cli

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
	"github.com/c3-oss/prosa/internal/cli/rpc"
)

// freshComputer has no agents, no login and a scheduler that only counts.
func freshComputer(t *testing.T) *int {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("PROSA_HOME", filepath.Join(home, "data"))
	t.Setenv("PROSA_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("PROSA_SERVER_URL", "")
	installed := 0
	original := installSchedule
	installSchedule = func(context.Context, string, time.Duration) error {
		installed++
		return nil
	}
	t.Cleanup(func() { installSchedule = original })
	return &installed
}

type refusingAuth struct {
	prosav1connect.UnimplementedAuthServiceHandler
}

func (refusingAuth) BeginLogin(context.Context, *connect.Request[prosav1.BeginLoginRequest]) (*connect.Response[prosav1.BeginLoginResponse], error) {
	return nil, connect.NewError(connect.CodePermissionDenied, errors.New("no logins today"))
}

func TestSetupWithoutServerStaysOnThisComputer(t *testing.T) {
	installed := freshComputer(t)

	stdout, stderr, err := executeProfilesCommandForTest(t, "setup", "--non-interactive")
	require.NoError(t, err)
	require.Contains(t, stdout, "step=server\tstatus=none\n")
	require.NotContains(t, stdout, "step=auth")
	require.Contains(t, stdout, "step=first_scan\tstatus=running\n")
	require.Contains(t, stdout, "status\tready\n")
	require.Contains(t, stderr, "prosa login --server <URL>")
	require.NotContains(t, stderr, "unredacted")
	require.Equal(t, 1, *installed)
	_, err = rpc.LoadAuth()
	require.ErrorIs(t, err, os.ErrNotExist)
}

func TestSetupUsesTheSavedLogin(t *testing.T) {
	freshComputer(t)
	server := httptest.NewServer(http.NotFoundHandler()) // an older one, that cannot say whose the login is
	t.Cleanup(server.Close)
	require.NoError(t, rpc.SaveAuth(rpc.AuthFile{Server: server.URL, Token: "made-up"}))

	stdout, stderr, err := executeProfilesCommandForTest(t, "setup", "--non-interactive", "--skip-scan")
	require.NoError(t, err)
	require.Contains(t, stdout, "step=server\tvalue="+server.URL+"\n")
	require.Contains(t, stdout, "step=auth\tstatus=cached\n")
	require.Empty(t, stderr)
}

func TestSetupSaysWhatIsSentBeforeItLogsIn(t *testing.T) {
	mux := http.NewServeMux()
	mux.Handle(prosav1connect.NewAuthServiceHandler(refusingAuth{}))
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	for name, args := range map[string][]string{
		"flag":        {"setup", "--non-interactive", "--skip-scan", "--server", server.URL},
		"environment": {"setup", "--non-interactive", "--skip-scan"},
	} {
		t.Run(name, func(t *testing.T) {
			freshComputer(t)
			if name == "environment" {
				t.Setenv("PROSA_SERVER_URL", server.URL)
			}
			_, stderr, err := executeProfilesCommandForTest(t, args...)
			require.ErrorContains(t, err, "no logins today")
			require.Contains(t, stderr, "sessions are sent to "+server.URL+" unredacted")
		})
	}
}

func TestDetectAgentsListsAll(t *testing.T) {
	reports := detectAgents()
	if len(reports) == 0 {
		t.Fatal("expected at least one importer registered")
	}
	names := make(map[string]bool)
	for _, r := range reports {
		names[r.name] = true
	}
	for _, expected := range []string{"claude-code", "codex", "cursor", "gemini", "antigravity", "grok-build", "opencode"} {
		if !names[expected] {
			t.Errorf("expected %q in detected agents, got %v", expected, names)
		}
	}
}

func TestRenderAgentSummaryMixed(t *testing.T) {
	reports := []agentReport{
		{name: "claude-code", foundAny: true},
		{name: "codex", foundAny: false},
	}
	summary := renderAgentSummary(reports)
	if !strings.Contains(summary, "claude-code") {
		t.Errorf("expected claude-code in summary, got %q", summary)
	}
	if !strings.Contains(summary, "codex") {
		t.Errorf("expected codex in summary, got %q", summary)
	}
}

func TestRenderAgentSummaryEmpty(t *testing.T) {
	if got := renderAgentSummary(nil); !strings.Contains(got, "none") {
		t.Errorf("empty reports expected to mention 'none', got %q", got)
	}
}

func TestSchedulerKindMatchesGOOS(t *testing.T) {
	got := schedulerKind()
	switch runtime.GOOS {
	case "darwin":
		if got != "LaunchAgent" {
			t.Errorf("schedulerKind on darwin = %q, want LaunchAgent", got)
		}
	case "linux":
		if got != "systemd timer" {
			t.Errorf("schedulerKind on linux = %q, want systemd timer", got)
		}
	default:
		if got != runtime.GOOS {
			t.Errorf("schedulerKind on %s = %q, want %s", runtime.GOOS, got, runtime.GOOS)
		}
	}
}
