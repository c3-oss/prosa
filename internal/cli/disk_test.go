package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
	"github.com/c3-oss/prosa/internal/cli/rpc"
	"github.com/c3-oss/prosa/internal/disk"
	"github.com/c3-oss/prosa/internal/paths"
	"github.com/c3-oss/prosa/internal/store"
	"github.com/c3-oss/prosa/pkg/session"
)

const (
	diskMain  = "11111111-1111-4111-8111-111111111111"
	diskOther = "22222222-2222-4222-8222-222222222222"
	diskSub   = "agent-0123456789abcdef0"
)

// diskServer is a server that has the sessions in holds and keeps one scan.
type diskServer struct {
	prosav1connect.UnimplementedDiskServiceHandler
	prosav1connect.UnimplementedSessionsServiceHandler
	holds   map[string]string // what the list says
	damaged map[string]bool   // what the server finds when it reads the file
	scan    *prosav1.DiskScan
	results map[int32]*prosav1.DiskResult
	reports int
	onBegin func()
}

func (s *diskServer) CreateDiskScan(_ context.Context, req *connect.Request[prosav1.CreateDiskScanRequest]) (*connect.Response[prosav1.CreateDiskScanResponse], error) {
	s.scan = proto.Clone(req.Msg.Scan).(*prosav1.DiskScan)
	s.scan.Id, s.scan.Parts = "scan-1", []string{"agent", "copy"}
	return connect.NewResponse(&prosav1.CreateDiskScanResponse{Id: "scan-1", Url: "http://panel.test/devices/dev/disk"}), nil
}

func (s *diskServer) GetDiskScan(context.Context, *connect.Request[prosav1.GetDiskScanRequest]) (*connect.Response[prosav1.GetDiskScanResponse], error) {
	return connect.NewResponse(&prosav1.GetDiskScanResponse{Scan: s.scan}), nil
}

func (s *diskServer) ReportDiskScan(_ context.Context, req *connect.Request[prosav1.ReportDiskScanRequest]) (*connect.Response[prosav1.ReportDiskScanResponse], error) {
	s.reports++
	if s.onBegin != nil && s.reports == 1 {
		s.onBegin()
	}
	if s.scan.ConfirmedAt == nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("this disk scan is not confirmed"))
	}
	if !proto.Equal(s.scan.ConfirmedAt, req.Msg.ConfirmedAt) {
		return nil, connect.NewError(connect.CodeAborted, errors.New("confirmed again"))
	}
	for _, r := range req.Msg.Results {
		s.results[r.Number] = r
		for _, i := range s.scan.Items {
			if i.Number == r.Number {
				i.Outcome = r.Outcome
			}
		}
	}
	if req.Msg.Finished {
		s.scan.FinishedAt = timestamppb.Now()
	}
	return connect.NewResponse(&prosav1.ReportDiskScanResponse{}), nil
}

func (s *diskServer) Manifest(context.Context, *connect.Request[prosav1.ManifestRequest]) (*connect.Response[prosav1.ManifestResponse], error) {
	out := &prosav1.ManifestResponse{}
	for id, hash := range s.holds {
		out.Entries = append(out.Entries, &prosav1.ManifestEntry{Id: id, RawHash: hash, ProjectionVersion: session.ProjectionVersion})
	}
	return connect.NewResponse(out), nil
}

func (s *diskServer) Get(context.Context, *connect.Request[prosav1.GetRequest]) (*connect.Response[prosav1.GetResponse], error) {
	return nil, connect.NewError(connect.CodeNotFound, errors.New("no such session"))
}

func (s *diskServer) ConfirmRaw(_ context.Context, req *connect.Request[prosav1.ConfirmRawRequest]) (*connect.Response[prosav1.ConfirmRawResponse], error) {
	return connect.NewResponse(&prosav1.ConfirmRawResponse{Held: s.holds[req.Msg.Id] == req.Msg.RawHash && !s.damaged[req.Msg.Id]}), nil
}

type diskFixture struct {
	t       *testing.T
	server  *diskServer
	store   *store.Store
	project string // a project folder of Claude Code
}

