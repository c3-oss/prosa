package handlers

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/server/auth"
	"github.com/c3-oss/prosa/internal/server/rawstore"
	"github.com/c3-oss/prosa/internal/sessionkind"
	"github.com/c3-oss/prosa/pkg/session"
)

const deviceLastSyncMinInterval = time.Minute

func (h *SessionsHandler) Push(ctx context.Context, req *connect.Request[prosav1.PushRequest]) (*connect.Response[prosav1.PushResponse], error) {
	deviceID, ok := auth.DeviceFromContext(ctx)
	if !ok {
		return nil, connect.NewError(connect.CodeUnauthenticated, errors.New("missing device context"))
	}
	sess, err := validatePushSession(req.Msg.Session)
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}

	// Force the device_id to the authenticated caller; clients can't
	// impersonate another device by setting a different value on the
	// wire.
	sess.DeviceId = deviceID

	// Sessions with no token usage signal (e.g. cursor by design or
	// pre-token_count codex transcripts) intentionally arrive with
	// sess.Usage == nil. The client already classified them as
	// admissible (UsageStateUnknown); the server stores the row and
	// `replaceSessionUsage` below correctly omits a session_usage entry.
	// No early-return here.

	found, err := h.compare(ctx, h.Pool, sess)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	if found != wanted {
		h.touchDeviceLastSync(ctx, deviceID, time.Now().UTC())
		return connect.NewResponse(&prosav1.PushResponse{Skipped: true, Outdated: found == outdated}), nil
	}
	if err := validateRawBytes(sess, req.Msg.Raw); err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}

	if err := validateRequests(sess, req.Msg.Requests); err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}
	return h.commitPush(ctx, deviceID, sess, req.Msg.Turns, req.Msg.Tools, req.Msg.Requests, bytes.NewReader(req.Msg.Raw), int64(len(req.Msg.Raw)))
}

func (h *SessionsHandler) PushChunk(ctx context.Context, req *connect.Request[prosav1.PushChunkRequest]) (*connect.Response[prosav1.PushChunkResponse], error) {
	deviceID, ok := auth.DeviceFromContext(ctx)
	if !ok {
		return nil, connect.NewError(connect.CodeUnauthenticated, errors.New("missing device context"))
	}
	sess, err := validatePushSession(req.Msg.Session)
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}
	sess.DeviceId = deviceID
	if req.Msg.Offset < 0 {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("push chunk offset must be non-negative"))
	}
	if req.Msg.Offset > sess.RawSize {
		return nil, connect.NewError(connect.CodeInvalidArgument,
			fmt.Errorf("push chunk offset %d exceeds raw size %d", req.Msg.Offset, sess.RawSize))
	}
	if req.Msg.Offset+int64(len(req.Msg.RawChunk)) > sess.RawSize {
		return nil, connect.NewError(connect.CodeInvalidArgument,
			fmt.Errorf("push chunk ending at %d exceeds raw size %d", req.Msg.Offset+int64(len(req.Msg.RawChunk)), sess.RawSize))
	}
	if !req.Msg.Final && len(req.Msg.RawChunk) == 0 {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("push chunk raw_chunk is empty"))
	}

	// Serialize all chunks for this exact upload (device + session + hash)
	// so a retried stream racing the original can't interleave writes into
	// the shared temp file; distinct uploads use distinct keys and stay
	// concurrent. The temp lives in the process-global TempDir, so the lock
	// is package-global too.
	tmpPath := pushChunkTempPath(deviceID, sess)
	unlock := pushChunkLocks.lock(tmpPath)
	defer unlock()

	// Opportunistically reap staging files from uploads that were abandoned
	// mid-stream (client crashed before the final chunk). Runs once per
	// upload, when the first chunk arrives.
	if req.Msg.Offset == 0 {
		sweepStalePushChunks(os.TempDir(), time.Now())
	}

	found, err := h.compare(ctx, h.Pool, sess)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	if found != wanted {
		_ = os.Remove(tmpPath)
		h.touchDeviceLastSync(ctx, deviceID, time.Now().UTC())
		return connect.NewResponse(&prosav1.PushChunkResponse{Skipped: true, Outdated: found == outdated}), nil
	}

	f, err := openPushChunkTemp(tmpPath, req.Msg.Offset)
	if err != nil {
		return nil, err
	}
	n, writeErr := f.Write(req.Msg.RawChunk)
	closeErr := f.Close()
	if writeErr != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("write raw temp file: %w", writeErr))
	}
	if closeErr != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("close raw temp file: %w", closeErr))
	}
	if n != len(req.Msg.RawChunk) {
		return nil, connect.NewError(connect.CodeInternal, io.ErrShortWrite)
	}

	received := req.Msg.Offset + int64(n)
	if !req.Msg.Final {
		return connect.NewResponse(&prosav1.PushChunkResponse{Accepted: true}), nil
	}
	// Under a name of its own, it stays as it is while another server takes the
	// same upload from the start.
	whole := strings.TrimSuffix(tmpPath, ".part") + "-" + rand.Text() + ".part"
	if err := os.Rename(tmpPath, whole); err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("set the raw temp file aside: %w", err))
	}
	defer func() { _ = os.Remove(whole) }()

	tmp, err := os.Open(whole)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("open raw temp file: %w", err))
	}
	defer func() { _ = tmp.Close() }()

	hasher := sha256.New()
	size, err := io.Copy(hasher, tmp)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("hash raw temp file: %w", err))
	}
	if size != received {
		return nil, connect.NewError(connect.CodeInvalidArgument,
			fmt.Errorf("raw size mismatch for session %s: staged %d bytes, received %d", sess.Id, size, received))
	}
	if err := validateRawIntegrity(sess, size, hex.EncodeToString(hasher.Sum(nil))); err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("rewind raw temp file: %w", err))
	}

	if err := validateRequests(sess, req.Msg.Requests); err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}
	resp, err := h.commitPush(ctx, deviceID, sess, req.Msg.Turns, req.Msg.Tools, req.Msg.Requests, tmp, size)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&prosav1.PushChunkResponse{
		Skipped:  resp.Msg.Skipped,
		RawUri:   resp.Msg.RawUri,
		Outdated: resp.Msg.Outdated,
	}), nil
}

