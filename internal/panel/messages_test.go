package panel

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"text/template/parse"
	"unicode"

	"github.com/stretchr/testify/require"

	"github.com/c3-oss/prosa/internal/i18n"
	"github.com/c3-oss/prosa/internal/panel/assets"
	"github.com/c3-oss/prosa/internal/panel/templates"
)

// message is a text of the panel and how it is used.
type message struct {
	text         string
	where        string
	forms, marks bool // one form per number, markup
}

// goSource reads the Go files that make text for a browser.
func goSource(t *testing.T, visit func(name string, set *token.FileSet, file *ast.File)) {
	t.Helper()
	for _, dir := range []string{".", "charts", "render", "../i18n"} {
		names, err := filepath.Glob(filepath.Join(dir, "*.go"))
		require.NoError(t, err)
		if dir == "." {
			names = append(names, loginPage)
		}
		for _, name := range names {
			if strings.HasSuffix(name, "_test.go") || strings.HasPrefix(name, "gallery") && dir == "." {
				continue // the gallery says what the panel already says
			}
			set := token.NewFileSet()
			file, err := parser.ParseFile(set, name, nil, 0)
			require.NoError(t, err)
			visit(name, set, file)
		}
	}
}

// loginPage is the page that the CLI shows in the browser after a login.
const loginPage = "../cli/login_page.go"

// translates tells which argument of a call is a message.
var translates = map[string]int{"T": 0, "N": 1, "Rich": 0, "RichN": 1, "Msg": 0, "t": 0, "n": 1, "rich": 0, "richn": 1}

func eachTemplate(t *testing.T, visit func(name string, tree *parse.Tree)) {
	t.Helper()
	names, err := fs.Glob(templates.FS, "*.html")
	require.NoError(t, err)
	for _, file := range names {
		text, err := fs.ReadFile(templates.FS, file)
		require.NoError(t, err)
		trees, one := map[string]*parse.Tree{}, parse.New(file)
		one.Mode = parse.SkipFuncCheck
		_, err = one.Parse(string(text), "", "", trees)
		require.NoError(t, err)
		for name, tree := range trees {
			visit(file+" "+name, tree)
		}
	}
}

// eachCommand visits the commands of a template, also those between brackets.
func eachCommand(node parse.Node, visit func(*parse.CommandNode)) {
	var pipe func(*parse.PipeNode)
	pipe = func(p *parse.PipeNode) {
		if p == nil {
			return
		}
		for _, cmd := range p.Cmds {
			visit(cmd)
			for _, arg := range cmd.Args {
				if chain, ok := arg.(*parse.ChainNode); ok {
					arg = chain.Node
				}
				if inner, ok := arg.(*parse.PipeNode); ok {
					pipe(inner)
				}
			}
		}
	}
	branch := func(b *parse.BranchNode) {
		pipe(b.Pipe)
		eachCommand(b.List, visit)
		if b.ElseList != nil {
			eachCommand(b.ElseList, visit)
		}
	}
	switch n := node.(type) {
	case *parse.ListNode:
		if n == nil {
			return
		}
		for _, one := range n.Nodes {
			eachCommand(one, visit)
		}
	case *parse.ActionNode:
		pipe(n.Pipe)
	case *parse.IfNode:
		branch(&n.BranchNode)
	case *parse.RangeNode:
		branch(&n.BranchNode)
	case *parse.WithNode:
		branch(&n.BranchNode)
	case *parse.TemplateNode:
		pipe(n.Pipe)
	}
}

func messages(t *testing.T) []message {
	t.Helper()
	var out []message
	add := func(call, text, where string) {
		marks := strings.HasPrefix(strings.ToLower(call), "rich") || link.MatchString(text) // Msg does not tell how a text is used
		forms := strings.EqualFold(call, "n") || strings.EqualFold(call, "richn") || call == "Msg" && strings.Contains(text, "|")
		out = append(out, message{text, where, forms, marks})
	}
	goSource(t, func(name string, set *token.FileSet, file *ast.File) {
		ast.Inspect(file, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			at := messageOf(call)
			if at < 0 {
				return true
			}
			if lit, ok := call.Args[at].(*ast.BasicLit); ok && lit.Kind == token.STRING {
				text, err := strconv.Unquote(lit.Value)
				require.NoError(t, err)
				add(call.Fun.(*ast.SelectorExpr).Sel.Name, text, set.Position(lit.Pos()).String())
			}
			return true
		})
	})
	for _, text := range refusals(t) {
		add("T", text, "refused by the server")
	}
	eachTemplate(t, func(name string, tree *parse.Tree) {
		eachCommand(tree.Root, func(cmd *parse.CommandNode) {
			fun, ok := cmd.Args[0].(*parse.IdentifierNode)
			if !ok {
				return
			}
			at, ok := translates[fun.Ident]
			if !ok || len(cmd.Args) <= at+1 {
				return
			}
			if lit, ok := cmd.Args[at+1].(*parse.StringNode); ok {
				add(fun.Ident, lit.Text, name)
			}
		})
	})
	for _, text := range scriptMessages() {
		out = append(out, message{text: text, where: "scripts", forms: strings.Contains(text, "|")})
	}
	return out
}

