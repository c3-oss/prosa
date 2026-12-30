package cli

import (
	"bufio"
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/cli/render"
	"github.com/c3-oss/prosa/internal/cli/rpc"
	"github.com/c3-oss/prosa/internal/paths"
	"github.com/c3-oss/prosa/internal/store"
	"github.com/c3-oss/prosa/pkg/session"
)

var (
	showRawFlag        bool
	showRemoteFlag     bool
	showMaxOutputLines int
)

const showContextRadius = 5

func newShowCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "show <session-id>",
		Short: "Print a session's transcript",
		Long: "Renders the session view by default. Use --raw for the original session " +
			"file, --json for a structured dump, --remote to fetch from the server.",
		Args: cobra.ExactArgs(1),
		RunE: runShow,
	}
	cmd.Flags().BoolVar(&showRawFlag, "raw", false,
		"print the original session file, unmodified")
	cmd.Flags().BoolVar(&showRemoteFlag, "remote", false,
		"fetch from the prosa server instead of the local store")
	cmd.Flags().IntVar(&showMaxOutputLines, "max-output-lines", 0,
		"cap lines per turn body (0 = no limit)")
	cmd.Flags().Int64("around", 0,
		"show a turn_id from search and up to five turns on either side")
	return cmd
}

type showPayload struct {
	Session session.Session
	Tools   []session.ToolUsage
	Turns   []session.Turn
}

// showJSON is the single object of `prosa show --json`.
type showJSON struct {
	Session timelineSessionJSON `json:"session"`
	Tools   []showToolJSON      `json:"tools"`
	Turns   []showTurnJSON      `json:"turns"`
}

type showToolJSON struct {
	ToolName string `json:"tool_name"`
	Uses     int    `json:"uses"`
}

type showTurnJSON struct {
	TurnID    int64     `json:"turn_id,omitempty"`
	Role      string    `json:"role"`
	Kind      string    `json:"kind"`
	ToolName  string    `json:"tool_name,omitempty"`
	Timestamp time.Time `json:"timestamp,omitzero"`
	Content   string    `json:"content"`
}

func runShow(cmd *cobra.Command, args []string) error {
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	if showMaxOutputLines < 0 {
		return fmt.Errorf("--max-output-lines must be >= 0")
	}

	id := args[0]
	var around int64
	if cmd.Flags().Changed("around") {
		var err error
		around, err = cmd.Flags().GetInt64("around")
		if err != nil {
			return err
		}
		if around <= 0 {
			return fmt.Errorf("--around needs a positive turn_id from search")
		}
		if showRawFlag {
			return fmt.Errorf("--around cannot be combined with --raw")
		}
	}
	mode := selectShowOutputMode(g.JSON, showRawFlag, showRemoteFlag, IsInteractive(), around)
	if mode == showModeRemoteRaw {
		return copyRemoteRaw(ctx, id, os.Stdout)
	}

	var payload showPayload
	var err error
	if showRemoteFlag {
		payload, err = loadShowRemote(ctx, id, around)
	} else {
		payload, err = loadShowLocal(ctx, id, mode, around)
	}
	if err != nil {
		return err
	}

	switch mode {
	case showModeJSON:
		payload = capShowPayloadLines(payload, showMaxOutputLines)
		return emitShowJSON(os.Stdout, payload)
	case showModePlainWindow:
		payload = capShowPayloadLines(payload, showMaxOutputLines)
		return render.ShowTurnsPlain(os.Stdout, payload.Turns, around)
	case showModeRendered:
		out := bufio.NewWriter(os.Stdout)
		if err := render.ShowSession(out, render.SessionDetail{
			Session:        payload.Session,
			Tools:          payload.Tools,
			Turns:          payload.Turns,
			Around:         around,
			Width:          TerminalWidth(),
			MaxOutputLines: showMaxOutputLines,
			DeviceLabels:   localDeviceLabels(ctx),
		}); err != nil {
			return err
		}
		return out.Flush()
	default:
		// Both --raw and the default piped output stream the original file.
		if payload.Session.PrunedAt != nil {
			return copyPrunedRemoteRaw(ctx, id)
		}
		return copyRaw(payload.Session.RawPath)
	}
}

type showOutputMode int

const (
	showModeJSON showOutputMode = iota
	showModeRemoteRaw
	showModeLocalRaw
	showModeRendered
	showModeLocalPipeRaw
	showModePlainWindow
)

func selectShowOutputMode(jsonMode, raw, remote, interactive bool, around int64) showOutputMode {
	switch {
	case jsonMode:
		return showModeJSON
	case around > 0 && !interactive:
		return showModePlainWindow
	case remote && (raw || !interactive):
		return showModeRemoteRaw
	case raw:
		return showModeLocalRaw
	case interactive:
		return showModeRendered
	default:
		return showModeLocalPipeRaw
	}
}

