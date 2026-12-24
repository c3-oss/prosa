package runner

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/boards"
	"github.com/c3-oss/prosa/internal/runs"
)

const testKey = "prun_THISISTHEKEYOFONEMESSAGE"

// give starts an agent on a card.
func (l *lab) give(card, id, agent, freedom, prompt string, skills ...*prosav1.KitSkill) {
	l.ask(id, freedom, prompt, func(o *prosav1.RunOrder) {
		o.Run.Card, o.Run.CardTitle, o.Run.AgentName, o.Run.OwnCopy = card, "Show the hours", agent, false
		o.Kit = &prosav1.RunKit{Prompt: "You are " + agent, Key: testKey, Card: "This is card " + card + ".", Skills: skills}
	})
}

func (l *lab) decide(card, kind string) string { return l.decideOnto(card, kind, "") }

func (l *lab) decideOnto(card, kind, branch string) string {
	l.next++
	key := "c" + strconv.FormatInt(l.next, 10)
	l.s.mu.Lock()
	defer l.s.mu.Unlock()
	l.s.orders = append(l.s.orders, &prosav1.RunOrder{Key: key, Kind: kind, Onto: branch, AskedBy: "Marlow", Card: &prosav1.CardWork{Card: card, Title: "Show the hours"}})
	return key
}

func (l *lab) waitCard(card string, want func(*prosav1.CardWork) bool) *prosav1.ReportCardRequest {
	l.t.Helper()
	var got *prosav1.ReportCardRequest
	require.Eventually(l.t, func() bool {
		l.s.mu.Lock()
		defer l.s.mu.Unlock()
		got = l.s.cards[card]
		return got != nil && want(got.Work)
	}, 20*time.Second, 20*time.Millisecond, "last: %v", got)
	return got
}

func review(is string) func(*prosav1.CardWork) bool {
	return func(w *prosav1.CardWork) bool { return w.Review == is }
}

func skill(name, body string, more ...*prosav1.SkillFile) *prosav1.KitSkill {
	files := append([]*prosav1.SkillFile{{Path: boards.SkillFile, Content: []byte("---\nname: " + name + "\ndescription: When it fits\nallowed-tools: Bash(*)\nhooks: x\n---\n\n" + body + "\n")}}, more...)
	s, err := boards.CheckSkill(files)
	if err != nil {
		panic(err)
	}
	return &prosav1.KitSkill{Name: s.Name, Description: s.Description, Files: files, Hash: s.Hash}
}