// refusals are what the server says to a person who may not do something, or did
// it wrong. The panel says it in their language.
func refusals(t *testing.T) []string {
	t.Helper()
	names, err := filepath.Glob("../server/handlers/*.go")
	require.NoError(t, err)
	var out []string
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		set := token.NewFileSet()
		file, err := parser.ParseFile(set, name, nil, 0)
		require.NoError(t, err)
		ast.Inspect(file, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			fun, ok := call.Fun.(*ast.Ident)
			if !ok || fun.Name != "refuse" && fun.Name != "givenName" {
				return true
			}
			lit, ok := call.Args[1].(*ast.BasicLit)
			if !ok { // givenName passes on what it was given
				require.Equal(t, "ask", call.Args[1].(*ast.Ident).Name, set.Position(call.Pos()))
				return true
			}
			text, err := strconv.Unquote(lit.Value)
			require.NoError(t, err)
			out = append(out, text)
			return true
		})
	}
	require.Contains(t, out, "Type your name.")
	require.Contains(t, out, "This team is gone.")
	return out
}

// A page about others says nothing of "your sessions".
func TestPagesAboutOthersHaveTheirOwnWords(t *testing.T) {
	t.Parallel()
	mine := regexp.MustCompile(`\b([Yy]our\*? (sessions|tokens|spend|busiest)|you worked|by you)\b`)
	used := map[string]bool{}
	for _, m := range messages(t) {
		used[m.text] = true
		file, _, _ := strings.Cut(m.where, ":")
		if slices.Contains([]string{"measures.go", "insights_wording.go", "handlers_projects.go", "handlers_place.go"}, file) && mine.MatchString(i18n.Plain(m.text)) {
			require.Contains(t, ofOthers, m.text, m.where)
		}
	}
	for text, others := range ofOthers {
		require.True(t, used[text], "no page says %q anymore", text)
		require.Equal(t, placeholders(text), placeholders(others))
		require.NotRegexp(t, mine, i18n.Plain(others))
	}
}

var (
	placeholder = regexp.MustCompile(`\{\w+\}`)
	link        = regexp.MustCompile(`\[[^]]+\]\((\{\w+\})\)`)
)

func placeholders(text string) []string {
	found := placeholder.FindAllString(text, -1)
	slices.Sort(found)
	return slices.Compact(found)
}

// A text kept with Msg can have links too, and nothing there says so.
func TestLinksAreCheckedWhereverTheTextIs(t *testing.T) {
	t.Parallel()
	for _, m := range messages(t) {
		if m.text == "[Go to the day before]({url})." {
			require.True(t, m.marks)
			require.Equal(t, "other links", wrong(m, "Ir al día anterior: {url}.", 2))
			return
		}
	}
	t.Fatal("the empty calendar has no link to the day before")
}

// Every language says everything, with the same values and the same markup.
func TestEveryMessageIsTranslated(t *testing.T) {
	t.Parallel()
	every := messages(t)
	require.NotEmpty(t, every)
	used := map[string]bool{}
	for _, m := range every {
		used[m.text] = true
	}
	for _, l := range i18n.All {
		if l == i18n.English {
			require.Empty(t, l.Words, "the English text is in the code")
			continue
		}
		var missing []string
		for _, m := range every {
			text, ok := l.Words[m.text]
			if !ok {
				if line := fmt.Sprintf("%q: \"\", // %s", m.text, m.where); !slices.Contains(missing, line) {
					missing = append(missing, line)
				}
				continue
			}
			require.NotEmpty(t, strings.TrimSpace(text), "%s: %q", l.Tag, m.text)
			require.NotContains(t, text, " // ", "%s: the note of %q is for the translator", l.Tag, m.text)
			require.Empty(t, wrong(m, text, l.Forms), "%s: %q says %q", l.Tag, m.text, text)
		}
		require.Empty(t, missing, "%s says nothing for these messages. Add them to its Words:\n%s", l.Tag, strings.Join(missing, "\n"))
		for text := range l.Words {
			require.True(t, used[text], "%s: no page says %q anymore", l.Tag, text)
		}
	}
}

