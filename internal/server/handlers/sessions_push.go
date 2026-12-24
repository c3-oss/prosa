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
	"github.com/c3-oss/prosa/internal/sessionkind"
	"github.com/c3-oss/prosa/pkg/session"
)

const deviceLastSyncMinInterval = time.Minute

func (h *SessionsHandler) Push(ctx context.Context, req *connect.Request[prosav1.PushRequest]) (*connect.Response[prosav1.PushResponse], error) {
	caller := auth.CallerFrom(ctx)
	deviceID := caller.Device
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

	current, err := h.pushAlreadyCurrent(ctx, caller, sess)
	if err != nil {
		return nil, err
	}
	if current {
		h.touchDeviceLastSync(ctx, deviceID, time.Now().UTC())
		return connect.NewResponse(&prosav1.PushResponse{Skipped: true}), nil
	}
	if err := validateRawBytes(sess, req.Msg.Raw); err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}

	if err := validateRequests(sess, req.Msg.Requests); err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}
	return h.commitPush(ctx, caller, sess, req.Msg.Turns, req.Msg.Tools, req.Msg.Requests, bytes.NewReader(req.Msg.Raw), int64(len(req.Msg.Raw)))
}

func (h *SessionsHandler) PushChunk(ctx context.Context, req *connect.Request[prosav1.PushChunkRequest]) (*connect.Response[prosav1.PushChunkResponse], error) {
	caller := auth.CallerFrom(ctx)
	deviceID := caller.Device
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

	current, err := h.pushAlreadyCurrent(ctx, caller, sess)
	if err != nil {
		return nil, err
	}
	if current {
		_ = os.Remove(tmpPath)
		h.touchDeviceLastSync(ctx, deviceID, time.Now().UTC())
		return connect.NewResponse(&prosav1.PushChunkResponse{Skipped: true}), nil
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
	defer func() { _ = os.Remove(tmpPath) }()

	tmp, err := os.Open(tmpPath)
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
	resp, err := h.commitPush(ctx, caller, sess, req.Msg.Turns, req.Msg.Tools, req.Msg.Requests, tmp, size)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&prosav1.PushChunkResponse{
		Skipped: resp.Msg.Skipped,
		RawUri:  resp.Msg.RawUri,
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

// errNotYours refuses a session that is on the server under someone else, which
// is what a computer that two people use has. The CLI goes on after it.
var errNotYours = connect.NewError(connect.CodeAlreadyExists, errors.New("this session is already here under another person"))

// errElsewhere refuses one of the same person in another organization, so that
// work sent from here never reaches the people there. The CLI goes on after it.
var errElsewhere = connect.NewError(connect.CodeAlreadyExists, errors.New("this session is in another organization, and stays there"))

// pushAlreadyCurrent reports whether the server has this content.
func (h *SessionsHandler) pushAlreadyCurrent(ctx context.Context, caller auth.Caller, sess *prosav1.Session) (bool, error) {
	stored, err := readStored(ctx, h.Pool, caller, sess.Id)
	if err != nil {
		return false, err
	}
	return stored.has(sess), nil
}

// stored is what the server has of a session before a push.
type stored struct {
	hash    string
	version int32
	parent  string
	uri     string
}

func (s stored) has(sess *prosav1.Session) bool {
	return s.hash != "" && s.hash == sess.RawHash && s.version >= sess.ProjectionVersion
}

// readStored returns the zero value for a new session, and an error for one that
// this caller may not replace.
func readStored(ctx context.Context, db querier, caller auth.Caller, id string) (stored, error) {
	var s stored
	var owner, organization string
	err := db.QueryRow(ctx, `
		SELECT s.person_id, s.organization_id, COALESCE(s.parent_session_id, ''), s.raw_uri,
		       COALESCE(ss.last_hash, ''), COALESCE(ss.projection_version, 0)
		FROM sessions s
		LEFT JOIN sync_state ss ON ss.session_id = s.id
		WHERE s.id = $1`, id).Scan(&owner, &organization, &s.parent, &s.uri, &s.hash, &s.version)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return stored{}, nil
	case err != nil:
		return stored{}, connect.NewError(connect.CodeInternal, fmt.Errorf("read what %s replaces: %w", id, err))
	case owner != caller.Person:
		return stored{}, errNotYours
	case organization != caller.Organization:
		return stored{}, errElsewhere
	}
	return s, nil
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

// commitPush stores the transcript as an object of its own, and the metadata that
// names it takes the place of the earlier one in one transaction.
func (h *SessionsHandler) commitPush(ctx context.Context, caller auth.Caller, sess *prosav1.Session, turns []*prosav1.Turn, tools []*prosav1.ToolUsage, requests []*prosav1.RequestUsage, raw io.Reader, rawSize int64) (*connect.Response[prosav1.PushResponse], error) {
	deviceID := caller.Device
	key := rawKey(deviceID, sess.Agent, sess.Id, sess.StartedAt.AsTime().UTC())
	unnamed := key // the object that no row names
	defer func() {
		if unnamed != "" {
			h.removeRaw(ctx, unnamed)
		}
	}()
	uri, err := h.Obj.Put(ctx, key, raw, rawSize)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("upload raw: %w", err))
	}
	sess.RawUri = uri

	// Each query has to see what was committed while this push waited for a lock.
	tx, err := h.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := stillIn(ctx, tx, caller); err != nil {
		return nil, err
	}
	// The sessions of a person are saved one at a time, and not while SetPrivate
	// looks: a subagent must find out that the one above it is Only you.
	if err := lockPerson(ctx, tx, caller.Person); err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, sess.Id); err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	// The previous parent is read before the upsert overwrites it, so a
	// re-parented or de-parented child can prune the orchestrator tag off
	// its former parent (issue #249).
	before, err := readStored(ctx, tx, caller, sess.Id)
	if err != nil {
		return nil, err
	}
	if before.has(sess) {
		_ = tx.Rollback(ctx) // the next query may need its connection
		h.touchDeviceLastSync(ctx, deviceID, time.Now().UTC())
		return connect.NewResponse(&prosav1.PushResponse{Skipped: true}), nil
	}
	oldParent, oldURI := before.parent, before.uri
	if err := lockFamilies(ctx, tx, sess.Id, sess.ParentSessionId, oldParent); err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}

	if err := upsertSession(ctx, tx, caller, sess); err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	if err := inheritPrivate(ctx, tx, sess.Id); err != nil {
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
	if err := reconcileOrchestratorKinds(ctx, tx, sess.Id, sess.ParentSessionId, oldParent); err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	if err := replaceTurns(ctx, tx, sess.Id, turns); err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	if err := recordSync(ctx, tx, sess.Id, sess.RawHash, sess.ProjectionVersion); err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	if oldParent != sess.ParentSessionId {
		if err := touchSync(ctx, tx, caller, oldParent); err != nil {
			return nil, connect.NewError(connect.CodeInternal, err)
		}
	}

	// A server of an earlier version may be writing to the key it has for the session.
	var replaced []string
	if oldURI != "" && strings.TrimSuffix(path.Base(oldURI), path.Ext(oldURI)) != sess.Id {
		replaced = append(replaced, oldURI)
	}
	if err := toRemove(ctx, tx, replaced); err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}

	unnamed = "" // Postgres may commit without the answer coming through
	if err := tx.Commit(ctx); err != nil && !h.isNamed(ctx, sess.Id, uri) {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	Removals{h.Pool, h.Obj}.now(ctx, replaced)
	h.touchDeviceLastSync(ctx, deviceID, time.Now().UTC())
	return connect.NewResponse(&prosav1.PushResponse{Skipped: false, RawUri: uri}), nil
}