// newDiskFixture is a computer that is logged in and has nothing on it.
func newDiskFixture(t *testing.T) *diskFixture {
	t.Helper()
	freshComputer(t)
	server := &diskServer{holds: map[string]string{}, damaged: map[string]bool{}, results: map[int32]*prosav1.DiskResult{}}
	mux := http.NewServeMux()
	mux.Handle(prosav1connect.NewDiskServiceHandler(server))
	mux.Handle(prosav1connect.NewSessionsServiceHandler(server))
	web := httptest.NewServer(mux)
	t.Cleanup(web.Close)
	require.NoError(t, rpc.SaveAuth(rpc.AuthFile{Server: web.URL, DeviceID: "dev", Token: "token"}))

	path, err := paths.StorePath()
	require.NoError(t, err)
	s, err := store.Open(t.Context(), path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	require.NoError(t, s.UpsertDevice(t.Context(), store.Device{ID: "dev", Hostname: "h", MachineID: "m", FriendlyName: "h", FingerprintedAt: time.Now()}))
	home, err := filepath.EvalSymlinks(os.Getenv("HOME"))
	require.NoError(t, err)
	return &diskFixture{t: t, server: server, store: s, project: filepath.Join(home, ".claude", "projects", "-work")}
}

func (f *diskFixture) write(path, body string) string {
	f.t.Helper()
	require.NoError(f.t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(f.t, os.WriteFile(path, []byte(body), 0o600))
	old := time.Now().Add(-40 * 24 * time.Hour)
	require.NoError(f.t, os.Chtimes(path, old, old))
	return path
}

// session is an old one that was imported and sent. It returns the file of Claude Code and
// prosa's copy of it.
func (f *diskFixture) session(id, parent string) (own, raw string) {
	f.t.Helper()
	body := `{"sessionId":"` + id + `"}` + "\n"
	own = filepath.Join(f.project, id+".jsonl")
	if parent != "" {
		own = filepath.Join(f.project, parent, "subagents", id+".jsonl")
	}
	f.write(own, body)
	root, err := paths.RawRoot("claude-code")
	require.NoError(f.t, err)
	raw = f.write(filepath.Join(root, "2026", "01", id+".jsonl"), body)
	sum := sha256.Sum256([]byte(body))
	hash := hex.EncodeToString(sum[:])
	old := time.Now().Add(-40 * 24 * time.Hour)
	sess := session.Session{
		ID: id, Agent: "claude-code", DeviceID: "dev", StartedAt: old, LastActivityAt: old,
		RawPath: raw, RawHash: hash, RawSize: int64(len(body)), Usage: &session.TokenUsage{TotalTokens: 1},
	}
	if parent != "" {
		sess.ParentSessionID = &parent
	}
	require.NoError(f.t, f.store.UpsertSession(f.t.Context(), sess, nil))
	require.NoError(f.t, f.store.RecordSync(f.t.Context(), id, hash))
	require.NoError(f.t, f.store.RecordPushed(f.t.Context(), id, hash, ""))
	f.server.holds[id] = hash
	return own, raw
}

func (f *diskFixture) run(args ...string) (string, string, error) {
	f.t.Helper()
	diskYesFlag, diskDryRunFlag = false, false
	return executeProfilesCommandForTest(f.t, append([]string{"disk"}, args...)...)
}

// confirm chooses every session, as the owner does in the panel.
func (f *diskFixture) confirm(parts ...string) {
	f.t.Helper()
	_, _, err := f.run("scan")
	require.NoError(f.t, err)
	for _, i := range f.server.scan.Items {
		i.Chosen = i.AgentBytes+i.CopyBytes+i.ExtraBytes > 0
	}
	if len(parts) > 0 {
		f.server.scan.Parts = parts
	}
	f.server.scan.ConfirmedAt = timestamppb.Now()
}

func (f *diskFixture) outcomes() (out []string) {
	for _, i := range f.server.scan.Items {
		out = append(out, i.Outcome)
	}
	return out
}

func TestDiskShowsEveryProfile(t *testing.T) {
	f := newDiskFixture(t)
	f.session(diskMain, "")
	out, notes, err := f.run()
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(out), "\n")
	require.Equal(t, "AGENT\tPROFILE\tSESSIONS\tAGENT FILES\tPROSA FILES\tON SERVER\tCAN GO", lines[0])
	require.Equal(t, "claude-code\tdefault\t1\t53 B\t53 B\t106 B\t106 B", lines[1])
	require.True(t, strings.HasPrefix(lines[2], "prosa\t(database)\t-\t-\t"), lines[2])
	require.True(t, strings.HasPrefix(lines[len(lines)-1], "total\t\t1\t53 B\t"))
	require.Contains(t, notes, "prosa disk scan")
	require.Nil(t, f.server.scan, "nothing was sent")
}

func TestDiskJSON(t *testing.T) {
	f := newDiskFixture(t)
	f.session(diskMain, "")
	f.write(filepath.Join(f.project, diskMain, "tool-results", "a.txt"), "output")
	out, _, err := f.run("--json", "--profile", "default", "--agent", "claude-code")
	require.NoError(t, err)
	require.Equal(t, `{"type":"profile","agent":"claude-code","profile":"default","sessions":1,"agent_bytes":59,"copy_bytes":53,"synced_bytes":106,"removable_bytes":106,"only_here_bytes":6}
{"type":"summary","sessions":1,"used_bytes":112,"agent_bytes":59,"copy_bytes":53,"database_bytes":0,"other_bytes":0,"synced_bytes":106,"removable_bytes":106,"only_here_bytes":6}
`, out)

	out, _, err = f.run("scan", "--json", "--profile", "default")
	require.NoError(t, err)
	require.Equal(t, `{"id":"scan-1","url":"http://panel.test/devices/dev/disk","sessions":1,"used_bytes":112,"synced_bytes":106,"removable_bytes":106,"only_here_bytes":6}`+"\n", out)

	f.confirm()
	out, _, err = f.run("apply", "--json", "--yes")
	require.NoError(t, err)
	require.Equal(t, `{"type":"session","session_id":"`+diskMain+`","agent":"claude-code","profile":"default","status":"removed","reclaimed_bytes":106}
{"type":"summary","removed":1,"skipped":0,"errors":0,"reclaimed_bytes":106,"dry_run":false}
`, out)
}

func TestDiskRefusesWhatItWouldIgnore(t *testing.T) {
	f := newDiskFixture(t)
	for _, args := range [][]string{
		{"--last", "7d"},
		{"--project", "prosa"},
		{"--remote"},
		{"scan", "--device", "laptop"},
		{"apply", "--agent", "codex"},
		{"apply", "--profile", "work"},
	} {
		_, _, err := f.run(args...)
		require.ErrorContains(t, err, "does not accept", strings.Join(args, " "))
	}
	_, _, err := f.run("--profile", "nope")
	require.ErrorContains(t, err, "no profile is called")
}

func TestDiskWorksWithoutAServer(t *testing.T) {
	f := newDiskFixture(t)
	f.session(diskMain, "")
	require.NoError(t, rpc.DeleteAuth())
	_, _, err := f.run()
	require.NoError(t, err)
	for _, sub := range []string{"scan", "apply"} {
		_, _, err = f.run(sub)
		require.ErrorContains(t, err, "prosa login")
	}
}

// The server learns the sizes. Which file is where stays on the computer.
func TestTheScanHasNoPaths(t *testing.T) {
	f := newDiskFixture(t)
	f.session(diskMain, "")
	out, _, err := f.run("scan")
	require.NoError(t, err)
	require.Equal(t, "http://panel.test/devices/dev/disk\n", out)
	sent, err := json.Marshal(f.server.scan)
	require.NoError(t, err)
	require.NotContains(t, string(sent), "projects")
	require.NotContains(t, string(sent), os.Getenv("HOME"))

	plan, err := disk.LoadPlan()
	require.NoError(t, err)
	require.Equal(t, "scan-1", plan.ScanID)
	path, err := paths.DiskScanPath()
	require.NoError(t, err)
	info, err := os.Stat(path)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}

func TestApplyRemovesWhatWasConfirmed(t *testing.T) {
	f := newDiskFixture(t)
	own, raw := f.session(diskMain, "")
	subOwn, subRaw := f.session(diskSub, diskMain)
	saved := f.write(filepath.Join(f.project, diskMain, "tool-results", "a.txt"), "output")
	memory := f.write(filepath.Join(f.project, "memory", "MEMORY.md"), "remember")
	f.confirm()

	list, _, err := f.run("apply", "--dry-run")
	require.NoError(t, err)
	require.Contains(t, list, own)
	require.NotContains(t, list, saved)
	require.FileExists(t, own)
	require.Zero(t, f.server.reports, "a dry run begins nothing")

	_, notes, err := f.run("apply", "--yes")
	require.NoError(t, err)
	require.Contains(t, notes, "removed 1 sessions")
	for _, gone := range []string{own, raw, subOwn, subRaw} {
		require.NoFileExists(t, gone)
	}
	require.FileExists(t, saved, "the server does not have it, and it was not chosen")
	require.FileExists(t, memory)
	require.Equal(t, []string{"removed"}, f.outcomes())
	require.NotNil(t, f.server.scan.FinishedAt)
	sess, err := f.store.GetSession(t.Context(), diskMain)
	require.NoError(t, err)
	require.NotNil(t, sess.PrunedAt)

	_, notes, err = f.run("apply", "--yes")
	require.NoError(t, err)
	require.Contains(t, notes, "done already")
}

func TestApplyRemovesTheFoldersThatItEmpties(t *testing.T) {
	f := newDiskFixture(t)
	f.session(diskMain, "")
	f.session(diskSub, diskMain)
	f.write(filepath.Join(f.project, diskMain, "tool-results", "a.txt"), "output")
	f.confirm("agent", "copy", "extra")
	_, _, err := f.run("apply", "--yes")
	require.NoError(t, err)
	require.NoDirExists(t, f.project)
	require.DirExists(t, filepath.Dir(f.project), "the folder that the profile points at stays")
}

func TestApplyKeepsPartsThatWereNotChosen(t *testing.T) {
	f := newDiskFixture(t)
	own, raw := f.session(diskMain, "")
	f.confirm("agent")
	_, _, err := f.run("apply", "--yes")
	require.NoError(t, err)
	require.NoFileExists(t, own)
	require.FileExists(t, raw)
}

// Whatever happened after the scan, a file only goes when the server holds the same bytes
// and nobody uses it.
func TestDiskScanAndApplyShareThePlanLock(t *testing.T) {
	f := newDiskFixture(t)
	own, raw := f.session(diskMain, "")
	f.confirm()
	unlock, err := disk.LockPlan()
	require.NoError(t, err)
	for _, args := range [][]string{{"scan"}, {"apply", "--yes"}} {
		_, _, err := f.run(args...)
		require.ErrorContains(t, err, "another disk scan or apply")
	}
	unlock()
	require.FileExists(t, own)
	require.FileExists(t, raw)
	_, _, err = f.run("apply", "--yes")
	require.NoError(t, err)
	require.NoFileExists(t, own)
	require.NoFileExists(t, raw)
}

func TestApplyKeepsTheGroupWhenACopyHasDifferentBytes(t *testing.T) {
	for _, parts := range [][]string{{"agent", "copy"}, {"agent"}} {
		f := newDiskFixture(t)
		own, raw := f.session(diskMain, "")
		f.confirm(parts...)
		info, err := os.Stat(raw)
		require.NoError(t, err)
		f.write(raw, strings.Repeat("x", int(info.Size())))
		require.NoError(t, os.Chtimes(raw, info.ModTime(), info.ModTime()))
		_, _, err = f.run("apply", "--yes")
		require.NoError(t, err)
		require.Equal(t, []string{"changed"}, f.outcomes())
		require.Zero(t, f.server.results[1].FreedBytes)
		require.FileExists(t, own)
		require.FileExists(t, raw)
	}
}

func TestApplyKeepsTheParentWhenASubagentArrivesAfterTheScan(t *testing.T) {
	f := newDiskFixture(t)
	own, raw := f.session(diskMain, "")
	f.confirm()
	child := f.write(filepath.Join(f.project, diskMain, "subagents", diskSub+".jsonl"), "{}\n")
	f.add(child)
	_, _, err := f.run("apply", "--yes")
	require.NoError(t, err)
	require.Equal(t, []string{"changed"}, f.outcomes())
	require.Zero(t, f.server.results[1].FreedBytes)
	require.FileExists(t, own)
	require.FileExists(t, raw)
	require.FileExists(t, child)
}

func TestApplySkipsItemsThatFreeNothingWithTheChosenParts(t *testing.T) {
	f := newDiskFixture(t)
	f.session(diskMain, "")
	f.session(diskOther, "")
	empty := f.write(filepath.Join(f.project, diskMain, "tool-results", "a.txt"), "")
	saved := f.write(filepath.Join(f.project, diskOther, "tool-results", "b.txt"), "output")
	f.confirm("extra")
	_, _, err := f.run("apply", "--yes")
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"", "removed"}, f.outcomes())
	require.FileExists(t, empty)
	require.NoFileExists(t, saved)
}

