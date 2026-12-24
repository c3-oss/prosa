package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/c3-oss/codexcw"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/importers/claudecode"
	"github.com/c3-oss/prosa/internal/paths"
	"github.com/c3-oss/prosa/internal/profiles"
	"github.com/c3-oss/prosa/internal/runs"
	"github.com/c3-oss/prosa/pkg/session"
)

const (
	claude = "claude-code"
	codex  = "codex"
	grok   = "grok-build"
)

// kind is an agent that prosa can start.
type kind struct {
	name    string // as the importers call it
	label   string
	exe     string
	wrap    codexcw.Agent
	homeEnv string // moves the folder where it keeps its sessions
	homeDir string // that folder, below the home folder
	efforts []string
	models  []string
	login   []string // asks whether it is signed in
	signIn  string
	signed  func(out string, err error) bool
}

var kinds = []kind{
	{
		name: claude, label: "Claude Code", exe: "claude", wrap: codexcw.AgentClaude, homeEnv: "CLAUDE_CONFIG_DIR", homeDir: ".claude",
		efforts: []string{"low", "medium", "high", "xhigh", "max"}, models: []string{"haiku", "sonnet", "opus", "fable"},
		login: []string{"auth", "status", "--json"}, signIn: "claude auth login",
		signed: func(out string, err error) bool {
			var s struct{ LoggedIn *bool }
			if json.Unmarshal([]byte(out), &s) == nil && s.LoggedIn != nil {
				return *s.LoggedIn
			}
			return err == nil
		},
	},
	{
		name: codex, label: "Codex", exe: "codex", wrap: codexcw.AgentCodex, homeEnv: "CODEX_HOME", homeDir: ".codex",
		efforts: []string{"minimal", "low", "medium", "high", "xhigh"},
		login:   []string{"login", "status"}, signIn: "codex login",
		signed: func(_ string, err error) bool { return err == nil },
	},
	{
		name: grok, label: "Grok Build", exe: "grok", wrap: codexcw.AgentGrok, homeEnv: "GROK_HOME", homeDir: ".grok",
		efforts: []string{"low", "medium", "high"},
		login:   []string{"models"}, signIn: "grok login",
		signed: func(out string, err error) bool { return err == nil && !strings.Contains(out, "not authenticated") },
	},
}

func kindOf(name string) (kind, bool) {
	i := slices.IndexFunc(kinds, func(k kind) bool { return k.name == name })
	if i < 0 {
		return kind{}, false
	}
	return kinds[i], true
}

// home is where an agent keeps its sessions for a profile. The environment
// variable to set is empty when the agent finds the folder by itself.
func (k kind) home(profile string) (dir, env string, err error) {
	if profile == "" {
		profile = session.DefaultProfile
	}
	conf, err := profiles.Load()
	if err != nil {
		return "", "", err
	}
	if p, ok := conf.Find(k.name, profile); ok {
		return p.Path, k.homeEnv + "=" + p.Path, nil
	}
	if profile != session.DefaultProfile {
		return "", "", fmt.Errorf("%s has no profile called %s on this machine", k.label, profile)
	}
	if dir := os.Getenv(k.homeEnv); dir != "" {
		return dir, "", nil
	}
	user, err := paths.UserHome()
	return filepath.Join(user, k.homeDir), "", err
}

var sessionID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// files are the files that the agent wrote for a session, the session's own
// first.
func (k kind) files(home, id string) []string {
	if !sessionID.MatchString(id) {
		return nil
	}
	var own, below string
	switch k.name {
	case claude:
		own, below = "projects/*/"+id+".jsonl", "projects/*/"+id+"/subagents"
	case codex:
		own = "sessions/*/*/*/rollout-*-" + id + ".jsonl"
	case grok:
		own = "sessions/*/" + id + "/summary.json"
	}
	// The folder of a profile may have a [ in its name, which is no pattern.
	find := func(pattern string) []string {
		found, _ := fs.Glob(os.DirFS(home), pattern)
		for i, name := range found {
			found[i] = filepath.Join(home, filepath.FromSlash(name))
		}
		return found
	}
	out := find(own)
	if len(out) == 0 {
		return nil
	}
	if below != "" {
		for _, dir := range find(below) {
			_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
				if err == nil && !d.IsDir() && claudecode.IsSubagentFile(d.Name()) {
					out = append(out, path)
				}
				return nil
			})
		}
	}
	return out
}

