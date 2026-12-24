package panel

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/i18n"
)

func TestWhatMachinesSayInTheLanguageOfTheReader(t *testing.T) {
	t.Parallel()
	pt, es := i18n.Find("pt-BR"), i18n.Find("es-ES")
	for _, tc := range []struct {
		list       said
		l          *i18n.Locale
		text, want string
	}{
		{activities, pt, "Thinking", "Pensando"},
		{activities, pt, "Reading cmd/door.go", "Lendo cmd/door.go"},
		{activities, es, "Running go test ./... · quiet for 3 min", "Ejecutando go test ./... · en silencio desde hace 3 min"},
		{activities, pt, "Reconnecting to the service", "Reconnecting to the service"},
		{problems, pt, "Stopped at its limit of $2.50. Reply to let it go on for as much again.", "Parou no limite de US$\u00a02,50. Responda para que continue por mais esse valor."},
		{problems, es, "/work/dungeon is not open to prosa on this machine. Run there: prosa runner allow /work/dungeon.", "/work/dungeon no está abierta a prosa en esta máquina. Ejecuta en ella: prosa runner allow /work/dungeon"},
		{problems, pt, "Something nobody knows.", "Something nobody knows."},
		{problems, i18n.English, "Codex ended without an answer.", "Codex ended without an answer."},
		{problems, pt, `This machine allows no more freedom than "look". To change that, run there: prosa runner on --freedom edit`, "Esta máquina não permite mais liberdade do que “Pode ler”. Para mudar isso, rode nela: prosa runner on --freedom edit"},
		{problems, es, "The project changed in the same places since this run began (a.go, b.go, c.go, 2 more). Ask the agent to bring its work up to date with main, or leave it as a branch.", "El proyecto ha cambiado en los mismos sitios desde que empezó esta ejecución (a.go, b.go, c.go y 2 más). Pide al agente que ponga su trabajo al día con main, o déjalo en una rama."},
		{grants, es, "commands that begin with npm test", "comandos que empiezan por npm test"},
	} {
		require.Equal(t, tc.want, tc.list.or(tc.l, tc.text))
	}
}

func TestARefusalOfTheServer(t *testing.T) {
	t.Parallel()
	pt := i18n.Find("pt-BR")
	say := func(l *i18n.Locale, text string) string {
		words, ok := refusal(connect.NewError(connect.CodeFailedPrecondition, errors.New(text)))
		require.True(t, ok)
		return refusalIn(l, words)
	}
	require.Equal(t, "Esta pergunta já foi respondida.", say(pt, "this question has been answered already"))
	require.Equal(t, "Isto já foi decidido: descartando as mudanças.", say(pt, "this was decided already: throwing the changes away"))
	require.Equal(t, "Isso não funcionou. O servidor diz: The moon is full.", say(pt, "the moon is full"))
	require.Equal(t, "The moon is full.", say(i18n.English, "the moon is full"))
	_, ok := refusal(connect.NewError(connect.CodeUnavailable, errors.New("no route")))
	require.False(t, ok, "that is no refusal")
}

// An agent describes its own commands, and those words are not the panel's.
func TestAQuestionKeepsTheWordsOfTheAgent(t *testing.T) {
	t.Parallel()
	pt := i18n.Find("pt-BR")
	q := &prosav1.RunQuestion{Tool: "Bash", Title: "Use the other map", Rule: "this exact command", Detail: "ls\n\n" + moreDetail}
	got := questionIn(pt, q)
	require.Equal(t, "Use the other map", got.Title)
	require.Equal(t, "este comando exato", got.Rule)
	require.Contains(t, got.Detail, "Há mais.")
	require.Equal(t, "this exact command", q.Rule, "the answer of the server stays as it was")
	require.Equal(t, "Usar Painter", questionIn(pt, &prosav1.RunQuestion{Tool: "Painter", Title: "Use Painter"}).Title)
}