func TestApplyChecksTheTranscriptBeforeRemovingOnlyExtras(t *testing.T) {
	f := newDiskFixture(t)
	own, _ := f.session(diskMain, "")
	body, err := os.ReadFile(own)
	require.NoError(t, err)
	f.write(own, strings.Replace(string(body), "sessionId", "sessionID", 1)) // same size
	saved := f.write(filepath.Join(f.project, diskMain, "tool-results", "a.txt"), "output")
	f.confirm("extra")
	_, _, err = f.run("apply", "--yes")
	require.NoError(t, err)
	require.Equal(t, []string{"changed"}, f.outcomes())
	require.Zero(t, f.server.results[1].FreedBytes)
	require.FileExists(t, saved)
}

func TestApplyChecksTheSubagentsBeforeRemovingOnlyExtras(t *testing.T) {
	f := newDiskFixture(t)
	f.session(diskMain, "")
	f.session(diskSub, diskMain)
	saved := f.write(filepath.Join(f.project, diskMain, "tool-results", "a.txt"), "output")
	f.confirm("extra")
	delete(f.server.holds, diskSub)
	_, _, err := f.run("apply", "--yes")
	require.NoError(t, err)
	require.Equal(t, []string{"not_held"}, f.outcomes())
	require.FileExists(t, saved)
}

