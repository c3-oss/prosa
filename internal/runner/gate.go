package runner

import (
	"context"
	"encoding/json"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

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
	onlySimple = "This run may only look, and it was not certain that this command only reads. Go on with Read, Grep and Glob, or with one plain command such as ls, git log or grep -rn. Write ./*.go and not *.go. Do not ask the person about it."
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

// options are what a reading command may be given. Everything else is not
// known to only read, so it is refused: a list of bad ones would miss some.
type options struct {
	flags  string // letters without a value
	values string // letters with one, in the same word or in the next
	long   string // long names, whole
	any    bool   // it cannot read a file at all
	// mixed says that a letter of values can also stand without a value, so
	// that letters after it may be more options.
	mixed bool
}

// readers are the commands that only read with these options. Not here are the
// ones that can start another command, and options that follow links.
var readers = map[string]options{
	"ls":       {flags: "aAdFghilnoprRsStuUvxX1cCmGk", long: "all almost-all human-readable recursive reverse size directory classify group-directories-first color"},
	"cat":      {flags: "AbeEnstTuv", long: "number number-nonblank show-all"},
	"head":     {flags: "qv0123456789", values: "nc", long: "lines bytes quiet verbose"},
	"tail":     {flags: "qv0123456789", values: "nc", long: "lines bytes quiet verbose"},
	"wc":       {flags: "clmwL", long: "lines words bytes chars"},
	"cut":      {flags: "s", values: "dfcb", long: "delimiter fields characters bytes only-delimited complement output-delimiter"},
	"nl":       {flags: "p", values: "bfhilnsvw"},
	"stat":     {flags: "x", values: "cf", long: "format printf"},
	"du":       {flags: "abchkmsS", values: "d", long: "max-depth human-readable summarize all total apparent-size"},
	"df":       {flags: "hkTPi", long: "human-readable"},
	"pwd":      {flags: "LP"},
	"echo":     {any: true},
	"true":     {any: true},
	"basename": {any: true},
	"dirname":  {any: true},
	"sort": {
		flags: "bdfgiMhnrRVcCmsuz", values: "kt",
		long: "reverse unique numeric-sort human-numeric-sort version-sort general-numeric-sort ignore-case stable key field-separator",
	},
	"tree": {flags: "adfisFhpugDtrcUnCAQxJX", values: "LPI", mixed: true, long: "noreport dirsfirst gitignore prune du"},
	"grep": {
		flags: "abcEFGhHiIlLnoPqrsTUvwxyzZ0123456789", values: "ABCem",
		long: "recursive line-number ignore-case files-with-matches files-without-match include exclude exclude-dir count context after-context " +
			"before-context extended-regexp fixed-strings perl-regexp word-regexp line-regexp only-matching no-messages max-count with-filename " +
			"no-filename invert-match color colour regexp text quiet null binary-files",
	},
	"rg": {
		flags: "acFHiIlnNoPpqsSUvwxu0.", values: "ABCegmMtTrd",
		long: "files hidden glob iglob type type-not type-list count count-matches files-with-matches files-without-match ignore-case smart-case " +
			"case-sensitive fixed-strings word-regexp line-regexp line-number no-line-number heading no-heading context after-context before-context " +
			"max-count max-depth max-columns multiline multiline-dotall only-matching pcre2 json stats sort sortr no-ignore no-ignore-vcs color trim " +
			"replace regexp no-messages null column vimgrep invert-match text with-filename no-filename quiet",
	},
	"git": {
		flags: "abcdeEFghiIlmopqrstuvwzPN0123456789", values: "nSGUMCL", mixed: true,
		long: "oneline stat shortstat numstat name-only name-status graph all decorate no-decorate pretty format abbrev-commit no-abbrev-commit abbrev date " +
			"since until after before author committer grep max-count skip reverse merges no-merges first-parent follow patch no-patch cached staged unified " +
			"word-diff color no-color no-renames find-renames diff-filter summary short branch branches tags remotes porcelain show-toplevel abbrev-ref verify " +
			"is-inside-work-tree git-dir show-prefix always long count left-right cherry-pick others exclude-standard ignored modified deleted line-number " +
			"ignore-case topo-order date-order minimal ignore-all-space ignore-space-change ignore-blank-lines no-ext-diff no-textconv exit-code quiet raw " +
			"symbolic-full-name root untracked-files ignore-submodules full-name files-with-matches fixed-strings extended-regexp perl-regexp word-regexp " +
			"numbered email compact-summary dirstat",
	},
}

// findWords are the tests and actions of find that only look.
var findWords = strings.Fields("-name -iname -path -ipath -wholename -type -maxdepth -mindepth -not -o -or -a -and -size -mtime -mmin -newer -empty " +
	"-print -print0 -ls -prune -regex -iregex -regextype -printf -perm -user -group -depth -xdev -mount -quit -true -false -links")

var gitReaders = []string{"status", "log", "diff", "show", "blame", "ls-files", "ls-tree", "rev-parse", "describe", "shortlog", "grep", "cat-file", "rev-list", "merge-base"}

var linesOnly = regexp.MustCompile(`^\d+(,(\d+|\$))?p$`)

// onlyReads says whether a shell line only reads files below dir. It is meant
// to be wrong on the safe side: a line with anything unusual in it is not.
func onlyReads(line, dir string) bool {
	parts, ok := simpleCommands(line)
	return ok && !slices.ContainsFunc(parts, func(words []string) bool { return !reads(words, dir) })
}

func reads(words []string, dir string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	name, args := words[0], words[1:]
	switch name {
	case "cd": // to where it is already
		return len(args) == 1 && filepath.IsAbs(args[0]) && filepath.Clean(args[0]) == filepath.Clean(dir)
	case "sed": // it can write and run things, but not when it prints lines
		return len(args) > 1 && args[0] == "-n" && linesOnly.MatchString(args[1]) &&
			!slices.ContainsFunc(args[2:], func(w string) bool { return strings.HasPrefix(w, "-") || !stays(w, dir) })
	case "find":
		return !slices.ContainsFunc(args, func(w string) bool {
			return strings.HasPrefix(w, "-") && !slices.Contains(findWords, w) || !stays(w, dir)
		})
	case "git": // the settings of a repository can name programs that git then starts
		if len(args) == 0 || !slices.Contains(gitReaders, args[0]) || len(programs(ctx, dir)) > 0 {
			return false
		}
		args = args[1:]
	}
	known, ok := readers[name]
	if !ok {
		return false
	}
	return !slices.ContainsFunc(args, func(w string) bool { return !known.any && !known.allow(w) || !stays(w, dir) })
}

// allow says whether a word is an operand or an option that is known. A long
// name has to be whole, because a command also takes the beginning of one.
func (o options) allow(word string) bool {
	if !strings.HasPrefix(word, "-") || word == "-" || word == "--" {
		return true
	}
	if long, ok := strings.CutPrefix(word, "--"); ok {
		long, _, _ = strings.Cut(long, "=")
		return slices.Contains(strings.Fields(o.long), long)
	}
	for i, letter := range word[1:] {
		if strings.ContainsRune(o.values, letter) {
			return !o.mixed || !strings.ContainsFunc(word[2+i:], func(r rune) bool { return !strings.ContainsRune("0123456789,", r) })
		}
		if !strings.ContainsRune(o.flags, letter) {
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
	below, err := filepath.Rel(dir, path)
	if err != nil {
		return true
	}
	found := []string{path}
	if strings.ContainsAny(below, "*?[") { // only here, because the name of dir is no pattern
		more, err := fs.Glob(os.DirFS(dir), filepath.ToSlash(below))
		if err != nil {
			return true
		}
		for _, m := range more {
			found = append(found, filepath.Join(dir, m))
		}
	}
	if root, err := filepath.EvalSymlinks(dir); err == nil {
		dir = root
	}
	return slices.ContainsFunc(found, func(p string) bool {
		real, err := filepath.EvalSymlinks(p)
		return err == nil && !runs.Below(real, dir)
	})
}

// simpleCommands splits a shell line at |, ;, && and ||. It gives up on
// everything else that a shell would act on.
func simpleCommands(line string) ([][]string, bool) {
	line = strings.TrimSpace(line)
	var (
		out   [][]string
		words []string
		word  strings.Builder
		odd   bool
		in    bool // inside a word
		// A quoted star next to one that counts is more than filepath.Glob can
		// tell apart.
		quoted, active bool
	)
	push := func() {
		if in {
			words = append(words, word.String())
			word.Reset()
			odd = odd || quoted && active
			in, quoted, active = false, false, false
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
		skipped := false
		if !in {
			for _, redirect := range []string{"2>/dev/null", "2>&1"} {
				end := i + len(redirect)
				if strings.HasPrefix(line[i:], redirect) &&
					(end == len(line) || strings.ContainsRune(" \t|;&", rune(line[end]))) {
					i = end - 1
					skipped = true
					break
				}
			}
		}
		if skipped {
			continue
		}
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
			quoted = quoted || strings.ContainsAny(line[i+1:i+1+end], `*?[]\`)
			in = true
			i += end + 1
		case '"':
			text, size, ok := doubleQuoted(line[i+1:])
			if !ok {
				return nil, false
			}
			word.WriteString(text)
			quoted = quoted || strings.ContainsAny(text, `*?[]\`)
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
		case '<', '>', '$', '`', '(', ')', '{', '}', '[', '\n', '\r', '\\', '!', '#', 0:
			return nil, false
		case '*', '?':
			// The names that a shell puts here could be options, or "..", and two
			// stars reach further than what leaves can see.
			if said := word.String(); said == "" || i > 0 && line[i-1] == '*' || strings.HasSuffix(said, "/.") || strings.HasSuffix(said, "/..") || said == "." || said == ".." {
				return nil, false
			}
			active = true
			fallthrough
		default:
			word.WriteByte(c)
			in = true
		}
	}
	if !next() || odd {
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