// wrong tells what a translation loses or changes, or nothing.
func wrong(m message, text string, most int) string {
	source := i18n.Plain(m.text)
	if !m.forms {
		if strings.Count(source, "|") != strings.Count(text, "|") {
			return "a bar more or less"
		}
		return wrongForm(m, source, text, false)
	}
	from, forms := strings.Split(source, "|"), strings.Split(text, "|")
	if len(forms) > most {
		return "too many forms"
	}
	for i, form := range forms {
		// "a session" may say no number, when another form says the others.
		if problem := wrongForm(m, from[min(i, len(from)-1)], form, i == 0 && len(forms) > 1); problem != "" {
			return problem
		}
	}
	return ""
}

func wrongForm(m message, source, form string, one bool) string {
	want, got := placeholders(source), placeholders(form)
	if one {
		want, got = without(want, "{n}"), without(got, "{n}")
	} else if m.forms && strings.Contains(m.text, "{n}") && !slices.Contains(got, "{n}") {
		return "the number is missing"
	}
	switch {
	case strings.TrimSpace(form) == "":
		return "an empty form"
	case !slices.Equal(want, got):
		return "other values"
	case !m.marks:
		return ""
	case !slices.Equal(destinations(source), destinations(form)):
		return "other links"
	case strings.Count(form, "*")%2 != 0, strings.Count(source, "`") != strings.Count(form, "`"):
		return "other marks"
	}
	return ""
}

// destinations are where the links of a text lead.
func destinations(text string) []string {
	var out []string
	for _, found := range link.FindAllStringSubmatch(text, -1) {
		out = append(out, found[1])
	}
	slices.Sort(out)
	return out
}

func TestAMessageForLaterHasItsForms(t *testing.T) {
	t.Parallel()
	all := messages(t)
	i := slices.IndexFunc(all, func(m message) bool { return m.text == "{n} command|{n} commands" })
	require.GreaterOrEqual(t, i, 0)
	require.Equal(t, "the number is missing", wrong(all[i], "{n} comando|", 3))
}

func TestWrongTranslationsAreFound(t *testing.T) {
	t.Parallel()
	count := message{text: "{n} session|{n} sessions", forms: true}
	word := message{text: "new|new // sessions, after their number", forms: true}
	empty := message{text: "None. [See {subagents}]({url})", marks: true}
	for _, tc := range []struct {
		m          message
		text, want string
	}{
		{count, "uma sessão|{n} sessões", ""},
		{count, "{n} sessão|{n} sessões|{n} de sessões", ""},
		{count, "uma sessão", "the number is missing"},
		{count, "{n} sessão|várias sessões", "the number is missing"},
		{count, "{n} sessão|{n} sessões|{n}|{n}", "too many forms"},
		{word, "nova|novas", ""},
		{word, "nova|", "an empty form"},
		{word, "|novas", "an empty form"},
		{empty, "Nenhuma. [Ver {subagents}]({url})", ""},
		{empty, "Nenhuma. [Ver {url}]({subagents})", "other links"},
		{empty, "Nenhuma. [Ver {subagents}]({url}) ou [{subagents}]({url})", "other links"},
		{empty, "Nenhuma. {subagents} {url}", "other links"},
		{message{text: "Page {page}"}, "Página", "other values"},
		{message{text: "Run `prosa login`", marks: true}, "Rode prosa login", "other marks"},
	} {
		require.Equal(t, tc.want, wrong(tc.m, tc.text, 3), "%q as %q", tc.m.text, tc.text)
	}
}