func TestApplyKeepsWhatIsNotAsItWas(t *testing.T) {
	for name, tc := range map[string]struct {
		spoil   func(f *diskFixture, own string)
		outcome string
	}{
		"the agent wrote more": {func(f *diskFixture, own string) { f.write(own, "something else") }, "changed"},
		"in use again":         {func(f *diskFixture, own string) { require.NoError(f.t, os.Chtimes(own, time.Now(), time.Now())) }, "recent"},
		"imported again": {func(f *diskFixture, _ string) {
			_, err := f.store.DB().Exec(`UPDATE sessions SET last_activity_at = ?`, time.Now().UTC().Format(time.RFC3339Nano))
			require.NoError(f.t, err)
		}, "recent"},
		"the server lost it":               {func(f *diskFixture, _ string) { delete(f.server.holds, diskMain) }, "not_held"},
		"the server has another version":   {func(f *diskFixture, _ string) { f.server.holds[diskMain] = "other" }, "not_held"},
		"the copy of the server is broken": {func(f *diskFixture, _ string) { f.server.damaged[diskMain] = true }, "not_held"},
		"a link is there now": {func(f *diskFixture, own string) {
			away := f.write(filepath.Join(f.t.TempDir(), "away.jsonl"), "x")
			require.NoError(f.t, os.Remove(own))
			require.NoError(f.t, os.Symlink(away, own))
		}, "changed"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newDiskFixture(t)
			own, _ := f.session(diskMain, "")
			saved := f.write(filepath.Join(f.project, diskMain, "tool-results", "a.txt"), "output")
			f.confirm("agent", "copy", "extra")
			tc.spoil(f, own)
			_, notes, err := f.run("apply", "--yes")
			require.NoError(t, err)
			require.Contains(t, notes, "kept 1")
			_, err = os.Lstat(own)
			require.NoError(t, err)
			require.FileExists(t, saved, "what only this computer has goes last")
			require.Equal(t, []string{tc.outcome}, f.outcomes())
		})
	}
}