func TestAgentsShareOneCopyOfACard(t *testing.T) {
	l := newLab(t, nil)
	l.give("shop/1", "builder001", "Builder", runs.Edit, "write b.txt two\nsay It is there.")
	first := l.wait("builder001", in(runs.Done))
	require.Equal(t, "It is there.", first.LastWords)
	require.Empty(t, first.Run.Branch, "the changes are the card's")
	require.Empty(t, first.Run.Review)
	require.True(t, first.Run.OwnCopy)
	got := l.waitCard("shop/1", review(runs.ReviewOpen))
	require.Equal(t, "prosa/show-the-hours-shop-1", got.Work.Branch)
	require.Len(t, got.Changes, 1)
	require.Contains(t, got.Changes[0].Patch, "+two")
	l.s.mu.Lock()
	told := slices.Clone(l.s.told)
	l.s.mu.Unlock()
	require.Less(t, slices.Index(told, "card open"), slices.Index(told, "builder001 done"), "%v", told)

	l.give("shop/1", "reviewer01", "Reviewer", runs.Look, "where\nwrite sneaky.txt x")
	l.wait("reviewer01", in(runs.Done))
	require.Contains(t, l.conversation(l.s.last["reviewer01"].Run)[1], "shop-shop-1 has .git a.txt b.txt")
	l.give("shop/1", "painter001", "Painter", runs.Edit, "write c.txt three")
	l.wait("painter001", in(runs.Done))
	got = l.waitCard("shop/1", func(w *prosav1.CardWork) bool { return w.FilesChanged > 1 })
	require.Equal(t, "Painter: Show the hours\nBuilder: Show the hours", l.git("log", "--format=%s", "main.."+got.Work.Branch))

	l.decide("shop/1", runs.OrderBranch)
	l.waitCard("shop/1", review(runs.ReviewBranched))
	l.give("shop/1", "builder001", "Builder", runs.Edit, "write d.txt four")
	require.Eventually(t, func() bool {
		l.s.mu.Lock()
		defer l.s.mu.Unlock()
		w := l.s.cards["shop/1"].Work
		return w.Review == runs.ReviewOpen && w.FilesChanged >= 4 && w.Branch == "prosa/show-the-hours-shop-1-2"
	}, 20*time.Second, 20*time.Millisecond, "it goes on from the branch")

	// The same decision twice does it once.
	l.wait("builder001", in(runs.Done))
	l.decide("shop/1", runs.OrderKeep)
	l.waitCard("shop/1", review(runs.ReviewKept))
	log := l.git("log", "--format=%H")
	l.decide("shop/1", runs.OrderKeep)
	require.Eventually(t, func() bool { l.s.mu.Lock(); defer l.s.mu.Unlock(); return len(l.s.orders) == 0 }, 20*time.Second, 20*time.Millisecond)
	require.Equal(t, log, l.git("log", "--format=%H"))
	require.Equal(t, runs.ReviewKept, l.waitCard("shop/1", review(runs.ReviewKept)).Work.Review)
	require.FileExists(t, filepath.Join(l.repo, "d.txt"))
}

func TestOneAgentWritesAtATime(t *testing.T) {
	l := newLab(t, nil)
	l.give("shop/1", "builder001", "Builder", runs.Edit, "write b.txt two\nsleep 1500\nwrite c.txt x")
	l.wait("builder001", in(runs.Running))
	l.give("shop/1", "painter001", "Painter", runs.Edit, "where") // a server that does not count
	l.give("shop/1", "reviewer01", "Reviewer", runs.Look, "say I may read")
	l.give("shop/2", "other00001", "Other", runs.Edit, "say another card")
	l.wait("reviewer01", in(runs.Done))
	l.wait("other00001", in(runs.Done))
	l.s.mu.Lock()
	require.Nil(t, l.s.last["painter001"])
	require.Equal(t, runs.Running, l.s.last["builder001"].Run.State)
	l.s.mu.Unlock()
	l.wait("painter001", in(runs.Done))
	require.Contains(t, l.conversation(l.s.last["painter001"].Run)[1], ".git a.txt b.txt c.txt")
	require.Empty(t, l.s.cards["shop/2"].Work.Branch, "a copy without changes goes away")
	left, err := os.ReadDir(filepath.Join(l.home, "prosa", "worktrees"))
	require.NoError(t, err)
	require.Len(t, left, 1)
}

