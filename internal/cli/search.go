package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/cli/render"
	"github.com/c3-oss/prosa/internal/cli/rpc"
	"github.com/c3-oss/prosa/internal/paths"
	"github.com/c3-oss/prosa/internal/store"
	"github.com/c3-oss/prosa/pkg/session"
)

const defaultSearchLimit = 20

var searchLimit int

func newSearchCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "search <query>",
		Short: "Full-text search across imported sessions",
		Long:  "Searches user and assistant messages. Supports AND, OR, NEAR, and prefix* operators.",
		Args:  cobra.MinimumNArgs(1),
		RunE:  runSearch,
	}
	addRefFlags(cmd)
	cmd.Flags().IntVar(&searchLimit, "limit", defaultSearchLimit, "maximum number of hits to return")
	return cmd
}

func runSearch(cmd *cobra.Command, args []string) error {
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	query := strings.TrimSpace(strings.Join(args, " "))
	if query == "" {
		return errors.New("empty search query")
	}

	now := time.Now().UTC()
	w, err := ResolveWindow(cmd, g.Last, g.Since, g.Between, now)
	if err != nil {
		return err
	}
	limit, err := effectiveSearchLimit(cmd)
	if err != nil {
		return err
	}

	if g.Remote {
		return runSearchRemote(ctx, query, w, limit)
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

	interactive := IsInteractive()
	filter := store.SessionFilter{
		Branch: g.Branch, PullRequest: g.PullRequest,
		Since: w.Since,
		Until: w.Until,
	}

	projectScope := ResolveProjectScope(ctx, g, s)
	projectScope.ApplySessionFilter(&filter)
	if g.T3 {
		if err := filterT3(ctx, &filter); err != nil {
			return err
		}
	}
	if interactive && !g.JSON {
		fmt.Fprintln(os.Stderr, render.SearchContextLine(render.ContextLineOptions{
			Command:    "search",
			Source:     "local",
			Scope:      projectScope.Scope,
			ScopeLabel: projectScope.Label,
			Query:      query,
		}))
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

	hits, err := s.SearchSummaries(ctx, query, filter, limit)
	if err != nil {
		return err
	}

	if g.JSON {
		return emitSearchJSON(os.Stdout, hits)
	}

	if len(hits) == 0 {
		if interactive {
			fmt.Fprintln(os.Stderr, "no matches")
			fmt.Fprintln(os.Stderr, searchEmptyHint())
			return nil
		}
		fmt.Fprintf(os.Stderr, "no matches for %q\n", query)
		return nil
	}
	deviceLabels, _ := s.ListDevicesMap(ctx)
	hideDevice := countDistinctDevices(hits) <= 1
	hideProject := projectScope.Scope == render.ScopeScoped && countDistinctProjects(hits) <= 1
	return render.SearchHitsWithOptions(os.Stdout, hits, now, render.SearchOptions{
		Interactive:  interactive,
		Width:        TerminalWidth(),
		DeviceLabels: deviceLabels,
		HideDevice:   hideDevice,
		HideProject:  hideProject,
	})
}

// searchHitJSON is one line of `prosa search --json`: the session, and the turn that matched.
type searchHitJSON struct {
	Session    timelineSessionJSON `json:"session"`
	TurnID     int64               `json:"turn_id"`
	Role       string              `json:"role"`
	Kind       string              `json:"kind"`
	ToolName   string              `json:"tool_name,omitempty"`
	Timestamp  time.Time           `json:"timestamp,omitzero"`
	Snippet    string              `json:"snippet"`
	MatchField string              `json:"match_field"`
	Rank       float64             `json:"rank"`
}

func emitSearchJSON(w io.Writer, hits []store.SearchHit) error {
	enc := json.NewEncoder(w)
	for _, h := range hits {
		if err := enc.Encode(searchHitJSON{
			Session: timelineSessionPayload(h.Session),
			TurnID:  h.TurnID, Role: h.Role, Kind: cmp.Or(h.Kind, session.KindMessage), ToolName: h.ToolName, Timestamp: h.TurnTS,
			Snippet: h.Snippet, MatchField: h.MatchField, Rank: h.Rank,
		}); err != nil {
			return err
		}
	}
	return nil
}

// searchEmptyHint suggests the next-widest search; it skips `--all`
// when the caller already opted out of project scoping.
func searchEmptyHint() string {
	if g.All {
		return "widen the window (e.g. --last 30d) or search a broader term"
	}
	return "try `--all`, widen the window, or search a broader term"
}

func countDistinctDevices(hits []store.SearchHit) int {
	seen := map[string]struct{}{}
	for _, h := range hits {
		seen[h.Session.DeviceID] = struct{}{}
	}
	return len(seen)
}

func countDistinctProjects(hits []store.SearchHit) int {
	seen := map[string]struct{}{}
	for _, h := range hits {
		p := ""
		switch {
		case h.Session.ProjectMarker != nil && *h.Session.ProjectMarker != "":
			p = *h.Session.ProjectMarker
		case h.Session.ProjectPath != nil:
			p = *h.Session.ProjectPath
		case h.Session.ProjectRemote != nil:
			p = *h.Session.ProjectRemote
		}
		seen[p] = struct{}{}
	}
	return len(seen)
}

func effectiveSearchLimit(cmd *cobra.Command) (int, error) {
	limit := searchLimit
	if cmd != nil {
		searchFlag := cmd.Flags().Lookup("limit")
		if searchFlag == nil || !searchFlag.Changed {
			if root := cmd.Root(); root != nil {
				if rootFlag := root.Flags().Lookup("limit"); rootFlag != nil && rootFlag.Changed {
					limit = g.Limit
				}
			}
		}
	}
	if limit < 0 {
		return 0, fmt.Errorf("--limit must be >= 0")
	}
	if limit == 0 {
		return defaultSearchLimit, nil
	}
	return limit, nil
}

func runSearchRemote(ctx context.Context, query string, w Window, limit int) error {
	auth, err := rpc.LoadAuth()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return errors.New("not logged in — run `prosa login --server <URL>` first")
		}
		return err
	}
	client := rpc.Sessions(auth.Server, auth.Token)
	interactive := IsInteractive()
	req := &prosav1.SearchRequest{
		Query:  query,
		Branch: g.Branch, PullRequest: g.PullRequest,
		Since: timestamppb.New(w.Since),
		Until: timestamppb.New(w.Until),
		Limit: int32(limit),
	}
	if g.Agent != "" {
		req.Agent = g.Agent
	}
	if g.Device != "" {
		req.DeviceName = g.Device
	}
	if g.Profile != "" {
		req.Profile = g.Profile
	}
	projectScope := ResolveProjectScopeFromLocalStore(ctx, g)
	projectScope.ApplySearchRequest(req)
	if interactive && !g.JSON {
		fmt.Fprintln(os.Stderr, render.SearchContextLine(render.ContextLineOptions{
			Command:    "search",
			Source:     "remote",
			Scope:      projectScope.Scope,
			ScopeLabel: projectScope.Label,
			Query:      query,
		}))
	}
	resp, err := client.Search(ctx, connect.NewRequest(req))
	if err != nil {
		return fmt.Errorf("search rpc: %s", rpc.ConnectError(err))
	}
	hits := remoteHitsToLocal(resp.Msg.Hits)
	if g.JSON {
		return emitSearchJSON(os.Stdout, hits)
	}
	if len(hits) == 0 {
		if interactive {
			fmt.Fprintln(os.Stderr, "no matches")
			fmt.Fprintln(os.Stderr, searchEmptyHint())
			return nil
		}
		fmt.Fprintf(os.Stderr, "no matches for %q (remote)\n", query)
		return nil
	}
	// Open local store only to fetch friendly device labels for rendering.
	var deviceLabels map[string]string
	if storePath, perr := paths.StorePath(); perr == nil {
		if s, oerr := store.OpenReadOnly(ctx, storePath); oerr == nil {
			deviceLabels, _ = s.ListDevicesMap(ctx)
			_ = s.Close()
		}
	}
	hideDevice := countDistinctDevices(hits) <= 1
	hideProject := projectScope.Scope == render.ScopeScoped && countDistinctProjects(hits) <= 1
	return render.SearchHitsWithOptions(os.Stdout, hits, w.Until, render.SearchOptions{
		Remote:       true,
		Interactive:  interactive,
		Width:        TerminalWidth(),
		DeviceLabels: deviceLabels,
		HideDevice:   hideDevice,
		HideProject:  hideProject,
	})
}

func remoteHitsToLocal(in []*prosav1.SearchHit) []store.SearchHit {
	out := make([]store.SearchHit, 0, len(in))
	for _, h := range in {
		hit := store.SearchHit{
			Session:    remoteSessionToLocal(h.Session),
			Snippet:    h.Snippet,
			Role:       h.Role,
			TurnID:     h.TurnId,
			Kind:       h.Kind,
			ToolName:   h.ToolName,
			MatchField: h.MatchField,
			Rank:       h.Rank,
		}
		if h.TurnTs != nil {
			hit.TurnTS = h.TurnTs.AsTime()
		}
		out = append(out, hit)
	}
	return out
}