// localDeviceLabels reads friendly device names from the local store
// for rendering. Best effort: a missing or unreadable store just means
// the raw fingerprint shows instead.
func localDeviceLabels(ctx context.Context) map[string]string {
	storePath, err := paths.StorePath()
	if err != nil {
		return nil
	}
	s, err := store.OpenReadOnly(ctx, storePath)
	if err != nil {
		return nil
	}
	defer func() { _ = s.Close() }()
	labels, _ := s.ListDevicesMap(ctx)
	return labels
}

func loadShowLocal(ctx context.Context, id string, mode showOutputMode, around int64) (showPayload, error) {
	storePath, err := paths.StorePath()
	if err != nil {
		return showPayload{}, err
	}
	s, err := store.OpenReadOnly(ctx, storePath)
	if err != nil {
		return showPayload{}, err
	}
	defer func() { _ = s.Close() }()

	sess, err := s.GetSessionSummary(ctx, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return showPayload{}, fmt.Errorf("session %s not found", id)
		}
		return showPayload{}, err
	}
	if mode == showModeLocalRaw || mode == showModeLocalPipeRaw {
		return showPayload{Session: sess}, nil
	}
	var turns []session.Turn
	if around > 0 {
		turns, err = s.GetTurnsAround(ctx, id, around, showContextRadius)
		if errors.Is(err, sql.ErrNoRows) {
			return showPayload{}, fmt.Errorf("turn %d not found in session %s", around, id)
		}
	} else {
		turns, err = s.GetTurns(ctx, id)
	}
	if err != nil {
		return showPayload{}, err
	}
	tools, err := s.GetSessionTools(ctx, id)
	if err != nil {
		return showPayload{}, err
	}
	return showPayload{Session: sess, Tools: tools, Turns: turns}, nil
}

func loadShowRemote(ctx context.Context, id string, around int64) (showPayload, error) {
	auth, err := rpc.LoadAuth()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return showPayload{}, errors.New("not logged in — run `prosa login --server <URL>` first")
		}
		return showPayload{}, err
	}
	client := rpc.Sessions(auth.Server, auth.Token)
	req := &prosav1.GetRequest{Id: id}
	if around > 0 {
		req.TurnId = around
		req.TurnLimit = 2*showContextRadius + 1
	}
	resp, err := client.Get(ctx, connect.NewRequest(req))
	if err != nil {
		return showPayload{}, fmt.Errorf("show rpc: %s", rpc.ConnectError(err))
	}
	// Older servers ignore turn_id and return the beginning of the transcript.
	if around > 0 && !slices.ContainsFunc(resp.Msg.Turns, func(t *prosav1.Turn) bool { return t.Id == around }) {
		return showPayload{}, fmt.Errorf("server did not return turn %d in session %s, check the server version and rerun search --remote", around, id)
	}
	return showPayload{
		Session: remoteSessionToLocal(resp.Msg.Session),
		Tools:   remoteToolsToLocal(resp.Msg.Tools),
		Turns:   remoteTurnsToLocal(resp.Msg.Turns, around > 0),
	}, nil
}

