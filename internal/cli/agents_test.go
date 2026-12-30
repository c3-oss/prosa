package cli

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/c3-oss/prosa/internal/cli/render"
	"github.com/c3-oss/prosa/internal/paths"
	"github.com/c3-oss/prosa/internal/store"
	"github.com/c3-oss/prosa/pkg/session"
)

func TestShowReadsAPartOfASessionInAPipe(t *testing.T) {
	goldenStore(t)
	run := func(args ...string) (string, string) {
		stdout, stderr, err := executeProfilesCommandForTest(t, append([]string{"show"}, args...)...)
		if err != nil {
			require.Empty(t, stdout)
			return "", err.Error()
		}
		return stdout, stderr
	}

	out, _ := run("s1", "--text")
	require.Contains(t, out, "turns: 3\n\n[1] user 2026-06-22T12:00:00Z\nfix the build\n\n[2] tool Bash ")
	out, _ = run("s1", "--turns", "2-3")
	require.Contains(t, out, "turns: 3 (here 2-3)\n\n[2] tool Bash ", "a part of the file has no meaning, so the text comes")
	out, _ = run("s1", "--turns", "-1", "--json")
	require.Contains(t, out, `"turn": 3`)
	require.NotContains(t, out, `"turn": 2`)

	_, problem := run("s")
	require.Equal(t, "more than one session begins with s: s2, s1", problem)
	_, problem = run("nope", "--text")
	require.Contains(t, problem, "session nope not found; `prosa` and `prosa search` print ids")
	for _, args := range [][]string{
		{"s1", "--turns", ""},
		{"s1", "--turns="},
		{"s1", "--turns", "  ", "--text"},
		{"s1", "--turns=", "--json"},
		{"s1", "--turns=", "--remote"},
		{"s1", "--turns=", "--raw"},
	} {
		_, problem = run(args...)
		require.Contains(t, problem, "--turns needs a turn or range", args)
	}
	_, problem = run("s1", "--turns", "4")
	require.Equal(t, "--turns 4: the session has 3 turns", problem)
	for _, args := range [][]string{{}, {""}, {"a", "b"}, {"s1", "--text", "--json"}, {"s1", "--text", "--raw"}, {"s1", "--raw", "--turns", "1"}} {
		_, problem = run(args...)
		require.NotEmpty(t, problem, args)
	}
}

func TestSelectTurns(t *testing.T) {
	all := showPayload{Turns: make([]session.Turn, 5)}
	for spec, want := range map[string][2]int{
		"": {1, 5}, "1": {1, 1}, "5": {5, 1}, "2-4": {2, 3}, "4-99": {4, 2}, "3-": {3, 3}, "-2": {4, 2}, "-9": {1, 5},
	} {
		got, err := selectTurns(all, spec)
		require.NoError(t, err, spec)
		require.Equal(t, want, [2]int{got.First, len(got.Turns)}, spec)
		require.Equal(t, 5, got.Total)
	}
	for _, spec := range []string{"0", "6", "6-9", "4-2", "-", "-0", "a", "1-b", "1-2-3", "--2"} {
		_, err := selectTurns(all, spec)
		require.Error(t, err, spec)
	}
	_, err := selectTurns(showPayload{}, "-1")
	require.ErrorContains(t, err, "the session has 0 turns")
}

func TestErrorsSayWhatToDo(t *testing.T) {
	freshComputer(t)
	for args, want := range map[string]string{
		"list":            "`prosa` without a command lists the sessions",
		"usage":           "did you mean `prosa analytics usage`?",
		"serch":           "did you mean `prosa search`?",
		"grep":            "did you mean `prosa search`?",
		"nonsense":        "`prosa --help` lists the commands",
		"search":          "prosa search <words>",
		"analytics":       "use one of sessions, tools, ",
		"analytics nope":  "there is no report \"nope\"; use one of sessions, ",
		"search x --nope": "unknown flag: --nope; `prosa search --help` lists the flags",
	} {
		_, _, err := executeProfilesCommandForTest(t, strings.Fields(args)...)
		require.ErrorContains(t, err, want, args)
		require.NotContains(t, err.Error(), "\n")
	}
}

// What the help tells an agent to type has to exist.
func TestExamplesNameCommandsAndFlagsThatExist(t *testing.T) {
	root := newRootCmd()
	line := regexp.MustCompile(`^  (prosa.*?)(   *[^ ].*)?$`)
	flag := regexp.MustCompile(`--([a-z][a-z-]*)`)
	seen := 0
	for _, cmd := range allCommands(root) {
		text := cmd.Example
		if cmd.IsAdditionalHelpTopicCommand() {
			text = cmd.Long
		}
		for example := range strings.SplitSeq(text, "\n") {
			m := line.FindStringSubmatch(example)
			if m == nil {
				continue
			}
			seen++
			target, _, err := root.Find(strings.Fields(m[1])[1:])
			require.NoError(t, err, example)
			require.NoError(t, target.ParseFlags(nil))
			for _, name := range flag.FindAllStringSubmatch(m[1], -1) {
				require.NotNil(t, target.Flags().Lookup(name[1]), example)
			}
		}
	}
	require.Greater(t, seen, 15)
}

