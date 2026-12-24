package cli

import (
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
	"github.com/c3-oss/prosa/internal/boards"
	"github.com/c3-oss/prosa/internal/cli/rpc"
	"github.com/c3-oss/prosa/internal/runs"
)

// boardLab is a project with a board, on a real server and a real machine.
type boardLab struct {
	*realLab
	boards prosav1connect.BoardsServiceClient
	crew   prosav1connect.AgentsServiceClient
}

func newBoardLab(t *testing.T) *boardLab {
	t.Helper()
	l := &boardLab{realLab: newRealLab(t)}
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	l.git("init", "-q", "-b", "main")
	l.git("config", "user.email", "marlow@example.com")
	l.git("config", "user.name", "Marlow")
	require.NoError(t, os.WriteFile(filepath.Join(l.folder, "a.txt"), []byte("one\n"), 0o600))
	l.git("add", ".")
	l.git("commit", "-qm", "first")
	l.boards, l.crew = rpc.Boards(l.login.Server, l.login.Token), rpc.Agents(l.login.Server, l.login.Token)
	require.Eventually(t, func() bool {
		_, err := l.boards.SaveBoard(t.Context(), connect.NewRequest(&prosav1.SaveBoardRequest{Name: "Shop", DeviceId: l.login.DeviceID, Folder: l.folder}))
		return err == nil
	}, 20*time.Second, 100*time.Millisecond)
	return l
}

func (l *boardLab) git(args ...string) string {
	l.t.Helper()
	out, err := exec.Command("git", append([]string{"-C", l.folder}, args...)...).CombinedOutput()
	require.NoError(l.t, err, string(out))
	return strings.TrimSpace(string(out))
}

func (l *boardLab) agent(name, freedom string) {
	l.t.Helper()
	_, err := l.crew.SaveAgent(l.t.Context(), connect.NewRequest(&prosav1.SaveAgentRequest{Agent: &prosav1.Agent{
		Name: name, Face: "owl/1", RunsOn: "claude-code", Freedom: freedom, Prompt: "You are " + name,
	}}))
	require.NoError(l.t, err)
}

func (l *boardLab) card(title, body string, limits *prosav1.CardLimits, seats ...string) *prosav1.CardRef {
	l.t.Helper()
	made, err := l.boards.CreateCard(l.t.Context(), connect.NewRequest(&prosav1.CreateCardRequest{BoardId: "shop", Title: title, Body: body}))
	require.NoError(l.t, err)
	ref := &prosav1.CardRef{BoardId: "shop", Number: made.Msg.Card.Number}
	give := &prosav1.GiveCardRequest{Card: ref, Limits: limits, Start: true}
	for _, s := range seats {
		name, starts, _ := strings.Cut(s, " ")
		give.Agents = append(give.Agents, &prosav1.CardSeat{Agent: name, Starts: starts})
	}
	_, err = l.boards.GiveCard(l.t.Context(), connect.NewRequest(give))
	require.NoError(l.t, err)
	return ref
}

func (l *boardLab) wait(ref *prosav1.CardRef, want func(*prosav1.Card) bool) *prosav1.GetCardResponse {
	l.t.Helper()
	var got *prosav1.GetCardResponse
	require.Eventually(l.t, func() bool {
		res, err := l.boards.GetCard(l.t.Context(), connect.NewRequest(&prosav1.GetCardRequest{Card: ref, WithChanges: true}))
		if err == nil {
			got = res.Msg
		}
		return err == nil && want(got.Card)
	}, 40*time.Second, 50*time.Millisecond, "%v", got)
	return got
}

func (l *boardLab) said(got *prosav1.GetCardResponse) (out []string) {
	for _, n := range got.Notes {
		if n.Kind == "comment" {
			out = append(out, n.By.Name+": "+n.Body)
		}
	}
	return out
}