// add writes to the end of a file, as an agent does when someone goes on with a session.
func (f *diskFixture) add(path string) {
	f.t.Helper()
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	require.NoError(f.t, err)
	_, err = file.WriteString("{\"more\":1}\n")
	require.NoError(f.t, errors.Join(err, file.Close()))
}

// Someone went on with the session after the scan, and prosa has not seen that yet. All of
// it stays, whatever was chosen.
func TestApplyKeepsAllOfASessionInUse(t *testing.T) {
	for _, parts := range [][]string{{"extra"}, {"copy"}, {"agent", "copy", "extra"}} {
		f := newDiskFixture(t)
		own, raw := f.session(diskMain, "")
		subOwn, subRaw := f.session(diskSub, diskMain)
		saved := f.write(filepath.Join(f.project, diskMain, "tool-results", "a.txt"), "output")
		f.confirm(parts...)
		f.add(own)
		_, _, err := f.run("apply", "--yes")
		require.NoError(t, err)
		for _, stays := range []string{own, raw, subOwn, subRaw, saved} {
			require.FileExists(t, stays, "%v", parts)
		}
		require.Equal(t, []string{"recent"}, f.outcomes())
		require.Zero(t, f.server.results[1].FreedBytes)
	}
}

// prosa does not have the session itself yet, only a subagent of it.
func TestApplyKeepsTheSubagentsOfAnUnknownSessionInUse(t *testing.T) {
	f := newDiskFixture(t)
	sub, subRaw := f.session(diskSub, diskMain)
	own := f.write(filepath.Join(f.project, diskMain+".jsonl"), `{"sessionId":"`+diskMain+`"}`+"\n")
	f.confirm()
	require.Len(t, f.server.scan.Items, 1)
	require.Equal(t, diskSub, f.server.scan.Items[0].SessionId, "the one that the server knows")
	f.add(own)
	_, _, err := f.run("apply", "--yes")
	require.NoError(t, err)
	require.FileExists(t, sub)
	require.FileExists(t, subRaw)
	require.Equal(t, []string{"recent"}, f.outcomes())
}