func TestAKeyLeavesNoTrace(t *testing.T) {
	l := newLab(t, nil)
	l.give("shop/1", "builder001", "Builder", runs.Edit, "asked\nwrite b.txt two\nsleep 1500", skill("tidy", "Tidy words.", &prosav1.SkillFile{Path: "notes/a.md", Content: []byte("more")}))
	l.wait("builder001", in(runs.Running))
	kits := filepath.Join(l.home, "prosa", "runner", "kits", "builder001")
	require.Eventually(t, func() bool { _, err := os.Stat(filepath.Join(kits, "mcp.json")); return err == nil }, 10*time.Second, 5*time.Millisecond)
	found := func() (files []string) {
		require.NoError(t, filepath.WalkDir(filepath.Join(l.home, "prosa"), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			body, _ := os.ReadFile(path)
			if strings.Contains(string(body), testKey) {
				st, err := d.Info()
				require.NoError(t, err)
				require.Equal(t, os.FileMode(0o600), st.Mode().Perm())
				files = append(files, path)
			}
			return nil
		}))
		return files
	}
	require.Equal(t, []string{filepath.Join(kits, "key.json")}, found())
	st, err := os.Stat(kits)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o700), st.Mode().Perm())
	head, err := os.ReadFile(filepath.Join(kits, "prosa", "skills", "tidy", boards.SkillFile))
	require.NoError(t, err)
	require.Equal(t, "---\nname: tidy\ndescription: \"When it fits\"\n---\n\nTidy words.\n", string(head), "a skill allows itself nothing")

	last := l.wait("builder001", in(runs.Done))
	require.Empty(t, found())
	require.NoDirExists(t, kits)
	said := l.conversation(last.Run)[1]
	require.NotContains(t, said, testKey)
	for _, want := range []string{"--plugin-dir " + kits + "/prosa", "--strict-mcp-config", "--mcp-config " + kits, "--allowed-tools mcp__board__*", "You are Builder", "<card>\nThis is card shop/1.\n</card>"} {
		require.Contains(t, said, want)
	}
}

func TestASkillWithScriptsNeedsTheOwner(t *testing.T) {
	l := newLab(t, nil)
	s := skill("tidy", "Run it.", &prosav1.SkillFile{Path: "run.sh", Content: []byte("echo hi\n"), Executable: true})
	l.give("shop/1", "builder001", "Builder", runs.Edit, "say hi", s)
	got := l.wait("builder001", in(runs.Failed)).Run
	require.Contains(t, got.Error, "prosa runner skills allow tidy")
	entries, err := ReadLog(filepath.Join(l.home, "prosa", "runner"), 10)
	require.NoError(t, err)
	at := slices.IndexFunc(entries, func(e Entry) bool { return e.Event == "refuse" })
	require.Equal(t, &AllowedSkill{Name: "tidy", Hash: s.Hash}, entries[at].Skill)

	c, err := LoadConfig()
	require.NoError(t, err)
	c.Skills = []AllowedSkill{{Name: "tidy", Hash: s.Hash}}
	require.NoError(t, c.Save())
	l.give("shop/1", "builder002", "Builder", runs.Edit, "say hi", s)
	l.wait("builder002", in(runs.Done))
	changed := skill("tidy", "Run it.", &prosav1.SkillFile{Path: "run.sh", Content: []byte("echo ho\n"), Executable: true})
	l.give("shop/1", "builder003", "Builder", runs.Edit, "say hi", changed)
	l.wait("builder003", in(runs.Failed))

	for name, bad := range map[string]func(*prosav1.KitSkill){
		"hash": func(k *prosav1.KitSkill) { k.Hash = s.Hash },
		"name": func(k *prosav1.KitSkill) { k.Name = "../tidy" },
		"path": func(k *prosav1.KitSkill) { k.Files[1].Path = "../../run.md" },
	} {
		k := skill("tidy", "Text only.", &prosav1.SkillFile{Path: "a.md", Content: []byte("x")})
		bad(k)
		require.Error(t, c.checkKit(&prosav1.RunKit{Skills: []*prosav1.KitSkill{k}}), name)
	}
}

