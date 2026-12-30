package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
	"github.com/c3-oss/prosa/internal/cli/render"
	"github.com/c3-oss/prosa/internal/cli/rpc"
	"github.com/c3-oss/prosa/internal/paths"
	"github.com/c3-oss/prosa/internal/store"
	"github.com/c3-oss/prosa/pkg/session"
)

// runNu implements the bare `prosa` invocation: list sessions in the window.
func runNu(cmd *cobra.Command, _ []string) error {
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}

	if g.Limit < 0 {
		return fmt.Errorf("--limit must be >= 0")
	}

	now := time.Now().UTC()
	w, err := ResolveWindow(cmd, g.Last, g.Since, g.Between, now)
	if err != nil {
		return err
	}
	if g.Remote {
		return runNuRemote(ctx, w, now)
	}
	storePath, err := paths.StorePath()
	if err != nil {
		return err
	}
	s, err := store.OpenReadOnly(ctx, storePath)
	if err != nil {
		return err
	}
	defer func() { _ = s.Close() }()

	filter := store.SessionFilter{
		Branch: g.Branch, PullRequest: g.PullRequest,
		Since: w.Since,
		Until: w.Until,
		Limit: g.Limit,
	}
	projectScope := ResolveProjectScope(ctx, g, s)
	projectScope.ApplySessionFilter(&filter)
	if g.T3 {
		if err := filterT3(ctx, &filter); err != nil {
			return err
		}
	}

	if g.Agent != "" {
		a := g.Agent
		filter.Agent = &a
	}
	if g.Device != "" {
		d := g.Device
		filter.DeviceName = &d
	}
	if g.Profile != "" {
		p := g.Profile
		filter.Profile = &p
	}

	sessions, err := s.ListSessionSummaries(ctx, filter)
	if err != nil {
		return err
	}

	if len(sessions) == 0 && (g.JSON || !IsInteractive()) {
		fmt.Fprintln(os.Stderr, emptyNote(ctx, s, "sessions", w, projectScope, 0))
		return nil
	}
	if g.JSON {
		return emitTimelineJSON(os.Stdout, sessions)
	}
	if !IsInteractive() {
		return render.TimelinePlain(os.Stdout, sessions)
	}

	tools, err := s.TimelineTools(ctx, sessions)
	if err != nil {
		return err
	}
	items := make([]render.TimelineItem, len(sessions))
	for i := range sessions {
		items[i] = render.TimelineItem{Session: sessions[i], Tools: tools[sessions[i].ID]}
	}
	layout := projectScope.timelineLayout()
	slots, uniform := render.ResolveSlots(items, layout)
	deviceLabels, derr := s.ListDevicesMap(ctx)
	if derr != nil {
		deviceLabels = nil // render falls back to truncated hex
	}

	fmt.Fprintln(os.Stderr, render.ContextLine(render.ContextLineOptions{
		Command:        "prosa",
		Source:         "local",
		Scope:          projectScope.Scope,
		ScopeLabel:     projectScope.Label,
		Last:           w.LastLabel,
		Since:          w.SinceLabel,
		Between:        w.BetweenLabel,
		UniformProject: projectScope.uniformProjectSegment(uniform),
		UniformDevice:  uniformDeviceSegment(uniform, deviceLabels),
	})+"\n")

	if len(sessions) == 0 {
		if projectScope.Label != "" {
			fmt.Fprintf(os.Stderr, "no sessions found for %s\n", projectScope.Label)
			fmt.Fprintln(os.Stderr, "use `prosa --all` to show every project")
			return nil
		}
		fmt.Fprintln(os.Stderr, "no sessions found")
		fmt.Fprintln(os.Stderr, "run `prosa sync` to import local agent history")
		return nil
	}

	return render.TimelineItems(os.Stdout, items, now, render.TimelineOptions{
		Interactive:  true,
		Width:        TerminalWidth(),
		Layout:       layout,
		Slots:        slots,
		DeviceLabels: deviceLabels,
		Title:        w.Title(g.Limit > 0 && len(sessions) == g.Limit),
		Hint:         timelineHint(projectScope, false),
	})
}

// timelineHint says how to open a row, and how to see the projects that the scope left out.
func timelineHint(scope ProjectScope, remote bool) string {
	show := "`prosa show <id>` opens a session"
	if remote {
		show = "`prosa show <id> --remote` opens a session"
	}
	if scope.Scope == render.ScopeScoped && scope.Project == "" {
		show += " · `--all` shows every project"
	}
	return show
}

func (s ProjectScope) timelineLayout() render.TimelineLayout {
	if s.Match.Found {
		return render.TimelineScoped
	}
	return render.TimelineGlobal
}

