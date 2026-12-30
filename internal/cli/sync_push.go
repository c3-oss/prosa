package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
	"github.com/c3-oss/prosa/internal/cli/rpc"
	"github.com/c3-oss/prosa/internal/paths"
	"github.com/c3-oss/prosa/internal/store"
	"github.com/c3-oss/prosa/pkg/importer"
	"github.com/c3-oss/prosa/pkg/session"
)

// pusher is the per-run uploader. Construct via loadPusher; nil return
// means no auth.json — push silently no-ops (sync stays local-only).
type pusher struct {
	client            prosav1connect.SessionsServiceClient
	store             *store.Store
	server            string
	remoteUnavailable bool
	remoteReason      string // what the server said, when it answered

	// logger is scoped per pusher so the TTY path can silence reconcile
	// chatter without touching the process-global slog default. nil → slog.Default().
	logger *slog.Logger
}

func (p *pusher) log() *slog.Logger {
	if p.logger != nil {
		return p.logger
	}
	return slog.Default()
}

// loadPusher returns (nil, nil) when no auth file exists (server-less sync).
func loadPusher(s *store.Store) (*pusher, error) {
	a, err := rpc.LoadAuth()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	server := rpc.NormalizeServerURL(a.Server)
	return &pusher{
		client: rpc.Sessions(server, a.Token),
		store:  s,
		server: server,
		logger: slog.Default(),
	}, nil
}

// pushOutcome describes one push attempt. Used to route counts in
// syncCounts (counts.pushImp / Skip / Err).
type pushOutcome int

const (
	pushSkippedNoAuth pushOutcome = iota
	pushImported
	pushAlreadyHashed
	pushFailed
	pushSkippedRemoteUnavailable
	pushSkippedNoUsage
	pushSkippedPruned
	pushSkippedElsewhere // it is on the server under another login
	pushSkippedOutdated
)

const (
	chunkPushThresholdBytes int64 = 32 * 1024 * 1024
	chunkPushChunkBytes           = 8 * 1024 * 1024
	maxPushMessageBytes           = 64 * 1024 * 1024
)

// shouldInlinePush reports whether the session should be pushed immediately
// after import. Synthetic markers (e.g. hermes state.db) are excluded; their
// real sessions surface in the catch-up reconcile phase.
func shouldInlinePush(push *pusher, res importer.ImportResult, importErr error) bool {
	return push != nil && importErr == nil && !res.Skipped && !res.Synthetic
}

// pushSession loads the session from the store and POSTs to Sessions.Push.
// Returns the outcome and the error that drove it (nil on success, even if server skipped).
func (p *pusher) pushSession(ctx context.Context, sessionID string) (pushOutcome, error) {
	if p == nil {
		return pushSkippedNoAuth, nil
	}
	if p.remoteUnavailable {
		return pushSkippedRemoteUnavailable, nil
	}
	sess, err := p.store.GetSession(ctx, sessionID)
	if err != nil {
		return pushFailed, fmt.Errorf("load session: %w", err)
	}
	if sess.PrunedAt != nil {
		// The local raw is gone; the server already holds it.
		return pushSkippedPruned, nil
	}
	turns, err := p.store.GetTurns(ctx, sessionID)
	if err != nil {
		return pushFailed, fmt.Errorf("load turns: %w", err)
	}
	tools, err := p.store.GetSessionTools(ctx, sessionID)
	if err != nil {
		return pushFailed, fmt.Errorf("load tools: %w", err)
	}
	rawPath, err := safeRawPathForPush(sess.Agent, sess.RawPath)
	if err != nil {
		return pushFailed, fmt.Errorf("validate raw path for %s: %w", sessionID, err)
	}
	if shouldChunkPush(sess.RawSize) {
		return p.pushSessionChunked(ctx, sess, turns, tools, rawPath)
	}
	raw, err := os.ReadFile(rawPath)
	if err != nil {
		return pushFailed, fmt.Errorf("read raw %s: %w", rawPath, err)
	}

	req := &prosav1.PushRequest{
		Session:  sessionToProto(sess),
		Turns:    turnsToProto(turns),
		Tools:    toolsToProto(tools),
		Raw:      raw,
		Requests: requestsToProto(sess.Requests),
	}
	resp, err := p.client.Push(ctx, connect.NewRequest(req))
	if err != nil {
		if isRemoteUnavailable(err) {
			p.markRemoteUnavailable(err)
			return pushSkippedRemoteUnavailable, nil
		}
		if connect.CodeOf(err) == connect.CodeAlreadyExists {
			return pushSkippedElsewhere, nil
		}
		if connect.CodeOf(err) == connect.CodeResourceExhausted {
			return p.pushSessionChunked(ctx, sess, turns, tools, rawPath)
		}
		return pushFailed, fmt.Errorf("push rpc: %w", err)
	}
	if resp.Msg.Outdated {
		return p.outdated(ctx, sess), nil
	}
	p.recordPushed(ctx, sess.ID, sess.RawHash, resp.Msg.RawUri)
	if resp.Msg.Skipped {
		return pushAlreadyHashed, nil
	}
	return pushImported, nil
}