func emitShowJSON(w io.Writer, p showPayload) error {
	out := showJSON{
		Session: timelineSessionPayload(p.Session),
		Tools:   make([]showToolJSON, len(p.Tools)),
		Turns:   make([]showTurnJSON, len(p.Turns)),
	}
	for i, t := range p.Tools {
		out.Tools[i] = showToolJSON{ToolName: t.Name, Uses: t.Count}
	}
	for i, t := range p.Turns {
		out.Turns[i] = showTurnJSON{
			TurnID: t.ID,
			Role:   t.Role, Kind: cmp.Or(t.Kind, session.KindMessage), ToolName: t.ToolName,
			Timestamp: t.Timestamp, Content: t.Content,
		}
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}

func capShowPayloadLines(p showPayload, max int) showPayload {
	if max <= 0 {
		return p
	}
	p.Turns = append([]session.Turn(nil), p.Turns...)
	for i := range p.Turns {
		p.Turns[i].Content = capLines(p.Turns[i].Content, max)
	}
	return p
}

func capLines(content string, max int) string {
	if max <= 0 {
		return content
	}
	lines := strings.Split(content, "\n")
	if len(lines) <= max {
		return content
	}
	out := make([]string, 0, max+1)
	out = append(out, lines[:max]...)
	out = append(out, "…")
	return strings.Join(out, "\n")
}

func remoteSessionToLocal(in *prosav1.Session) session.Session {
	if in == nil {
		return session.Session{}
	}
	out := session.Session{
		ID:             in.Id,
		Agent:          in.Agent,
		DeviceID:       in.DeviceId,
		StartedAt:      in.StartedAt.AsTime(),
		LastActivityAt: in.LastActivityAt.AsTime(),
		RawPath:        in.RawUri,
		RawHash:        in.RawHash,
		RawSize:        in.RawSize,
	}
	if in.ProjectPath != "" {
		v := in.ProjectPath
		out.ProjectPath = &v
	}
	if in.ProjectRemote != "" {
		v := in.ProjectRemote
		out.ProjectRemote = &v
	}
	if in.ProjectMarker != "" {
		v := in.ProjectMarker
		out.ProjectMarker = &v
	}
	if in.FirstPrompt != "" {
		v := in.FirstPrompt
		out.FirstPrompt = &v
	}
	if in.Model != "" {
		v := in.Model
		out.Model = &v
	}
	if in.ParentSessionId != "" {
		v := in.ParentSessionId
		out.ParentSessionID = &v
	}
	out.Profile = session.ProfileOrDefault(in.Profile)
	out.Branches, out.PullRequests = in.Branches, in.PullRequests
	if len(in.Kinds) > 0 {
		out.Kinds = append([]string(nil), in.Kinds...)
	}
	if in.Usage != nil {
		out.Usage = &session.TokenUsage{
			TotalTokens:         in.Usage.TotalTokens,
			InputTokens:         in.Usage.InputTokens,
			OutputTokens:        in.Usage.OutputTokens,
			CachedTokens:        in.Usage.CachedTokens,
			CacheReadTokens:     in.Usage.CacheReadTokens,
			CacheCreationTokens: in.Usage.CacheCreationTokens,
		}
	}
	return out
}

func remoteTurnsToLocal(in []*prosav1.Turn, withIDs bool) []session.Turn {
	out := make([]session.Turn, len(in))
	for i, t := range in {
		out[i] = session.Turn{
			Role:      t.Role,
			Content:   t.Content,
			Timestamp: t.Ts.AsTime(),
			Kind:      t.Kind,
			ToolName:  t.ToolName,
		}
		if withIDs {
			out[i].ID = t.Id
		}
	}
	return out
}

func remoteToolsToLocal(in []*prosav1.ToolUsage) []session.ToolUsage {
	out := make([]session.ToolUsage, 0, len(in))
	for _, t := range in {
		out = append(out, session.ToolUsage{Name: t.Name, Count: int(t.Count)})
	}
	return out
}

func copyRaw(rawPath string) error {
	f, err := os.Open(rawPath)
	if err != nil {
		return fmt.Errorf("open raw %s: %w", rawPath, err)
	}
	defer f.Close()
	_, err = io.Copy(os.Stdout, f)
	return err
}

type rawGetter interface {
	GetRaw(context.Context, *connect.Request[prosav1.GetRawRequest]) (*connect.Response[prosav1.GetRawResponse], error)
}

const showRemoteRawChunkLimit = 1 << 20

// copyPrunedRemoteRaw streams a pruned session's raw from the server — the
// local copy was deleted by `prosa prune`.
func copyPrunedRemoteRaw(ctx context.Context, id string) error {
	auth, err := rpc.LoadAuth()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("session %s is pruned locally; its raw lives on the server — run `prosa login --server <URL>` first", id)
		}
		return err
	}
	if err := streamRemoteRaw(ctx, rpc.Sessions(auth.Server, auth.Token), id, os.Stdout); err != nil {
		return fmt.Errorf("stream pruned raw: %w", err)
	}
	return nil
}

func copyRemoteRaw(ctx context.Context, id string, w io.Writer) error {
	auth, err := rpc.LoadAuth()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return errors.New("not logged in — run `prosa login --server <URL>` first")
		}
		return err
	}
	return streamRemoteRaw(ctx, rpc.Sessions(auth.Server, auth.Token), id, w)
}

func streamRemoteRaw(ctx context.Context, client rawGetter, id string, w io.Writer) error {
	var offset int64
	for {
		resp, err := client.GetRaw(ctx, connect.NewRequest(&prosav1.GetRawRequest{
			Id:     id,
			Offset: offset,
			Limit:  showRemoteRawChunkLimit,
		}))
		if err != nil {
			return unanswered{"raw rpc", err}
		}
		chunk := resp.Msg.Chunk
		if len(chunk) > 0 {
			if _, err := w.Write(chunk); err != nil {
				return err
			}
			offset += int64(len(chunk))
		}
		if resp.Msg.Eof {
			return nil
		}
		if len(chunk) == 0 {
			return errors.New("raw rpc returned an empty non-EOF chunk")
		}
	}
}