func TestTwoAgentsOnOneCard(t *testing.T) {
	l := newBoardLab(t)
	l.agent("Builder", runs.Edit)
	l.agent("Reviewer", runs.Look)
	const question = `call read_card {}` + "\n" + `call comment {"text":"Fine so far.\nwrite c.txt three\nsay thanks"}`
	ref := l.card("Show the hours", strings.Join([]string{
		"only Builder write b.txt two",
		`only Builder call comment {"text":"The hours are there."}`,
		`only Builder call move_card {"column":"nowhere"}`,
		`only Builder call ask_agent {"agent":"Reviewer","question":` + quoted(question) + `}`,
	}, "\n"), &prosav1.CardLimits{Freedom: runs.Edit, MaxUsd: 2, MaxTurns: 8, MayAsk: true}, "Builder now", "Reviewer asked")

	got := l.wait(ref, func(c *prosav1.Card) bool { return c.WaitsFor == boards.WaitsChanges })
	require.Equal(t, boards.Blocked, got.Card.Column)
	require.Equal(t, []string{
		"Builder: The hours are there.", "Builder: " + question, "Reviewer: Fine so far.\nwrite c.txt three\nsay thanks", "Builder: thanks",
	}, l.said(got))
	require.EqualValues(t, 3, got.Card.Turns)
	require.Len(t, got.Changes, 2, "both turns changed one copy")
	require.Equal(t, "prosa/show-the-hours-shop-1", got.Card.Branch)
	require.Equal(t, "Builder: Show the hours\nBuilder: Show the hours", l.git("log", "--format=%s", "main.."+got.Card.Branch))
	_, err := os.Stat(filepath.Join(l.folder, "b.txt"))
	require.Error(t, err, "nothing lands without a person")

	_, err = l.boards.ControlCard(t.Context(), connect.NewRequest(&prosav1.ControlCardRequest{Card: ref, Action: "keep"}))
	require.NoError(t, err)
	got = l.wait(ref, func(c *prosav1.Card) bool { return c.Review == runs.ReviewKept })
	require.Equal(t, boards.Done, got.Card.Column)
	require.Empty(t, got.Card.Branch)
	require.FileExists(t, filepath.Join(l.folder, "b.txt"))
	require.FileExists(t, filepath.Join(l.folder, "c.txt"))
	require.Equal(t, "* main", l.git("branch"))
}

func quoted(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(s) + `"`
}

// prosa runs a command the way a script would, and returns what it prints.
func (l *boardLab) prosa(args ...string) (string, error) {
	l.t.Helper()
	was := os.Stdout
	r, w, err := os.Pipe()
	require.NoError(l.t, err)
	os.Stdout = w
	said := make(chan string)
	go func() { body, _ := io.ReadAll(r); said <- string(body) }()
	cmd := newRootCmd()
	cmd.SetArgs(args)
	err = cmd.ExecuteContext(l.t.Context())
	os.Stdout = was
	_ = w.Close()
	return <-said, err
}

func (l *boardLab) must(args ...string) string {
	l.t.Helper()
	out, err := l.prosa(args...)
	require.NoError(l.t, err, "%v: %s", args, out)
	return out
}