// recordPushed persists the server-confirmed push state. Best effort: the
// upload already happened, and the reconcile backfill self-heals a missed
// record on the next sync.
func (p *pusher) recordPushed(ctx context.Context, sessionID, rawHash, rawURI string) {
	if err := p.store.RecordPushed(ctx, sessionID, rawHash, rawURI); err != nil {
		p.log().WarnContext(ctx, "record pushed state", "session", sessionID, "err", err)
	}
}

// outdated notes that the server has another version, so that nothing counts this one as
// safe to prune.
func (p *pusher) outdated(ctx context.Context, sess session.Session) pushOutcome {
	if err := p.store.ForgetPushed(ctx, sess.ID, sess.RawHash); err != nil {
		p.log().WarnContext(ctx, "forget pushed state", "session", sess.ID, "err", err)
	}
	return pushSkippedOutdated
}

func shouldChunkPush(rawSize int64) bool {
	return rawSize > chunkPushThresholdBytes
}

func (p *pusher) pushSessionChunked(ctx context.Context, sess session.Session, turns []session.Turn, tools []session.ToolUsage, rawPath string) (pushOutcome, error) {
	f, err := os.Open(rawPath)
	if err != nil {
		return pushFailed, fmt.Errorf("read raw %s: %w", rawPath, err)
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return pushFailed, fmt.Errorf("stat raw %s: %w", rawPath, err)
	}
	if info.Size() != sess.RawSize {
		return pushFailed, fmt.Errorf("raw size mismatch before push for %s: file has %d bytes, session records %d", sess.ID, info.Size(), sess.RawSize)
	}

	sessProto := sessionToProto(sess)
	turnsProto := turnsToProto(turns)
	toolsProto := toolsToProto(tools)
	requestsProto := requestsToProto(sess.Requests)
	if sess.RawSize == 0 {
		req := &prosav1.PushChunkRequest{
			Session:  sessProto,
			Turns:    turnsProto,
			Tools:    toolsProto,
			Requests: requestsProto,
			Final:    true,
		}
		if err := validatePushChunkSize(req); err != nil {
			return pushFailed, err
		}
		resp, err := p.client.PushChunk(ctx, connect.NewRequest(req))
		if err != nil {
			return p.pushChunkError(err)
		}
		if resp.Msg.Outdated {
			return p.outdated(ctx, sess), nil
		}
		p.recordPushed(ctx, sess.ID, sess.RawHash, resp.Msg.RawUri)
		if resp.Msg.Skipped {
			return pushAlreadyHashed, nil
		}
		return pushImported, nil
	}

	buf := make([]byte, chunkPushChunkBytes)
	var offset int64
	var lastRawURI string
	chunkIndex := 0
	for offset < sess.RawSize {
		remaining := sess.RawSize - offset
		readBuf := buf
		if remaining < int64(len(readBuf)) {
			readBuf = readBuf[:remaining]
		}
		n, readErr := f.Read(readBuf)
		if n == 0 {
			if readErr == nil {
				return pushFailed, fmt.Errorf("read raw %s: zero-byte read before offset %d", rawPath, offset)
			}
			return pushFailed, fmt.Errorf("read raw %s: %w", rawPath, readErr)
		}
		chunk := make([]byte, n)
		copy(chunk, readBuf[:n])
		final := offset+int64(n) == sess.RawSize
		req := &prosav1.PushChunkRequest{
			Session:  sessProto,
			Offset:   offset,
			RawChunk: chunk,
			Final:    final,
		}
		if final {
			req.Turns = turnsProto
			req.Tools = toolsProto
			req.Requests = requestsProto
		}
		if err := validatePushChunkSize(req); err != nil {
			return pushFailed, err
		}
		resp, err := p.client.PushChunk(ctx, connect.NewRequest(req))
		if err != nil {
			return p.pushChunkError(fmt.Errorf("send raw chunk %d at offset %d: %w", chunkIndex, offset, err))
		}
		if resp.Msg.Outdated {
			return p.outdated(ctx, sess), nil
		}
		lastRawURI = resp.Msg.RawUri
		if resp.Msg.Skipped {
			p.recordPushed(ctx, sess.ID, sess.RawHash, resp.Msg.RawUri)
			return pushAlreadyHashed, nil
		}
		offset += int64(n)
		chunkIndex++
		if readErr != nil {
			if !errors.Is(readErr, io.EOF) {
				return pushFailed, fmt.Errorf("read raw %s: %w", rawPath, readErr)
			}
			if !final {
				return pushFailed, fmt.Errorf("read raw %s: unexpected EOF before offset %d", rawPath, offset)
			}
			break
		}
		if final {
			p.recordPushed(ctx, sess.ID, sess.RawHash, resp.Msg.RawUri)
			return pushImported, nil
		}
	}
	p.recordPushed(ctx, sess.ID, sess.RawHash, lastRawURI)
	return pushImported, nil
}