func (s ProjectScope) uniformProjectSegment(uniform render.UniformValues) string {
	if s.Match.Found || s.Label == uniform.Project {
		return ""
	}
	return uniform.Project
}

func uniformDeviceSegment(uniform render.UniformValues, deviceLabels map[string]string) string {
	if uniform.DeviceID == "" {
		return ""
	}
	return render.DeviceLabel(deviceLabels, uniform.DeviceID)
}

func runNuRemote(ctx context.Context, w Window, now time.Time) error {
	auth, err := rpc.LoadAuth()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return errors.New("not logged in — run `prosa login --server <URL>` first")
		}
		return err
	}
	req := &prosav1.ListRequest{
		Branch: g.Branch, PullRequest: g.PullRequest,
		Since: timestamppb.New(w.Since),
		Until: timestamppb.New(w.Until),
	}
	projectScope := ResolveProjectScopeFromLocalStore(ctx, g)
	projectScope.ApplyListRequest(req)
	if g.Agent != "" {
		req.Agent = g.Agent
	}
	if g.Device != "" {
		req.DeviceName = g.Device
	}
	if g.Profile != "" {
		req.Profile = g.Profile
	}

	sessions, err := listRemote(ctx, rpc.Sessions(auth.Server, auth.Token), req, g.Limit)
	if err != nil {
		return err
	}
	if len(sessions) == 0 && (g.JSON || !IsInteractive()) {
		fmt.Fprintln(os.Stderr, emptyNote(ctx, nil, "sessions", w, projectScope, 0))
		return nil
	}
	if g.JSON {
		return emitTimelineJSON(os.Stdout, sessions)
	}
	if !IsInteractive() {
		return render.TimelinePlain(os.Stdout, sessions)
	}

	items := make([]render.TimelineItem, len(sessions))
	for i := range sessions {
		items[i] = render.TimelineItem{Session: sessions[i]}
	}
	layout := projectScope.timelineLayout()
	slots, uniform := render.ResolveSlots(items, layout)
	deviceLabels := remoteDeviceLabels(ctx, auth)

	fmt.Fprintln(os.Stderr, render.ContextLine(render.ContextLineOptions{
		Command:        "prosa",
		Source:         "remote",
		Scope:          projectScope.Scope,
		ScopeLabel:     projectScope.Label,
		Last:           w.LastLabel,
		Since:          w.SinceLabel,
		Between:        w.BetweenLabel,
		UniformProject: projectScope.uniformProjectSegment(uniform),
		UniformDevice:  uniformDeviceSegment(uniform, deviceLabels),
	})+"\n")

	if len(sessions) == 0 {
		if projectScope.Label != "" {
			fmt.Fprintf(os.Stderr, "no sessions found for %s\n", projectScope.Label)
			fmt.Fprintln(os.Stderr, "use `prosa --all` to show every project")
			return nil
		}
		fmt.Fprintln(os.Stderr, "no sessions found")
		return nil
	}

	return render.TimelineItems(os.Stdout, items, now, render.TimelineOptions{
		Interactive:  true,
		Width:        TerminalWidth(),
		Layout:       layout,
		Slots:        slots,
		DeviceLabels: deviceLabels,
		Title:        w.Title(g.Limit > 0 && len(sessions) == g.Limit),
		Hint:         timelineHint(projectScope, true),
	})
}

// remotePage is the most sessions that the server sends at once.
const remotePage = 1000

// listRemote reads the newest sessions that req asks for page by page, up to limit of
// them, or all when it is 0. A session that a push moves to a later page counts once.
func listRemote(ctx context.Context, client prosav1connect.SessionsServiceClient, req *prosav1.ListRequest, limit int) ([]session.Session, error) {
	req.Limit = remotePage
	if limit > 0 {
		req.Limit = int32(min(limit, remotePage))
	}
	var out []session.Session
	seen := map[string]bool{}
	for {
		resp, err := client.List(ctx, connect.NewRequest(req))
		if err != nil {
			return nil, fmt.Errorf("list rpc: %s", rpc.ConnectError(err))
		}
		page, before := resp.Msg.Sessions, len(out)
		for _, s := range page {
			if !seen[s.Id] {
				seen[s.Id] = true
				out = append(out, remoteSessionToLocal(s))
			}
		}
		if limit > 0 && len(out) >= limit {
			return out[:limit], nil
		}
		if int64(len(page)) >= resp.Msg.TotalCount {
			return out, nil
		}
		if len(out) == before {
			return nil, errors.New("the server repeats a page of the list, so it may be older than this prosa")
		}
		last := page[len(page)-1]
		req.Until, req.AfterId = last.StartedAt, last.Id
	}
}