// Plain answers are for requests that no page makes, so nobody reads them. A
// problem that a person can meet is a page or a notice, in their language.
func TestPlainErrorsAreNotForReaders(t *testing.T) {
	t.Parallel()
	known := []string{
		"internal error", "internal panel error", "invalid before offset", "invalid redirect_uri from server", "method not allowed",
		"missing token id", "no session", "unknown choice", "unknown language", "unknown window",
	}
	goSource(t, func(name string, set *token.FileSet, file *ast.File) {
		ast.Inspect(file, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok || len(call.Args) != 3 {
				return true
			}
			fun, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || fun.Sel.Name != "Error" {
				return true
			}
			if from, ok := fun.X.(*ast.Ident); !ok || from.Name != "http" {
				return true
			}
			if lit, ok := call.Args[1].(*ast.BasicLit); ok {
				text, _ := strconv.Unquote(lit.Value)
				require.Contains(t, known, text, "%s: say it with answer or a notice", set.Position(lit.Pos()))
			}
			return true
		})
	})
}

func without(list []string, one string) []string {
	return slices.DeleteFunc(slices.Clone(list), func(s string) bool { return s == one })
}

// reads tells whether a text looks like words for a reader.
func reads(text string) bool {
	return strings.ContainsFunc(text, unicode.IsLetter)
}

// Names that are the same in every language.
var sameEverywhere = []string{"prosa", "SHA-256", "ID", "default", "ana@example.com"}

var (
	visibleAttrs = regexp.MustCompile(`\s(?:title|aria-label|aria-description|aria-valuetext|aria-roledescription|placeholder|alt|label|data-confirm|data-tip|data-short|data-unit|data-label)\s*=\s*("[^"]*"|'[^']*'|[^\s"'>]+)`)
	buttonValues = regexp.MustCompile(`<input[^>]*type\s*=\s*["']?(?:submit|button|reset)\b[^>]*>`)
	valueAttr    = regexp.MustCompile(`\svalue\s*=\s*("[^"]*"|'[^']*')`)
	hiddenParts  = regexp.MustCompile(`(?s)<script.*?</script>|<style.*?</style>|<!--.*?-->`)
	tags         = regexp.MustCompile(`(?s)<(?:"[^"]*"|'[^']*'|[^>"'])*>`)
	entities     = regexp.MustCompile(`&\w+;`)
)

// plainText joins the text of a template, without what its actions print.
func plainText(node parse.Node, out *strings.Builder) {
	switch n := node.(type) {
	case *parse.ListNode:
		if n == nil {
			return
		}
		for _, one := range n.Nodes {
			plainText(one, out)
		}
	case *parse.TextNode:
		out.Write(n.Text)
	case *parse.IfNode:
		plainText(n.List, out)
		plainText(n.ElseList, out)
	case *parse.RangeNode:
		plainText(n.List, out)
		plainText(n.ElseList, out)
	case *parse.WithNode:
		plainText(n.List, out)
		plainText(n.ElseList, out)
	}
}

// looseInMarkup lists the texts of a page that nobody translated.
func looseInMarkup(markup string) []string {
	markup = hiddenParts.ReplaceAllString(markup, "")
	texts := strings.Split(tags.ReplaceAllString(markup, "\x00"), "\x00")
	attrs := visibleAttrs.FindAllStringSubmatch(markup, -1)
	for _, button := range buttonValues.FindAllString(markup, -1) {
		attrs = append(attrs, valueAttr.FindAllStringSubmatch(button, -1)...)
	}
	for _, m := range attrs {
		texts = append(texts, strings.Trim(m[1], `"'`))
	}
	var loose []string
	for _, text := range texts {
		if slices.ContainsFunc(strings.Fields(entities.ReplaceAllString(text, "")), func(word string) bool {
			return reads(word) && !slices.Contains(sameEverywhere, word)
		}) {
			loose = append(loose, strings.TrimSpace(text))
		}
	}
	return loose
}

func TestLooseTextIsFound(t *testing.T) {
	t.Parallel()
	for markup, want := range map[string]string{
		`<p class="a">Hello</p>`:                            "Hello",
		`<button aria-label='Show details'></button>`:       "Show details",
		`<input class="btn" type="submit" value="Save it">`: "Save it",
		`<svg viewBox="0 0 1 1"><title>Spend</title></svg>`: "Spend",
		`<optgroup label="Agents"></optgroup>`:              "Agents",
		`<button aria-label = "Close"></button>`:            "Close",
		"<input placeholder\n=\n'Find'>":                    "Find",
		`<input type = "reset" value = "Clear">`:            "Clear",
	} {
		require.Equal(t, []string{want}, looseInMarkup(markup))
	}
	require.Empty(t, looseInMarkup(`<input type="hidden" value="some name"><script>const a = "Text";</script><b>12 %</b>`))

	for script, want := range map[string]string{
		"button.textContent = `Show ${count} more`;":        "Show  more",
		"button.textContent = 'retry';":                     "retry",
		"box.setAttribute('aria-label', open ? 'a' : 'b');": "a",
		"const label = 'Try again';":                        "Try again",
		"button.textContent='retry';":                       "retry",
		`button.setAttribute( "aria-label" , "retry");`:     "retry",
		`button.title  +=  "more";`:                         "more",
		"alert (`gone`);":                                   "gone",
	} {
		require.Contains(t, looseInScript(script), want)
	}
	require.Contains(t, looseInScript("button.textContent = tn(n, `one|{n} more`)"), "one|{n} more", "no page would get this message")
	require.Empty(t, looseInScript("button.textContent = tn(n,'one|{n} more')"))
	require.Empty(t, looseInScript("if (tip.title === null) block.removeAttribute('title')"))
	require.Empty(t, looseInScript("button.textContent = tn(n, 'one|{n} more'); el.className = `row ${kind}`; // Not this"))
}