func validatePushChunkSize(req *prosav1.PushChunkRequest) error {
	if size := proto.Size(req); size > maxPushMessageBytes {
		return fmt.Errorf("push session %s: final projection payload is %d bytes, exceeding the %d-byte server limit", req.GetSession().GetId(), size, maxPushMessageBytes)
	}
	return nil
}

func (p *pusher) pushChunkError(err error) (pushOutcome, error) {
	if isRemoteUnavailable(err) {
		p.markRemoteUnavailable(err)
		return pushSkippedRemoteUnavailable, nil
	}
	if connect.CodeOf(err) == connect.CodeAlreadyExists {
		return pushSkippedElsewhere, nil
	}
	return pushFailed, fmt.Errorf("push chunk rpc: %w", err)
}

func safeRawPathForPush(agent, rawPath string) (string, error) {
	if strings.TrimSpace(agent) == "" {
		return "", errors.New("session agent is empty")
	}
	if strings.TrimSpace(rawPath) == "" {
		return "", errors.New("session raw_path is empty")
	}

	root, err := paths.RawRoot(agent)
	if err != nil {
		return "", fmt.Errorf("resolve raw root: %w", err)
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return "", fmt.Errorf("resolve raw root %s: %w", root, err)
	}
	rawPath, err = filepath.EvalSymlinks(rawPath)
	if err != nil {
		return "", fmt.Errorf("resolve raw path %s: %w", rawPath, err)
	}

	root = filepath.Clean(root)
	rawPath = filepath.Clean(rawPath)
	rel, err := filepath.Rel(root, rawPath)
	if err != nil {
		return "", fmt.Errorf("compare raw path %s to root %s: %w", rawPath, root, err)
	}
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("raw path %s resolves outside raw root %s", rawPath, root)
	}
	return rawPath, nil
}

// isRemoteUnavailable classifies errors that mean "the server cannot
// be reached at all" — the signal that flips the pusher's circuit
// breaker so the remaining import doesn't pay one connect timeout per
// session. Transport-level failures (dial timeout, refused, DNS) reach
// us as net errors wrapped by connect; those and the explicit
// Unavailable/DeadlineExceeded codes all mean the same thing here.
func isRemoteUnavailable(err error) bool {
	if err == nil {
		return false
	}
	switch connect.CodeOf(err) {
	case connect.CodeUnavailable, connect.CodeDeadlineExceeded:
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr)
}

// markRemoteUnavailable keeps the reason when it came from the server itself,
// for example that the disk with the raw files is full.
func (p *pusher) markRemoteUnavailable(err error) {
	if p == nil || p.remoteUnavailable {
		return
	}
	p.remoteUnavailable = true
	var said *connect.Error
	if connect.IsWireError(err) && errors.As(err, &said) {
		p.remoteReason = said.Message()
	}
}

func sessionToProto(s session.Session) *prosav1.Session {
	out := &prosav1.Session{
		Id:                s.ID,
		Agent:             s.Agent,
		DeviceId:          s.DeviceID,
		Profile:           session.ProfileOrDefault(s.Profile),
		StartedAt:         timestamppb.New(s.StartedAt),
		LastActivityAt:    timestamppb.New(s.LastActivityAt),
		RawHash:           s.RawHash,
		RawSize:           s.RawSize,
		ProjectionVersion: int32(s.ProjectionVersion),
		RequestCoverage:   s.RequestCoverage,
	}
	if s.ProjectPath != nil {
		out.ProjectPath = wireText(*s.ProjectPath)
	}
	if s.ProjectRemote != nil {
		out.ProjectRemote = wireText(*s.ProjectRemote)
	}
	if s.ProjectMarker != nil {
		out.ProjectMarker = wireText(*s.ProjectMarker)
	}
	if s.FirstPrompt != nil {
		out.FirstPrompt = wireText(*s.FirstPrompt)
	}
	if s.Model != nil {
		out.Model = wireText(*s.Model)
	}
	if s.ParentSessionID != nil {
		out.ParentSessionId = *s.ParentSessionID
	}
	out.Kinds = s.Kinds
	if s.Usage != nil {
		out.Usage = &prosav1.TokenUsage{
			TotalTokens:         s.Usage.TotalTokens,
			InputTokens:         s.Usage.InputTokens,
			OutputTokens:        s.Usage.OutputTokens,
			CachedTokens:        s.Usage.CachedTokens,
			CacheReadTokens:     s.Usage.CacheReadTokens,
			CacheCreationTokens: s.Usage.CacheCreationTokens,
		}
	}
	return out
}