func validatePushSession(sess *prosav1.Session) (*prosav1.Session, error) {
	if sess == nil {
		return nil, missingFields("session")
	}
	if sess.Id == "" || sess.RawHash == "" || sess.Agent == "" {
		return nil, missingFields("session.id", "session.raw_hash", "session.agent")
	}
	if err := validatePushedSessionID(sess.Id); err != nil {
		return nil, err
	}
	if err := validatePushedAgent(sess.Agent); err != nil {
		return nil, err
	}
	for _, branch := range sess.Branches {
		if !session.IsBranch(branch) {
			return nil, errors.New("invalid branch name")
		}
	}
	for i, pr := range sess.PullRequests {
		key := session.PullRequestKey(pr)
		if key == "" {
			return nil, errors.New("expected pull request owner/repo#number")
		}
		sess.PullRequests[i] = key
	}
	if sess.ProjectionVersion == 0 {
		sess.ProjectionVersion = session.LegacyProjectionVersion
	}
	if sess.ProjectionVersion < 0 {
		return nil, errors.New("negative projection version")
	}
	if sess.RequestCoverage == "" {
		sess.RequestCoverage = session.RequestCoverageNone
	}
	switch sess.RequestCoverage {
	case session.RequestCoverageNone, session.RequestCoveragePartial, session.RequestCoverageComplete:
	default:
		return nil, errors.New("invalid request coverage")
	}
	return sess, nil
}

type queries interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// standing is what a push of a session is to the server.
type standing int

const (
	wanted   standing = iota // it brings something
	current                  // the server has all of it
	outdated                 // another device sent a later version
)

