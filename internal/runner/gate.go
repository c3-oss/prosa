package runner

import (
	"encoding/json"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/c3-oss/prosa/internal/runs"
)

// verdict is what the gate says about one use of a tool.
type verdict int

const (
	refuse verdict = iota
	allow
	ask
)

const (
	onlyLooks  = "This run may only look, so that is not possible here. Say what you would do, and the person can start a run that may edit."
	onlySimple = "This run may only look, and it was not certain that this command only reads. Go on with Read, Grep and Glob, or with one plain command such as ls, git log or grep -rn. Do not ask the person about it."
)

// refusal tells the agent how to go on without what it wanted.
func refusal(u use) string {
	if u.Tool == "Bash" {
		return onlySimple
	}
	return onlyLooks
}

// use is one thing that an agent wants to do.
type use struct {
	Tool  string
	Input json.RawMessage
}

func (u use) field(name string) string {
	var in map[string]any
	_ = json.Unmarshal(u.Input, &in)
	s, _ := in[name].(string)
	return s
}

// judge decides about a tool that Claude asks about. What it does not know is
// refused in a run that looks, and asked about in a run that edits.
func judge(freedom, dir string, u use) verdict {
	if freedom == runs.Full {
		return allow
	}
	if u.Tool == "Bash" && onlyReads(u.field("command"), dir) {
		return allow
	}
	if freedom == runs.Edit {
		return ask
	}
	return refuse
}

// readers only read, whatever their arguments are, but for the ones listed
// with them. Commands that can start another one are not here.
var readers = map[string][]string{
	"ls": nil, "cat": nil, "head": nil, "tail": nil, "wc": nil, "cut": nil, "nl": nil,
	"pwd": nil, "echo": nil, "stat": nil, "du": nil, "df": nil, "basename": nil, "dirname": nil, "diff": nil, "cmp": nil, "true": nil,
	// The ones that follow links are left out too: a link can point outside.
	"grep": {"-R", "--dereference-recursive"},
	"rg":   {"--pre", "--hostname-bin", "-z", "--search-zip", "-L", "--follow"},
	"sort": {"-o", "--output", "--compress-program", "-T"},
	"tree": {"-o", "-l"},
	"find": {"-L", "-follow", "-exec", "-execdir", "-ok", "-okdir", "-delete", "-fprint", "-fprint0", "-fprintf", "-fls"},
	"git":  {"--output", "--ext-diff", "--textconv", "-O", "--open-files-in-pager", "--exec", "--upload-pack"},
}

var gitReaders = []string{"status", "log", "diff", "show", "blame", "ls-files", "ls-tree", "rev-parse", "describe", "shortlog", "grep", "cat-file", "rev-list", "merge-base"}

var linesOnly = regexp.MustCompile(`^\d+(,(\d+|\$))?p$`)

// onlyReads says whether a shell line only reads files below dir. It is meant
// to be wrong on the safe side: a line with anything unusual in it is not.
func onlyReads(line, dir string) bool {
	parts, ok := simpleCommands(line)
	return ok && !slices.ContainsFunc(parts, func(words []string) bool { return !reads(words, dir) })
}

func reads(words []string, dir string) bool {
	switch words[0] {
	case "cd": // to where it is already
		return len(words) == 2 && filepath.IsAbs(words[1]) && filepath.Clean(words[1]) == filepath.Clean(dir)
	case "sed": // it can write and run things, but not when it prints lines
		return len(words) > 2 && words[1] == "-n" && linesOnly.MatchString(words[2]) &&
			!slices.ContainsFunc(words[3:], func(w string) bool { return strings.HasPrefix(w, "-") || !stays(w, dir) })
	}
	bad, known := readers[words[0]]
	if !known || words[0] == "git" && (len(words) < 2 || !slices.Contains(gitReaders, words[1])) {
		return false
	}
	for _, w := range words[1:] {
		for _, b := range bad {
			if w == b || strings.HasPrefix(w, b+"=") || len(b) == 2 && strings.HasPrefix(w, "-") && !strings.HasPrefix(w, "--") && strings.Contains(w, b[1:]) {
				return false
			}
		}
		if !stays(w, dir) {
			return false
		}
	}
	return true
}

// acts is the one command of a line that does more than read, as in
// "go test ./... | tail -5". It reports false when there is not exactly one.
func acts(line, dir string) ([]string, bool) {
	parts, ok := simpleCommands(line)
	if !ok {
		return nil, false
	}
	parts = slices.DeleteFunc(parts, func(words []string) bool { return reads(words, dir) })
	if len(parts) != 1 {
		return nil, false
	}
	return parts[0], true
}

// stays says whether an argument can only name something below dir.
func stays(word, dir string) bool {
	if _, value, ok := strings.Cut(word, "="); ok && strings.HasPrefix(word, "-") {
		word = value
	} else if strings.HasPrefix(word, "-") && strings.ContainsAny(word, "/~") {
		return false // a value stuck to a short option
	}
	if strings.HasPrefix(word, "~") || slices.Contains(strings.Split(word, "/"), "..") || strings.Contains(word, ":/") {
		return false
	}
	if filepath.IsAbs(word) {
		return word == "/dev/null" || runs.Below(filepath.Clean(word), dir) && !leaves(word, dir)
	}
	return !leaves(filepath.Join(dir, word), dir)
}