func requestsToProto(requests []session.RequestUsage) []*prosav1.RequestUsage {
	out := make([]*prosav1.RequestUsage, 0, len(requests))
	for _, request := range requests {
		u := request.Usage
		r := &prosav1.RequestUsage{
			Id:    wireText(request.ID),
			Model: wireText(request.Model),
			Usage: &prosav1.TokenUsage{
				TotalTokens:         u.TotalTokens,
				InputTokens:         u.InputTokens,
				OutputTokens:        u.OutputTokens,
				CachedTokens:        u.CachedTokens,
				CacheReadTokens:     u.CacheReadTokens,
				CacheCreationTokens: u.CacheCreationTokens,
			},
			PromptTokens:           request.PromptTokens,
			Provider:               optionalWireText(request.Provider),
			ServiceTier:            optionalWireText(request.ServiceTier),
			Speed:                  optionalWireText(request.Speed),
			InferenceGeo:           optionalWireText(request.InferenceGeo),
			CacheCreation_5MTokens: request.CacheCreation5mTokens,
			CacheCreation_1HTokens: request.CacheCreation1hTokens,
		}
		if request.Timestamp != nil {
			r.Timestamp = timestamppb.New(*request.Timestamp)
		}
		out = append(out, r)
	}
	return out
}

func optionalWireText(s *string) *string {
	if s == nil {
		return nil
	}
	out := wireText(*s)
	return &out
}

func turnsToProto(turns []session.Turn) []*prosav1.Turn {
	out := make([]*prosav1.Turn, 0, len(turns))
	for _, t := range turns {
		kind := t.Kind
		if kind == "" {
			kind = session.KindMessage
		}
		out = append(out, &prosav1.Turn{
			Role:     wireText(t.Role),
			Content:  wireText(t.Content),
			Ts:       timestamppb.New(t.Timestamp),
			Kind:     wireText(kind),
			ToolName: wireText(t.ToolName),
		})
	}
	return out
}

func toolsToProto(tools []session.ToolUsage) []*prosav1.ToolUsage {
	out := make([]*prosav1.ToolUsage, 0, len(tools))
	for _, t := range tools {
		out = append(out, &prosav1.ToolUsage{Name: wireText(t.Name), Count: int32(t.Count)})
	}
	return out
}

func wireText(s string) string {
	return strings.ReplaceAll(s, "\x00", " ")
}

// pushCountsAsSkipped reports outcomes that did not send a new raw.
// The interactive spinner and the JSON status share this set so a new
// skip reason cannot be counted as a send in only one of them.
func pushCountsAsSkipped(outcome pushOutcome) bool {
	switch outcome {
	case pushAlreadyHashed, pushSkippedNoUsage, pushSkippedRemoteUnavailable, pushSkippedPruned, pushSkippedElsewhere, pushSkippedOutdated:
		return true
	default:
		return false
	}
}

func logPush(sessionID string, outcome pushOutcome, err error) {
	switch outcome {
	case pushImported:
		slog.Info("pushed", "session", sessionID, "status", "done")
	case pushAlreadyHashed:
		slog.Info("pushed", "session", sessionID, "status", "skipped")
	case pushSkippedNoUsage:
		slog.Info("pushed", "session", sessionID, "status", "skipped", "reason", "no_usage")
	case pushSkippedPruned:
		slog.Info("pushed", "session", sessionID, "status", "skipped", "reason", "pruned")
	case pushSkippedElsewhere:
		slog.Info("pushed", "session", sessionID, "status", "skipped", "reason", "another_login")
	case pushSkippedOutdated:
		slog.Info("pushed", "session", sessionID, "status", "skipped", "reason", "outdated")
	case pushFailed:
		slog.Warn("push failed", "session", sessionID, "err", err)
	}
}
