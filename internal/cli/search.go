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
		Long: "Searches what you, the agents and their tools wrote. All words must be in one turn.\n" +
			"Local results name the matching turn in each session, best match first. Local search\n" +
			"supports AND, OR, NEAR, prefix* and \"exact phrases\".\n\n" +
			"With --remote the server searches for all words and returns one hit per session,\n" +
			"without turn numbers. Use --around with the turn ID to open either kind of hit.",
		Example: `  prosa search sqlite index                  sessions of this project with both words in a turn
  prosa search '"rate limit"' --all --last 90d   an exact phrase, in every project
  prosa show <id> --text --turns 12              the turn that matched
  prosa show <id> --around 87                    the matching turn ID and its neighbors`,
		SuggestFor: []string{"find", "grep", "query"},
		Args:       searchArgs,
		RunE:       runSearch,
	}
	addRefFlags(cmd)
	cmd.Flags().IntVar(&searchLimit, "limit", defaultSearchLimit, "maximum number of sessions to return")
	return cmd
}

func searchArgs(_ *cobra.Command, args []string) error {
	if len(args) == 0 {
		return errors.New("search needs something to look for: prosa search <words>")
	}
	return nil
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
		return runSearchRemote(ctx, cmd, query, w, limit)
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
		})+"\n")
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

	hits, err := s.SearchSummaries(ctx, query, filter, askLimit(cmd, limit))
	if err != nil {
		return err
	}
	hits, cut := cutHits(cmd, hits, limit)

	if cut && (g.JSON || !interactive) {
		fmt.Fprintf(os.Stderr, "these are the best %d sessions; `--limit %d` shows more\n", limit, 10*limit)
	}
	if g.JSON && len(hits) > 0 {
		return emitSearchJSON(os.Stdout, hits)
	}

	if len(hits) == 0 {
		if interactive && !g.JSON {
			fmt.Fprintln(os.Stderr, "no matches")
			fmt.Fprintln(os.Stderr, searchEmptyHint())
			return nil
		}
		fmt.Fprintln(os.Stderr, noMatchNote(ctx, s, query, w, projectScope, filter))
		return nil
	}
	deviceLabels, _ := s.ListDevicesMap(ctx)
	hideDevice := countDistinctDevices(hits) <= 1
	hideProject := projectScope.Scope == render.ScopeScoped && countDistinctProjects(hits) <= 1
	return render.SearchHitsWithOptions(os.Stdout, hits, now, render.SearchOptions{
		Interactive:  interactive,
		Cut:          cut,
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
	Turn       int                 `json:"turn,omitempty"`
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
			TurnID:  h.TurnID, Turn: h.Turn, Role: h.Role, Kind: cmp.Or(h.Kind, session.KindMessage), ToolName: h.ToolName, Timestamp: h.TurnTS,
			Snippet: h.Snippet, MatchField: h.MatchField, Rank: h.Rank,
		}); err != nil {
			return err
		}
	}
	return nil
}

// searchEmptyHint suggests the next-widest search; it skips `--all`
// when the caller already opted out of project scoping, or chose the project.
func searchEmptyHint() string {
	if g.All || g.Project != "" {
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

// limitGiven reports a limit that the caller chose, and so knows about.
func limitGiven(cmd *cobra.Command) bool {
	own, root := cmd.Flags().Lookup("limit"), cmd.Root().Flags().Lookup("limit")
	return own != nil && own.Changed && searchLimit > 0 || root != nil && root.Changed && g.Limit > 0
}

// askLimit asks for one hit more than the default limit, to learn whether there are more.
func askLimit(cmd *cobra.Command, limit int) int {
	if limit == defaultSearchLimit && !limitGiven(cmd) {
		return limit + 1
	}
	return limit
}

func cutHits(cmd *cobra.Command, hits []store.SearchHit, limit int) ([]store.SearchHit, bool) {
	if askLimit(cmd, limit) > limit && len(hits) > limit {
		return hits[:limit], true
	}
	return hits, false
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

func runSearchRemote(ctx context.Context, cmd *cobra.Command, query string, w Window, limit int) error {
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
		Limit: int32(askLimit(cmd, limit)),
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
		})+"\n")
	}
	resp, err := client.Search(ctx, connect.NewRequest(req))
	if err != nil {
		return fmt.Errorf("search rpc: %s", rpc.ConnectError(err))
	}
	hits, cut := cutHits(cmd, remoteHitsToLocal(resp.Msg.Hits), limit)
	if cut && (g.JSON || !interactive) {
		fmt.Fprintf(os.Stderr, "showing %d sessions; `--limit %d` shows more\n", limit, 10*limit)
	}
	if g.JSON && len(hits) > 0 {
		return emitSearchJSON(os.Stdout, hits)
	}
	if len(hits) == 0 {
		if interactive && !g.JSON {
			fmt.Fprintln(os.Stderr, "no matches")
			fmt.Fprintln(os.Stderr, searchEmptyHint())
			return nil
		}
		fmt.Fprintln(os.Stderr, noMatchNote(ctx, nil, query, w, projectScope, store.SessionFilter{}))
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
		Cut:          cut,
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