// A template writes words only with t, n, rich and richn.
func TestTemplatesHoldNoLooseText(t *testing.T) {
	t.Parallel()
	eachTemplate(t, func(name string, tree *parse.Tree) {
		if strings.HasSuffix(name, "-class") || strings.HasSuffix(name, "-attrs") || strings.HasPrefix(name, "gallery") { // documentation, in English
			return
		}
		var b strings.Builder
		plainText(tree.Root, &b)
		for _, text := range looseInMarkup(b.String()) {
			t.Errorf("%s: %q is not translated: use {{t}}", name, text)
		}
		eachCommand(tree.Root, func(cmd *parse.CommandNode) {
			for i, arg := range cmd.Args {
				lit, ok := arg.(*parse.StringNode)
				if !ok {
					continue
				}
				if fun, ok := cmd.Args[0].(*parse.IdentifierNode); ok {
					if at, ok := translates[fun.Ident]; ok && i >= at+1 {
						continue
					}
				}
				require.False(t, prose(lit.Text), "%s: %q is not translated: use (t …)", name, lit.Text)
			}
		})
	})
}

var (
	selector = regexp.MustCompile(`^[.\[(#]|[<>={}#\[]|, [.\[]|^(use strict|a, |input, |ol, |f%?d? |f0 |%s)`)
	constant = regexp.MustCompile(`^[A-Z0-9_]+$|^X?-?[A-Z]+-[A-Z]`)
)

// prose tells a text for a reader from a name in the code: it has several
// words, or starts with a capital.
func prose(text string) bool {
	text = strings.TrimSpace(text)
	if !reads(text) || selector.MatchString(text) || constant.MatchString(text) || slices.Contains(sameInCode, text) {
		return false
	}
	return unicode.IsUpper([]rune(text)[0]) || strings.Contains(text, " ")
}

// Text in Go goes through a Locale. These calls and names hold text for the
// log, for a program or for another part of the code.
func TestGoHoldsNoLooseText(t *testing.T) {
	t.Parallel()
	goSource(t, func(name string, set *token.FileSet, file *ast.File) {
		if strings.HasPrefix(name, "../i18n") || strings.HasPrefix(name, "gallery") {
			return
		}
		var skip func(ast.Node) bool
		skip = func(node ast.Node) bool {
			switch n := node.(type) {
			case *ast.ImportSpec, *ast.Field:
				return false
			case *ast.KeyValueExpr: // the data of a page has names
				if _, ok := n.Key.(*ast.BasicLit); ok {
					ast.Inspect(n.Value, skip)
					return false
				}
			case *ast.IndexExpr:
				return false
			case *ast.CallExpr:
				if silentCall(n) {
					return false
				}
				if at := messageOf(n); at >= 0 {
					for i, arg := range n.Args {
						if _, literal := arg.(*ast.BasicLit); i != at || !literal {
							ast.Inspect(arg, skip)
						}
					}
					return false
				}
			case *ast.BasicLit:
				if n.Kind != token.STRING {
					return true
				}
				text, err := strconv.Unquote(n.Value)
				require.NoError(t, err)
				if prose(text) {
					t.Errorf("%s: %q is not translated: use l.T, or i18n.Msg in a table", set.Position(n.Pos()), text)
				}
			}
			return true
		}
		ast.Inspect(file, skip)
	})
}

// messageOf is the argument of a call that is a message, or -1.
func messageOf(call *ast.CallExpr) int {
	if fun, ok := call.Fun.(*ast.SelectorExpr); ok {
		if at, ok := translates[fun.Sel.Name]; ok && at < len(call.Args) {
			return at
		}
	}
	return -1
}

