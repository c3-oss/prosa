package runner

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/c3-oss/prosa/internal/paths"
)

const (
	unitName  = "prosa-runner.service"
	agentName = "com.c3-oss.prosa.runner"
)

// carried are the settings that a service does not get by itself. Keys are
// not among them, because they would end up in a file.
var carried = []string{
	"PATH", "LANG", "PROSA_HOME", "PROSA_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CONFIG_HOME", "CLAUDE_CONFIG_DIR", "CODEX_HOME", "GROK_HOME",
}

// ServicePath is the file that keeps the runner on, on this system.
func ServicePath() (string, error) {
	home, err := paths.UserHome()
	if err != nil {
		return "", err
	}
	switch runtime.GOOS {
	case "linux":
		return filepath.Join(home, ".config/systemd/user", unitName), nil
	case "darwin":
		return filepath.Join(home, "Library/LaunchAgents", agentName+".plist"), nil
	}
	return "", errors.New("prosa cannot keep the runner on by itself on this system. Keep this running instead: prosa runner run")
}

// Install keeps the runner on, also after the machine starts again.
func Install(ctx context.Context, binary string) error {
	path, err := ServicePath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if runtime.GOOS == "darwin" {
		dir, err := Dir()
		if err != nil {
			return err
		}
		if err := writeFile(path, launchAgent(binary, filepath.Join(dir, "service.log"))); err != nil {
			return err
		}
		_ = say(ctx, "launchctl", "bootout", "gui/"+uid(), path)
		return say(ctx, "launchctl", "bootstrap", "gui/"+uid(), path)
	}
	if err := writeFile(path, systemdUnit(binary)); err != nil {
		return err
	}
	for _, args := range [][]string{{"daemon-reload"}, {"enable", unitName}, {"restart", unitName}} {
		if err := say(ctx, "systemctl", append([]string{"--user"}, args...)...); err != nil {
			return fmt.Errorf("%w. You can also keep this running: prosa runner run", err)
		}
	}
	return nil
}

// Uninstall turns the runner off for good. It reports whether it was on. When
// the system does not stop it, everything stays as it was.
func Uninstall(ctx context.Context) (bool, error) {
	path, err := ServicePath()
	if err != nil {
		return false, err
	}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err := stopService(ctx, path); err != nil {
		return true, fmt.Errorf("the runner could not be turned off, so agents can still start here: %w", err)
	}
	if err := os.Remove(path); err != nil {
		return true, err
	}
	if runtime.GOOS == "linux" {
		_ = say(ctx, "systemctl", "--user", "daemon-reload")
	}
	return true, nil
}

// stopService fails when the service may still be there afterwards. A system
// that does not know the service has nothing to stop.
func stopService(ctx context.Context, path string) error {
	if runtime.GOOS == "darwin" {
		err := say(ctx, "launchctl", "bootout", "gui/"+uid(), path)
		if err != nil && say(ctx, "launchctl", "print", "gui/"+uid()+"/"+agentName) != nil {
			return nil
		}
		return err
	}
	if err := say(ctx, "systemctl", "--user", "daemon-reload"); err != nil {
		return err
	}
	return say(ctx, "systemctl", "--user", "disable", "--now", unitName)
}

func uid() string { return fmt.Sprint(os.Getuid()) }

func say(ctx context.Context, name string, args ...string) error {
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %s", name, strings.Join(args, " "), lastLines(string(out), err.Error()))
	}
	return nil
}

func settings() [][2]string {
	var out [][2]string
	for _, name := range carried {
		if v := os.Getenv(name); v != "" && !strings.ContainsAny(v, "\r\n") {
			out = append(out, [2]string{name, v})
		}
	}
	return out
}

func systemdUnit(binary string) []byte {
	quote := func(s string) string {
		return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "%", "%%", "$", "$$").Replace(s) + `"`
	}
	var b strings.Builder
	b.WriteString("[Unit]\nDescription=prosa runner: starts agents on this machine when you ask\nAfter=network-online.target\n\n[Service]\n")
	for _, kv := range settings() {
		// A dollar sign has no meaning in Environment=, unlike in ExecStart=.
		b.WriteString("Environment=" + strings.ReplaceAll(quote(kv[0]+"="+kv[1]), "$$", "$") + "\n")
	}
	// The runner ends its agents itself, so only it gets the signal.
	b.WriteString("ExecStart=" + quote(binary) + " runner run\nRestart=on-failure\nRestartSec=5\nKillMode=mixed\nTimeoutStopSec=60\n\n[Install]\nWantedBy=default.target\n")
	return []byte(b.String())
}

func launchAgent(binary, log string) []byte {
	esc := func(s string) string {
		var b strings.Builder
		_ = xml.EscapeText(&b, []byte(s))
		return b.String()
	}
	var env strings.Builder
	for _, kv := range settings() {
		fmt.Fprintf(&env, "        <key>%s</key>\n        <string>%s</string>\n", esc(kv[0]), esc(kv[1]))
	}
	return fmt.Appendf(nil, `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>Label</key>
    <string>%s</string>
    <key>ProgramArguments</key>
    <array>
        <string>%s</string>
        <string>runner</string>
        <string>run</string>
    </array>
    <key>EnvironmentVariables</key>
    <dict>
%s    </dict>
    <key>RunAtLoad</key>
    <true/>
    <key>KeepAlive</key>
    <dict>
        <key>SuccessfulExit</key>
        <false/>
    </dict>
    <key>ExitTimeOut</key>
    <integer>60</integer>
    <key>StandardErrorPath</key>
    <string>%s</string>
</dict>
</plist>
`, agentName, esc(binary), env.String(), esc(log))
}