func TestAgentsTopicNamesTheColumns(t *testing.T) {
	goldenStore(t)
	topic := newAgentsTopic().Long
	for command, args := range map[string][]string{
		"prosa":        {"--all", "--since", "2026-06-01"},
		"prosa search": {"search", "linker", "--all", "--since", "2026-06-01"},
	} {
		named := regexp.MustCompile(`(?m)^  ` + command + `  +(.*,.*)$`).FindStringSubmatch(topic)
		require.NotNil(t, named, command)
		stdout, _, err := executeProfilesCommandForTest(t, args...)
		require.NoError(t, err)
		row := strings.Split(strings.Split(stdout, "\n")[0], "\t")
		columns := strings.Split(named[1], ", ")
		require.Len(t, row, len(columns), command)
		require.Contains(t, []string{"s1", "s2"}, row[slices.Index(columns, "id")])
	}
}

func TestNothingFoundSaysWhereItLooked(t *testing.T) {
	goldenStore(t)
	for args, want := range map[string]string{
		"search nope --all": "no matches for \"nope\" in the last 7d in any project; `--last 90d` looks further back",
		"search nope --project prosa --since 2020-01-01":   "no matches for \"nope\" since 2020-01-01 in prosa (1 session); an earlier `--since` looks further back",
		"--project prosa --between 2020-01-01..2020-02-01": "no sessions between 2020-01-01 and 2020-02-01 in prosa; an earlier `--since` looks further back",
		"search nope --all --last 9999d":                   "no matches for \"nope\" in the last 9999d in any project (2 sessions)",
		"search fix linker --all --last 9999d": "no matches for \"fix linker\" in the last 9999d in any project (2 sessions); " +
			"the words must all be in one turn, `OR` between them asks for any",
		"--project typo":               "no project matches \"typo\"; `prosa analytics projects --all --last 3650d` lists them",
		"analytics tools --all --json": "no sessions for this report in the last 7d in any project; `--last 90d` looks further back",
	} {
		_, stderr, err := executeProfilesCommandForTest(t, strings.Fields(args)...)
		require.NoError(t, err)
		require.Equal(t, want+"\n", stderr, args)
	}
}

func TestSearchSaysWhenMoreMatch(t *testing.T) {
	goldenStore(t)
	path, err := paths.StorePath()
	require.NoError(t, err)
	s, err := store.Open(t.Context(), path)
	require.NoError(t, err)
	at := time.Now().Add(-time.Hour)
	seed := func(i int) {
		id := fmt.Sprintf("many-%02d", i)
		require.NoError(t, s.UpsertSession(t.Context(), session.Session{ID: id, Agent: "codex", DeviceID: "device-a", StartedAt: at, LastActivityAt: at}, nil))
		require.NoError(t, s.InsertTurns(t.Context(), id, []session.Turn{{Role: "user", Content: "needle", Timestamp: at}}))
	}
	for i := range defaultSearchLimit {
		seed(i)
	}
	stdout, stderr, err := executeProfilesCommandForTest(t, "search", "needle", "--all")
	require.NoError(t, err)
	require.Equal(t, defaultSearchLimit, strings.Count(stdout, "\n"))
	require.Empty(t, stderr, "these are all")
	seed(defaultSearchLimit)
	require.NoError(t, s.Close())

	for args, want := range map[string]string{
		"search needle --all":            "these are the best 20 sessions; `--limit 200` shows more\n",
		"search needle --all --json":     "these are the best 20 sessions; `--limit 200` shows more\n",
		"search needle --all --limit 5":  "",
		"--limit 5 search needle --all":  "",
		"search needle --all --limit 50": "",
	} {
		stdout, stderr, err := executeProfilesCommandForTest(t, strings.Fields(args)...)
		require.NoError(t, err)
		require.Equal(t, want, stderr, args)
		if want != "" {
			require.Equal(t, defaultSearchLimit, strings.Count(stdout, "\n"))
		}
	}
}

func TestHintsLeaveOutFlagsThatConflict(t *testing.T) {
	require.Contains(t, timelineHint(ProjectScope{Scope: render.ScopeScoped, Match: Match{Found: true}}, false), "--all")
	require.NotContains(t, timelineHint(ProjectScope{Scope: render.ScopeScoped, Project: "api"}, false), "--all")

	before := g
	t.Cleanup(func() { g = before })
	g = globalFlags{Project: "api"}
	require.NotContains(t, searchEmptyHint(), "--all")
	g = globalFlags{}
	require.Contains(t, searchEmptyHint(), "--all")
}

func TestWholeID(t *testing.T) {
	goldenStore(t)
	require.Equal(t, "s1", wholeID(t.Context(), "s1"))
	require.Equal(t, "s", wholeID(t.Context(), "s"), "two sessions begin with it")
	require.Equal(t, "elsewhere", wholeID(t.Context(), "elsewhere"))
}
