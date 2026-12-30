package handlers

import (
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
)

// from pushes a version of the session whose last activity is so many minutes after its start.
func (p *pushed) from(device, body string, minutes int) *prosav1.PushResponse {
	p.Helper()
	req := kindSessionPush("bearer-"+device, "one", "", body)
	started := req.Msg.Session.StartedAt.AsTime()
	req.Msg.Session.LastActivityAt = timestamppb.New(started.Add(time.Duration(minutes)*time.Minute + time.Nanosecond))
	resp, err := p.client.Push(p.Context(), req)
	require.NoError(p, err)
	return resp.Msg
}

func (p *pushed) owner() (device string) {
	p.Helper()
	require.NoError(p, p.pool.QueryRow(p.Context(), `SELECT device_id FROM sessions WHERE id = 'one'`).Scan(&device))
	return device
}

func newPushedByTwo(t *testing.T) *pushed {
	t.Helper()
	p := newPushed(t)
	insertDeviceToken(t, t.Context(), p.pool, "device-b", "bearer-b")
	return p
}

// Device A may have pruned its file, so what device B has from before must not take its place.
func TestAnOlderVersionFromAnotherDeviceReplacesNothing(t *testing.T) {
	p := newPushedByTwo(t)
	p.from("a", "one two three", 3)
	for body, minutes := range map[string]int{
		"one two":                       2, // an earlier part
		"one two, and longer than that": 2, // more bytes, less recent
		"one":                           3, // as recent, fewer bytes
		"ONE TWO THREE":                 3, // neither is later
	} {
		resp := p.from("b", body, minutes)
		require.True(t, resp.Outdated, body)
		require.True(t, resp.Skipped, body)
		p.requireStored("one two three")
		require.Equal(t, "device-a", p.owner())
	}
	require.Empty(t, p.noted())

	same := p.from("b", "one two three", 3)
	require.True(t, same.Skipped)
	require.False(t, same.Outdated)
}

func TestAnOlderVersionInChunksStopsAtTheFirst(t *testing.T) {
	p := newPushedByTwo(t)
	p.from("a", "one two three", 3)
	push := kindSessionPush("bearer-b", "one", "", "one two").Msg
	req := connect.NewRequest(&prosav1.PushChunkRequest{Session: push.Session, RawChunk: push.Raw[:3]})
	req.Header().Set("Authorization", "Bearer bearer-b")
	resp, err := p.client.PushChunk(t.Context(), req)
	require.NoError(t, err)
	require.True(t, resp.Msg.Outdated)
	require.True(t, resp.Msg.Skipped)
	require.False(t, resp.Msg.Accepted)
	p.requireStored("one two three")
}

// Both devices may have gone on from the same start, so the file of the other one stays.
func TestALaterVersionFromAnotherDeviceKeepsTheOneBefore(t *testing.T) {
	p := newPushedByTwo(t)
	p.from("a", "one two", 2)
	require.False(t, p.from("b", "one 2 three", 3).Skipped)
	require.Equal(t, "device-b", p.owner())
	require.Equal(t, "one 2 three", p.raw())
	require.ElementsMatch(t, []string{"one two", "one 2 three"}, p.fake.bodies())
	require.Equal(t, []string{sha256Hex([]byte("one two")) + " 7"}, p.noted())
	var apart bool
	require.NoError(t, p.pool.QueryRow(t.Context(), `SELECT apart FROM storage_copies`).Scan(&apart))
	require.True(t, apart)

	require.True(t, p.from("a", "one two", 2).Outdated)
	require.Equal(t, "device-b", p.owner())
}

func TestADeviceReplacesItsOwnVersionWithAnyOther(t *testing.T) {
	p := newPushedByTwo(t)
	p.from("a", "one two three", 3)
	require.False(t, p.from("a", "one", 1).Skipped)
	require.Equal(t, "one", p.raw())
	require.ElementsMatch(t, []string{"one two three", "one"}, p.fake.bodies(), "the later version stays as an old copy")

	require.False(t, p.from("a", "one 2 three 4", 4).Skipped)
	require.ElementsMatch(t, []string{"one two three", "one 2 three 4"}, p.fake.bodies(), "an earlier one goes")
}

// The device may have removed its own file, so nothing but the server has the start.
func TestAVersionWithoutTheStartKeepsTheOneBefore(t *testing.T) {
	p := newPushedByTwo(t)
	begun := func(minute int, body string) {
		req := kindSessionPush("bearer-a", "one", "", body)
		sess := req.Msg.Session
		sess.StartedAt = timestamppb.New(sess.StartedAt.AsTime().Add(time.Duration(minute) * time.Minute))
		sess.LastActivityAt = timestamppb.New(sess.StartedAt.AsTime().Add(time.Second))
		_, err := p.client.Push(t.Context(), req)
		require.NoError(t, err)
	}
	begun(0, "one two")
	begun(4, "one two three")
	require.Equal(t, []string{"one two three"}, p.fake.bodies(), "it has all of the one before, whatever its times say")
	begun(8, "four, and what came after that")
	require.Equal(t, "four, and what came after that", p.raw())
	require.ElementsMatch(t, []string{"one two three", "four, and what came after that"}, p.fake.bodies())
	begun(8, "five, but from the same moment on")
	require.ElementsMatch(t, []string{"one two three", "four, and what came after that", "five, but from the same moment on"}, p.fake.bodies())
}