// The session went on after the scan, was sent, and is idle again. What the owner chose was
// another version.
func TestApplyKeepsALaterVersionOfTheSession(t *testing.T) {
	f := newDiskFixture(t)
	own, raw := f.session(diskMain, "")
	f.confirm("copy")
	body := []byte("a later version\n")
	f.write(raw, string(body))
	sum := sha256.Sum256(body)
	hash := hex.EncodeToString(sum[:])
	_, err := f.store.DB().Exec(`UPDATE sessions SET raw_hash = ?, raw_size = ?`, hash, len(body))
	require.NoError(t, err)
	f.server.holds[diskMain] = hash
	_, _, err = f.run("apply", "--yes")
	require.NoError(t, err)
	require.FileExists(t, own)
	require.FileExists(t, raw)
	require.Equal(t, []string{"changed"}, f.outcomes())
}

func TestApplyNoticesThatTheFolderIsAway(t *testing.T) {
	f := newDiskFixture(t)
	f.session(diskMain, "")
	f.confirm()
	root := filepath.Dir(f.project)
	require.NoError(t, os.Rename(root, root+"-away"))
	_, notes, err := f.run("apply", "--yes")
	require.NoError(t, err)
	require.Contains(t, notes, "is not there anymore")
	require.Equal(t, []string{"changed"}, f.outcomes())
}

// A run was killed after it marked the copy as pruned and before it removed the file.
func TestApplyRemovesACopyThatWasLeftBehind(t *testing.T) {
	f := newDiskFixture(t)
	_, raw := f.session(diskMain, "")
	f.confirm()
	ok, err := f.store.MarkPruned(t.Context(), diskMain, f.server.holds[diskMain])
	require.NoError(t, err)
	require.True(t, ok)
	_, _, err = f.run("apply", "--yes")
	require.NoError(t, err)
	require.NoFileExists(t, raw)
	require.Equal(t, []string{"removed"}, f.outcomes())
}

func TestApplyKeepsSavedOutputThatChanged(t *testing.T) {
	f := newDiskFixture(t)
	f.session(diskMain, "")
	saved := f.write(filepath.Join(f.project, diskMain, "tool-results", "a.txt"), "output")
	f.confirm("extra")
	f.write(saved, "another output")
	_, _, err := f.run("apply", "--yes")
	require.NoError(t, err)
	require.FileExists(t, saved)
	require.Equal(t, []string{"changed"}, f.outcomes())
}