// compare tells what a push of sess would bring. A device may replace its own version
// with any other, but that of another device only with a later one: the other device may
// have pruned its file since. The same bytes repair a file, and once the owner has accepted
// that it is lost, any version is better than none.
func (h *SessionsHandler) compare(ctx context.Context, q queries, sess *prosav1.Session) (standing, error) {
	var hash, uri string
	var version int32
	var replaces bool
	err := q.QueryRow(ctx, `SELECT COALESCE(y.last_hash, ''), COALESCE(y.projection_version, 0), s.raw_uri,
			s.device_id = $2 OR s.raw_hash = $3 OR (s.last_activity_at, s.raw_size) < ($4::timestamptz, $5::bigint)
			OR EXISTS (SELECT 1 FROM storage_problems p WHERE p.session_id = s.id AND p.accepted_at IS NOT NULL)
		FROM sessions s LEFT JOIN sync_state y ON y.session_id = s.id WHERE s.id = $1`,
		sess.Id, sess.DeviceId, sess.RawHash, tsToTime(sess.LastActivityAt), sess.RawSize).
		Scan(&hash, &version, &uri, &replaces)
	if errors.Is(err, pgx.ErrNoRows) {
		return wanted, nil
	}
	if err != nil {
		return wanted, fmt.Errorf("read sync_state: %w", err)
	}
	if hash != sess.RawHash {
		if replaces {
			return wanted, nil
		}
		return outdated, nil
	}
	if version < sess.ProjectionVersion {
		return wanted, nil
	}
	held, err := h.Raw.Held(ctx, q)
	if err != nil || !held(uri) {
		return wanted, err
	}
	return current, nil
}

func pushChunkTempPath(deviceID string, sess *prosav1.Session) string {
	sum := sha256.Sum256([]byte(deviceID + "\x00" + sess.Id + "\x00" + sess.RawHash))
	return filepath.Join(os.TempDir(), "prosa-push-"+hex.EncodeToString(sum[:])+".part")
}

// pushChunkStaleAfter bounds how long an in-flight chunked upload may sit
// idle before its staging file is considered abandoned and reaped. No real
// upload takes anywhere near this long, so active uploads are never swept.
const pushChunkStaleAfter = 24 * time.Hour

// sweepStalePushChunks removes staging files from chunked uploads that never
// sent a final chunk (client crashed/aborted) and are older than
// pushChunkStaleAfter, so abandoned partials don't accumulate in TempDir.
// Best-effort: glob/stat/remove errors are ignored.
func sweepStalePushChunks(dir string, now time.Time) {
	matches, err := filepath.Glob(filepath.Join(dir, "prosa-push-*.part"))
	if err != nil {
		return
	}
	for _, p := range matches {
		info, statErr := os.Stat(p)
		if statErr != nil {
			continue
		}
		if now.Sub(info.ModTime()) > pushChunkStaleAfter {
			_ = os.Remove(p)
		}
	}
}

// pushChunkLocks serializes concurrent chunk writes to the same staging file.
var pushChunkLocks = &keyedMutex{}

// keyedMutex hands out a mutex per key and reclaims it once no goroutine
// holds or waits on it, so the map can't grow without bound across the
// server's lifetime.
type keyedMutex struct {
	mu sync.Mutex
	m  map[string]*keyedMutexEntry
}

type keyedMutexEntry struct {
	mu   sync.Mutex
	refs int
}

func (k *keyedMutex) lock(key string) func() {
	k.mu.Lock()
	if k.m == nil {
		k.m = make(map[string]*keyedMutexEntry)
	}
	e := k.m[key]
	if e == nil {
		e = &keyedMutexEntry{}
		k.m[key] = e
	}
	e.refs++
	k.mu.Unlock()

	e.mu.Lock()
	return func() {
		e.mu.Unlock()
		k.mu.Lock()
		e.refs--
		if e.refs == 0 {
			delete(k.m, key)
		}
		k.mu.Unlock()
	}
}

func openPushChunkTemp(tmpPath string, offset int64) (*os.File, error) {
	if offset == 0 {
		f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
		if err != nil {
			return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("create raw temp file: %w", err))
		}
		return f, nil
	}
	info, err := os.Stat(tmpPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("missing previous push chunks at offset %d", offset))
		}
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("stat raw temp file: %w", err))
	}
	if info.Size() != offset {
		return nil, connect.NewError(connect.CodeInvalidArgument,
			fmt.Errorf("push chunk offset mismatch: got %d, staged %d", offset, info.Size()))
	}
	f, err := os.OpenFile(tmpPath, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("open raw temp file: %w", err))
	}
	return f, nil
}