// After disk apply, the same device can resume an old backup that lacks the last turn.
func TestPushOfADivergentVersionWithTheSameStart(t *testing.T) {
	for _, agent := range []string{"codex", "claude-code", "gemini"} {
		t.Run(agent, func(t *testing.T) {
			p := newPushed(t)
			for i, body := range []string{"A B", "A C"} {
				req := kindSessionPush("bearer-a", "one", "", body)
				s := req.Msg.Session
				s.Agent = agent
				s.LastActivityAt = timestamppb.New(s.LastActivityAt.AsTime().Add(time.Duration(i) * time.Hour))
				_, err := p.client.Push(t.Context(), req)
				require.NoError(t, err)
			}
			if agent == "gemini" { // its files can be rewritten
				p.requireStored("A C")
				require.Empty(t, p.noted())
				return
			}
			require.Equal(t, "A C", p.raw())
			require.ElementsMatch(t, []string{"A B", "A C"}, p.fake.bodies())
			var apart bool
			require.NoError(t, p.pool.QueryRow(t.Context(), `SELECT apart FROM storage_copies WHERE raw_hash = $1`, sha256Hex([]byte("A B"))).Scan(&apart))
			require.True(t, apart)
		})
	}
}

// A file that cannot be reached now may come back. Only its owner can say that it is lost.
func TestAnOlderVersionWaitsUntilALossIsAccepted(t *testing.T) {
	p := newPushedByTwo(t)
	p.from("a", "one two three", 3)
	exec := func(sql string) {
		_, err := p.pool.Exec(t.Context(), sql)
		require.NoError(t, err)
	}
	trouble := func() {
		exec(`UPDATE sync_state SET last_hash = ''`)
		exec(`INSERT INTO storage_problems(session_id, kind, uri) SELECT id, 'missing', raw_uri FROM sessions`)
	}
	trouble()
	require.True(t, p.from("b", "one two", 2).Outdated)
	require.False(t, p.from("b", "one two three", 3).Skipped, "the same bytes repair it")
	p.requireStored("one two three")

	trouble()
	exec(`UPDATE storage_problems SET accepted_at = NOW()`)
	require.False(t, p.from("b", "one two", 2).Skipped)
	require.Equal(t, "one two", p.raw())
	require.False(t, p.from("a", "one two three", 3).Skipped)
	require.Equal(t, "one two three", p.raw())
}

func TestAnOlderVersionWaitsAlsoWithoutSyncState(t *testing.T) {
	p := newPushedByTwo(t)
	p.from("a", "one two three", 3)
	_, err := p.pool.Exec(t.Context(), `DELETE FROM sync_state`)
	require.NoError(t, err)
	require.True(t, p.from("b", "one two", 2).Outdated)
	require.False(t, p.from("a", "one two three", 3).Skipped)
	p.requireStored("one two three")
}

// A newer CLI on device B sends the same bytes again, and later an older version.
func TestTheSameBytesFromAnotherDeviceDoNotMakeItTheirs(t *testing.T) {
	p := newPushedByTwo(t)
	p.from("a", "one two three", 3)
	again := kindSessionPush("bearer-b", "one", "", "one two three")
	again.Msg.Session.ProjectionVersion = 99
	again.Msg.Session.Profile = "work"
	again.Msg.Session.ProjectPath = "" // the checkout is not on this device
	resp, err := p.client.Push(t.Context(), again)
	require.NoError(t, err)
	require.False(t, resp.Msg.Skipped)
	require.Equal(t, "device-a", p.owner())
	var profile, project string
	var version int
	require.NoError(t, p.pool.QueryRow(t.Context(), `SELECT profile, COALESCE(project_path, ''), projection_version FROM sessions`).Scan(&profile, &project, &version))
	require.Equal(t, "default", profile)
	require.Equal(t, "/work/prosa", project)
	require.Equal(t, 99, version)

	require.True(t, p.from("b", "one", 0).Outdated)
	p.requireStored("one two three")
}

// The later version commits while the older one is being stored.
func TestAnOlderVersionLosesAlsoWhenItComesFirst(t *testing.T) {
	p := newPushedByTwo(t)
	p.from("a", "one", 1)
	p.fake.stored = func() {
		p.fake.stored = nil
		p.from("a", "one two three", 3)
	}
	require.True(t, p.from("b", "one two", 2).Outdated)
	p.requireStored("one two three")
	require.Equal(t, "device-a", p.owner())
}