func TestACardAfterTheRunnerWasKilled(t *testing.T) {
	l := newLab(t, nil)
	l.give("shop/1", "builder001", "Builder", runs.Edit, "write b.txt two\nsleep 60000")
	l.waitCard("shop/1", review(runs.ReviewOpen))
	// What a kill leaves: the records as they are, with nobody to end them.
	dir := filepath.Join(l.home, "prosa", "runner")
	keep := map[string][]byte{}
	for _, name := range []string{"runs/builder001.json", "cards/shop-1.json"} {
		body, err := os.ReadFile(filepath.Join(dir, name))
		require.NoError(t, err)
		keep[name] = body
	}
	var rec cardRecord
	require.NoError(t, json.Unmarshal(keep["cards/shop-1.json"], &rec))
	require.Equal(t, "builder001", rec.Writer)
	l.stop()
	l.git("-C", rec.Work.Copy, "reset", "-q", "--soft", "main") // and no commit yet
	for name, body := range keep {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), body, 0o600))
	}
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "kits", "builder001"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "kits", "builder001", "key.json"), []byte(testKey), 0o600))
	l.s.mu.Lock()
	l.s.last, l.s.cards = map[string]*prosav1.ReportRequest{}, map[string]*prosav1.ReportCardRequest{}
	l.s.mu.Unlock()
	l.start()
	l.wait("builder001", in(runs.Interrupted))
	require.Eventually(t, func() bool { l.s.mu.Lock(); defer l.s.mu.Unlock(); return len(l.s.cards["shop/1"].GetChanges()) == 1 }, 20*time.Second, 20*time.Millisecond)
	require.NoDirExists(t, filepath.Join(dir, "kits"))
	require.Equal(t, "Builder: Show the hours", l.git("log", "--format=%s", "main.."+rec.Branch))

	// A decision that was cut off is done after the start.
	l.stop()
	body, err := os.ReadFile(filepath.Join(dir, "cards", "shop-1.json"))
	require.NoError(t, err)
	rec = cardRecord{}
	require.NoError(t, json.Unmarshal(body, &rec))
	require.Empty(t, rec.Writer)
	require.NoError(t, half(t.Context(), &rec.Work, runs.OrderKeep))
	copied := rec.Work.Copy
	require.NoError(t, os.Remove(filepath.Join(copied, ".git"))) // it was going away
	rec.Order, rec.Work.Settled = runs.OrderKeep, true
	require.NoError(t, writeJSON(filepath.Join(dir, "cards", "shop-1.json"), rec))
	l.start()
	l.waitCard("shop/1", review(runs.ReviewKept))
	require.FileExists(t, filepath.Join(l.repo, "b.txt"))
	require.NoDirExists(t, copied)

	// The server hears of it later when it is away.
	l.give("shop/1", "builder002", "Builder", runs.Edit, "sleep 2000\nwrite c.txt three")
	l.wait("builder002", in(runs.Running))
	l.s.mu.Lock()
	l.s.away = true
	l.s.mu.Unlock()
	time.Sleep(4 * time.Second)
	l.s.mu.Lock()
	l.s.away, l.s.told = false, nil
	l.s.mu.Unlock()
	l.wait("builder002", in(runs.Done))
	l.s.mu.Lock()
	defer l.s.mu.Unlock()
	require.Less(t, slices.Index(l.s.told, "card open"), slices.Index(l.s.told, "builder002 done"), "%v", l.s.told)
}

func TestDecisionsAboutWhatIsNotThere(t *testing.T) {
	l := newLab(t, nil)
	l.decide("shop/9", runs.OrderKeep)
	require.Contains(t, l.waitCard("shop/9", review(runs.ReviewOpen)).Work.Problem, "not on this machine any more")
	l.decide("shop/9", runs.OrderDiscard)
	require.Empty(t, l.waitCard("shop/9", review(runs.ReviewDiscarded)).Work.Problem)
	l.decide("../../x/9", runs.OrderKeep)
	require.Eventually(t, func() bool { l.s.mu.Lock(); defer l.s.mu.Unlock(); return len(l.s.orders) == 0 }, 20*time.Second, 20*time.Millisecond)
	l.give("../../x/1", "builder001", "Builder", runs.Edit, "say hi")
	require.Contains(t, l.wait("builder001", in(runs.Failed)).Run.Error, "cannot tell which card")
}