func validateRawBytes(sess *prosav1.Session, raw []byte) error {
	sum := sha256.Sum256(raw)
	return validateRawIntegrity(sess, int64(len(raw)), hex.EncodeToString(sum[:]))
}

func validateRawIntegrity(sess *prosav1.Session, gotSize int64, gotHash string) error {
	if gotSize != sess.RawSize {
		return fmt.Errorf("raw size mismatch for session %s: got %d bytes, want %d", sess.Id, gotSize, sess.RawSize)
	}
	if gotHash != sess.RawHash {
		return fmt.Errorf("raw hash mismatch for session %s: got %s, want %s", sess.Id, gotHash, sess.RawHash)
	}
	return nil
}

// errMoved says that new files go to another place since this one was stored.
var errMoved = errors.New("the place for new files changed during the push")

func (h *SessionsHandler) commitPush(ctx context.Context, deviceID string, sess *prosav1.Session, turns []*prosav1.Turn, tools []*prosav1.ToolUsage, requests []*prosav1.RequestUsage, raw io.ReadSeeker, rawSize int64) (*connect.Response[prosav1.PushResponse], error) {
	for try := 1; ; try++ {
		resp, err := h.tryPush(ctx, deviceID, sess, turns, tools, requests, raw, rawSize)
		if !errors.Is(err, errMoved) || try == 3 {
			return resp, err
		}
		if _, err := raw.Seek(0, io.SeekStart); err != nil {
			return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("rewind the raw file: %w", err))
		}
	}
}

