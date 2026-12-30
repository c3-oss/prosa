package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"time"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
	"github.com/c3-oss/prosa/internal/cli/render"
	"github.com/c3-oss/prosa/internal/cli/rpc"
	"github.com/c3-oss/prosa/internal/importers/importerutil"
	"github.com/c3-oss/prosa/internal/paths"
	"github.com/c3-oss/prosa/internal/rawlock"
	"github.com/c3-oss/prosa/internal/store"
)

var (
	pruneOlderThanFlag string
	pruneDryRunFlag    bool
	pruneLimitFlag     int
)

const (
	// pruneDefaultAge is the default --older-than window.
	pruneDefaultAge = 30 * 24 * time.Hour
	// pruneAdvisoryPushGrace keeps freshly pushed sessions out of the sync
	// advisory so the hint only surfaces settled history.
	pruneAdvisoryPushGrace = 7 * 24 * time.Hour
)

func newPruneCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "prune",
		Short: "Delete local raw copies of old sessions already stored on the server",
		Long: "prune deletes the local raw files of sessions the server confirmed\n" +
			"holding, once they have been inactive for the --older-than window.\n" +
			"Sessions stay listed, searchable, and viewable from the local store;\n" +
			"`prosa show --raw` streams a pruned raw from the server.\n" +
			"Every project of this device is pruned unless --agent, --profile or\n" +
			"--project narrows it.",
		Args: cobra.NoArgs,
		RunE: runPrune,
	}
	cmd.Flags().StringVar(&pruneOlderThanFlag, "older-than", "30d",
		"prune sessions whose last activity is older than this window (e.g. 30d, 12h)")
	cmd.Flags().BoolVar(&pruneDryRunFlag, "dry-run", false,
		"estimate what would be pruned from what the server lists, without having it read its copies, and delete nothing")
	cmd.Flags().IntVar(&pruneLimitFlag, "limit", 0,
		"cap the number of sessions pruned (0 = no limit)")
	return cmd
}

// pruneJSONRecord is one NDJSON line emitted per candidate by
// `prosa prune --json`.
type pruneJSONRecord struct {
	Type           string `json:"type"` // always "session"
	SessionID      string `json:"session_id"`
	Agent          string `json:"agent"`
	Status         string `json:"status"` // pruned | would_prune | skipped | error
	ReclaimedBytes int64  `json:"reclaimed_bytes,omitempty"`
	Err            string `json:"err,omitempty"`
}

// pruneJSONSummary is the final NDJSON record with the run tally.
type pruneJSONSummary struct {
	Type           string `json:"type"` // always "summary"
	Pruned         int    `json:"pruned"`
	Skipped        int    `json:"skipped"`
	Errors         int    `json:"errors"`
	ReclaimedBytes int64  `json:"reclaimed_bytes"`
	DryRun         bool   `json:"dry_run"`
	Unverified     bool   `json:"unverified,omitempty"` // the server has not read its copies
	Unconfirmed    int    `json:"unconfirmed,omitempty"`
}

