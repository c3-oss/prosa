// Package fakeagent stands in for Claude Code in tests. It speaks the same
// lines on its output, writes the same kind of session file, and does what
// the prompt tells it, one step per line:
//
//	say <text>        a message, in the stream and in the file
//	slowly <text>     the same, word by word
//	use <Tool> <json> asks for permission and says how that went
//	call <tool> <json> uses the board that it was given, and says the answer
//	only <name> <step> does the step when its instructions say "You are <name>"
//	asked             says what it was started with
//	write <file> <text>
//	git <words>       a git command
//	where             says where it is, and what git does there
//	sleep <ms>
//	nonsense          a line that is not JSON
//	fail <text>       ends with an error
//	exit <code>       ends without a word
//	hang              stops listening, also to signals
//	child             starts a process that would outlive it
package fakeagent

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Install puts the fake on the PATH as claude. The test binary has to call
// Main first thing in TestMain.
func Install(dir string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	return os.Symlink(self, filepath.Join(dir, "claude"))
}

// Main plays the agent when this process was started as one.
func Main() {
	if filepath.Base(os.Args[0]) != "claude" {
		return
	}
	args := strings.Join(os.Args[1:], " ")
	switch {
	case args == "--version":
		fmt.Println("9.9.9 (Claude Code)")
	case strings.HasPrefix(args, "auth"):
		fmt.Println(`{"loggedIn":true}`)
	default:
		play()
	}
	os.Exit(0)
}

type agent struct {
	id   string
	file *os.File
	in   *bufio.Scanner
	n    int

	board     *bufio.Reader
	toBoard   io.Writer
	boardCall int
	prompt    string
}

func flag(name string) string {
	for i, a := range os.Args {
		if a == name && i+1 < len(os.Args) {
			return os.Args[i+1]
		}
	}
	return ""
}

func (a *agent) emit(v map[string]any) {
	v["session_id"] = a.id
	_ = json.NewEncoder(os.Stdout).Encode(v)
}

func (a *agent) keep(role string, message map[string]any) {
	a.n++
	cwd, _ := os.Getwd()
	message["role"] = role
	_ = json.NewEncoder(a.file).Encode(map[string]any{
		"type": role, "uuid": fmt.Sprintf("%s-%d-%d", a.id, os.Getpid(), a.n), "sessionId": a.id, "cwd": cwd, "version": "9.9.9",
		"timestamp": time.Now().UTC().Format(time.RFC3339Nano), "message": message,
	})
}

func (a *agent) say(text string, slowly bool) {
	if slowly {
		for word := range strings.FieldsSeq(text) {
			a.emit(map[string]any{"type": "stream_event", "event": map[string]any{
				"type": "content_block_delta", "delta": map[string]string{"type": "text_delta", "text": word + " "},
			}})
			time.Sleep(30 * time.Millisecond)
		}
	}
	m := map[string]any{
		"id": fmt.Sprintf("msg_%d_%d", os.Getpid(), a.n), "model": "claude-haiku-4-5",
		"content": []map[string]string{{"type": "text", "text": text}},
		"usage":   map[string]int{"input_tokens": 1000, "output_tokens": 100},
	}
	a.keep("assistant", m)
	a.emit(map[string]any{"type": "assistant", "message": m})
}

func play() {
	a := &agent{id: flag("--session-id"), in: bufio.NewScanner(os.Stdin)}
	a.in.Buffer(nil, 1<<20)
	mode := os.O_CREATE | os.O_EXCL | os.O_APPEND | os.O_WRONLY
	if r := flag("--resume"); r != "" {
		a.id, mode = r, os.O_APPEND|os.O_WRONLY
	}
	dir := filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "projects", "-fake")
	_ = os.MkdirAll(dir, 0o700)
	var err error
	if a.file, err = os.OpenFile(filepath.Join(dir, a.id+".jsonl"), mode, 0o600); err != nil {
		fmt.Fprintln(os.Stderr, "No conversation found with session ID", a.id)
		os.Exit(1)
	}
	if !a.in.Scan() {
		os.Exit(1)
	}
	var first struct {
		Message struct {
			Content []struct{ Text string }
		}
	}
	if json.Unmarshal(a.in.Bytes(), &first) != nil || len(first.Message.Content) == 0 {
		os.Exit(2)
	}
	prompt := first.Message.Content[0].Text
	a.prompt = prompt
	a.keep("user", map[string]any{"content": prompt})
	a.emit(map[string]any{"type": "system", "subtype": "init"})
	lines := make(chan string)
	go func() {
		for a.in.Scan() {
			lines <- a.in.Text()
		}
		close(lines)
	}()
	task, _, _ := strings.Cut(prompt, "\n<card>\n") // what others said is not for it to do
	for step := range strings.Lines(task) {
		select {
		case line, open := <-lines:
			if !open || strings.Contains(line, `"interrupt"`) {
				a.emit(map[string]any{"type": "result", "subtype": "error_during_execution", "is_error": true, "result": "interrupted"})
				return
			}
		default:
		}
		a.step(strings.TrimSpace(strings.TrimPrefix(step, "> ")), lines) // others are quoted
	}
	a.emit(map[string]any{"type": "result", "subtype": "success", "result": "", "total_cost_usd": 0.01})
	for range lines { //nolint:revive // the real one waits for the end of its input too
	}
}

