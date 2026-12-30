package importerutil

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/c3-oss/prosa/internal/importers/importertest"
	"github.com/c3-oss/prosa/pkg/importer"
	"github.com/c3-oss/prosa/pkg/session"
)

var began = time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)

// source is the history file of one session, one minute for each line.
type source struct {
	t     *testing.T
	agent string
	path  string
	sink  importer.Sink
	start time.Time // when unset, began
}

func newSource(t *testing.T, agent string, sink importer.Sink) source {
	t.Setenv("PROSA_HOME", t.TempDir())
	return source{t: t, agent: agent, path: filepath.Join(t.TempDir(), "s1.jsonl"), sink: sink}
}

func (s source) try(content string, minutes int, overwrite bool) (importer.ImportResult, error) {
	s.t.Helper()
	require.NoError(s.t, os.WriteFile(s.path, []byte(content), 0o600))
	return RunSingleFile(context.Background(), SingleFileConfig{
		Agent: s.agent, Path: s.path, Sink: s.sink, Opts: importer.ImportOptions{Overwrite: overwrite},
		Hash:   HashAndSize,
		PeekID: func(string) (string, error) { return "s1", nil },
		Parse: func(context.Context, string) (session.Session, []session.Turn, []session.ToolUsage, session.UsageState, error) {
			start := s.start
			if start.IsZero() {
				start = began
			}
			return session.Session{StartedAt: start, LastActivityAt: began.Add(time.Duration(minutes) * time.Minute)}, nil, nil, session.UsageStateUnknown, nil
		},
		PreserveRaw: func(src, id string, started time.Time) (string, error) {
			return PreserveRaw(s.agent, id, ".jsonl", started, src)
		},
	})
}

func (s source) imports(content string, minutes int, overwrite bool) importer.ImportResult {
	s.t.Helper()
	res, err := s.try(content, minutes, overwrite)
	require.NoError(s.t, err)
	return res
}

// raws returns what the raw folder holds, by content.
func (s source) raws() []string {
	s.t.Helper()
	files, err := filepath.Glob(filepath.Join(os.Getenv("PROSA_HOME"), "raw", s.agent, "2026", "05", "*"))
	require.NoError(s.t, err)
	var out []string
	for _, f := range files {
		body, err := os.ReadFile(f)
		require.NoError(s.t, err)
		out = append(out, string(body))
	}
	return out
}

func TestAnEarlierVersionReplacesNothing(t *testing.T) {
	sink := importertest.NewSink()
	s := newSource(t, "claude-code", sink)
	s.imports("one two three", 3, false)

	for range 2 { // the second time without reading the file again
		res := s.imports("one", 1, false)
		require.True(t, res.Skipped)
		require.Equal(t, importer.SkipReasonEarlier, res.SkipReason)
	}
	require.Equal(t, []string{"one two three"}, s.raws())
	require.EqualValues(t, len("one two three"), sink.Sessions["s1"].RawSize)

	require.False(t, s.imports("one two three four", 4, false).Skipped)
	require.Equal(t, []string{"one two three four"}, s.raws())
}

// The file of the agent was removed while the session was still open, so the agent began a
// new one with what came next.
func TestAFileWithoutTheStartReplacesNothing(t *testing.T) {
	sink := importertest.NewSink()
	s := newSource(t, "claude-code", sink)
	s.imports("one two three", 3, false)

	later := s
	later.start = began.Add(4 * time.Minute)
	for _, body := range []string{"four", "four and more than there was before"} {
		res := later.imports(body, 9, false)
		require.Equal(t, importer.SkipReasonEarlier, res.SkipReason)
	}
	require.Equal(t, []string{"one two three"}, s.raws())

	// With the start back in front, it goes on.
	require.False(t, s.imports("one two three four", 9, false).Skipped)
	require.Equal(t, []string{"one two three four"}, s.raws())
}

func TestTheSameTimeGoesByTheSize(t *testing.T) {
	s := newSource(t, "cursor", importertest.NewSink())
	s.imports("one two", 1, false)
	require.True(t, s.imports("one", 1, false).Skipped)
	require.False(t, s.imports("one 2 three", 1, false).Skipped)
	require.Equal(t, []string{"one 2 three"}, s.raws())
}

func TestAContinuationIsLaterWhateverItsTime(t *testing.T) {
	s := newSource(t, "codex", importertest.NewSink())
	s.imports("one two", 2, false)
	require.False(t, s.imports("one two three", 1, false).Skipped)
	require.Equal(t, []string{"one two three"}, s.raws())
}