func runPrune(cmd *cobra.Command, _ []string) error {
	ctx := rpc.ContextOrBackground(cmd.Context())

	if err := validatePruneFlags(cmd); err != nil {
		return err
	}
	olderThan, err := ParseLast(pruneOlderThanFlag)
	if err != nil {
		return fmt.Errorf("--older-than: %w", err)
	}

	a, err := rpc.LoadAuth()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return errors.New("prune needs the server that holds the raws — run `prosa login --server <URL>` first")
		}
		return err
	}

	storePath, err := paths.StorePath()
	if err != nil {
		return err
	}
	s, err := store.Open(ctx, storePath)
	if err != nil {
		return err
	}
	defer func() { _ = s.Close() }()

	dev, err := bindLocalDevice(ctx, s)
	if err != nil {
		return err
	}

	before := time.Now().UTC().Add(-olderThan)
	scope := store.PruneScope{Agent: g.Agent, Profile: g.Profile, Project: g.Project}
	// Limit is applied after the server confirms a row. A SQL limit would
	// let unconfirmed old sessions consume the whole cap.
	candidates, err := s.ListPruneCandidates(ctx, dev.ID, before, scope, 0)
	if err != nil {
		return fmt.Errorf("list prune candidates: %w", err)
	}

	enc := json.NewEncoder(os.Stdout)
	if len(candidates) == 0 {
		unconfirmed, err := s.CountOldUnconfirmed(ctx, dev.ID, before, scope)
		if err != nil {
			return err
		}
		if g.JSON {
			return enc.Encode(pruneJSONSummary{
				Type: "summary", DryRun: pruneDryRunFlag, Unverified: pruneDryRunFlag, Unconfirmed: unconfirmed,
			})
		}
		if unconfirmed > 0 {
			fmt.Fprintf(os.Stderr, "Nothing to prune. Unconfirmed sessions older than the window: %d. Run `prosa sync` to send them. Those on the server under another login keep their files.\n", unconfirmed)
			return nil
		}
		fmt.Fprintln(os.Stderr, "Nothing to prune.")
		return nil
	}

	// Dry-run goes by the server's list too. It does not make the server read
	// its files, so a real run can still keep some of these.
	server := rpc.NormalizeServerURL(a.Server)
	serverHas, err := loadPruneManifest(ctx, server, a.Token)
	if err != nil {
		if isRemoteUnavailable(err) {
			return fmt.Errorf("server unavailable at %s; nothing was pruned", server)
		}
		return fmt.Errorf("confirm sessions with the server: %s", rpc.ConnectError(err))
	}

	client, patient := rpc.Sessions(server, a.Token), rpc.PatientSessions(server, a.Token)
	var pruned, skipped, errCount int
	var reclaimed int64
	agents := map[string]struct{}{}
	var would []store.PruneCandidate
	kept := 0
	for _, c := range candidates {
		if err := ctx.Err(); err != nil {
			return err
		}
		if pruneLimitFlag > 0 && kept >= pruneLimitFlag {
			break
		}
		if _, err := os.Lstat(c.RawPath); errors.Is(err, fs.ErrNotExist) {
			c.RawSize = 0 // already gone, so nothing is reclaimed
		}
		var status string
		var perr error
		if perr = addUnlisted(ctx, client, serverHas, c); perr != nil {
			status = "skipped"
		} else if pruneDryRunFlag {
			status, perr = classifyPruneCandidate(serverHas, c)
		} else if perr = pruneServerReject(serverHas, c); perr != nil {
			status = "skipped"
		} else if perr = confirmHeld(ctx, patient, c); perr != nil {
			status = "skipped"
		} else {
			status, perr = pruneOne(ctx, s, serverHas, c)
		}
		if errors.As(perr, new(unanswered)) {
			status = "error"
		}
		switch status {
		case "pruned", "would_prune":
			kept++
			pruned++
			reclaimed += c.RawSize
			if status == "pruned" {
				agents[c.Agent] = struct{}{}
			} else {
				would = append(would, c)
			}
		case "skipped":
			skipped++
		case "error":
			errCount++
		}
		if g.JSON {
			rec := pruneJSONRecord{Type: "session", SessionID: c.ID, Agent: c.Agent, Status: status}
			if status == "pruned" || status == "would_prune" {
				rec.ReclaimedBytes = c.RawSize
			}
			if perr != nil {
				rec.Err = perr.Error()
			}
			_ = enc.Encode(rec)
		} else if perr != nil {
			fmt.Fprintf(os.Stderr, "prune %s: %v\n", c.ID, perr)
		}
		if isRemoteUnavailable(perr) {
			break
		}
	}

	if !pruneDryRunFlag {
		removeEmptyRawDirs(agents)
	}

	if g.JSON {
		if err := enc.Encode(pruneJSONSummary{
			Type: "summary", Pruned: pruned, Skipped: skipped,
			Errors: errCount, ReclaimedBytes: reclaimed, DryRun: pruneDryRunFlag, Unverified: pruneDryRunFlag,
		}); err != nil {
			return err
		}
		return pruneFinished(errCount)
	}
	if pruneDryRunFlag {
		return finishPruneDryRun(would, pruned, skipped, reclaimed, errCount)
	}
	fmt.Fprintf(os.Stderr, "pruned %d sessions · reclaimed %s · skipped %d · errors %d\n",
		pruned, humanBytes(reclaimed), skipped, errCount)
	return pruneFinished(errCount)
}