// stillIn refuses a device that lost its access while it was sending, also when
// the computer has logged in again since.
func stillIn(ctx context.Context, tx pgx.Tx, caller auth.Caller) error {
	err := auth.Hold(ctx, tx, caller.Organization, caller.Person)
	if err == nil {
		// Whoever revokes the token waits until the session is saved.
		var device string
		err = tx.QueryRow(ctx, `SELECT device_id FROM device_tokens WHERE token_hash = $1 AND device_id = $2 AND revoked_at IS NULL FOR SHARE`,
			caller.Token, caller.Device).Scan(&device)
	}
	switch {
	case errors.Is(err, auth.ErrNoOrganization), errors.Is(err, pgx.ErrNoRows):
		return connect.NewError(connect.CodeUnauthenticated, auth.ErrUnknownToken)
	case err != nil:
		return connect.NewError(connect.CodeInternal, err)
	}
	return nil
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

// removeRaw deletes an object that no row names, also when the client is gone.
func (h *SessionsHandler) removeRaw(ctx context.Context, key string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := h.Obj.Remove(ctx, key); err != nil {
		slog.WarnContext(ctx, "push: raw file waits to be removed", "key", key, "err", err)
		note, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		if err := toRemove(note, h.Pool, []string{"s3://" + h.Obj.Bucket + "/" + key}); err != nil {
			slog.WarnContext(ctx, "push: raw file stays behind", "key", key, "err", err)
		}
	}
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

// rawKey makes a new S3 key for a session's raw transcript, one that no other
// push has.
//
//	<device-id>/<agent>/<YYYY>/<MM>/<id>/<random>.<ext>
//
// The extension is derived from the agent name; falls back to .bin for
// unknown agents.
func rawKey(deviceID, agent, sessionID string, started time.Time) string {
	if started.IsZero() {
		started = time.Now().UTC()
	}
	year := fmt.Sprintf("%04d", started.UTC().Year())
	month := fmt.Sprintf("%02d", started.UTC().Month())
	ext := extForAgent(agent)
	return path.Join(deviceID, agent, year, month, sessionID, rand.Text()+ext)
}

func extForAgent(agent string) string {
	switch agent {
	case "claude-code", "codex", "hermes", "grok-build", "opencode":
		return ".jsonl"
	case "gemini":
		return ".json"
	case "cursor", "antigravity":
		return ".db"
	}
	return ".bin"
}

// upsertSession gives a new session to the caller. One that is already there
// keeps its person, its organization and whether it is private.
func upsertSession(ctx context.Context, tx pgx.Tx, caller auth.Caller, s *prosav1.Session) error {
	_, err := tx.Exec(
		ctx, `
		INSERT INTO sessions (
			id, agent, device_id, project_path, project_remote, project_marker,
			started_at, last_activity_at, first_prompt, model,
			raw_uri, raw_hash, raw_size, parent_session_id, profile, request_coverage, projection_version,
			organization_id, person_id, private
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19,
			COALESCE($7 < (SELECT private_before FROM devices WHERE id = $3), FALSE) OR EXISTS (SELECT 1 FROM deleted_sessions WHERE id = $1))
		ON CONFLICT (id) DO UPDATE SET
			agent             = EXCLUDED.agent,
			device_id         = EXCLUDED.device_id,
			project_path      = EXCLUDED.project_path,
			project_remote    = EXCLUDED.project_remote,
			project_marker    = EXCLUDED.project_marker,
			started_at        = EXCLUDED.started_at,
			last_activity_at  = EXCLUDED.last_activity_at,
			first_prompt      = EXCLUDED.first_prompt,
			model             = EXCLUDED.model,
			raw_uri           = EXCLUDED.raw_uri,
			raw_hash          = EXCLUDED.raw_hash,
			raw_size          = EXCLUDED.raw_size,
			parent_session_id = EXCLUDED.parent_session_id,
			profile           = EXCLUDED.profile,
			request_coverage  = EXCLUDED.request_coverage,
			projection_version = EXCLUDED.projection_version
		WHERE sessions.person_id = EXCLUDED.person_id AND sessions.organization_id = EXCLUDED.organization_id
	`,
		s.Id, s.Agent, s.DeviceId,
		nullIfEmpty(s.ProjectPath), nullIfEmpty(s.ProjectRemote), nullIfEmpty(s.ProjectMarker),
		tsToTime(s.StartedAt), tsToTime(s.LastActivityAt),
		nullIfEmpty(s.FirstPrompt), nullIfEmpty(s.Model),
		s.RawUri, s.RawHash, s.RawSize, nullIfEmpty(s.ParentSessionId), session.ProfileOrDefault(s.Profile), s.RequestCoverage, s.ProjectionVersion,
		caller.Organization, caller.Person,
	)
	if err != nil {
		return fmt.Errorf("upsert session %s: %w", s.Id, err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM deleted_sessions WHERE id = $1`, s.Id); err != nil {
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
	for _, k := range kinds {
		if k == sessionkind.KindOrchestrator {
			continue
		}
		if _, err := tx.Exec(
			ctx,
			`INSERT INTO session_kinds(session_id, kind) VALUES ($1, $2)
			 ON CONFLICT (session_id, kind) DO NOTHING`,
			sessionID, pgText(k),
		); err != nil {
			return fmt.Errorf("insert session_kinds(%s,%s): %w", sessionID, k, err)
		}
	}
	return nil
}

// sameOwner is whether a session s and another one o are of the same person in the
// same organization. A session can name any other as its parent.
const sameOwner = `s.person_id = o.person_id AND s.organization_id = o.organization_id`

// startedBy is whether o started s. Only you follows it into every organization of
// the person, unlike what an organization is told of a family.
const startedBy = `o.id = s.parent_session_id AND o.person_id = s.person_id`

// familyOf are the sessions that a query on s picks, and all that they started.
// What a session in another organization started is left out when only here is set.
func familyOf(first string, onlyHere bool) string {
	below := startedBy
	if onlyHere {
		below = sameOwner + ` AND ` + startedBy
	}
	return `WITH RECURSIVE family AS (
		SELECT id, person_id, organization_id FROM sessions s WHERE ` + first + `
		UNION
		SELECT s.id, s.person_id, s.organization_id FROM sessions s JOIN family o ON ` + below + `
	) `
}

// lockPerson is for what changes who sees sessions of a person. A family can be in
// several organizations, so their changes wait, and those before this go first.
func lockPerson(ctx context.Context, tx pgx.Tx, person string) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock_shared(5, organization) FROM (
			SELECT DISTINCT hashtext(organization_id) AS organization FROM organization_people WHERE person_id = $1 ORDER BY organization
		) AS theirs`, person); err != nil {
		return fmt.Errorf("lock organizations: %w", err)
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(4, hashtext($1))`, person); err != nil {
		return fmt.Errorf("lock person: %w", err)
	}
	return nil
}

// inheritPrivate makes a pushed session private when the one that started it is,
// and then those it started.
func inheritPrivate(ctx context.Context, tx pgx.Tx, id string) error {
	above, err := markPrivate(ctx, tx, `UPDATE sessions s SET private = TRUE FROM sessions o
		WHERE s.id = $1 AND `+startedBy+` AND o.private AND NOT s.private`, id)
	if err != nil {
		return fmt.Errorf("inherit private %s: %w", id, err)
	}
	below, err := markPrivate(ctx, tx, familyOf(`id = $1`, false)+`UPDATE sessions s SET private = TRUE FROM family f
		WHERE s.id = f.id AND NOT s.private AND (SELECT private FROM sessions WHERE id = $1)`, id)
	if err != nil {
		return fmt.Errorf("pass on private %s: %w", id, err)
	}
	return bumpAll(ctx, tx, slices.Concat(above, below))
}

// markPrivate runs an update of sessions s, and returns the organization of each.
// What the panel remembers of them is old then, see bumpAll.
func markPrivate(ctx context.Context, tx pgx.Tx, update string, args ...any) ([]string, error) {
	return collect(ctx, tx, pgx.RowTo[string], update+` RETURNING s.organization_id`, args...)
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
			WHERE EXISTS (SELECT 1 FROM sessions s JOIN sessions o ON o.id = s.parent_session_id AND `+sameOwner+` WHERE o.id = $1)
			ON CONFLICT (session_id, kind) DO NOTHING
		`, id, sessionkind.KindOrchestrator); err != nil {
			return fmt.Errorf("ensure orchestrator %s: %w", id, err)
		}
		if _, err := tx.Exec(ctx, `
			DELETE FROM session_kinds
			WHERE session_id = $1 AND kind = $2
			  AND NOT EXISTS (SELECT 1 FROM sessions s JOIN sessions o ON o.id = s.parent_session_id AND `+sameOwner+` WHERE o.id = $1)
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
	rows := make([][]any, 0, len(turns))
	for _, t := range turns {
		kind := t.Kind
		if kind == "" {
			kind = session.KindMessage
		}
		rows = append(rows, []any{
			sessionID,
			pgText(t.Role),
			pgText(t.Content),
			tsToTime(t.Ts),
			pgText(kind),
			nullIfEmpty(t.ToolName),
		})
	}
	if len(rows) == 0 {
		return nil
	}
	if _, err := tx.CopyFrom(
		ctx,
		pgx.Identifier{"turns"},
		[]string{"session_id", "role", "content", "ts", "kind", "tool_name"},
		pgx.CopyFromRows(rows),
	); err != nil {
		return fmt.Errorf("copy turns: %w", err)
	}
	return nil
}

// touchSync dates a session that changed because of another one's push.
func touchSync(ctx context.Context, tx pgx.Tx, caller auth.Caller, sessionID string) error {
	if _, err := tx.Exec(ctx, `UPDATE sync_state SET last_synced_at = $2
		WHERE session_id = (SELECT id FROM sessions WHERE id = $1 AND person_id = $3 AND organization_id = $4)`,
		sessionID, time.Now().UTC(), caller.Person, caller.Organization); err != nil {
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
