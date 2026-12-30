package cli

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/c3-oss/prosa/internal/cli/render"
	"github.com/c3-oss/prosa/internal/cli/rpc"
	"github.com/c3-oss/prosa/internal/cli/schedule"
	"github.com/c3-oss/prosa/internal/paths"
)

const connectServerHint = "to connect a server, run `prosa login --server <URL>`"

// installSchedule is replaced in tests, which must not change the jobs of the computer.
var installSchedule = schedule.Install

var (
	setupServerFlag     string
	setupIntervalFlag   time.Duration
	setupSkipScanFlag   bool
	setupNonInteractive bool
)

func newSetupCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "setup",
		Short: "Set up this computer: detect agents, schedule sync, first sync",
		Long: "Detects installed agents, installs the background sync job, and runs the first " +
			"sync. Sessions stay on this computer unless a server is set: with --server, " +
			"PROSA_SERVER_URL or a saved login, setup also logs in there. Safe to re-run.",
		RunE: runSetup,
	}
	cmd.Flags().StringVar(&setupServerFlag, "server", "",
		"prosa server to connect (default: $PROSA_SERVER_URL, then the saved login, then none)")
	cmd.Flags().DurationVar(&setupIntervalFlag, "interval", 15*time.Minute,
		"background sync interval (e.g. 15m, 1h)")
	cmd.Flags().BoolVar(&setupSkipScanFlag, "skip-scan", false,
		"skip the first sync at the end")
	cmd.Flags().BoolVar(&setupNonInteractive, "non-interactive", false,
		"no prompts and no formatting; values must come from flags or env")
	return cmd
}

// agentReport summarizes one importer's discoverability on this machine.
type agentReport struct {
	name     string
	roots    []string
	foundAny bool
}

func detectAgents() []agentReport {
	imps := registeredImporters()
	out := make([]agentReport, 0, len(imps))
	for _, imp := range imps {
		roots := imp.DefaultRoots()
		report := agentReport{name: imp.Name(), roots: roots}
		for _, r := range roots {
			if _, err := os.Stat(r); err == nil {
				report.foundAny = true
				break
			}
		}
		out = append(out, report)
	}
	return out
}

func runSetup(cmd *cobra.Command, _ []string) error {
	ctx := rpc.ContextOrBackground(cmd.Context())
	interactive := !setupNonInteractive && IsInteractive()

	cwd, _ := os.Getwd()
	storePath, err := paths.StorePath()
	if err != nil {
		return err
	}

	server, err := setupServer()
	if err != nil {
		return err
	}

	reports := detectAgents()
	var foundAgents []string
	for _, a := range reports {
		if a.foundAny {
			foundAgents = append(foundAgents, a.name)
		}
	}

	if interactive {
		fmt.Fprintln(os.Stdout, render.StyleHeader.Render("prosa setup"))
		fmt.Fprintln(os.Stdout)
		fmt.Fprintln(os.Stdout, stepLine(markDone, "store", render.StyleMuted.Render(render.AbbreviateHome(storePath))))
		fmt.Fprintln(os.Stdout, stepLine(markDone, "agents", renderAgentSummary(reports)))
		if server == "" {
			fmt.Fprintln(os.Stdout, stepLine(markNote, "server", "none, sessions stay on this computer"))
		} else {
			fmt.Fprintln(os.Stdout, stepLine(markDone, "server", render.StyleAccent.Render(server)))
		}
	} else {
		fmt.Fprintf(os.Stdout, "step=cwd\tvalue=%s\n", cwd)
		fmt.Fprintf(os.Stdout, "step=store\tvalue=%s\n", storePath)
		fmt.Fprintf(os.Stdout, "step=agents\tvalue=%s\n",
			strings.Join(foundAgents, ","))
		if server == "" {
			fmt.Fprintln(os.Stdout, "step=server\tstatus=none")
		} else {
			fmt.Fprintf(os.Stdout, "step=server\tvalue=%s\n", server)
		}
	}

	if server != "" {
		if err := runSetupAuth(ctx, server, interactive); err != nil {
			return err
		}
	}

	if err := runSetupScheduler(ctx, interactive); err != nil {
		return err
	}

	if setupSkipScanFlag {
		if interactive {
			fmt.Fprintln(os.Stdout, stepLine(markNote, "first sync", render.StyleMuted.Render("skipped")))
		} else {
			fmt.Fprintln(os.Stdout, "step=first_scan\tstatus=skipped")
		}
	} else {
		if !interactive {
			fmt.Fprintln(os.Stdout, "step=first_scan\tstatus=running")
		}
		if err := runSync(cmd, nil); err != nil && !errors.Is(err, errSyncPartial) {
			return err
		}
	}

	if interactive {
		fmt.Fprintln(os.Stdout)
		fmt.Fprintf(os.Stdout, "%s · next sync in %s\n",
			render.StyleActive.Render("ready"),
			shortInterval(setupIntervalFlag))
		fmt.Fprintln(os.Stdout, render.Hint("`prosa` lists the sessions of the project you are in"))
		if server == "" {
			fmt.Fprintln(os.Stdout, render.Hint(connectServerHint))
		}
	} else {
		fmt.Fprintln(os.Stdout, "status\tready")
		if server == "" {
			fmt.Fprintln(os.Stderr, connectServerHint)
		}
	}
	return nil
}

