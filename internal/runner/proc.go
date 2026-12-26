package runner

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// shimEnv names the file that says how to become the agent. codexcw starts
// prosa itself, which then sets what codexcw has no option for (the folder,
// more flags, a process group, a clean environment) and turns into the agent.
const shimEnv = "PROSA_AGENT_SHIM"

type shim struct {
	Exe  string   `json:"exe"`
	Dir  string   `json:"dir"`
	Args []string `json:"args"`
	Env  []string `json:"env"`
	Pid  string   `json:"pid"` // the file that gets the process ID
	// The runner. Without it, nobody would look after the agent.
	Parent int `json:"parent"`
}

// BecomeAgent turns this process into an agent when the runner started it for
// that. Otherwise it does nothing.
func BecomeAgent() {
	path := os.Getenv(shimEnv)
	if path == "" {
		return
	}
	err := becomeAgent(path)
	fmt.Fprintln(os.Stderr, "prosa could not start the agent:", err)
	os.Exit(127)
}

func becomeAgent(path string) error {
	body, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var s shim
	if err := json.Unmarshal(body, &s); err != nil {
		return err
	}
	// A group of its own, so that stopping reaches what the agent started.
	if err := syscall.Setpgid(0, 0); err != nil {
		return err
	}
	if err := writeFile(s.Pid, []byte(strconv.Itoa(os.Getpid())+" "+began(os.Getpid()))); err != nil {
		return err
	}
	if s.Parent != 0 && os.Getppid() != s.Parent {
		return errors.New("the runner is gone")
	}
	if err := os.Chdir(s.Dir); err != nil {
		return err
	}
	args := append(append([]string{s.Exe}, os.Args[1:]...), s.Args...)
	env := slices.DeleteFunc(cleanEnv(os.Environ()), func(kv string) bool { // the first of two would count
		name, _, _ := strings.Cut(kv, "=")
		return slices.ContainsFunc(s.Env, func(own string) bool { return strings.HasPrefix(own, name+"=") })
	})
	return syscall.Exec(s.Exe, args, append(env, s.Env...)) // #nosec G204 -- starting the agent is the point
}

// cleanEnv leaves out what belongs to prosa, and what tells an agent that it
// runs inside another one.
func cleanEnv(env []string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		switch name {
		case "CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT", "CLAUDE_CODE_SSE_PORT", "CLAUDE_CODE_SESSION_ID", "CLAUDE_CODE_CHILD_SESSION", "PWD", "OLDPWD":
			return true
		}
		return strings.HasPrefix(name, "PROSA_")
	})
}

// process is a process that can be told apart from a later one with its number.
type process struct {
	Pid   int    `json:"pid"`
	Began string `json:"began"`
}

func readProcess(file string) (process, bool) {
	body, err := os.ReadFile(file)
	if err != nil {
		return process{}, false
	}
	number, start, _ := strings.Cut(strings.TrimSpace(string(body)), " ")
	pid, err := strconv.Atoi(number)
	if err != nil || pid <= 1 {
		return process{}, false
	}
	return process{Pid: pid, Began: start}, true
}

func began(pid int) string {
	cmd := exec.Command("ps", "-o", "lstart=", "-p", strconv.Itoa(pid))
	cmd.Env = append(os.Environ(), "LC_ALL=C", "TZ=UTC")
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// signal reaches the whole group. It reports false when nobody is left.
func (p process) signal(sig syscall.Signal) bool {
	return p.Pid > 1 && syscall.Kill(-p.Pid, sig) == nil
}

// end stops the group: it asks, and then does not ask. It reports whether
// everyone is gone.
func (p process) end(patience time.Duration) bool {
	if !p.signal(syscall.SIGTERM) || p.gone(patience) {
		return true
	}
	p.signal(syscall.SIGKILL)
	return p.gone(5 * time.Second)
}

func (p process) gone(within time.Duration) bool {
	for until := time.Now().Add(within); ; time.Sleep(50 * time.Millisecond) {
		if !p.signal(0) {
			return true
		}
		if time.Now().After(until) {
			return false
		}
	}
}

// endOrphan ends what an earlier runner left behind, if it is still the same.
// It reports whether that was so.
func (p process) endOrphan() bool {
	if p.Pid <= 1 || p.Began == "" || began(p.Pid) != p.Began {
		return false
	}
	p.end(3 * time.Second)
	return true
}

// ErrAlreadyOn means that another runner has the lock.
var ErrAlreadyOn = errors.New("a runner is already on for this machine")

func lockFile(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, ErrAlreadyOn
	}
	return f, nil
}
