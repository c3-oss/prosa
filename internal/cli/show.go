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
	"strconv"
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
	showTextFlag       bool
	showTurnsFlag      string
	showMaxOutputLines int
)

const showContextRadius = 5

func newShowCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "show <session-id>",
		Short: "Print a session's transcript",
		Long: "In a terminal, renders the conversation. In a pipe, prints the original session file;\n" +
			"use --text for a transcript that is easy to read there, or --json for its data.\n\n" +
			"The first characters of an id are enough when no other session begins with them. With --remote\n" +
			"that works for sessions that this computer has too.",
		Example: `  prosa show 7c1f0a52                                 read a session
  prosa show 7c1f0a52 --text --max-output-lines 8     the same in a pipe, with long output cut
  prosa show 7c1f0a52 --text --turns 12-20            only a part of it
  prosa show 7c1f0a52 --turns -3                      how it ended
  prosa show 7c1f0a52 --around 87                     a search hit and its neighbors`,
		SuggestFor: []string{"open", "view", "cat", "get", "read", "session"},
		Args:       showArgs,
		RunE:       runShow,
	}
	cmd.Flags().BoolVar(&showRawFlag, "raw", false,
		"print the original session file, unmodified")
	cmd.Flags().BoolVar(&showTextFlag, "text", false,
		"print the transcript as plain text with numbered turns, also in a pipe")
	cmd.Flags().StringVar(&showTurnsFlag, "turns", "",
		"only these turns: 12, 12-20, 12- (to the end) or -5 (the last five)")
	cmd.Flags().BoolVar(&showRemoteFlag, "remote", false,
		"fetch from the prosa server instead of the local store")
	cmd.Flags().IntVar(&showMaxOutputLines, "max-output-lines", 0,
		"cap lines per turn body (0 = no limit); without it, tool output folds in a terminal")
	cmd.Flags().Int64("around", 0,
		"show a turn_id from search and up to five turns on either side")
	return cmd
}