// setupServer returns the server to log in to, or "" to stay on this computer.
func setupServer() (string, error) {
	server := setupServerFlag
	if server == "" {
		server = os.Getenv("PROSA_SERVER_URL")
	}
	if server == "" {
		saved, err := rpc.LoadAuth()
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		if err != nil {
			return "", fmt.Errorf("read the saved login: %w; run `prosa login --server <URL>` again", err)
		}
		return saved.Server, nil
	}
	if u, err := url.Parse(server); err != nil || u.Scheme == "" {
		return "", fmt.Errorf("invalid server URL: %q", server)
	}
	return server, nil
}

// sayWhatIsSent comes before a login, while a person can still stop.
func sayWhatIsSent(server string, interactive bool) {
	if interactive {
		fmt.Fprintln(os.Stdout, stepLine(markNote, "notice",
			render.StyleWarning.Render("sessions are sent to this server unredacted, secrets included")))
		return
	}
	fmt.Fprintf(os.Stderr, "sessions are sent to %s unredacted, secrets included\n", server)
}

// runSetupAuth fast-paths when auth.json already names the same server.
func runSetupAuth(ctx context.Context, server string, interactive bool) error {
	if existing, err := rpc.LoadAuth(); err == nil {
		if rpc.NormalizeServerURL(existing.Server) == rpc.NormalizeServerURL(server) {
			if interactive {
				fmt.Fprintln(os.Stdout, stepLine(markDone, "auth", "already approved"))
			} else {
				fmt.Fprintln(os.Stdout, "step=auth\tstatus=cached")
			}
			return nil
		}
	}
	sayWhatIsSent(server, interactive)
	if interactive {
		return loginInteractive(ctx, server)
	}
	fmt.Fprintln(os.Stdout, "step=auth\tstatus=waiting")
	return pkceLogin(ctx, server, func(url string) {
		fmt.Fprintf(os.Stdout, "step=auth\tauth_url=%s\n", url)
	}, func() {
		fmt.Fprintln(os.Stdout, "step=auth\tstatus=approved")
	})
}

// runSetupScheduler skips silently on platforms with no native scheduler.
func runSetupScheduler(ctx context.Context, interactive bool) error {
	binary, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve binary path: %w", err)
	}
	if err := installSchedule(ctx, binary, setupIntervalFlag); err != nil {
		if errors.Is(err, schedule.ErrUnsupported) {
			if interactive {
				fmt.Fprintln(os.Stdout, stepLine(markNote, "scheduler", "not supported on this platform"))
			} else {
				fmt.Fprintln(os.Stdout, "step=scheduler\tstatus=skipped\treason=unsupported_platform")
			}
			return nil
		}
		return fmt.Errorf("scheduler install: %w", err)
	}
	if interactive {
		fmt.Fprintln(os.Stdout, stepLine(markDone, "scheduler",
			fmt.Sprintf("%s, every %s", schedulerKind(), shortInterval(setupIntervalFlag))))
	} else {
		fmt.Fprintf(os.Stdout, "step=scheduler\tstatus=installed\tkind=%s\tinterval=%s\n",
			schedulerKind(), setupIntervalFlag)
	}
	return nil
}

// shortInterval drops the parts that are zero: 15m, not 15m0s.
func shortInterval(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}

// renderAgentSummary lists the agents found, and on a line below them those that are not
// on this computer.
func renderAgentSummary(reports []agentReport) string {
	var found, missing []string
	for _, a := range reports {
		if a.foundAny {
			found = append(found, a.name)
		} else {
			missing = append(missing, a.name)
		}
	}
	out := joinDots(found...)
	if len(found) == 0 {
		out = "none detected"
	}
	if len(missing) == 0 {
		return out
	}
	return out + "\n" + render.StyleMuted.Render("not found: "+strings.Join(missing, ", "))
}

// schedulerKind returns the OS-native scheduler label for the interactive checklist.
func schedulerKind() string {
	switch runtime.GOOS {
	case "darwin":
		return "LaunchAgent"
	case "linux":
		return "systemd timer"
	default:
		return runtime.GOOS
	}
}