// touched is when an agent last wrote to a session.
func touched(files []string) (at time.Time, size int64) {
	for _, f := range files {
		// Grok Build keeps the conversation next to the file that names it.
		for _, name := range []string{f, filepath.Join(filepath.Dir(f), "chat_history.jsonl"), filepath.Join(filepath.Dir(f), "updates.jsonl")} {
			if name != f && filepath.Base(f) != "summary.json" {
				continue
			}
			if st, err := os.Stat(name); err == nil {
				size += st.Size()
				if st.ModTime().After(at) {
					at = st.ModTime()
				}
			}
		}
	}
	return at, size
}

// finder looks for the agents on this machine now and then.
type finder struct {
	mu    sync.Mutex
	at    time.Time
	found []*prosav1.MachineAgent
}

const findAgain = 5 * time.Minute

func (f *finder) agents(ctx context.Context, conf Config) []*prosav1.MachineAgent {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.at.IsZero() || time.Since(f.at) > findAgain {
		var (
			wait sync.WaitGroup
			all  = make([]*prosav1.MachineAgent, len(kinds))
		)
		for i, k := range kinds {
			wait.Go(func() { all[i] = k.find(ctx) })
		}
		wait.Wait()
		f.found, f.at = slices.DeleteFunc(all, func(a *prosav1.MachineAgent) bool { return a == nil }), time.Now()
	}
	return slices.DeleteFunc(slices.Clone(f.found), func(a *prosav1.MachineAgent) bool { return !conf.allowsAgent(a.Name) })
}

func (f *finder) forget() {
	f.mu.Lock()
	f.at = time.Time{}
	f.mu.Unlock()
}

// FindAgents lists the agents on this machine that conf allows: the ones that
// the runner found when it is on, or else the ones that are found here.
func FindAgents(ctx context.Context, conf Config, st Status, on bool) []*prosav1.MachineAgent {
	f := &finder{}
	if on && st.Agents != nil {
		f.found, f.at = st.Agents, time.Now()
	}
	return f.agents(ctx, conf)
}

var number = regexp.MustCompile(`\d+(\.\d+)+`)

func (k kind) find(ctx context.Context) *prosav1.MachineAgent {
	exe, err := exec.LookPath(k.exe)
	if err != nil {
		return nil
	}
	_, env, err := k.home("")
	if err != nil {
		return nil
	}
	say := func(args ...string) (string, error) {
		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, exe, args...) // #nosec G204 -- a known agent with fixed words
		cmd.Env, cmd.WaitDelay = cleanEnv(os.Environ()), time.Second
		if env != "" {
			cmd.Env = append(cmd.Env, env)
		}
		out, err := cmd.Output()
		return string(out), err
	}
	a := &prosav1.MachineAgent{Name: k.name, Models: k.models, Efforts: k.efforts}
	version, err := say("--version")
	if err != nil {
		a.Problem = k.label + " is here but does not start. Run there: " + k.exe + " --version"
		return a
	}
	a.Version = number.FindString(version)
	if !k.signed(say(k.login...)) {
		a.Problem = k.label + " is not signed in on this machine. Run there: " + k.signIn
	}
	if conf, err := profiles.Load(); err == nil {
		for _, p := range conf.For(k.name) {
			if p.Name != session.DefaultProfile {
				a.Profiles = append(a.Profiles, p.Name)
			}
		}
	}
	return a
}

// findFolders lists the projects in the allowed folders: the folder itself,
// and the git projects up to two levels down.
func findFolders(ctx context.Context, allowed []string) []*prosav1.MachineFolder {
	const most = 300
	var out []*prosav1.MachineFolder
	seen := map[string]bool{}
	add := func(dir string, git bool) {
		if seen[dir] || len(out) >= most {
			return
		}
		seen[dir] = true
		f := &prosav1.MachineFolder{Path: dir, Name: filepath.Base(dir), Git: git}
		if git {
			f.Remote = withoutKeys(gitLine(ctx, dir, "remote", "get-url", "origin"))
			f.Branch = gitLine(ctx, dir, "symbolic-ref", "--quiet", "--short", "HEAD")
		}
		out = append(out, f)
	}
	var look func(dir string, depth int)
	look = func(dir string, depth int) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, e := range entries {
			if !e.IsDir() || strings.HasPrefix(e.Name(), ".") || e.Name() == "node_modules" || e.Name() == "vendor" {
				continue
			}
			child := filepath.Join(dir, e.Name())
			if hasGit(child) {
				add(child, true)
			} else if depth > 1 {
				look(child, depth-1)
			}
		}
	}
	for _, dir := range allowed {
		git := hasGit(dir) || gitLine(ctx, dir, "rev-parse", "--show-toplevel") != ""
		add(dir, git)
		if !git {
			look(dir, 2)
		}
	}
	return out
}