// leaves says whether a path that exists points out of dir through a link. A
// pattern leaves when one of its matches does.
func leaves(path, dir string) bool {
	if root, err := filepath.EvalSymlinks(dir); err == nil {
		dir = root
	}
	found := []string{path}
	if strings.ContainsAny(path, "*?[") {
		more, _ := filepath.Glob(path)
		found = append(found, more...)
	}
	return slices.ContainsFunc(found, func(p string) bool {
		real, err := filepath.EvalSymlinks(p)
		return err == nil && !runs.Below(real, dir)
	})
}

// simpleCommands splits a shell line at |, ;, && and ||. It gives up on
// everything else that a shell would act on.
func simpleCommands(line string) ([][]string, bool) {
	line = strings.TrimSpace(strings.NewReplacer(" 2>/dev/null", " ", " 2>&1", " ").Replace(line))
	var (
		out   [][]string
		words []string
		word  strings.Builder
		in    bool // inside a word
	)
	push := func() {
		if in {
			words = append(words, word.String())
			word.Reset()
			in = false
		}
	}
	next := func() bool {
		push()
		if len(words) == 0 {
			return false
		}
		out, words = append(out, words), nil
		return true
	}
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch c {
		case ' ', '\t':
			push()
		case '\'':
			end := strings.IndexByte(line[i+1:], c)
			if end < 0 {
				return nil, false
			}
			word.WriteString(line[i+1 : i+1+end])
			in = true
			i += end + 1
		case '"':
			text, size, ok := doubleQuoted(line[i+1:])
			if !ok {
				return nil, false
			}
			word.WriteString(text)
			in = true
			i += size
		case ';':
			if !next() {
				return nil, false
			}
		case '|', '&':
			double := i+1 < len(line) && line[i+1] == c
			if c == '&' && !double || !next() {
				return nil, false
			}
			if double {
				i++
			}
		case '<', '>', '$', '`', '(', ')', '{', '}', '\n', '\r', '\\', '!', '#', 0:
			return nil, false
		default:
			word.WriteByte(c)
			in = true
		}
	}
	if !next() {
		return nil, false
	}
	return out, true
}

// doubleQuoted reads up to the closing quote, the way a shell does. size counts
// the quote. It gives up on what a shell would replace.
func doubleQuoted(s string) (text string, size int, ok bool) {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case '"':
			return b.String(), i + 1, true
		case '$', '`', '\n', '\r', 0:
			return "", 0, false
		case '\\':
			if i+1 == len(s) || s[i+1] == '\n' {
				return "", 0, false
			}
			if strings.IndexByte("$`\"\\", s[i+1]) < 0 {
				b.WriteByte(c)
			}
			i++
			b.WriteByte(s[i])
		default:
			b.WriteByte(c)
		}
	}
	return "", 0, false
}

// rule is what "allow for the rest of the run" covers.
type rule struct {
	Tool  string
	Words []string // a command that begins with these
	Line  string   // or exactly this one
	Host  string
}

// wide are commands whose first words say little about what they will do.
var wide = []string{
	"rm", "sudo", "sh", "bash", "zsh", "env", "xargs", "eval", "exec", "curl", "wget", "ssh", "scp", "rsync", "dd", "chmod", "chown", "kill", "pkill",
	"python", "python3", "node", "ruby", "perl", "deno", "bun", "npx", "uvx", "docker", "kubectl", "mv", "cp", "find", "sed", "awk", "tee", "gh", "git",
}

// ruleFor is the widest rule that is still easy to understand. The second
// value says it in words, and is empty when each use has to be asked about.
func ruleFor(u use, dir string) (rule, string) {
	switch u.Tool {
	case "Bash":
		line := strings.TrimSpace(u.field("command"))
		if line == "" {
			return rule{}, ""
		}
		words, ok := acts(line, dir)
		if ok && len(words) > 2 && words[0] == "python3" && words[1] == "-m" && plainWord(words[2]) {
			return rule{Tool: "Bash", Words: words[:3]}, "commands that begin with " + strings.Join(words[:3], " ")
		}
		if !ok || slices.Contains(wide, words[0]) || strings.Contains(words[0], "=") {
			return rule{Tool: "Bash", Line: line}, "this exact command"
		}
		most := 2
		if slices.Contains([]string{"npm", "pnpm", "yarn"}, words[0]) {
			most = 3 // npm run <name> says more than npm run
		}
		n := 1
		for n < len(words) && n < most && plainWord(words[n]) {
			n++
		}
		return rule{Tool: "Bash", Words: words[:n]}, "commands that begin with " + strings.Join(words[:n], " ")
	case "WebFetch":
		if at, err := url.Parse(u.field("url")); err == nil && at.Hostname() != "" {
			return rule{Tool: u.Tool, Host: at.Hostname()}, "pages of " + at.Hostname()
		}
	case "WebSearch":
		return rule{Tool: u.Tool}, "searches on the web"
	}
	return rule{}, ""
}

func plainWord(w string) bool {
	return w != "" && w[0] != '-' && !strings.ContainsFunc(w, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' && r != ':' && r != '_'
	})
}

func (r rule) covers(u use, dir string) bool {
	if r.Tool == "" || r.Tool != u.Tool {
		return false
	}
	switch {
	case r.Line != "":
		return strings.TrimSpace(u.field("command")) == r.Line
	case len(r.Words) > 0:
		words, ok := acts(u.field("command"), dir)
		return ok && len(words) >= len(r.Words) && slices.Equal(words[:len(r.Words)], r.Words)
	case r.Host != "":
		at, err := url.Parse(u.field("url"))
		return err == nil && at.Hostname() == r.Host
	}
	return r.Tool == "WebSearch"
}