type showPayload struct {
	Session session.Session
	Tools   []session.ToolUsage
	Turns   []session.Turn
	// First is the number of Turns[0] and Total how many turns the session has.
	First, Total int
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
	Turn      int       `json:"turn"`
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
	if cmd.Flags().Changed("turns") && strings.TrimSpace(showTurnsFlag) == "" {
		return errors.New("--turns needs a turn or range, such as 12, 12-20, 12- or -5")
	}
	if showTextFlag && (g.JSON || showRawFlag) {
		return errors.New("--text, --json and --raw are different outputs; use one of them")
	}
	if showTurnsFlag != "" && showRawFlag {
		return errors.New("--raw prints the whole file; use --turns with --text or --json")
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
		if showRawFlag || showTurnsFlag != "" {
			return errors.New("--around cannot be combined with --raw or --turns")
		}
	}
	if showRemoteFlag {
		id = wholeID(ctx, id)
	}
	mode := selectShowOutputMode(g.JSON, showRawFlag, showRemoteFlag, IsInteractive(), around)
	if showTextFlag || showTurnsFlag != "" && (mode == showModeRemoteRaw || mode == showModeLocalPipeRaw) {
		mode = showModeText
	}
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

	id = payload.Session.ID
	if around == 0 {
		if payload, err = selectTurns(payload, showTurnsFlag); err != nil {
			return err
		}
	}
	detail := render.SessionDetail{
		Session:        payload.Session,
		Tools:          payload.Tools,
		Turns:          payload.Turns,
		FirstTurn:      payload.First,
		Around:         around,
		TurnCount:      payload.Total,
		Width:          TerminalWidth(),
		MaxOutputLines: showMaxOutputLines,
		FoldOutput:     !cmd.Flags().Changed("max-output-lines"),
	}

	switch mode {
	case showModeJSON:
		payload = capShowPayloadLines(payload, showMaxOutputLines)
		return emitShowJSON(os.Stdout, payload)
	case showModeRendered, showModeText:
		detail.DeviceLabels = localDeviceLabels(ctx)
		show := render.ShowSession
		if mode == showModeText {
			show = render.ShowText
		}
		out := bufio.NewWriter(os.Stdout)
		if err := show(out, detail); err != nil {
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
	showModeText
)

func selectShowOutputMode(jsonMode, raw, remote, interactive bool, around int64) showOutputMode {
	switch {
	case jsonMode:
		return showModeJSON
	case around > 0 && !interactive:
		return showModeText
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
	if errors.Is(err, sql.ErrNoRows) {
		if id, err = completeSessionID(ctx, s, id); err == nil {
			sess, err = s.GetSessionSummary(ctx, id)
		}
	}
	if err != nil {
		return showPayload{}, err
	}
	if mode == showModeLocalRaw || mode == showModeLocalPipeRaw {
		return showPayload{Session: sess}, nil
	}
	var turns []session.Turn
	var first, total int
	if around > 0 {
		turns, first, total, err = s.GetTurnsAround(ctx, id, around, showContextRadius)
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
	return showPayload{Session: sess, Tools: tools, Turns: turns, First: first, Total: total}, nil
}

// completeSessionID finds the only session whose id begins with prefix.
func completeSessionID(ctx context.Context, s *store.Store, prefix string) (string, error) {
	const listed = 5
	ids, err := s.SessionIDs(ctx, prefix, listed+1)
	if err != nil {
		return "", err
	}
	switch {
	case len(ids) == 0:
		return "", fmt.Errorf("session %s not found; `prosa` and `prosa search` print ids, and --remote asks the server", prefix)
	case len(ids) == 1:
		return ids[0], nil
	}
	more := ""
	if len(ids) > listed {
		ids, more = ids[:listed], ", …"
	}
	return "", fmt.Errorf("more than one session begins with %s: %s%s", prefix, strings.Join(ids, ", "), more)
}

// wholeID completes an id for the server, which knows only whole ones, from the sessions of
// this computer. An id that is not here goes to the server as it is.
func wholeID(ctx context.Context, id string) string {
	storePath, err := paths.StorePath()
	if err != nil {
		return id
	}
	s, err := store.OpenReadOnly(ctx, storePath)
	if err != nil {
		return id
	}
	defer func() { _ = s.Close() }()
	if ids, err := s.SessionIDs(ctx, id, 2); err == nil && len(ids) == 1 {
		return ids[0]
	}
	return id
}

func showArgs(_ *cobra.Command, args []string) error {
	if len(args) != 1 || args[0] == "" {
		return errors.New("show takes one session id; `prosa` and `prosa search` print ids")
	}
	return nil
}

// selectTurns keeps the turns that --turns asks for.
func selectTurns(p showPayload, spec string) (showPayload, error) {
	p.First, p.Total = 1, len(p.Turns)
	if spec == "" {
		return p, nil
	}
	from, to, isRange := strings.Cut(spec, "-")
	first, last := 1, p.Total
	var err error
	if from != "" {
		first, err = strconv.Atoi(from)
	}
	switch {
	case err != nil:
	case !isRange:
		last = first
	case to != "":
		last, err = strconv.Atoi(to)
		if err == nil && from == "" {
			first, last = max(p.Total-last+1, 1), p.Total
		}
	case from == "":
		err = strconv.ErrSyntax
	}
	if err != nil || first < 1 || last < first && first <= p.Total {
		return p, fmt.Errorf("--turns %q is not a part of a session; use 12, 12-20, 12- or -5", spec)
	}
	if first > p.Total {
		return p, fmt.Errorf("--turns %s: the session has %d turns", spec, p.Total)
	}
	p.First = first
	p.Turns = p.Turns[first-1 : min(last, p.Total)]
	return p, nil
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
		First:   int(resp.Msg.TurnOffset) + 1, Total: int(resp.Msg.TotalTurns),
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
			Turn:   max(p.First, 1) + i, Role: t.Role, Kind: cmp.Or(t.Kind, session.KindMessage), ToolName: t.ToolName,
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