func TestAPersonWithATerminal(t *testing.T) {
	l := newBoardLab(t)
	t.Chdir(l.folder)
	out := l.must("boards")
	require.Contains(t, out, "shop\tShop\t0\t0\t0\t"+l.folder+" on Desk")
	_, err := l.prosa("boards", "new", "Shop again")
	require.ErrorContains(t, err, "has a board already: shop")
	_, err = l.prosa("cards", "nowhere")
	require.ErrorContains(t, err, "There is: shop")

	skill := filepath.Join(t.TempDir(), "tidy")
	require.NoError(t, os.MkdirAll(filepath.Join(skill, "scripts"), 0o700))
	write := func(name, text string, mode os.FileMode) {
		require.NoError(t, os.WriteFile(filepath.Join(skill, name), []byte(text), mode))
	}
	write("SKILL.md", "---\nname: tidy\ndescription: When it is a mess\n---\n\nRun scripts/tidy.sh.\n", 0o600)
	write(".env", "x", 0o600)
	_, err = l.prosa("skills", "add", skill)
	require.ErrorContains(t, err, ".env is hidden")
	require.NoError(t, os.Remove(filepath.Join(skill, ".env")))
	require.NoError(t, os.Symlink("/etc/hosts", filepath.Join(skill, "hosts.txt")))
	_, err = l.prosa("skills", "add", skill)
	require.ErrorContains(t, err, "hosts.txt is a link")
	require.NoError(t, os.Remove(filepath.Join(skill, "hosts.txt")))
	require.Contains(t, l.must("skills", "add", skill), "Added tidy.")
	require.Contains(t, l.must("runner", "skills"), "No skill with scripts is allowed")

	require.Contains(t, l.must("crew", "new", "Builder", "--agent", "claude", "--freedom", "edit", "--skill", "tidy", "--about", "Builds things"), "Made Builder. It may edit")
	l.must("crew", "new", "Heron", "--agent", "grok")
	require.Contains(t, l.must("crew", "show", "Heron"), "grok-build")
	l.must("crew", "remove", "Heron")
	_, err = l.prosa("crew", "new", "Nobody")
	require.ErrorContains(t, err, "--agent")
	require.Contains(t, l.must("crew"), "Builder\tclaude-code\tedit\t0\t0.00\tBuilds things")
	require.Contains(t, l.must("crew", "edit", "builder", "--model", "haiku"), "version 2")
	require.Contains(t, l.must("crew", "show", "Builder"), "claude-code haiku")

	require.Contains(t, l.must("cards", "add", "write b.txt two"), "Added shop/1 to Backlog. Nobody works on it yet.")
	out = l.must("cards", "assign", "1", "Builder", "--limit", "1.5", "--turns", "3")
	require.Contains(t, out, "Nobody started, and nothing is spent.")
	require.Contains(t, l.must("cards"), "shop/1\tbacklog\t\tBuilder\t0.00\twrite b.txt two")
	out = l.must("cards", "assign", "shop/1", "--start")
	require.Contains(t, out, "The card spends at most $1.50 more. After this, agents may start 2 more times.")
	ref := &prosav1.CardRef{BoardId: "shop", Number: 1}
	l.wait(ref, func(c *prosav1.Card) bool { return c.WaitsFor == boards.WaitsChanges })
	require.Contains(t, l.must("cards", "--needs-you"), "shop/1\tblocked\tchanges\tBuilder")
	require.Contains(t, l.must("cards", "show", "1"), "Look at the changes: prosa cards diff shop/1")
	require.Contains(t, l.must("cards", "diff", "1"), "+++ b/b.txt\n@@ -0,0 +1 @@\n+two")
	require.Contains(t, l.must("cards", "keep", "1"), "Kept.")
	_, err = l.prosa("cards", "keep", "1")
	require.ErrorContains(t, err, "there are no changes to settle")
	require.FileExists(t, filepath.Join(l.folder, "b.txt"))

	// A skill with a script that comes from elsewhere needs a word here first.
	write("scripts/tidy.sh", "echo tidy\n", 0o700)
	files, err := readSkillFolder(skill)
	require.NoError(t, err)
	_, err = l.crew.SaveSkill(t.Context(), connect.NewRequest(&prosav1.SaveSkillRequest{Files: files, Version: 1}))
	require.NoError(t, err)
	l.must("cards", "add", "say hello", "--column", "to do")
	l.must("cards", "assign", "2", "Builder", "--start")
	got := l.wait(&prosav1.CardRef{BoardId: "shop", Number: 2}, func(c *prosav1.Card) bool { return c.WaitsFor == boards.WaitsFailed })
	require.Contains(t, got.Card.WaitsText, "prosa runner skills allow tidy")
	require.Contains(t, l.must("runner", "skills"), "Refused lately\n  tidy ")
	out, err = l.prosa("runner", "skills", "allow", "tidy")
	require.ErrorContains(t, err, "nothing is allowed yet")
	require.Regexp(t, `scripts/tidy.sh\s+10 B\s+can run`, out)
	require.Contains(t, out, "prosa skills show tidy --version 2 --file scripts/tidy.sh")
	require.Equal(t, "echo tidy\n", l.must("skills", "show", "tidy", "--file", "scripts/tidy.sh"))
	require.Contains(t, l.must("runner", "skills", "allow", "tidy", "--yes"), "Allowed.")
	require.Contains(t, l.must("cards", "comment", "2", "say again", "--ask", "Builder"), "Builder starts on it. The card spends at most $")
	l.wait(&prosav1.CardRef{BoardId: "shop", Number: 2}, func(c *prosav1.Card) bool { return c.Column == boards.Done })
	require.Contains(t, l.must("cards", "move", "2", "blocked", "--reason", "Wait for the paint"), "shop/2 is in Blocked.")
	require.Contains(t, l.must("cards", "show", "2"), "moved it to Blocked\n│ Wait for the paint")
	require.Contains(t, l.must("cards", "edit", "2", "--title", "Say more"), "Saved.")
	require.Contains(t, l.must("cards", "remove", "2"), "Removed shop/2.")
	require.Contains(t, l.must("runner", "skills", "deny", "tidy"), "cannot bring tidy here")
	require.Contains(t, l.must("runner", "log"), "refuse")

	write("SKILL.md", "---\nname: tidy\ndescription: When it is a mess\n---\n\nRun it.\n", 0o600)
	require.Contains(t, l.must("skills", "add", skill), "This machine allows them now, because they come from here.")
	_, err = l.prosa("skills", "remove", "tidy")
	require.ErrorContains(t, err, "Builder has this skill")
	l.must("crew", "edit", "Builder", "--no-skills")
	require.Contains(t, l.must("skills", "remove", "tidy"), "Removed tidy.")
	require.Contains(t, l.must("crew", "remove", "Builder"), "Removed Builder.")
	for _, list := range [][]string{{"boards"}, {"cards"}, {"cards", "show", "1"}, {"crew"}, {"skills"}, {"runner", "skills"}} {
		for line := range strings.Lines(l.must(append(list, "--json")...)) {
			require.True(t, json.Valid([]byte(line)), "%v: %s", list, line)
		}
	}
}