func TestApplyNeedsTheConfirmationOfThisScan(t *testing.T) {
	f := newDiskFixture(t)
	own, _ := f.session(diskMain, "")
	_, _, err := f.run("apply", "--yes")
	require.ErrorContains(t, err, "no scan of this computer yet")

	f.confirm()
	f.server.scan.ConfirmedAt = nil
	_, _, err = f.run("apply", "--yes")
	require.ErrorContains(t, err, "nothing is confirmed yet; choose what to remove at http://panel.test/devices/dev/disk")

	f.confirm()
	f.server.scan.Id = "scan-2"
	_, _, err = f.run("apply", "--yes")
	require.ErrorContains(t, err, "scan` again")

	f.confirm()
	f.server.scan.Items[0].SessionId = diskOther
	_, _, err = f.run("apply", "--yes")
	require.ErrorContains(t, err, "does not fit")

	// The owner takes it back while the question waits for an answer.
	f.confirm()
	f.server.reports, f.server.onBegin = 0, func() { f.server.scan.ConfirmedAt = nil }
	_, _, err = f.run("apply", "--yes")
	require.ErrorContains(t, err, "not confirmed")
	require.FileExists(t, own)

	// Or they choose something else and confirm that.
	f.confirm()
	f.server.reports, f.server.onBegin = 0, func() { f.server.scan.ConfirmedAt = timestamppb.New(time.Now().Add(time.Second)) }
	_, _, err = f.run("apply", "--yes")
	require.ErrorContains(t, err, "the choice was changed in the panel meanwhile")
	require.FileExists(t, own)
}

func TestApplyAsksFirst(t *testing.T) {
	f := newDiskFixture(t)
	own, _ := f.session(diskMain, "")
	f.confirm()
	_, _, err := f.run("apply")
	require.ErrorContains(t, err, "--yes")
	require.FileExists(t, own)

	for answer, want := range map[string]bool{"y\n": true, "YES\n": true, "\n": false, "": false, "n\n": false, "yep\n": false} {
		got, err := askYes(strings.NewReader(answer), &bytes.Buffer{}, "Remove?")
		require.NoError(t, err)
		require.Equal(t, want, got, "%q", answer)
	}
}

func TestApplySaysWhatIsAboutToGo(t *testing.T) {
	var out bytes.Buffer
	describeChoice(&out, []disk.Item{{Agent: "claude-code", Files: []disk.File{
		{Part: disk.Agent, Size: 2048}, {Part: disk.Copy, Size: 1024}, {Part: disk.Extra, Size: 1024},
	}}}, []string{"agent", "extra", "copy"})
	require.Contains(t, out.String(), "1 sessions, 4.0 KiB")
	require.Contains(t, out.String(), "claude-code can no longer resume")
	require.Contains(t, out.String(), "gone for good")
	require.Contains(t, out.String(), "still open in claude-code, close it first")
}

// The connection breaks after the first session. The next run goes on from there.
func TestApplyGoesOnAfterAnInterruption(t *testing.T) {
	f := newDiskFixture(t)
	own1, _ := f.session(diskMain, "")
	own2, _ := f.session(diskOther, "")
	f.confirm()
	real, calls := confirmHeld, 0
	t.Cleanup(func() { confirmHeld = real })
	confirmHeld = func(ctx context.Context, c prosav1connect.SessionsServiceClient, p store.PruneCandidate) error {
		if calls++; calls == 2 {
			return unanswered{"the server could not read its copy, so this one stays", connect.NewError(connect.CodeUnavailable, errors.New("gone away"))}
		}
		return real(ctx, c, p)
	}
	_, _, err := f.run("apply", "--yes")
	require.ErrorContains(t, err, "run `prosa disk apply` again")
	require.NoFileExists(t, own1)
	require.FileExists(t, own2)
	require.Nil(t, f.server.scan.FinishedAt)
	require.Equal(t, []string{"removed", ""}, f.outcomes())

	_, _, err = f.run("apply", "--yes")
	require.NoError(t, err)
	require.NoFileExists(t, own2)
	require.Equal(t, []string{"removed", "removed"}, f.outcomes())
	require.NotNil(t, f.server.scan.FinishedAt)
}

// A file that went in a run that could not tell the server counts as freed in the next.
func TestAFileThatIsGoneAlreadyCounts(t *testing.T) {
	f := newDiskFixture(t)
	own, _ := f.session(diskMain, "")
	f.confirm()
	require.NoError(t, os.Remove(own))
	_, _, err := f.run("apply", "--yes")
	require.NoError(t, err)
	require.EqualValues(t, 106, f.server.results[1].FreedBytes)
}

func TestAnOlderServerHasNoDiskService(t *testing.T) {
	f := newDiskFixture(t)
	f.session(diskMain, "")
	web := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(web.Close)
	require.NoError(t, rpc.SaveAuth(rpc.AuthFile{Server: web.URL, DeviceID: "dev", Token: "token"}))
	_, _, err := f.run("scan")
	require.ErrorContains(t, err, "older than this prosa")
}