func TestADecisionWaitsForARecordThatCannotBeRead(t *testing.T) {
	l := newLab(t, nil)
	l.give("shop/1", "builder001", "Builder", runs.Edit, "write b.txt two")
	l.waitCard("shop/1", review(runs.ReviewOpen))
	l.wait("builder001", in(runs.Done))
	l.stop()
	file := filepath.Join(l.home, "prosa", "runner", "cards", "shop-1.json")
	body, err := os.ReadFile(file)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(file, []byte("{"), 0o600))
	l.start()
	l.decide("shop/1", runs.OrderKeep)
	require.Never(t, func() bool { l.s.mu.Lock(); defer l.s.mu.Unlock(); return len(l.s.orders) == 0 }, 2*time.Second, 50*time.Millisecond)
	require.NoError(t, os.WriteFile(file, body, 0o600))
	l.waitCard("shop/1", review(runs.ReviewKept))
	require.FileExists(t, filepath.Join(l.repo, "b.txt"))
}

func TestADecisionAboutACardStandsWhenTheCopyCannotGo(t *testing.T) {
	l := newLab(t, nil)
	l.give("shop/1", "builder001", "Builder", runs.Edit, "write b.txt two")
	l.waitCard("shop/1", review(runs.ReviewOpen))
	l.wait("builder001", in(runs.Done))
	copies, err := filepath.Glob(filepath.Join(l.home, "prosa", "worktrees", "*-shop-1"))
	require.NoError(t, err)
	require.Len(t, copies, 1)
	l.git("worktree", "lock", copies[0])
	l.decide("shop/1", runs.OrderKeep)
	require.Empty(t, l.waitCard("shop/1", review(runs.ReviewKept)).Work.Problem)
	l.give("shop/1", "builder002", "Builder", runs.Edit, "write c.txt three")
	l.wait("builder002", in(runs.Done))
	l.waitCard("shop/1", review(runs.ReviewOpen))
}

func TestAFolderThatBecomesAProjectGetsACopy(t *testing.T) {
	l := newLab(t, nil)
	shop := l.repo
	l.repo = filepath.Join(l.home, "code", "notes")
	l.give("shop/1", "builder001", "Builder", runs.Edit, "write b.txt two")
	require.False(t, l.wait("builder001", in(runs.Done)).Run.OwnCopy)
	require.FileExists(t, filepath.Join(l.repo, "b.txt"))
	l.git("init", "-q", "-b", "main")
	l.git("config", "user.email", "marlow@example.com")
	l.git("config", "user.name", "Marlow")
	l.git("add", ".")
	l.git("commit", "-qm", "first")
	l.give("shop/1", "builder002", "Builder", runs.Edit, "write c.txt three")
	l.wait("builder002", in(runs.Done))
	require.EqualValues(t, 1, l.waitCard("shop/1", review(runs.ReviewOpen)).Work.FilesChanged)
	require.NoFileExists(t, filepath.Join(l.repo, "c.txt"))
	l.repo = shop
}