// The panel only knows a sentence while the server or the runner still says it
// with the same words.
func TestSaidSentencesAreInTheirSource(t *testing.T) {
	t.Parallel()
	var (
		verbs = regexp.MustCompile(`(?:'%s'|\$?%(?:\.\d)?[a-z])`)
		gaps  = regexp.MustCompile(`"?\{\w+\}"?`)
		norm  = func(text string) string {
			return i18n.Upper(strings.Trim(gaps.ReplaceAllString(verbs.ReplaceAllString(text, "{x}"), "\x00"), " .:,\x00"))
		}
		source []string
	)
	for _, dir := range []string{"../runner", "../server/handlers", "../boards"} {
		names, err := filepath.Glob(filepath.Join(dir, "*.go"))
		require.NoError(t, err)
		for _, name := range names {
			if strings.HasSuffix(name, "_test.go") {
				continue
			}
			file, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
			require.NoError(t, err)
			ast.Inspect(file, func(node ast.Node) bool {
				if lit, ok := node.(*ast.BasicLit); ok && lit.Kind == token.STRING {
					text, err := strconv.Unquote(lit.Value)
					require.NoError(t, err)
					source = append(source, norm(text))
				}
				return true
			})
		}
	}
	all := strings.Join(source, "\n")
	for _, list := range []said{activities, problems, fields, conflicts, asks, otherTools, grants} {
		for _, one := range list() {
			// A command at the end is part of the sentence there.
			text, _, _ := strings.Cut(norm(i18n.Plain(one.msg)), "un there")
			require.Contains(t, all, strings.TrimRight(text, " R"), "nobody says %q anymore", one.msg)
		}
	}
}

// notShown are the files, functions and single texts whose words never reach a
// page of the panel.
var notShown = map[string]bool{
	// for the terminal of the machine
	"service.go":                              true,
	"config.go LoadConfig":                    true,
	"config.go Folder":                        true,
	"config.go checkFolder":                   true,
	"runner.go explain":                       true,
	"a runner is already on for this machine": true,
	// for the agent
	"gate.go": true,
	"You work in a temporary copy of the project. Files that git ignores are not kept, so put results where git sees them.": true,
	"What was done on this card so far is on the branch %s and not in these files. Look at it with git show or git diff.":   true,
	"ask.go question":          true,
	"ask.go answered":          true,
	"ask.go withAnswers":       true,
	"boards.go person":         true,
	"boards.go cardID":         true,
	"boards.go board":          true,
	"card_work.go CommentCard": true,
	"card_work.go ask":         true,
	"card_work.go agentMoves":  true,
	"card_work.go mayMake":     true,
	"card_work.go seatMade":    true,
	"card_work.go cardText":    true,
	"Go on with this card.":    true,
	// for devices, the log and other code
	"git.go conflicts":                      true,
	"proc.go becomeAgent":                   true,
	"card.go cardName":                      true,
	"The skills of this agent":              true,
	"prosa does not know how to %s changes": true,
	"runs.go asker":                         true,
	"runs.go mayUse":                        true,
	"runs.go find":                          true,
	"runs.go scanMachine":                   true,
	"runs.go scanRun":                       true,
	"runs.go ForgetMachine":                 true,
	"runner.go Poll":                        true,
	"runner.go Report":                      true,
	"card_work.go ReportCard":               true,
	"the same request again":                true,
	// for a caller with a mistake in it
	"a run goes on with one session or gets one as text, not both":         true,
	"freedom is look, edit or full":                                        true,
	"a run can be started, stopped, kept, branched, discarded or deleted":  true,
	"a card can be started, stopped, kept, branched, discarded or removed": true,
	"an agent cannot do this":                                              true,
	"you work on the board %s and cannot see others":                       true,
	"there is no board %s":                                                 true,
	"there is no card %s":                                                  true,
	"the columns are backlog, todo, doing, blocked and done":               true,
	"a new card goes to Backlog or To do":                                  true,
	"%s is on the card twice":                                              true,
	"an agent starts now, after the ones before it, or when it is asked":   true,
	"an agent starts now, after the others, or when asked":                 true,
	"%s has no version %d":                                                 true,
	"an agent runs on claude-code, codex or grok-build":                    true,
	"the face is a drawing and a color, such as owl/3":                     true,
	"missing agent": true,
	"the name of a skill does not change. Make a new one with the name %s": true,
}