// validatePruneFlags rejects what prune would otherwise ignore and delete more than asked.
func validatePruneFlags(cmd *cobra.Command) error {
	if pruneLimitFlag < 0 {
		return errors.New("--limit must be >= 0")
	}
	for _, name := range []string{"last", "since", "between"} {
		if cmd.Flags().Changed(name) {
			return fmt.Errorf("prune does not accept --%s; use --older-than", name)
		}
	}
	for _, name := range []string{"device", "remote"} {
		if cmd.Flags().Changed(name) {
			return fmt.Errorf("prune does not accept --%s; it deletes files of this device only", name)
		}
	}
	for _, name := range []string{"agent", "profile", "project"} {
		if f := cmd.Flags().Lookup(name); f != nil && f.Changed && f.Value.String() == "" {
			return fmt.Errorf("--%s is empty", name)
		}
	}
	return nil
}

// loadPruneManifest confirms candidates against the server. Tests replace it.
var loadPruneManifest = func(ctx context.Context, server, token string) (map[string]serverManifestRow, error) {
	push := &pusher{client: rpc.Sessions(server, token), server: server}
	return fetchServerManifest(ctx, push, true)
}

// unanswered is a call that says nothing about the file, unlike a copy that is not whole.
type unanswered struct {
	what string
	err  error
}

func (u unanswered) Error() string { return u.what + ": " + rpc.ConnectError(u.err) }
func (u unanswered) Unwrap() error { return u.err }

// addUnlisted looks up a session that the manifest lacks. The manifest has only the
// sessions this device sent last, and another device may have sent the same one.
func addUnlisted(ctx context.Context, client prosav1connect.SessionsServiceClient, serverHas map[string]serverManifestRow, c store.PruneCandidate) error {
	if _, listed := serverHas[c.ID]; listed {
		return nil
	}
	resp, err := client.Get(ctx, connect.NewRequest(&prosav1.GetRequest{Id: c.ID, TurnLimit: 1}))
	if connect.CodeOf(err) == connect.CodeNotFound {
		return nil
	}
	if err != nil {
		return unanswered{"the server could not be asked about it, so this one stays", err}
	}
	row := serverManifestRow{
		RawHash:           resp.Msg.GetSession().GetRawHash(),
		ProjectionVersion: int(resp.Msg.GetSession().GetProjectionVersion()),
	}
	// The manifest has no hash for a file it cannot count on. When that file is another
	// version, sending this one is no remedy, so its hash stays.
	if resp.Msg.RawProblem != nil && row.RawHash == c.RawHash {
		row.RawHash = ""
	}
	serverHas[c.ID] = row
	return nil
}

// confirmHeld asks the server to read the file whole right before this copy goes. The
// manifest may be old by then. Tests replace it.
var confirmHeld = func(ctx context.Context, client prosav1connect.SessionsServiceClient, c store.PruneCandidate) error {
	resp, err := client.ConfirmRaw(ctx, connect.NewRequest(&prosav1.ConfirmRawRequest{Id: c.ID, RawHash: c.RawHash}))
	switch {
	case connect.CodeOf(err) == connect.CodeUnimplemented:
		// An older server cannot look, so its copy is read here.
		sum := sha256.New()
		if err := streamRemoteRaw(ctx, client, c.ID, sum); err != nil {
			return unanswered{"the server could not send its copy, so this one stays", err}
		}
		if hex.EncodeToString(sum.Sum(nil)) != c.RawHash {
			return errors.New("the server's copy is damaged, so this one stays")
		}
	case err != nil:
		return unanswered{"the server could not read its copy, so this one stays", err}
	case !resp.Msg.Held:
		return errors.New("the server's copy is missing or damaged, so this one stays; run `prosa sync` to send it again")
	}
	return nil
}

func pruneFinished(errCount int) error {
	if errCount > 0 {
		return fmt.Errorf("prune finished with %d errors", errCount)
	}
	return nil
}

// errRawChanged means the on-disk bytes are no longer the hash the server
// confirmed. The file must stay; a newer import may already own it.
var errRawChanged = errors.New("local raw changed since the server confirmed it; skipping")

func pruneServerReject(serverHas map[string]serverManifestRow, c store.PruneCandidate) error {
	remote, ok := serverHas[c.ID]
	if !ok {
		return errors.New("not on the server; run `prosa sync` to send it")
	}
	if remote.RawHash == "" {
		return errors.New("the server's copy is missing or damaged, so this one stays; run `prosa sync` to send it again")
	}
	if remote.RawHash != c.RawHash {
		return errors.New("the server has a different copy, so this one stays")
	}
	if remote.ProjectionVersion < c.ProjectionVersion {
		return fmt.Errorf("server projection is stale; sync first, then prune")
	}
	return nil
}