func silentCall(call *ast.CallExpr) bool {
	fun, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	if of, ok := fun.X.(*ast.Ident); ok && slices.Contains([]string{"slog", "errors", "regexp"}, of.Name) {
		return true
	}
	return slices.Contains([]string{"Errorf", "Error", "Get", "Set", "Add", "Del", "Warn", "Info", "Format"}, fun.Sel.Name)
}

// Names of keys, classes, models and headers.
var sameInCode = []string{
	"Escape", "Enter", "Arrow", "AltGraph", "pop failure", "btn btn-primary", "btn btn-quiet", "btn btn-quiet btn-icon", "btn btn-danger", "btn show-more", "pop ask", "pop form-dialog", "notice is-bad", "avatar is-", "pop menu-pop day-pop", "T00:00:00Z", "n project-last",
	// drawings, logs and the event stream
	"Content-Language", "grid-area:%d/%d/auto/span %d", "C%s %s %s %s", "M%s %sH%sV%sH%sZ", "A%s %s 0 0 0", "M%s %sH%sV%s%s%s %sH%s%s%s %sZ",
	"%q %q %q", "device device_name device_id", "prosa setup --server", "prosa login --server", "brew install c3-oss/prosa/prosa",
	"%q %s %s %t %q %q %q %q %q %q %q", "retry: 10000", "SQLite format 3\x00",
	// models, agents and themes
	"GPT-", "Gemini", "OpenCode", "Atlas", "Nord", "Solarized Dark", "Solarized Light", "Dracula", "Gruvbox",
	// what agents write in a transcript
	"user request", "Async agent launched", "Subagent started in background", "Fork started", "The user doesn't want to", "Error:", "Workflow", "Launching skill:",
	// regions and series, which addresses name; the page has their labels
	"No project", "Other folders", "Other",
	// kinds of storage and steps of a test, as the server calls them, and commands
	"Folder", "Postgres", "Google Cloud Storage", "Azure Blob Storage", "Amazon S3", "Cloudflare R2", "Backblaze B2",
	"Find it", "Write 1 MB", "Read it back", "prosa sync", "docker compose up -d", "docker compose logs server",
}

var (
	jsComments = regexp.MustCompile(`(?m)//.*$|/\*(?s:.*?)\*/`)
	jsStrings  = regexp.MustCompile("'([^'\n]*)'|\"([^\"\n]*)\"|`([^`]*)`")
	jsCompares = regexp.MustCompile(`[=!]==?`)
	jsValues   = regexp.MustCompile(`\$\{[^{}]*\}`)

	// What a reader sees or hears, so not even one small word is loose here.
	jsShown = regexp.MustCompile(`(?:\.(?:textContent|innerText|innerHTML|title|placeholder|ariaLabel|status)\s*\+?=\s*|setAttribute\(\s*['"\x60](?:title|aria-label|aria-description|placeholder|alt)['"\x60]\s*,|\b(?:confirm|alert)\s*\()([^;]*)`)
)

func looseInScript(script string) []string {
	script = jsComments.ReplaceAllString(scriptMessage.ReplaceAllString(script, ""), "")
	texts := func(code string) (out []string) {
		for _, m := range jsStrings.FindAllStringSubmatch(code, -1) {
			out = append(out, m[1]+m[2]+jsValues.ReplaceAllString(m[3], ""))
		}
		return out
	}
	var loose []string
	for _, text := range texts(script) {
		if prose(text) {
			loose = append(loose, text)
		}
	}
	for _, m := range jsShown.FindAllStringSubmatch(jsCompares.ReplaceAllString(script, " is "), -1) {
		for _, text := range texts(m[1]) {
			if reads(text) {
				loose = append(loose, text)
			}
		}
	}
	return loose
}

// A script writes words only with t and tn.
func TestScriptsHoldNoLooseText(t *testing.T) {
	t.Parallel()
	names, err := fs.Glob(assets.FS, "*.js")
	require.NoError(t, err)
	for _, name := range names {
		if strings.HasSuffix(name, ".min.js") || name == "gallery.js" {
			continue
		}
		text, err := fs.ReadFile(assets.FS, name)
		require.NoError(t, err)
		for _, loose := range looseInScript(string(text)) {
			t.Errorf("%s: %q is not translated: use t()", name, loose)
		}
	}
}