// tryPush stores the transcript as a file of its own, and the metadata that
// names it takes the place of the earlier one in one transaction.
func (h *SessionsHandler) tryPush(ctx context.Context, deviceID string, sess *prosav1.Session, turns []*prosav1.Turn, tools []*prosav1.ToolUsage, requests []*prosav1.RequestUsage, raw io.ReadSeeker, rawSize int64) (*connect.Response[prosav1.PushResponse], error) {
	uri, stored, err := h.Raw.Put(ctx, rawstore.NewKey(deviceID, sess.Agent, sess.Id, sess.StartedAt.AsTime().UTC()), raw, rawSize, sess.RawHash)
	if err != nil {
		return nil, storageError("store the raw file", err)
	}
	unnamed := uri // the file that no row names
	defer func() {
		if unnamed != "" {
			h.removeRaw(ctx, sess.Id, unnamed)
		}
	}()
	sess.RawUri = uri

	// Each query has to see what was committed while this push waited for a lock.
	tx, err := h.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, sess.Id); err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	if found, err := h.compare(ctx, tx, sess); err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	} else if found != wanted {
		_ = tx.Rollback(ctx) // the next query may need its connection
		h.touchDeviceLastSync(ctx, deviceID, time.Now().UTC())
		return connect.NewResponse(&prosav1.PushResponse{Skipped: true, Outdated: found == outdated}), nil
	}

	// Capture the previous parent before the upsert overwrites it, so a
	// re-parented or de-parented child can prune the orchestrator tag off
	// its former parent (issue #249).
	oldParent, old, err := selectReplaced(ctx, tx, sess)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	if err := lockFamilies(ctx, tx, sess.Id, sess.ParentSessionId, oldParent); err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}

	if err := upsertSession(ctx, tx, sess, stored); err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	if err := replaceSessionUsage(ctx, tx, sess.Id, sess.Usage); err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	if err := replaceSessionRequests(ctx, tx, sess.Id, requests); err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	if err := replaceSessionTools(ctx, tx, sess.Id, tools); err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	if err := replaceSessionKinds(ctx, tx, sess.Id, sess.Kinds); err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	if err := replaceSessionRefs(ctx, tx, sess); err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	if err := reconcileOrchestratorKinds(ctx, tx, sess.Id, sess.ParentSessionId, oldParent); err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	if err := replaceTurns(ctx, tx, sess.Id, turns); err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM storage_problems WHERE session_id = $1`, sess.Id); err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	if err := recordSync(ctx, tx, sess.Id, sess.RawHash, sess.ProjectionVersion); err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	if oldParent != sess.ParentSessionId {
		if err := touchSync(ctx, tx, oldParent); err != nil {
			return nil, connect.NewError(connect.CodeInternal, err)
		}
	}

	if still, err := h.Raw.StillCurrent(ctx, tx, uri); err != nil {
		return nil, storageError("store the raw file", err)
	} else if !still {
		return nil, connect.NewError(connect.CodeAborted, errMoved)
	}

	// What another device sent, or what is later, may hold turns that this version lacks,
	// so it stays as an old copy.
	apart := old.hash != sess.RawHash && (old.device != deviceID || old.later)
	if old.uri != "" { // written down with the change, so that it is found whatever comes next
		if err := noteCopy(ctx, tx, sess.Id, old, apart); err != nil {
			return nil, connect.NewError(connect.CodeInternal, err)
		}
	}

	unnamed = "" // Postgres may commit without the answer coming through
	if err := tx.Commit(ctx); err != nil && !h.isNamed(ctx, sess.Id, uri) {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	// A server of an earlier version may be writing to the key it has for the session.
	if !apart && strings.TrimSuffix(path.Base(old.uri), path.Ext(old.uri)) != sess.Id {
		unnamed = old.uri
	}
	h.touchDeviceLastSync(ctx, deviceID, time.Now().UTC())
	return connect.NewResponse(&prosav1.PushResponse{Skipped: false, RawUri: uri}), nil
}

// isNamed reports whether the row of a session is known to name an object, also
// when the client is gone.
func (h *SessionsHandler) isNamed(ctx context.Context, id, uri string) bool {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	var named string
	err := h.Pool.QueryRow(ctx, `SELECT raw_uri FROM sessions WHERE id = $1`, id).Scan(&named)
	return err == nil && named == uri
}

// removeRaw deletes a file that no row names, also when the client is gone.
func (h *SessionsHandler) removeRaw(ctx context.Context, id, uri string) {
	removing, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := h.Raw.Remove(removing, uri); err != nil {
		slog.WarnContext(ctx, "push: raw file stays behind", "uri", uri, "err", err)
		noting, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if _, err := h.Pool.Exec(noting, `INSERT INTO storage_copies(uri, session_id, raw_hash, size) VALUES ($1, $2, '', 0) ON CONFLICT DO NOTHING`, uri, id); err != nil {
			slog.WarnContext(ctx, "push: raw file is not written down", "uri", uri, "err", err)
		}
		return
	}
	forgetting, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if _, err := h.Pool.Exec(forgetting, `DELETE FROM storage_copies WHERE uri = $1`, uri); err != nil {
		slog.WarnContext(ctx, "push: a file that is gone still counts as an old copy", "uri", uri, "err", err)
	}
}

// noteCopy writes down the file that a push replaces. An older note is of what a server of an
// earlier version had under the same key.
func noteCopy(ctx context.Context, tx pgx.Tx, id string, file rawFile, apart bool) error {
	_, err := tx.Exec(ctx, `INSERT INTO storage_copies(uri, session_id, raw_hash, size, apart) VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (uri) DO UPDATE SET raw_hash = EXCLUDED.raw_hash, size = EXCLUDED.size, copied_at = EXCLUDED.copied_at, apart = EXCLUDED.apart`, file.uri, id, file.hash, file.stored, apart)
	if err != nil {
		return fmt.Errorf("note the old copy %s: %w", file.uri, err)
	}
	return nil
}

// touchDeviceLastSync records recent device activity outside the session
// ingestion transaction. The WHERE guard keeps a burst of pushes from the
// same device from repeatedly updating and locking the same devices row.
func (h *SessionsHandler) touchDeviceLastSync(ctx context.Context, deviceID string, now time.Time) {
	touchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	threshold := now.Add(-deviceLastSyncMinInterval)
	if _, err := h.Pool.Exec(
		touchCtx,
		`UPDATE devices
		 SET last_sync = $1
		 WHERE id = $2
		   AND (last_sync IS NULL OR last_sync < $3)`,
		now, deviceID, threshold,
	); err != nil {
		slog.WarnContext(ctx, "push: device last_sync touch failed", "device", deviceID, "err", err)
	}
}

func validatePushedSessionID(id string) error {
	if id == "" {
		return missingFields("session.id")
	}
	if err := session.ValidateID(id); err != nil {
		return fmt.Errorf("invalid session.id: %w", err)
	}
	return nil
}

func validatePushedAgent(agent string) error {
	switch agent {
	case "claude-code", "codex", "cursor", "gemini", "antigravity", "hermes", "grok-build", "opencode":
		return nil
	case "":
		return missingFields("session.agent")
	default:
		return fmt.Errorf("invalid session.agent: %q is not supported", agent)
	}
}

// upsertSession leaves a session with the device that sent its bytes first, and with the
// profile and the project it has there. Another one with the same bytes brings the rest.
func upsertSession(ctx context.Context, tx pgx.Tx, s *prosav1.Session, stored int64) error {
	const theirs = `CASE WHEN sessions.raw_hash = EXCLUDED.raw_hash AND sessions.device_id <> EXCLUDED.device_id THEN sessions.`
	_, err := tx.Exec(
		ctx, `
		INSERT INTO sessions (
			id, agent, device_id, project_path, project_remote, project_marker,
			started_at, last_activity_at, first_prompt, model,
			raw_uri, raw_hash, raw_size, parent_session_id, profile, request_coverage, projection_version, raw_stored
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18)
		ON CONFLICT (id) DO UPDATE SET
			agent             = EXCLUDED.agent,
			device_id         = `+theirs+`device_id ELSE EXCLUDED.device_id END,
			project_path      = `+theirs+`project_path ELSE EXCLUDED.project_path END,
			project_remote    = `+theirs+`project_remote ELSE EXCLUDED.project_remote END,
			project_marker    = `+theirs+`project_marker ELSE EXCLUDED.project_marker END,
			started_at        = EXCLUDED.started_at,
			last_activity_at  = EXCLUDED.last_activity_at,
			first_prompt      = EXCLUDED.first_prompt,
			model             = EXCLUDED.model,
			raw_uri           = EXCLUDED.raw_uri,
			raw_hash          = EXCLUDED.raw_hash,
			raw_size          = EXCLUDED.raw_size,
			parent_session_id = EXCLUDED.parent_session_id,
			profile           = `+theirs+`profile ELSE EXCLUDED.profile END,
			request_coverage  = EXCLUDED.request_coverage,
			projection_version = EXCLUDED.projection_version,
			raw_stored        = EXCLUDED.raw_stored
	`,
		s.Id, s.Agent, s.DeviceId,
		nullIfEmpty(s.ProjectPath), nullIfEmpty(s.ProjectRemote), nullIfEmpty(s.ProjectMarker),
		tsToTime(s.StartedAt), tsToTime(s.LastActivityAt),
		nullIfEmpty(s.FirstPrompt), nullIfEmpty(s.Model),
		s.RawUri, s.RawHash, s.RawSize, nullIfEmpty(s.ParentSessionId), session.ProfileOrDefault(s.Profile), s.RequestCoverage, s.ProjectionVersion, stored,
	)
	if err != nil {
		return fmt.Errorf("upsert session %s: %w", s.Id, err)
	}
	return nil
}

func replaceSessionTools(ctx context.Context, tx pgx.Tx, sessionID string, tools []*prosav1.ToolUsage) error {
	if _, err := tx.Exec(
		ctx,
		`DELETE FROM session_tools WHERE session_id = $1`, sessionID,
	); err != nil {
		return fmt.Errorf("clear session_tools: %w", err)
	}
	for _, t := range tools {
		if _, err := tx.Exec(
			ctx,
			`INSERT INTO session_tools(session_id, name, count) VALUES ($1, $2, $3)`,
			sessionID, pgText(t.Name), t.Count,
		); err != nil {
			return fmt.Errorf("insert session_tools(%s,%s): %w", sessionID, t.Name, err)
		}
	}
	return nil
}

func replaceSessionRefs(ctx context.Context, tx pgx.Tx, sess *prosav1.Session) error {
	if _, err := tx.Exec(ctx, `DELETE FROM session_refs WHERE session_id = $1`, sess.Id); err != nil {
		return fmt.Errorf("clear session_refs: %w", err)
	}
	if len(sess.Branches) == 0 && len(sess.PullRequests) == 0 {
		return nil
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO session_refs(session_id, kind, ref)
		SELECT $1, 'branch', unnest($2::text[])
		UNION ALL
		SELECT $1, 'pr', unnest($3::text[])
		ON CONFLICT DO NOTHING`, sess.Id, sess.Branches, sess.PullRequests); err != nil {
		return fmt.Errorf("insert session_refs: %w", err)
	}
	return nil
}