// confirmRawBytes checks the file still hashes to the confirmed raw.
// A missing file is fine: there is nothing newer to protect.
func confirmRawBytes(c store.PruneCandidate) error {
	hash, _, err := importerutil.HashAndSize(c.RawPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	if hash != c.RawHash {
		return errRawChanged
	}
	return nil
}

func classifyPruneCandidate(serverHas map[string]serverManifestRow, c store.PruneCandidate) (string, error) {
	if err := pruneServerReject(serverHas, c); err != nil {
		return "skipped", err
	}
	if err := confirmRawBytes(c); err != nil {
		if errors.Is(err, errRawChanged) {
			return "skipped", err
		}
		return "error", err
	}
	return "would_prune", nil
}

// pruneOne verifies one candidate against the server manifest, re-checks the
// local bytes under the raw lock, flips the row, and deletes the file.
// DB first: the dangerous inconsistency is a deleted file the store still
// believes in, not the reverse.
func pruneOne(ctx context.Context, s *store.Store, serverHas map[string]serverManifestRow, c store.PruneCandidate) (string, error) {
	if err := pruneServerReject(serverHas, c); err != nil {
		return "skipped", err
	}
	release, err := rawlock.Hold(c.ID)
	if err != nil {
		return "error", err
	}
	defer release()

	sess, err := s.GetSession(ctx, c.ID)
	if err != nil {
		return "error", err
	}
	// The importer commits the new hash before it drops the lock. A mismatch
	// here means those bytes are not the ones the server confirmed.
	if sess.PrunedAt != nil || sess.RawHash != c.RawHash || sess.RawPath != c.RawPath {
		return "skipped", nil
	}
	if err := confirmRawBytes(c); err != nil {
		if errors.Is(err, errRawChanged) {
			return "skipped", err
		}
		return "error", err
	}
	ok, err := s.MarkPruned(ctx, c.ID, c.RawHash)
	if err != nil {
		return "error", err
	}
	if !ok {
		return "skipped", nil
	}
	if err := os.Remove(c.RawPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
		if cerr := s.ClearPruned(ctx, c.ID); cerr != nil {
			return "error", fmt.Errorf("delete raw: %w (and revert failed: %v)", err, cerr)
		}
		return "error", fmt.Errorf("delete raw: %w", err)
	}
	return "pruned", nil
}

func finishPruneDryRun(would []store.PruneCandidate, pruned, skipped int, reclaimed int64, errCount int) error {
	if len(would) == 0 {
		fmt.Fprintf(os.Stderr, "Nothing to prune. skipped %d\n", skipped)
		return pruneFinished(errCount)
	}
	cols := []render.TableColumn{
		{Header: "SESSION"},
		{Header: "AGENT"},
		{Header: "LAST ACTIVITY"},
		{Header: "SIZE", Right: true},
	}
	rows := make([][]render.TableCell, 0, len(would))
	for _, c := range would {
		rows = append(rows, []render.TableCell{
			render.Cell(c.ID),
			render.Cell(c.Agent),
			{Text: c.LastActivityAt.Local().Format("2006-01-02 15:04"), Style: render.StyleMuted},
			{Text: humanBytes(c.RawSize), Style: render.StyleAccent},
		})
	}
	if err := render.Table(os.Stdout, cols, rows, IsInteractive()); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "would prune %d sessions · reclaim %s · skipped %d\n",
		pruned, humanBytes(reclaimed), skipped)
	fmt.Fprintln(os.Stderr, "This is an estimate: the server has not read its copies. A real run has it do that, and keeps a file whose copy is not whole.")
	return pruneFinished(errCount)
}

// removeEmptyRawDirs clears out now-empty YYYY/MM shard directories under
// each touched agent's raw root. Best effort: os.Remove refuses non-empty
// directories, which is exactly the guard we want.
func removeEmptyRawDirs(agents map[string]struct{}) {
	for agent := range agents {
		root, err := paths.RawRoot(agent)
		if err != nil {
			continue
		}
		var dirs []string
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err == nil && d.IsDir() && path != root {
				dirs = append(dirs, path)
			}
			return nil
		})
		// Deepest first so an emptied MM dir lets its YYYY parent go too.
		sort.Slice(dirs, func(i, j int) bool { return len(dirs[i]) > len(dirs[j]) })
		for _, d := range dirs {
			_ = os.Remove(d)
		}
	}
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for v := n / unit; v >= unit; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}
