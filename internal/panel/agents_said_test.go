package panel

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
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
		gaps  = regexp.MustCompile(`\{\w+\}`)
		norm  = func(text string) string {
			return i18n.Upper(strings.Trim(gaps.ReplaceAllString(verbs.ReplaceAllString(text, "{x}"), "\x00"), " .:\x00"))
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
	for _, list := range []said{activities, problems, fields, asks, otherTools, grants} {
		for _, one := range list() {
			// A command at the end is part of the sentence there.
			text, _, _ := strings.Cut(norm(i18n.Plain(one.msg)), "un there")
			require.Contains(t, all, strings.TrimRight(text, " R"), "nobody says %q anymore", one.msg)
		}
	}
}
