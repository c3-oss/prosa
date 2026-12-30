package cli

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/require"
)

func allCommands(cmd *cobra.Command) []*cobra.Command {
	out := []*cobra.Command{cmd}
	for _, sub := range cmd.Commands() {
		out = append(out, allCommands(sub)...)
	}
	return out
}

func TestHelpForTerminalsNamesEveryCommandAndFlag(t *testing.T) {
	root := newRootCmd()
	root.InitDefaultHelpCmd()
	for _, cmd := range allCommands(root) {
		if cmd.Name() == "completion" || cmd.HasParent() && cmd.Parent().Name() == "completion" {
			continue
		}
		cmd.InitDefaultHelpFlag()
		cmd.InitDefaultVersionFlag()
		for _, width := range []int{60, 80, 100} {
			var b bytes.Buffer
			helpTTY(&b, cmd, width)
			out := b.String()
			for _, line := range strings.Split(out, "\n") {
				require.LessOrEqual(t, lipgloss.Width(line), width, "%s: %q", cmd.CommandPath(), line)
			}
			for _, sub := range cmd.Commands() {
				if sub.IsAvailableCommand() {
					require.Contains(t, out, "\n  "+sub.Name()+" ", cmd.CommandPath())
				}
			}
			cmd.LocalFlags().VisitAll(func(f *pflag.Flag) {
				if !f.Hidden {
					require.Contains(t, out, "--"+f.Name, cmd.CommandPath())
				}
			})
		}
	}
}

func TestHelpSaysOnlyTheFiltersACommandTakes(t *testing.T) {
	root := newRootCmd()
	help := func(path ...string) string {
		cmd, _, err := root.Find(path)
		require.NoError(t, err)
		var b bytes.Buffer
		helpTTY(&b, cmd, 100)
		return b.String()
	}
	require.Contains(t, help("search"), "--since <date>")
	require.NotContains(t, help("sync"), "--since", "sync refuses it")
	require.Contains(t, help("sync"), "--json")
	prune := help("prune")
	for _, name := range []string{"last", "since", "between", "device", "remote", "all"} {
		require.NotContains(t, prune, "--"+name)
	}
	for _, name := range []string{"older-than", "agent", "project", "profile", "json", "no-color"} {
		require.Contains(t, prune, "--"+name)
	}
	show := help("show")
	require.Contains(t, show, "--remote")
	require.Contains(t, show, "--json")
	require.NotContains(t, show, "--project")
	require.NotContains(t, show, "--since")
	require.Contains(t, help("devices", "list"), "--json")
	require.NotContains(t, help("devices", "rename"), "--json")
	require.Contains(t, help("schedule", "status"), "--json")
	require.NotContains(t, help("schedule", "install"), "--json")
	require.Contains(t, help("profiles", "add"), "--json")
	require.NotContains(t, help("login"), "--json")
}

func TestHelpStaysPlainWhereNobodyReadsIt(t *testing.T) {
	var out bytes.Buffer
	cmd := newRootCmd()
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"search", "--help"})
	require.NoError(t, cmd.Execute())
	require.Contains(t, out.String(), "Global Flags:")
}

func TestShortInterval(t *testing.T) {
	for d, want := range map[time.Duration]string{
		15 * time.Minute: "15m", time.Hour: "1h", 90 * time.Minute: "1h30m", 45 * time.Second: "45s", 10 * time.Minute: "10m", 20 * time.Hour: "20h",
	} {
		require.Equal(t, want, shortInterval(d))
	}
}