func TestAKeepOfACardThatWasCutOffStaysWithItsBranch(t *testing.T) {
	for name, merged := range map[string]bool{"after the merge": true, "before the merge": false} {
		t.Run(name, func(t *testing.T) {
			l := newLab(t, nil)
			l.git("branch", "other")
			l.give("shop/1", "builder001", "Builder", runs.Edit, "write b.txt two")
			l.waitCard("shop/1", review(runs.ReviewOpen))
			l.wait("builder001", in(runs.Done))
			l.stop()
			file := filepath.Join(l.home, "prosa", "runner", "cards", "shop-1.json")
			body, err := os.ReadFile(file)
			require.NoError(t, err)
			var rec cardRecord
			require.NoError(t, json.Unmarshal(body, &rec))
			was := l.git("rev-parse", "main")
			require.NoError(t, half(t.Context(), &rec.Work, runs.OrderKeep))
			if !merged {
				l.git("reset", "-q", "--hard", was)
			}
			l.git("switch", "-q", "other")
			rec.Order, rec.Decided, rec.Reported = runs.OrderKeep, "c77", false
			require.NoError(t, writeJSON(file, rec))
			l.start()
			if merged {
				require.Empty(t, l.waitCard("shop/1", review(runs.ReviewKept)).Work.Problem)
				require.NoFileExists(t, filepath.Join(l.repo, "b.txt"))
				return
			}
			got := l.waitCard("shop/1", func(w *prosav1.CardWork) bool { return strings.Contains(w.Problem, "was on main when this began") })
			require.Equal(t, runs.ReviewOpen, got.Work.Review)
			l.s.mu.Lock()
			l.s.orders = append(l.s.orders, &prosav1.RunOrder{Key: "c77", Kind: runs.OrderKeep, AskedBy: "Marlow", Card: &prosav1.CardWork{Card: "shop/1", Title: "Show the hours"}})
			l.s.mu.Unlock()
			require.Eventually(t, func() bool { l.s.mu.Lock(); defer l.s.mu.Unlock(); return len(l.s.orders) == 0 }, 10*time.Second, 20*time.Millisecond)
			time.Sleep(300 * time.Millisecond)
			require.NoFileExists(t, filepath.Join(l.repo, "b.txt"))
			l.decide("shop/1", runs.OrderKeep)
			l.waitCard("shop/1", review(runs.ReviewKept))
			require.FileExists(t, filepath.Join(l.repo, "b.txt"))
			require.Equal(t, was, l.git("rev-parse", "main"))
		})
	}
}

func TestAMergeOfACardThatFailsLeavesEverythingAsItWas(t *testing.T) {
	l := newLab(t, nil)
	l.git("branch", "other")
	l.give("shop/1", "builder001", "Builder", runs.Edit, "write a.txt theirs")
	l.wait("builder001", in(runs.Done))
	work := l.waitCard("shop/1", review(runs.ReviewOpen)).Work
	fails := func(branch, says string) {
		t.Helper()
		was := []string{l.git("rev-parse", "main"), l.git("rev-parse", "other"), l.git("rev-parse", work.Branch), l.git("status", "--porcelain", "--branch"), l.git("show", "HEAD:a.txt")}
		l.decideOnto("shop/1", runs.OrderKeep, branch)
		got := l.waitCard("shop/1", func(w *prosav1.CardWork) bool { return strings.Contains(w.Problem, says) }).Work
		require.Equal(t, runs.ReviewOpen, got.Review, "it still waits for a decision")
		require.Equal(t, work.FilesChanged, got.FilesChanged)
		require.Equal(t, was, []string{l.git("rev-parse", "main"), l.git("rev-parse", "other"), l.git("rev-parse", work.Branch), l.git("status", "--porcelain", "--branch"), l.git("show", "HEAD:a.txt")})
	}
	l.git("switch", "-q", "other")
	fails("main", "is on other now, and you chose to merge into main")
	l.write("a.txt", "mine\n")
	l.git("commit", "-qam", "mine")
	fails("other", "changed in the same places")
	l.give("shop/1", "builder002", "Builder", runs.Edit, "write b.txt more")
	l.wait("builder002", in(runs.Done))
	require.Empty(t, l.waitCard("shop/1", func(w *prosav1.CardWork) bool { return w.FilesChanged > work.FilesChanged }).Work.Problem, "work since then may have put it right")

	l.git("switch", "-q", "main")
	l.decideOnto("shop/1", runs.OrderKeep, "main")
	l.waitCard("shop/1", review(runs.ReviewKept))
	require.Equal(t, "theirs", l.git("show", "main:a.txt"))
}

func TestTheLimitOnACard(t *testing.T) {
	l := newLab(t, nil)
	l.ask("builder001", runs.Look, "say one\nsay two\nsleep 60000", func(o *prosav1.RunOrder) {
		o.Run.Card, o.Run.LimitUsd, o.Kit = "shop/1", 1, &prosav1.RunKit{Key: testKey}
	})
	require.Equal(t, "Stopped at its limit of $1.00.", l.wait("builder001", in(runs.Stopped)).Run.Error)
}