// replaceSessionKinds writes the client-projected kinds (goal / workflow /
// ralph-loop). The orchestrator kind is intentionally dropped here and
// owned server-side by deriveOrchestratorKinds, since it depends on
// parent/child edges the server resolves itself.
func replaceSessionKinds(ctx context.Context, tx pgx.Tx, sessionID string, kinds []string) error {
	if _, err := tx.Exec(
		ctx,
		`DELETE FROM session_kinds WHERE session_id = $1`, sessionID,
	); err != nil {
		return fmt.Errorf("clear session_kinds: %w", err)
	}
	var known []string
	for _, k := range kinds {
		switch k {
		case sessionkind.KindGoal, sessionkind.KindWorkflow, sessionkind.KindRalphLoop:
			if !slices.Contains(known, k) {
				known = append(known, k)
			}
		}
	}
	if len(known) == 0 {
		return nil
	}
	if _, err := tx.Exec(
		ctx,
		`INSERT INTO session_kinds(session_id, kind) SELECT $1, unnest($2::text[])`,
		sessionID, known,
	); err != nil {
		return fmt.Errorf("insert session_kinds(%s): %w", sessionID, err)
	}
	return nil
}

// rawFile is the file that a session had, and what it takes where it is.
type rawFile struct {
	uri, hash, device string
	stored            int64
	later             bool // than the version that replaces it
}