func TestALaterVersionThatLacksTurnsKeepsTheOneBefore(t *testing.T) {
	s := newSource(t, "claude-code", importertest.NewSink())
	s.imports("one two three", 3, false)
	require.False(t, s.imports("one 2 three four", 4, false).Skipped)
	require.ElementsMatch(t, []string{"one two three", "one 2 three four"}, s.raws())
}

func TestOverwriteTakesAnEarlierVersionAndKeepsTheOther(t *testing.T) {
	sink := importertest.NewSink()
	s := newSource(t, "gemini", sink)
	s.imports("one two three", 3, false)
	require.False(t, s.imports("one", 1, true).Skipped)
	require.ElementsMatch(t, []string{"one two three", "one"}, s.raws())
	require.EqualValues(t, len("one"), sink.Sessions["s1"].RawSize)
}

func TestWhatWasLeftOutCanBecomeTheLaterOne(t *testing.T) {
	s := newSource(t, "claude-code", importertest.NewSink())
	s.imports("one two three", 3, false)
	require.True(t, s.imports("one two", 2, false).Skipped)
	s.imports("one", 1, true)
	require.False(t, s.imports("one two", 2, false).Skipped)
}

func TestAnImportThatWasKilledLosesNothing(t *testing.T) {
	sink := importertest.NewSink()
	s := newSource(t, "claude-code", sink)
	s.imports("one two three", 3, false)
	raw := sink.Sessions["s1"].RawPath
	require.NoError(t, os.Rename(raw, raw+".before"))
	require.NoError(t, os.WriteFile(raw, []byte("one 2 three four"), 0o600))

	s.imports("one 2 three four", 4, false)
	require.ElementsMatch(t, []string{"one two three", "one 2 three four"}, s.raws())
}

func TestAnotherProjectionOfTheSameTurnsIsNotEarlier(t *testing.T) {
	t.Setenv("PROSA_HOME", t.TempDir())
	sink := importertest.NewSink()
	save := func(version, minutes int, line string) importer.ImportResult {
		res, err := SaveProjected(context.Background(), sink, Version{Session: session.Session{
			ID: "s1", Agent: "opencode", StartedAt: began, ProjectionVersion: version,
			LastActivityAt: began.Add(time.Duration(minutes) * time.Minute),
		}}, []json.RawMessage{json.RawMessage(line)}, false)
		require.NoError(t, err)
		return res
	}
	save(1, 2, `{"longer":"line"}`)
	require.False(t, save(2, 2, `{"l":"line"}`).Skipped)
	require.True(t, save(2, 2, `{}`).Skipped)
	require.True(t, save(3, 1, `{"longer":"line"}`).Skipped, "a new projection of an earlier version is earlier")
}

type brokenSink struct {
	*importertest.Sink
	broken bool
}

func (s *brokenSink) WriteSession(ctx context.Context, sess session.Session, tools []session.ToolUsage, turns []session.Turn, hash string) error {
	if s.broken {
		return errors.New("disk is full")
	}
	return s.Sink.WriteSession(ctx, sess, tools, turns, hash)
}

func TestAFailedWriteLeavesTheRawFileOfTheRow(t *testing.T) {
	sink := &brokenSink{Sink: importertest.NewSink(), broken: true}
	s := newSource(t, "claude-code", sink)
	_, err := s.try("one", 1, false)
	require.ErrorContains(t, err, "disk is full")
	require.Empty(t, s.raws())

	sink.broken = false
	s.imports("one", 1, false)
	sink.broken = true
	_, err = s.try("one two", 2, false)
	require.ErrorContains(t, err, "disk is full")
	require.Equal(t, []string{"one"}, s.raws())

	sink.broken = false
	s.imports("one two", 2, false)
	require.Equal(t, []string{"one two"}, s.raws())
}

func TestAKnownProjectOutlivesItsFolder(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "worktree")
	remote, marker := "git@example.com:team/app.git", "app"
	stored := session.Session{ProjectPath: &folder, ProjectRemote: &remote, ProjectMarker: &marker}

	sess := session.Session{ProjectPath: &folder}
	keepIdentity(&sess, stored)
	require.Equal(t, &remote, sess.ProjectRemote)
	require.Equal(t, &marker, sess.ProjectMarker)

	require.NoError(t, os.Mkdir(folder, 0o700))
	sess = session.Session{ProjectPath: &folder}
	keepIdentity(&sess, stored)
	require.Nil(t, sess.ProjectRemote)
	require.Nil(t, sess.ProjectMarker)
}