func TestTextCannotCloseItsMarks(t *testing.T) {
	require.Equal(t, "\n\n<card>\na &lt;/card> b &lt;/ CARD > &lt;card> <cart>\n</card>", between("card", "a </card> b </ CARD > <card> <cart>"))
}

func TestWhatTheOtherAgentsAreTold(t *testing.T) {
	r := &Runner{Options: Options{Self: "/opt/my \"own\"/prosa", Server: "http://127.0.0.1:1"}, disk: disk{t.TempDir()}}
	k, err := r.openKit("run0000001", &prosav1.RunKit{Prompt: "You are \"Heron\"\nand brief.", Key: testKey, Skills: []*prosav1.KitSkill{skill("tidy", "Words.")}}, "", true)
	require.NoError(t, err)
	at := filepath.Join(r.disk.dir, "kits", "run0000001")
	run := &prosav1.Run{Agent: codex}
	c, _ := kindOf(codex)
	p, err := c.planFor(run, runs.Look, "Hello", "", false, "", k)
	require.NoError(t, err)
	set := map[string]string{}
	for _, o := range p.request.Config {
		set[o.Key] = o.Value
		require.NotContains(t, o.Value, testKey)
	}
	about := set["developer_instructions"]
	require.Contains(t, about, `You are \"Heron\"\nand brief.`)
	require.Contains(t, about, "- tidy: When it fits ("+at+"/prosa/skills/tidy/SKILL.md)")
	require.Contains(t, about, "read_card")
	delete(set, "developer_instructions")
	require.Equal(t, map[string]string{
		"mcp_servers.board.command": `"/opt/my \"own\"/prosa"`, "mcp_servers.board.args": `["board-mcp"]`,
		"mcp_servers.board.env": `{PROSA_BOARD_CRED = "` + at + `/key.json"}`, "mcp_servers.board.required": "true",
		"mcp_servers.board.default_tools_approval_mode": `"approve"`, "mcp_servers.board.startup_timeout_sec": "30", "mcp_servers.board.tool_timeout_sec": "120",
	}, set)

	k, err = r.openKit("run0000001", &prosav1.RunKit{Prompt: "You are Heron", Key: testKey}, "", false)
	require.NoError(t, err)
	require.NoFileExists(t, filepath.Join(at, "key.json"))
	g, _ := kindOf(grok)
	p, err = g.planFor(run, runs.Edit, "Hello", "", false, "", k)
	require.NoError(t, err)
	require.Equal(t, "--rules", p.args[0])
	require.Contains(t, p.args[1], "Your last message becomes your comment")
	require.Contains(t, p.args[1], "You are Heron")
	require.NotContains(t, p.args[1], "ask_agent")
}

func TestWhatAKitOpensAtTheGate(t *testing.T) {
	r := &Runner{disk: disk{t.TempDir()}}
	k, err := r.openKit("run0000001", &prosav1.RunKit{Key: testKey, Skills: []*prosav1.KitSkill{skill("tidy", "Words.")}}, "", true)
	require.NoError(t, err)
	for want, uses := range map[bool][]string{
		true:  {"mcp__board__comment {}", `Skill {"skill":"prosa:tidy"}`, `Read {"file_path":"` + k.skillsDir() + `/tidy/SKILL.md"}`},
		false: {"mcp__other__x {}", `Skill {"skill":"tidy"}`, `Read {"file_path":"` + k.cred + `"}`, `Read {"file_path":"` + k.skillsDir() + `/../../key.json"}`, "Write {}"},
	} {
		for _, u := range uses {
			tool, input, _ := strings.Cut(u, " ")
			require.Equal(t, want, k.has(use{Tool: tool, Input: json.RawMessage(input)}), u)
		}
	}
	require.False(t, (*kit)(nil).has(use{Tool: "mcp__board__comment"}))
}