// Whoever adds a sentence to the runner or the server learns here that the
// panel has to know it.
func TestThePanelKnowsWhatMachinesSay(t *testing.T) {
	t.Parallel()
	var (
		verbs  = regexp.MustCompile(`\$?%(?:\.\d)?[a-z]`)
		sample = func(format string) string {
			return verbs.ReplaceAllStringFunc(format, func(verb string) string {
				switch {
				case verb == "%d":
					return "3"
				case verb == "%q":
					return `"x"`
				case verb[0] == '$':
					return "$1.00"
				}
				return "x"
			})
		}
		sentence = regexp.MustCompile(`^(?:[A-Z][a-z]+ (?:[a-z]|%s)|%[sq] [a-z])`)
		words    = regexp.MustCompile(`[a-z]+ [a-z]+`)
		stored   = regexp.MustCompile(`\berror = '([^']+)'`)
		known    = func(text string) bool {
			for _, list := range []said{activities, problems, conflicts, asks, otherTools, grants} {
				for _, one := range list() {
					if one.form.MatchString(text) || one.form.MatchString(inWords(text)) {
						return true
					}
				}
			}
			return false
		}
	)
	files, err := filepath.Glob("../runner/*.go")
	require.NoError(t, err)
	files = append(files, "../server/handlers/runs.go", "../server/handlers/runner.go",
		"../server/handlers/boards.go", "../server/handlers/card_work.go", "../server/handlers/agents.go", "../boards/skill.go")
	seen := map[string]bool{}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		require.NoError(t, err)
		for _, decl := range file.Decls {
			where := filepath.Base(name)
			if fn, ok := decl.(*ast.FuncDecl); ok {
				where += " " + fn.Name.Name
			}
			if notShown[filepath.Base(name)] || notShown[where] {
				continue
			}
			check := func(text string, said bool) {
				if !said || seen[text] || notShown[text] || strings.Contains(text, "\n\n") {
					return
				}
				seen[text] = true
				if !known(sample(text)) {
					t.Errorf("%s says %q. Add it to agents_said.go, or to notShown when no page shows it.", where, text)
				}
			}
			ast.Inspect(decl, func(node ast.Node) bool {
				switch node := node.(type) {
				case *ast.CallExpr:
					if len(node.Args) > 0 && makesText(node.Fun) {
						text, _ := literal(node.Args[0])
						check(text, words.MatchString(text))
					}
				case *ast.BinaryExpr, *ast.BasicLit:
					text, ok := literal(node.(ast.Expr))
					for _, found := range stored.FindAllStringSubmatch(text, -1) {
						check(found[1], true)
					}
					check(text, ok && sentence.MatchString(text))
					return !ok
				}
				return true
			})
		}
	}
	require.Greater(t, len(seen), 80, "the test no longer finds the sentences")
}

// makesText is for the functions that make a message of their first argument.
func makesText(fn ast.Expr) bool {
	switch fn := fn.(type) {
	case *ast.SelectorExpr:
		pkg, ok := fn.X.(*ast.Ident)
		return ok && slices.Contains([]string{"errors.New", "fmt.Errorf", "fmt.Sprintf"}, pkg.Name+"."+fn.Sel.Name)
	case *ast.Ident:
		return fn.Name == "refused" || fn.Name == "invalid"
	}
	return false
}

// literal is a text of the source, with %s for what is added to it.
func literal(expr ast.Expr) (string, bool) {
	switch expr := expr.(type) {
	case *ast.BasicLit:
		if expr.Kind == token.STRING {
			text, err := strconv.Unquote(expr.Value)
			return text, err == nil
		}
	case *ast.BinaryExpr:
		if expr.Op == token.ADD {
			x, okX := literal(expr.X)
			y, okY := literal(expr.Y)
			if !okX && !okY {
				return "", false
			}
			if !okX {
				x = "%s"
			}
			if !okY {
				y = "%s"
			}
			return x + y, true
		}
	}
	return "", false
}