type timelineSessionJSON struct {
	ID             string             `json:"id"`
	Agent          string             `json:"agent"`
	DeviceID       string             `json:"device_id"`
	Project        string             `json:"project,omitempty"`
	ProjectPath    string             `json:"project_path,omitempty"`
	ProjectRemote  string             `json:"project_remote,omitempty"`
	ProjectMarker  string             `json:"project_marker,omitempty"`
	StartedAt      time.Time          `json:"started_at"`
	LastActivityAt time.Time          `json:"last_activity_at"`
	FirstPrompt    string             `json:"first_prompt,omitempty"`
	Model          string             `json:"model,omitempty"`
	RawPath        string             `json:"raw_path,omitempty"`
	RawHash        string             `json:"raw_hash,omitempty"`
	RawSize        int64              `json:"raw_size,omitempty"`
	PrunedAt       *time.Time         `json:"pruned_at,omitempty"`
	Usage          *timelineUsageJSON `json:"usage,omitempty"`
	ParentID       string             `json:"parent_session_id,omitempty"`
	Profile        string             `json:"profile"`
	Kinds          []string           `json:"kinds,omitempty"`
	Branches       []string           `json:"branches,omitempty"`
	PullRequests   []string           `json:"pull_requests,omitempty"`
}

type timelineUsageJSON struct {
	TotalTokens         int64 `json:"total_tokens"`
	InputTokens         int64 `json:"input_tokens"`
	OutputTokens        int64 `json:"output_tokens"`
	CachedTokens        int64 `json:"cached_tokens"`
	CacheReadTokens     int64 `json:"cache_read_tokens"`
	CacheCreationTokens int64 `json:"cache_creation_tokens"`
}

func emitTimelineJSON(w io.Writer, sessions []session.Session) error {
	enc := json.NewEncoder(w)
	for i := range sessions {
		if err := enc.Encode(timelineSessionPayload(sessions[i])); err != nil {
			return err
		}
	}
	return nil
}

func timelineSessionPayload(s session.Session) timelineSessionJSON {
	out := timelineSessionJSON{
		ID:             s.ID,
		Agent:          s.Agent,
		DeviceID:       s.DeviceID,
		ProjectPath:    ptrText(s.ProjectPath),
		ProjectRemote:  ptrText(s.ProjectRemote),
		ProjectMarker:  ptrText(s.ProjectMarker),
		StartedAt:      s.StartedAt,
		LastActivityAt: s.LastActivityAt,
		FirstPrompt:    ptrText(s.FirstPrompt),
		Model:          ptrText(s.Model),
		RawPath:        s.RawPath,
		RawHash:        s.RawHash,
		RawSize:        s.RawSize,
		PrunedAt:       s.PrunedAt,
		Usage:          timelineUsagePayload(s.Usage),
		ParentID:       ptrText(s.ParentSessionID),
		Profile:        session.ProfileOrDefault(s.Profile),
		Branches:       s.Branches,
		PullRequests:   s.PullRequests,
	}
	out.Project = timelineProject(out.ProjectPath, out.ProjectRemote, out.ProjectMarker)
	if len(s.Kinds) > 0 {
		out.Kinds = append([]string(nil), s.Kinds...)
	}
	return out
}

func timelineProject(path, remote, marker string) string {
	switch {
	case marker != "":
		return marker
	case remote != "":
		return remote
	default:
		return path
	}
}

func timelineUsagePayload(u *session.TokenUsage) *timelineUsageJSON {
	if u == nil {
		return nil
	}
	return &timelineUsageJSON{
		TotalTokens:         u.TotalTokens,
		InputTokens:         u.InputTokens,
		OutputTokens:        u.OutputTokens,
		CachedTokens:        u.CachedTokens,
		CacheReadTokens:     u.CacheReadTokens,
		CacheCreationTokens: u.CacheCreationTokens,
	}
}

func ptrText(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}

func remoteDeviceLabels(ctx context.Context, auth rpc.AuthFile) map[string]string {
	client := rpc.Devices(auth.Server, auth.Token)
	resp, err := client.List(ctx, connect.NewRequest(&prosav1.DevicesServiceListRequest{}))
	if err != nil {
		return nil
	}
	out := make(map[string]string, len(resp.Msg.Devices))
	for _, d := range resp.Msg.Devices {
		label := d.FriendlyName
		if label == "" {
			label = d.Hostname
		}
		if label != "" {
			out[d.Id] = label
		}
	}
	return out
}