// call starts the server for the board the way Claude Code does, and uses one of
// its tools.
func (a *agent) call(tool, input string) string {
	if a.board == nil {
		var conf struct {
			Servers map[string]struct {
				Command string
				Args    []string
				Env     map[string]string
			} `json:"mcpServers"`
		}
		body, err := os.ReadFile(flag("--mcp-config"))
		if err != nil || json.Unmarshal(body, &conf) != nil {
			return "no board"
		}
		s := conf.Servers["board"]
		cmd := exec.Command(s.Command, s.Args...) // #nosec G204 -- the test binary
		cmd.Env = os.Environ()
		for k, v := range s.Env {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
		cmd.Stderr = os.Stderr
		out, _ := cmd.StdoutPipe()
		if a.toBoard, err = cmd.StdinPipe(); err != nil || cmd.Start() != nil {
			return "the board did not start"
		}
		a.board = bufio.NewReader(out)
		a.boardSays("initialize", `{"protocolVersion":"2025-06-18"}`)
		_, _ = fmt.Fprintln(a.toBoard, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	}
	var r struct {
		Result struct {
			Content []struct{ Text string }
			Error   bool `json:"isError"`
		}
		Error struct{ Message string }
	}
	_ = json.Unmarshal([]byte(a.boardSays("tools/call", fmt.Sprintf(`{"name":%q,"arguments":%s}`, tool, input))), &r)
	switch {
	case len(r.Result.Content) == 0:
		return "broken: " + r.Error.Message
	case r.Result.Error:
		return "error: " + r.Result.Content[0].Text
	}
	return r.Result.Content[0].Text
}

func (a *agent) boardSays(method, params string) string {
	a.boardCall++
	_, _ = fmt.Fprintf(a.toBoard, `{"jsonrpc":"2.0","id":%d,"method":%q,"params":%s}`+"\n", a.boardCall, method, params)
	line, _ := a.board.ReadString('\n')
	return line
}

func (a *agent) step(step string, lines <-chan string) {
	word, rest, _ := strings.Cut(step, " ")
	switch word {
	case "say":
		a.say(rest, false)
	case "slowly":
		a.say(rest, true)
	case "use":
		tool, input, _ := strings.Cut(rest, " ")
		a.n++
		a.emit(map[string]any{"type": "control_request", "request_id": strconv.Itoa(a.n), "request": map[string]any{
			"subtype": "can_use_tool", "tool_name": tool, "input": json.RawMessage(input),
		}})
		for line := range lines {
			var r struct {
				Response struct{ Response json.RawMessage }
			}
			if json.Unmarshal([]byte(line), &r) == nil && len(r.Response.Response) > 0 {
				a.say("answer "+string(r.Response.Response), false)
				return
			}
		}
	case "call":
		tool, input, _ := strings.Cut(rest, " ")
		a.say(tool+": "+a.call(tool, input), false)
	case "only":
		name, step, _ := strings.Cut(rest, " ")
		if about, _ := os.ReadFile(flag("--append-system-prompt-file")); strings.Contains(string(about), "You are "+name) {
			a.step(step, lines)
		}
	case "asked":
		about, _ := os.ReadFile(flag("--append-system-prompt-file"))
		a.say(fmt.Sprintf("%s\n%s\n%s", strings.Join(os.Args[1:], " "), about, a.prompt), false)
	case "write":
		name, text, _ := strings.Cut(rest, " ")
		_ = os.WriteFile(name, []byte(text+"\n"), 0o600)
		a.emit(map[string]any{"type": "assistant", "message": map[string]any{"content": []map[string]any{
			{"type": "tool_use", "id": "t" + name, "name": "Write", "input": map[string]string{"file_path": name}},
		}}})
		a.emit(map[string]any{"type": "user", "message": map[string]any{"content": []map[string]any{{"type": "tool_result", "tool_use_id": "t" + name, "content": "ok"}}}})
	case "git":
		_ = exec.Command("git", strings.Fields(rest)...).Run() // #nosec G204 -- the words of a test
	case "where":
		dir, _ := os.Getwd()
		files, _ := filepath.Glob("*")
		a.say(fmt.Sprintf("%s has %s, hooks %s", dir, strings.Join(files, " "), os.Getenv("GIT_CONFIG_VALUE_0")), false)
	case "sleep":
		ms, _ := strconv.Atoi(rest)
		time.Sleep(time.Duration(ms) * time.Millisecond)
	case "nonsense":
		fmt.Println("Segmentation fault (core dumped)")
	case "fail":
		a.emit(map[string]any{"type": "result", "subtype": "error", "is_error": true, "result": rest})
		os.Exit(1)
	case "exit":
		code, _ := strconv.Atoi(rest)
		fmt.Fprintln(os.Stderr, "it broke")
		os.Exit(code)
	case "hang":
		signal.Ignore(syscall.SIGINT, syscall.SIGTERM)
		select {}
	case "child":
		cmd := exec.Command("sleep", "300")
		_ = cmd.Start()
		_ = os.WriteFile("child.pid", []byte(strconv.Itoa(cmd.Process.Pid)), 0o600)
	}
}