// selectReplaced returns the parent and the object that the row of a session
// names, or nothing when the session is new. Read inside the push tx before the
// upsert.
func selectReplaced(ctx context.Context, tx pgx.Tx, sess *prosav1.Session) (parent string, old rawFile, err error) {
	err = tx.QueryRow(ctx, `SELECT COALESCE(parent_session_id, ''), raw_uri, raw_hash, device_id, COALESCE(raw_stored, raw_size),
			(last_activity_at, raw_size) > ($2::timestamptz, $3::bigint)
		FROM sessions WHERE id = $1`, sess.Id, tsToTime(sess.LastActivityAt), sess.RawSize).
		Scan(&parent, &old.uri, &old.hash, &old.device, &old.stored, &old.later)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", rawFile{}, fmt.Errorf("read what %s replaces: %w", sess.Id, err)
	}
	return parent, old, nil
}

// lockFamilies keeps other pushes from changing who the children of these
// sessions are until this one commits. All take the locks in one order, so that
// none wait for each other.
func lockFamilies(ctx context.Context, tx pgx.Tx, ids ...string) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(1, family) FROM (
			SELECT DISTINCT hashtext(id) AS family FROM unnest($1::text[]) AS id WHERE id <> '' ORDER BY family
		) AS families`, ids); err != nil {
		return fmt.Errorf("lock families: %w", err)
	}
	return nil
}

// reconcileOrchestratorKinds brings the edge-dependent orchestrator tag in
// line for every candidate id: a session is an orchestrator iff it
// currently has at least one child. Ensure the tag when it does (and the
// row exists — so a child arriving before its parent never trips the
// foreign key), prune it when it does not. Passing the session, its new
// parent, and its previous parent makes re-parenting and de-parenting
// order-independent and free of stale tags (issue #249). Empty / duplicate
// ids are skipped.
func reconcileOrchestratorKinds(ctx context.Context, tx pgx.Tx, ids ...string) error {
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		if _, err := tx.Exec(ctx, `
			INSERT INTO session_kinds(session_id, kind)
			SELECT $1, $2
			WHERE EXISTS (SELECT 1 FROM sessions WHERE id = $1)
			  AND EXISTS (SELECT 1 FROM sessions WHERE parent_session_id = $1)
			ON CONFLICT (session_id, kind) DO NOTHING
		`, id, sessionkind.KindOrchestrator); err != nil {
			return fmt.Errorf("ensure orchestrator %s: %w", id, err)
		}
		if _, err := tx.Exec(ctx, `
			DELETE FROM session_kinds
			WHERE session_id = $1 AND kind = $2
			  AND NOT EXISTS (SELECT 1 FROM sessions WHERE parent_session_id = $1)
		`, id, sessionkind.KindOrchestrator); err != nil {
			return fmt.Errorf("prune orchestrator %s: %w", id, err)
		}
	}
	return nil
}

func replaceSessionUsage(ctx context.Context, tx pgx.Tx, sessionID string, usage *prosav1.TokenUsage) error {
	if usage == nil {
		if _, err := tx.Exec(ctx, `DELETE FROM session_usage WHERE session_id = $1`, sessionID); err != nil {
			return fmt.Errorf("clear session_usage: %w", err)
		}
		return nil
	}
	_, err := tx.Exec(
		ctx, `
		INSERT INTO session_usage (
			session_id, total_tokens, input_tokens, output_tokens,
			cached_tokens, cache_read_tokens, cache_creation_tokens
		) VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (session_id) DO UPDATE SET
			total_tokens          = EXCLUDED.total_tokens,
			input_tokens          = EXCLUDED.input_tokens,
			output_tokens         = EXCLUDED.output_tokens,
			cached_tokens         = EXCLUDED.cached_tokens,
			cache_read_tokens     = EXCLUDED.cache_read_tokens,
			cache_creation_tokens = EXCLUDED.cache_creation_tokens
	`, sessionID,
		usage.TotalTokens, usage.InputTokens, usage.OutputTokens,
		usage.CachedTokens, usage.CacheReadTokens, usage.CacheCreationTokens,
	)
	if err != nil {
		return fmt.Errorf("upsert session_usage: %w", err)
	}
	return nil
}

func replaceTurns(ctx context.Context, tx pgx.Tx, sessionID string, turns []*prosav1.Turn) error {
	if _, err := tx.Exec(
		ctx,
		`DELETE FROM turns WHERE session_id = $1`, sessionID,
	); err != nil {
		return fmt.Errorf("clear turns: %w", err)
	}
	if len(turns) == 0 {
		return nil
	}
	if _, err := tx.CopyFrom(
		ctx,
		pgx.Identifier{"turns"},
		[]string{"session_id", "role", "content", "ts", "kind", "tool_name"},
		turnCopySource(ctx, sessionID, turns),
	); err != nil {
		return fmt.Errorf("copy turns: %w", err)
	}
	return nil
}

// turnCopySource projects one row at a time while pgx fills its COPY buffer.
func turnCopySource(ctx context.Context, sessionID string, turns []*prosav1.Turn) pgx.CopyFromSource {
	return pgx.CopyFromSlice(len(turns), func(i int) ([]any, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		t := turns[i]
		if t == nil {
			return nil, fmt.Errorf("turn %d is missing", i)
		}
		kind := t.Kind
		if kind == "" {
			kind = session.KindMessage
		}
		return []any{
			sessionID,
			pgText(t.Role),
			pgText(t.Content),
			tsToTime(t.Ts),
			pgText(kind),
			nullIfEmpty(t.ToolName),
		}, nil
	})
}

// touchSync dates a session that changed because of another one's push.
func touchSync(ctx context.Context, tx pgx.Tx, sessionID string) error {
	if _, err := tx.Exec(ctx, `UPDATE sync_state SET last_synced_at = $2 WHERE session_id = $1`, sessionID, time.Now().UTC()); err != nil {
		return fmt.Errorf("touch sync_state %s: %w", sessionID, err)
	}
	return nil
}

func recordSync(ctx context.Context, tx pgx.Tx, sessionID, hash string, version int32) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO sync_state(session_id, last_hash, last_synced_at, projection_version) VALUES ($1, $2, $3, $4)
		ON CONFLICT (session_id) DO UPDATE SET
			last_hash          = EXCLUDED.last_hash,
			last_synced_at     = EXCLUDED.last_synced_at,
			projection_version = EXCLUDED.projection_version
	`, sessionID, hash, time.Now().UTC(), version)
	if err != nil {
		return fmt.Errorf("record sync_state: %w", err)
	}
	return nil
}
