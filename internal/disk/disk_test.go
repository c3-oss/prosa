package disk

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/c3-oss/prosa/internal/importers/claudecode"
	"github.com/c3-oss/prosa/internal/importers/codex"
	"github.com/c3-oss/prosa/internal/importers/cursor"
	"github.com/c3-oss/prosa/internal/profiles"
	"github.com/c3-oss/prosa/internal/store"
	"github.com/c3-oss/prosa/pkg/importer"
)

const (
	main1 = "11111111-1111-4111-8111-111111111111"
	main2 = "22222222-2222-4222-8222-222222222222"
	sub1  = "agent-0123456789abcdef0"
)

var now = time.Date(2026, 6, 30, 12, 0, 0, 0, time.UTC)

type computer struct {
	t        *testing.T
	home     string // of prosa
	claude   string
	sessions []store.DiskSession
	noUsage  map[string]bool
	profiles profiles.Config
	only     string
}

func newComputer(t *testing.T) *computer {
	t.Helper()
	// Measure tells the real path of a file, and a temporary folder can be behind a link.
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	t.Setenv("HOME", dir)
	return &computer{t: t, home: filepath.Join(dir, "prosa"), claude: filepath.Join(dir, ".claude", "projects"), noUsage: map[string]bool{}}
}

// write makes a file that was last written to that many days ago.
func (c *computer) write(path string, size int, days float64) string {
	c.t.Helper()
	require.NoError(c.t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(c.t, os.WriteFile(path, []byte(strings.Repeat("x", size)), 0o600))
	at := now.Add(-time.Duration(days * 24 * float64(time.Hour)))
	require.NoError(c.t, os.Chtimes(path, at, at))
	return path
}

// session is one that prosa has, with a copy of size bytes. It is on the server.
func (c *computer) session(id, parent string, size int64, days int) *store.DiskSession {
	c.t.Helper()
	raw := c.write(filepath.Join(c.home, "raw", "claude-code", "2026", "01", id+".jsonl"), int(size), 0)
	c.sessions = append(c.sessions, store.DiskSession{
		PruneCandidate: store.PruneCandidate{
			ID: id, Agent: "claude-code", RawPath: raw, RawHash: "hash-" + id, RawSize: size, LastActivityAt: now.AddDate(0, 0, -days),
		},
		Profile: "default", ParentID: parent, PushedHash: "hash-" + id,
	})
	return &c.sessions[len(c.sessions)-1]
}

func (c *computer) measure() *Report {
	c.t.Helper()
	r, err := Measure(c.t.Context(), Input{
		Importers: []importer.Importer{claudecode.New(), codex.New(), cursor.New()}, Profiles: c.profiles, Sessions: c.sessions,
		NoUsage: func(_ context.Context, id string) (bool, error) { return c.noUsage[id], nil },
		Home:    c.home, Now: now, OnlyProfile: c.only,
	})
	require.NoError(c.t, err)
	return r
}

func (c *computer) only1() Item {
	c.t.Helper()
	r := c.measure()
	require.Len(c.t, r.Items, 1)
	return r.Items[0]
}

func filesOf(item Item) (out []string) {
	for _, f := range item.Files {
		out = append(out, f.Path)
	}
	return out
}

func TestASessionGoesWithItsSubagentsAndWhatIsBeside(t *testing.T) {
	c := newComputer(t)
	c.session(main1, "", 100, 40)
	c.session(sub1, main1, 30, 40)
	project := filepath.Join(c.claude, "-work")
	want := []string{
		c.write(filepath.Join(project, main1+".jsonl"), 100, 40),
		c.write(filepath.Join(project, main1, "subagents", sub1+".jsonl"), 30, 40),
		c.write(filepath.Join(project, main1, "subagents", sub1+".meta.json"), 2, 40),
		c.write(filepath.Join(project, main1, "tool-results", "big.txt"), 500, 40),
		c.sessions[0].RawPath, c.sessions[1].RawPath,
	}
	// What belongs to the project never goes.
	c.write(filepath.Join(project, "memory", "MEMORY.md"), 7, 40)
	c.write(filepath.Join(project, "sessions-index.json"), 3, 40)
	c.write(filepath.Join(c.home, "store.db"), 1000, 0)
	c.write(filepath.Join(c.home, "store.db-wal"), 10, 0)
	c.write(filepath.Join(c.home, "raw", "claude-code", "2026", "01", main1+".older.jsonl"), 4, 0)

	r := c.measure()
	require.Len(t, r.Items, 1)
	item := r.Items[0]
	require.ElementsMatch(t, want, filesOf(item))
	require.Equal(t, main1, item.Session)
	require.Equal(t, 2, item.Sessions)
	require.EqualValues(t, 130, item.Free(Agent))
	require.EqualValues(t, 130, item.Free(Copy))
	require.EqualValues(t, 502, item.Free(Extra))
	require.Zero(t, item.Kept)
	require.Empty(t, item.Why)

	claude := r.Profiles[0]
	require.Equal(t, Profile{
		Agent: "claude-code", Name: "default", Configured: true, Removable: true, Sessions: 2,
		AgentBytes: 642, CopyBytes: 130, SyncedBytes: 260, FreeBytes: 260, ExtraBytes: 502,
	}, claude)
	require.EqualValues(t, 1010, r.DatabaseBytes)
	require.EqualValues(t, 4, r.OtherBytes)
	require.EqualValues(t, 642+130+1010+4, r.Used())
}

func TestWhyASessionStays(t *testing.T) {
	transcript := func(c *computer, size int, days float64) {
		c.write(filepath.Join(c.claude, "-work", main1+".jsonl"), size, days)
	}
	for name, tc := range map[string]struct {
		make func(c *computer)
		why  string
		kept int64
	}{
		"never sent": {func(c *computer) {
			c.session(main1, "", 100, 40).PushedHash = ""
			transcript(c, 100, 40)
		}, Unsynced, 200},
		"imported again since it was sent": {func(c *computer) {
			c.session(main1, "", 100, 40).PushedHash = "older"
			transcript(c, 100, 40)
		}, Unsynced, 200},
		"never imported": {func(c *computer) { transcript(c, 100, 40) }, Unsynced, 100},
		"without tokens": {func(c *computer) {
			c.noUsage[main1] = true
			transcript(c, 100, 40)
		}, NoUsage, 100},
		"used today": {func(c *computer) {
			c.session(main1, "", 100, 0)
			transcript(c, 100, 40)
		}, Recent, 200},
		"written to today": {func(c *computer) {
			c.session(main1, "", 100, 40)
			transcript(c, 100, 0.9)
		}, Recent, 200},
		"saved output today": {func(c *computer) {
			c.session(main1, "", 100, 40)
			c.write(filepath.Join(c.claude, "-work", main1, "tool-results", "a.txt"), 5, 0.1)
		}, Recent, 105},
	} {
		t.Run(name, func(t *testing.T) {
			c := newComputer(t)
			tc.make(c)
			item := c.only1()
			require.Empty(t, item.Files)
			require.Equal(t, tc.why, item.Why)
			require.Equal(t, tc.kept, item.Kept)
		})
	}
}

// The transcript grew after the last sync, and prosa's copy is of the version that the
// server has.
func TestOnlyTheChangedFileStays(t *testing.T) {
	c := newComputer(t)
	c.session(main1, "", 100, 40)
	c.write(filepath.Join(c.claude, "-work", main1+".jsonl"), 130, 30)
	c.write(filepath.Join(c.claude, "-work", main1, "tool-results", "a.txt"), 5, 40)
	item := c.only1()
	require.Equal(t, []string{c.sessions[0].RawPath}, filesOf(item))
	require.Equal(t, Unsynced, item.Why)
	require.EqualValues(t, 135, item.Kept, "saved output stays with its session")
}

func TestARecentSubagentKeepsTheWholeSession(t *testing.T) {
	c := newComputer(t)
	c.session(main1, "", 100, 40)
	c.session(sub1, main1, 30, 0)
	item := c.only1()
	require.Empty(t, item.Files)
	require.Equal(t, Recent, item.Why)
	require.EqualValues(t, 130, item.Kept)
}

func TestRecentCodexSubagentBeforeFirstImport(t *testing.T) {
	const root = "33333333-3333-4333-8333-333333333333"
	for _, nested := range []bool{false, true} {
		c := newComputer(t)
		rollout := func(id, parent string, days int) int64 {
			t.Helper()
			body := `{"type":"session_meta","payload":{"id":"` + id + `"`
			if parent != "" {
				body += `,"source":{"subagent":{"thread_spawn":{"parent_thread_id":"` + parent + `"}}}`
			}
			body += "}}\n"
			path := filepath.Join(os.Getenv("HOME"), ".codex", "sessions", "rollout-2026-06-07T10-15-12-"+id+".jsonl")
			require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
			require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
			at := now.AddDate(0, 0, -days)
			require.NoError(t, os.Chtimes(path, at, at))
			return int64(len(body))
		}
		c.session(root, "", rollout(root, "", 40), 40).Agent = "codex"
		parent := root
		if nested {
			// The grandchild sorts before its unimported parent in the walk.
			rollout(main2, root, 30)
			parent = main2
		}
		rollout(main1, parent, 0)
		item := c.only1()
		require.Equal(t, root, item.Session)
		require.Empty(t, item.Files)
		require.Equal(t, Recent, item.Why)
	}
}

func TestSessionsThatLeadToEachOther(t *testing.T) {
	c := newComputer(t)
	c.session(main1, main2, 100, 40)
	c.session(main2, main1, 100, 40)
	r := c.measure()
	var files int
	for _, item := range r.Items {
		files += len(item.Files)
	}
	require.Equal(t, 2, files)
}

func TestTheFilesOfOtherAgentsAreOnlyMeasured(t *testing.T) {
	c := newComputer(t)
	db := c.write(filepath.Join(filepath.Dir(filepath.Dir(c.claude)), ".cursor", "chats", "w", main1, "store.db"), 900, 40)
	s := c.session(main1, "", 100, 40)
	s.Agent = "cursor"
	r := c.measure()
	require.Len(t, r.Items, 1)
	require.Equal(t, []string{s.RawPath}, filesOf(r.Items[0]), "prosa's own copy still can go")
	at := r.Profiles[2]
	require.Equal(t, "cursor", at.Agent)
	require.False(t, at.Removable)
	require.EqualValues(t, 900, at.AgentBytes)
	require.EqualValues(t, 100, at.SyncedBytes)
	require.FileExists(t, db)
}

func TestTwoProfilesWithTheSameFolder(t *testing.T) {
	c := newComputer(t)
	base := filepath.Dir(c.claude)
	link := base + "-link"
	require.NoError(t, os.Symlink(base, link))
	c.profiles.Set("claude-code", profiles.Profile{Name: "again", Path: base})
	c.profiles.Set("claude-code", profiles.Profile{Name: "link", Path: link})
	c.session(main1, "", 100, 40)
	c.write(filepath.Join(c.claude, "-work", main1+".jsonl"), 100, 40)
	r := c.measure()
	require.Len(t, r.Items, 1, "a file is there once")
	require.EqualValues(t, 100, r.Totals().AgentBytes)
}

func TestLinksAreNotFiles(t *testing.T) {
	c := newComputer(t)
	c.session(main1, "", 100, 40)
	away := c.write(filepath.Join(filepath.Dir(c.home), "elsewhere.jsonl"), 100, 40)
	require.NoError(t, os.MkdirAll(filepath.Join(c.claude, "-work"), 0o700))
	require.NoError(t, os.Symlink(away, filepath.Join(c.claude, "-work", main1+".jsonl")))
	require.Equal(t, []string{c.sessions[0].RawPath}, filesOf(c.only1()))
}

// The session was imported from a profile that has another name by now, and one profile is
// gone for good.
func TestCopiesOfProfilesThatAreGone(t *testing.T) {
	c := newComputer(t)
	c.session(main1, "", 100, 40).Profile = "old-name"
	c.write(filepath.Join(c.claude, "-work", main1+".jsonl"), 100, 40)
	c.session(main2, "", 50, 40).Profile = "gone"
	r := c.measure()
	require.Len(t, r.Items, 2)
	require.Equal(t, "default", r.Items[0].Profile)
	require.Len(t, r.Items[0].Files, 2)
	require.Equal(t, "gone", r.Items[1].Profile)
	require.Equal(t, 2, r.Items[1].Number)
	require.False(t, r.Profiles[1].Configured)
	require.EqualValues(t, 50, r.Profiles[1].FreeBytes)
}

func TestOneProfile(t *testing.T) {
	c := newComputer(t)
	work := filepath.Join(filepath.Dir(c.home), "claude-work")
	c.profiles.Set("claude-code", profiles.Profile{Name: "work", Path: work})
	c.session(main1, "", 100, 40)
	c.write(filepath.Join(c.claude, "-work", main1+".jsonl"), 100, 40)
	c.session(main2, "", 50, 40).Profile = "work"
	c.write(filepath.Join(work, "projects", "-work", main2+".jsonl"), 50, 40)
	c.only = "work"
	r := c.measure()
	require.Len(t, r.Items, 1)
	require.Equal(t, main2, r.Items[0].Session)
	require.EqualValues(t, 100, r.Used())
}

func TestAPrunedCopyIsNotCounted(t *testing.T) {
	c := newComputer(t)
	s := c.session(main1, "", 100, 40)
	require.NoError(t, os.Remove(s.RawPath))
	s.Pruned = true
	c.write(filepath.Join(c.claude, "-work", main1+".jsonl"), 100, 40)
	item := c.only1()
	require.Zero(t, item.Free(Copy))
	require.EqualValues(t, 100, item.Free(Agent))
}

// blind is an importer that cannot tell where the sessions are.
type blind struct{ *claudecode.Importer }

func (blind) Walk(context.Context, string) ([]string, error) { return nil, errors.New("no access") }

// Without the transcripts, that of a subagent would look like a file that is only beside one.
func TestAFolderThatCannotBeReadIsOnlyMeasured(t *testing.T) {
	c := newComputer(t)
	c.session(main1, "", 100, 40)
	c.write(filepath.Join(c.claude, "-work", main1+".jsonl"), 100, 40)
	c.write(filepath.Join(c.claude, "-work", main1, "subagents", sub1+".jsonl"), 30, 40)
	c.write(filepath.Join(c.claude, "-work", main1, "tool-results", "a.txt"), 5, 40)
	r, err := Measure(t.Context(), Input{
		Importers: []importer.Importer{blind{claudecode.New()}}, Sessions: c.sessions, Home: c.home, Now: now,
	})
	require.NoError(t, err)
	require.NotEmpty(t, r.Problems)
	require.EqualValues(t, 135, r.Profiles[0].AgentBytes)
	require.Len(t, r.Items, 1)
	require.Equal(t, []string{c.sessions[0].RawPath}, filesOf(r.Items[0]), "only prosa's own copy can go")
}

func TestATranscriptInAnUnknownFormStays(t *testing.T) {
	c := newComputer(t)
	c.session(main1, "", 100, 40)
	c.write(filepath.Join(c.claude, "-work", main1+".jsonl"), 100, 40)
	c.write(filepath.Join(c.claude, "-work", main1, "subagents", "helper-1.jsonl"), 30, 40)
	require.Zero(t, c.only1().Free(Extra))
}

func TestASubagentGoesByASessionThatIsNotKnownYet(t *testing.T) {
	c := newComputer(t)
	c.session(sub1, main1, 30, 40)
	c.write(filepath.Join(c.claude, "-work", main1, "subagents", sub1+".jsonl"), 30, 40)
	c.write(filepath.Join(c.claude, "-work", main1+".jsonl"), 100, 0.1)
	item := c.only1()
	require.Equal(t, sub1, item.Session, "the one that has a name")
	require.Empty(t, item.Files, "the session is in use")
}

func TestPlanKeepsOnlyWhatCanGo(t *testing.T) {
	c := newComputer(t)
	t.Setenv("PROSA_HOME", c.home)
	_, err := LoadPlan()
	require.True(t, errors.Is(err, os.ErrNotExist))

	c.session(main1, "", 100, 40)
	c.session(main2, "", 500, 0)
	r := c.measure()
	require.Len(t, r.Items, 2)
	require.NoError(t, NewPlan(r, "http://server", "scan", "http://panel", now).Save())
	p, err := LoadPlan()
	require.NoError(t, err)
	require.Len(t, p.Items, 1)
	require.Equal(t, r.Items[1], p.Items[0])
	require.Equal(t, 2, p.Items[0].Number, "the server knows it by this number")
}

func TestAdditionsKeepsBothGroupsWhenAnImportJoinsThem(t *testing.T) {
	parent := File{Path: "parent.jsonl", Session: main1}
	child := File{Path: "child.jsonl", Session: sub1}
	chosen := []Item{
		{Number: 1, Session: main1, Files: []File{parent}},
		{Number: 2, Session: sub1, Files: []File{child}},
	}
	current := &Report{Items: []Item{{Session: main1, Files: []File{parent}, Stay: []File{child}}}}
	require.Equal(t, map[int]bool{1: true, 2: true}, current.Additions(chosen))
	current.Items[0].Stay = nil
	require.Empty(t, current.Additions(chosen), "a retry can find fewer files")
}