// withoutKeys takes a name, a password and a query out of the address of a
// repository, because some people keep a token there.
func withoutKeys(remote string) string {
	at, err := url.Parse(remote)
	if err != nil || at.Host == "" {
		if strings.Contains(remote, "://") {
			return ""
		}
		return remote
	}
	at.User, at.RawQuery, at.Fragment = nil, "", ""
	return at.String()
}

func hasGit(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, ".git"))
	return err == nil
}

// plan is how an agent gets started for one message.
type plan struct {
	request codexcw.Request
	args    []string
	talks   bool // it takes control messages on its input
}

// planFor turns a freedom into the flags of an agent.
func (k kind) planFor(run *prosav1.Run, freedom, prompt, id string, resume bool, notes string, brings *kit) (plan, error) {
	req := codexcw.Request{
		Model: run.Model, Effort: run.Effort, Persistent: true, IncludePartialMessages: k.name != codex,
	}
	if resume {
		req.ResumeID = id
	}
	var args []string
	switch k.name {
	case claude:
		p := plan{request: req, talks: true, args: []string{"--input-format", "stream-json", "--permission-prompt-tool", "stdio"}}
		if !resume {
			p.args = append(p.args, "--session-id", id)
		}
		settings := map[string]any{}
		if brings != nil {
			args, err := brings.forClaude(notes)
			if err != nil {
				return p, err
			}
			p.args = append(p.args, args...)
			p.request.AllowedTools = []string{"mcp__board__*"}
			// Text in a skill can name commands that run when somebody reads it.
			settings["disableSkillShellExecution"] = true
		} else if notes != "" {
			p.args = append(p.args, "--append-system-prompt", notes)
		}
		// These wait for a person at a terminal, or work after the run ends.
		p.request.DisallowedTools = []string{"EnterWorktree", "ExitWorktree", "CronCreate", "ScheduleWakeup", "RemoteTrigger"}
		if freedom == runs.Full {
			p.request.PermissionMode = codexcw.PermissionBypassPermissions
			if len(settings) > 0 {
				p.args = append(p.args, "--settings", inJSON(settings))
			}
			return p, nil
		}
		// The project's own settings can start commands, so they stay out, and
		// so do the owner's connections to other services. Every command asks,
		// and the gate answers.
		settings["disableAllHooks"], settings["permissions"] = true, map[string][]string{"ask": {"Bash", "WebFetch", "WebSearch"}}
		p.args = append(p.args, "--setting-sources", "user", "--strict-mcp-config", "--settings", inJSON(settings))
		p.request.PermissionMode = codexcw.PermissionAcceptEdits
		if freedom == runs.Look {
			p.request.PermissionMode = codexcw.PermissionManual
			tools := "Read,Grep,Glob,Bash,AskUserQuestion,TodoWrite,Task,Agent,TaskCreate,TaskUpdate,TaskList,TaskGet,TaskOutput"
			if brings != nil && len(brings.skills) > 0 {
				tools += ",Skill"
			}
			p.args = append(p.args, "--tools", tools)
		}
		return p, nil
	case grok:
		req.Prompt = prompt
		req.PermissionMode = codexcw.PermissionAcceptEdits
		if brings != nil {
			args = []string{"--rules", brings.instructions(true)}
		}
	default:
		req.Prompt = prompt
		if brings != nil {
			req.Config = brings.forCodex()
		}
	}
	switch freedom {
	case runs.Full:
		req.DangerouslyBypassSandbox, req.PermissionMode = true, ""
	case runs.Edit:
		req.Sandbox = codexcw.SandboxWorkspaceWrite
	default:
		req.Sandbox = codexcw.SandboxReadOnly
		if k.name == grok {
			req.PermissionMode = codexcw.PermissionDontAsk
		}
	}
	return plan{request: req, args: args}, nil
}

func inJSON(v any) string {
	body, _ := json.Marshal(v) // of words and switches, so it always works
	return string(body)
}

// projectNotes are the instructions that a project has for Claude, which it
// does not read by itself without the project's settings.
func projectNotes(dir, top string) string {
	const most = 32 << 10
	var parts []string
	for at := dir; ; at = filepath.Dir(at) {
		if body, err := os.ReadFile(filepath.Join(at, "CLAUDE.md")); err == nil && len(body) <= most && !leaves(filepath.Join(at, "CLAUDE.md"), at) {
			parts = append(parts, fmt.Sprintf("Instructions of the project, from %s:\n\n%s", filepath.Join(at, "CLAUDE.md"), body))
		}
		if at == top || !runs.Below(at, top) || at == filepath.Dir(at) {
			break
		}
	}
	if len(parts) == 0 {
		return ""
	}
	slices.Reverse(parts)
	return strings.Join(parts, "\n\n") + "\n\nA name after @ in these instructions is one more file with instructions. Read it before you start."
}
