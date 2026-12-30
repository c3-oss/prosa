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
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"
	"golang.org/x/term"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
	"github.com/c3-oss/prosa/internal/cli/render"
	"github.com/c3-oss/prosa/internal/cli/rpc"
	"github.com/c3-oss/prosa/internal/disk"
	"github.com/c3-oss/prosa/internal/importers/importerutil"
	"github.com/c3-oss/prosa/internal/paths"
	"github.com/c3-oss/prosa/internal/rawlock"
	"github.com/c3-oss/prosa/internal/store"
)

var (
	diskYesFlag    bool
	diskDryRunFlag bool
)

// diskReportEvery is how often the server hears what is done.
const diskReportEvery = 2 * time.Second

// What became of a chosen session. The server and the panel know the same words.
const (
	diskRemoved = "removed"
	diskChanged = "changed"
	diskRecent  = "recent"
	diskNotHeld = "not_held"
	diskFailed  = "failed"
)

func newDiskApplyCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "apply",
		Short: "Remove what you chose and confirmed in the panel",
		Long: "apply gets what you confirmed in the panel for the last `prosa disk scan` of this\n" +
			"computer, asks once more, and removes those files. Right before a session goes,\n" +
			"the server reads its own copy whole. A session stays when that copy is missing or\n" +
			"different, when its files changed since the scan, and when it was used in the last\n" +
			"24 hours. If it is interrupted, run it again to go on.",
		Args: cobra.NoArgs,
		RunE: runDiskApply,
	}
	cmd.Flags().BoolVarP(&diskYesFlag, "yes", "y", false, "do not ask before removing")
	cmd.Flags().BoolVar(&diskDryRunFlag, "dry-run", false, "list the files that would be removed, and remove nothing")
	return cmd
}

// diskApplyJSON is a line of `prosa disk apply --json` for each session, or for each file
// with --dry-run.
type diskApplyJSON struct {
	Type           string `json:"type"` // session, or file with --dry-run
	SessionID      string `json:"session_id"`
	Agent          string `json:"agent"`
	Profile        string `json:"profile"`
	Status         string `json:"status"` // removed | would_remove | skipped | error
	Reason         string `json:"reason,omitempty"`
	Path           string `json:"path,omitempty"`
	ReclaimedBytes int64  `json:"reclaimed_bytes,omitempty"`
	Err            string `json:"err,omitempty"`
}

// diskApplyTotal is the last line of `prosa disk apply --json`.
type diskApplyTotal struct {
	Type           string `json:"type"` // always "summary"
	Removed        int    `json:"removed"`
	Skipped        int    `json:"skipped"`
	Errors         int    `json:"errors"`
	ReclaimedBytes int64  `json:"reclaimed_bytes"`
	DryRun         bool   `json:"dry_run"`
}

func runDiskApply(cmd *cobra.Command, _ []string) error {
	// An interrupted run still tells the server what it has done.
	ctx, stop := signal.NotifyContext(rpc.ContextOrBackground(cmd.Context()), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := rejectDiskFlags(cmd, "agent", "profile"); err != nil {
		return err
	}
	a, err := loadDiskAuth()
	if err != nil {
		return err
	}
	unlock, err := disk.LockPlan()
	if err != nil {
		return err
	}
	defer unlock()
	server := rpc.NormalizeServerURL(a.Server)
	plan, err := disk.LoadPlan()
	if errors.Is(err, os.ErrNotExist) {
		return errors.New("there is no scan of this computer yet; run `prosa disk scan` first")
	}
	if err != nil {
		return err
	}
	if plan.Server != server {
		return fmt.Errorf("the last scan went to %s, and you are logged in at %s; run `prosa disk scan` again", plan.Server, server)
	}

	client := rpc.Disk(server, a.Token)
	got, err := client.GetDiskScan(ctx, connect.NewRequest(&prosav1.GetDiskScanRequest{}))
	if err != nil {
		return diskServerError(server, "get what you chose", err)
	}
	scan := got.Msg.Scan
	switch {
	case scan.GetId() != plan.ScanID:
		return errors.New("the server does not have the last scan of this computer; run `prosa disk scan` again")
	case scan.ConfirmedAt == nil:
		return fmt.Errorf("nothing is confirmed yet; choose what to remove at %s", plan.URL)
	case scan.FinishedAt != nil:
		if g.JSON {
			return json.NewEncoder(os.Stdout).Encode(diskApplyTotal{Type: "summary", DryRun: diskDryRunFlag})
		}
		fmt.Fprintln(os.Stderr, "This is done already. Run `prosa disk scan` to look for more.")
		return nil
	}
	todo, err := chosenItems(plan, scan)
	if err != nil {
		return err
	}
	if diskDryRunFlag {
		return listChosenFiles(todo)
	}

	if !diskYesFlag {
		if g.JSON || !term.IsTerminal(int(os.Stdin.Fd())) {
			return errors.New("nobody can answer the question here; use --yes to remove without it, or --dry-run to look first")
		}
		describeChoice(os.Stderr, todo, scan.Parts)
		yes, err := askYes(os.Stdin, os.Stderr, "Remove them from this computer?")
		if err != nil {
			return err
		}
		if !yes {
			fmt.Fprintln(os.Stderr, "Nothing was removed.")
			return nil
		}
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
	serverHas, err := loadPruneManifest(ctx, server, a.Token)
	if err != nil {
		return diskServerError(server, "ask the server which sessions it has", err)
	}

	run := &diskApply{
		store: s, sessions: rpc.Sessions(server, a.Token), patient: rpc.PatientSessions(server, a.Token),
		disk: client, scanID: scan.Id, confirmed: scan.ConfirmedAt, serverHas: serverHas, total: len(todo),
		live: !g.JSON && IsInteractive(),
	}
	current, err := measureDisk(ctx, todo)
	if err != nil {
		return err
	}
	if len(current.Problems) > 0 {
		return errors.New("could not check all session files; nothing was removed")
	}
	run.added = current.Additions(todo)
	// From here on the owner cannot take the choice back in the panel.
	if err := run.report(ctx, false); err != nil {
		if connect.CodeOf(err) == connect.CodeAborted {
			return errors.New("the choice was changed in the panel meanwhile, so nothing was removed; run `prosa disk apply` again")
		}
		return diskServerError(server, "begin", err)
	}
	return run.all(ctx, todo)
}

// chosenItems are the confirmed items that the device has not reported yet. Files are those
// of the chosen parts, and the others stay. All of them come from the plan of this device.
func chosenItems(plan disk.Plan, scan *prosav1.DiskScan) ([]disk.Item, error) {
	byNumber := make(map[int]disk.Item, len(plan.Items))
	for _, item := range plan.Items {
		byNumber[item.Number] = item
	}
	out := []disk.Item{}
	for _, chosen := range scan.Items {
		if !chosen.Chosen || chosen.Outcome != "" {
			continue
		}
		item, ok := byNumber[int(chosen.Number)]
		if !ok || item.Agent != chosen.Agent || item.Profile != chosen.Profile || item.Session != chosen.SessionId {
			return nil, errors.New("what the server has does not fit the last scan of this computer; run `prosa disk scan` again")
		}
		all := item.Files
		item.Files, item.Stay = nil, slices.Clone(item.Stay)
		for _, f := range all {
			if slices.Contains(scan.Parts, string(f.Part)) {
				item.Files = append(item.Files, f)
			} else {
				item.Stay = append(item.Stay, f)
			}
		}
		if slices.ContainsFunc(item.Files, func(f disk.File) bool { return f.Size > 0 }) {
			out = append(out, item)
		}
	}
	return out, nil
}

func listChosenFiles(items []disk.Item) error {
	enc := json.NewEncoder(os.Stdout)
	cols := []render.TableColumn{{Header: "SIZE", Right: true}, {Header: "KIND"}, {Header: "FILE"}}
	var rows [][]render.TableCell
	var bytes int64
	for _, item := range items {
		for _, f := range item.Files {
			bytes += f.Size
			if g.JSON {
				if err := enc.Encode(diskApplyJSON{
					Type: "file", SessionID: f.Session, Agent: item.Agent, Profile: item.Profile,
					Status: "would_remove", Path: f.Path, ReclaimedBytes: f.Size,
				}); err != nil {
					return err
				}
				continue
			}
			rows = append(rows, []render.TableCell{
				{Text: humanBytes(f.Size), Style: render.StyleAccent}, {Text: partName(f.Part), Style: render.StyleMuted}, render.Cell(f.Path),
			})
		}
	}
	if g.JSON {
		return enc.Encode(diskApplyTotal{Type: "summary", Removed: len(items), ReclaimedBytes: bytes, DryRun: true})
	}
	if len(rows) > 0 {
		if err := render.Table(os.Stdout, cols, rows, IsInteractive()); err != nil {
			return err
		}
	}
	fmt.Fprintf(os.Stderr, "would remove %d sessions · %d files · %s\n", len(items), len(rows), humanBytes(bytes))
	fmt.Fprintln(os.Stderr, "A real run checks every file and the server's copy first, and keeps what does not match.")
	return nil
}

func partName(p disk.Part) string {
	switch p {
	case disk.Agent:
		return "agent"
	case disk.Copy:
		return "prosa copy"
	}
	return "only here"
}

// describeChoice says what is about to go.
func describeChoice(w io.Writer, items []disk.Item, parts []string) {
	var total int64
	sum, agents := map[disk.Part]int64{}, []string{}
	for _, item := range items {
		for _, part := range disk.Parts {
			sum[part] += item.Free(part)
			total += item.Free(part)
		}
		if item.Free(disk.Agent) > 0 && !slices.Contains(agents, item.Agent) {
			agents = append(agents, item.Agent)
		}
	}
	slices.Sort(agents)
	fmt.Fprintf(w, "You confirmed %d sessions, %s:\n", len(items), humanBytes(total))
	for _, part := range disk.Parts {
		if !slices.Contains(parts, string(part)) || sum[part] == 0 {
			continue
		}
		what := map[disk.Part]string{
			disk.Agent: "files of the agent; " + strings.Join(agents, " and ") + " can no longer resume these sessions",
			disk.Copy:  "prosa's copies of them",
			disk.Extra: "saved tool output and the like; the server does not have it, so it is gone for good",
		}[part]
		fmt.Fprintf(w, "  %10s  %s\n", humanBytes(sum[part]), what)
	}
	fmt.Fprintln(w, "The sessions stay in prosa, and the server keeps their raw files.")
	if len(agents) > 0 {
		fmt.Fprintf(w, "If one of them is still open in %s, close it first.\n", strings.Join(agents, " or "))
	}
}

func askYes(in io.Reader, out io.Writer, question string) (bool, error) {
	fmt.Fprintf(out, "%s [y/N] ", question)
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return false, err
	}
	answer := strings.ToLower(strings.TrimSpace(line))
	return answer == "y" || answer == "yes", nil
}

// diskApply removes the files of one confirmed scan.
type diskApply struct {
	store     *store.Store
	sessions  prosav1connect.SessionsServiceClient
	patient   prosav1connect.SessionsServiceClient
	disk      prosav1connect.DiskServiceClient
	scanID    string
	confirmed *timestamppb.Timestamp
	serverHas map[string]serverManifestRow
	added     map[int]bool // groups that gained a file after the scan
	live      bool         // draws one line of progress

	total, removed, skipped, errs int
	freed                         int64
	untold                        []*prosav1.DiskResult
	told                          time.Time
	notes                         []string // held back while the line of progress is there
}

// kept is why a session stays.
type kept struct {
	outcome string
	err     error
}

func (k *kept) Error() string { return k.err.Error() }
func (k *kept) Unwrap() error { return k.err }

func (d *diskApply) all(ctx context.Context, items []disk.Item) error {
	enc := json.NewEncoder(os.Stdout)
	agents := map[string]struct{}{}
	var stopped error
	for i, item := range items {
		if stopped = ctx.Err(); stopped != nil {
			break
		}
		d.progress(i)
		freed, err := d.item(ctx, item)
		if err != nil && (ctx.Err() != nil || isRemoteUnavailable(err)) {
			stopped = cmp.Or(ctx.Err(), err) // the next run takes this one up again
			break
		}
		result := &prosav1.DiskResult{Number: int32(item.Number), Outcome: diskRemoved, FreedBytes: freed}
		line := diskApplyJSON{Type: "session", SessionID: item.Session, Agent: item.Agent, Profile: item.Profile, Status: "removed", ReclaimedBytes: freed}
		if err != nil {
			result.Outcome = diskFailed
			if k := new(kept); errors.As(err, &k) {
				result.Outcome = k.outcome
			}
			line.Status, line.Reason, line.Err = "skipped", result.Outcome, err.Error()
			if result.Outcome == diskFailed {
				line.Status = "error"
				d.errs++
			} else {
				d.skipped++
			}
			d.note(fmt.Sprintf("kept %s: %v", item.Session, err))
		} else {
			d.removed++
		}
		d.freed += freed
		agents[item.Agent] = struct{}{}
		d.untold = append(d.untold, result)
		if g.JSON {
			_ = enc.Encode(line)
		}
		if time.Since(d.told) > diskReportEvery {
			// The next report repeats what this one could not tell.
			_ = d.report(ctx, false)
		}
	}
	removeEmptyRawDirs(agents)
	told := d.report(context.WithoutCancel(ctx), stopped == nil)
	d.clear()
	for _, note := range d.notes {
		fmt.Fprintln(os.Stderr, render.Visible(note))
	}

	if g.JSON {
		if err := enc.Encode(diskApplyTotal{Type: "summary", Removed: d.removed, Skipped: d.skipped, Errors: d.errs, ReclaimedBytes: d.freed}); err != nil {
			return err
		}
	} else {
		fmt.Fprintf(os.Stderr, "removed %d sessions · reclaimed %s · kept %d\n", d.removed, humanBytes(d.freed), d.skipped+d.errs)
	}
	switch {
	case errors.Is(stopped, context.Canceled):
		return errors.New("interrupted; run `prosa disk apply` again to go on")
	case stopped != nil:
		return fmt.Errorf("stopped, because the server does not answer: %s; run `prosa disk apply` again to go on", rpc.ConnectError(stopped))
	case told != nil:
		return fmt.Errorf("the files are gone, but the server could not be told (%s); run `prosa disk apply` again", rpc.ConnectError(told))
	case d.errs > 0:
		return fmt.Errorf("finished with %d errors", d.errs)
	}
	return nil
}

func (d *diskApply) report(ctx context.Context, finished bool) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	d.told = time.Now()
	_, err := d.disk.ReportDiskScan(ctx, connect.NewRequest(&prosav1.ReportDiskScanRequest{
		ScanId: d.scanID, ConfirmedAt: d.confirmed, Results: d.untold, Finished: finished,
	}))
	if err == nil {
		d.untold = nil
	}
	return err
}

func (d *diskApply) note(text string) {
	if d.live {
		d.notes = append(d.notes, text)
	} else if !g.JSON {
		fmt.Fprintln(os.Stderr, render.Visible(text))
	}
}

func (d *diskApply) progress(done int) {
	if d.live {
		fmt.Fprintf(os.Stderr, "\r\x1b[Kremoving  %d / %d · %s reclaimed", done, d.total, humanBytes(d.freed))
	}
}

func (d *diskApply) clear() {
	if d.live {
		fmt.Fprint(os.Stderr, "\r\x1b[K")
	}
}

// item removes the files of one item. All of it has to be as it was, and the server has to
// hold every session of it. What the server does not hold goes last, and only when the rest
// is gone.
func (d *diskApply) item(ctx context.Context, item disk.Item) (int64, error) {
	if err := asScanned(item); err != nil {
		return 0, err
	}
	if d.added[item.Number] {
		return 0, &kept{diskChanged, errors.New("the session has new files since the scan")}
	}
	held := map[string]store.PruneCandidate{}
	files := item.Files
	if slices.ContainsFunc(files, func(f disk.File) bool { return f.Part == disk.Extra }) {
		// Extras have no backup. Every transcript must still have one,
		// even when only the extras were selected.
		files = slices.Concat(files, item.Stay)
	}
	for _, f := range files {
		c, done := held[f.Session]
		if !done {
			var err error
			if c, err = d.confirm(ctx, f.Session); err != nil {
				return 0, err
			}
			held[f.Session] = c
		}
		if f.Hash != "" && f.Hash != c.RawHash {
			return 0, &kept{diskChanged, errors.New("prosa has another version of it since the scan")}
		}
		if f.Part == disk.Copy && f.Path != c.RawPath {
			return 0, &kept{diskChanged, errors.New("prosa's copy moved since the scan")}
		}
	}
	// Verify the entire group before unlinking the first file. Checking
	// each file only as it goes would discover a damaged copy too late.
	for _, f := range slices.Concat(item.Files, item.Stay) {
		if f.Hash == "" {
			continue
		}
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		hash, _, err := importerutil.HashAndSize(f.Path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return 0, err
		}
		if hash != f.Hash {
			return 0, &kept{diskChanged, errors.New("a file differs from the version sent to the server")}
		}
	}
	if err := asScanned(item); err != nil { // the checks may have taken a while
		return 0, err
	}

	var freed int64
	var failed error
	for _, part := range disk.Parts {
		if part == disk.Extra && failed != nil {
			break
		}
		for _, f := range item.Files {
			if f.Part != part {
				continue
			}
			err := d.remove(ctx, f, held[f.Session])
			if ctx.Err() != nil {
				return freed, ctx.Err()
			}
			if err == nil {
				freed += f.Size
			} else if failed == nil || !errors.As(err, new(*kept)) {
				failed = err
			}
		}
	}
	return freed, failed
}

// asScanned looks at every file of an item, also at those that stay:
// somebody who goes on with a session needs all of it. Files that are gone are fine, since
// an interrupted run may have removed them.
func asScanned(item disk.Item) error {
	for _, f := range slices.Concat(item.Files, item.Stay) {
		info, err := os.Lstat(f.Path)
		if errors.Is(err, fs.ErrNotExist) {
			if f.Part == disk.Copy {
				continue
			}
			if _, err := os.Stat(f.Root); errors.Is(err, fs.ErrNotExist) {
				return &kept{diskChanged, fmt.Errorf("the folder %s is not there anymore", f.Root)}
			}
			continue
		}
		switch {
		case err != nil:
			return err
		case !info.Mode().IsRegular():
			return &kept{diskChanged, errors.New("one of its files is not a regular file anymore")}
		case f.Part != disk.Copy && time.Since(info.ModTime()) < disk.InUse:
			return &kept{diskRecent, errors.New("the agent wrote to it in the last 24 hours")}
		case info.Size() != f.Size || !info.ModTime().Equal(f.ModTime):
			return &kept{diskChanged, errors.New("its files changed since the scan")}
		}
	}
	return nil
}

// confirm makes sure that the server holds a session as this device has it now.
func (d *diskApply) confirm(ctx context.Context, id string) (store.PruneCandidate, error) {
	sess, err := d.store.GetSession(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return store.PruneCandidate{}, &kept{diskNotHeld, errors.New("prosa does not have this session anymore")}
	}
	if err != nil {
		return store.PruneCandidate{}, err
	}
	c := store.PruneCandidate{
		ID: sess.ID, Agent: sess.Agent, RawPath: sess.RawPath, RawHash: sess.RawHash, RawSize: sess.RawSize,
		LastActivityAt: sess.LastActivityAt, ProjectionVersion: sess.ProjectionVersion,
	}
	if time.Since(c.LastActivityAt) < disk.InUse {
		return c, &kept{diskRecent, errors.New("it was used in the last 24 hours")}
	}
	if err := addUnlisted(ctx, d.sessions, d.serverHas, c); err != nil {
		return c, err
	}
	if err := pruneServerReject(d.serverHas, c); err != nil {
		return c, &kept{diskNotHeld, err}
	}
	if err := confirmHeld(ctx, d.patient, c); err != nil {
		if errors.As(err, new(unanswered)) {
			return c, err
		}
		return c, &kept{diskNotHeld, err}
	}
	return c, nil
}

// remove deletes one file. One that is gone already is fine.
func (d *diskApply) remove(ctx context.Context, f disk.File, c store.PruneCandidate) error {
	switch f.Part {
	case disk.Copy:
		status, err := pruneOne(ctx, d.store, d.serverHas, c)
		if errors.Is(err, errRawChanged) {
			return &kept{diskChanged, err}
		}
		if err == nil && status == "skipped" {
			return d.leftover(ctx, c)
		}
		return err
	case disk.Agent:
		release, err := rawlock.Hold(c.ID)
		if err != nil {
			return err
		}
		defer release()
		return removeUnchanged(f, func(info fs.FileInfo) error {
			if time.Since(info.ModTime()) < disk.InUse {
				return &kept{diskRecent, errors.New("the agent wrote to it in the last 24 hours")}
			}
			hash, _, err := importerutil.HashAndSize(f.Path)
			if err != nil {
				return err
			}
			if hash != c.RawHash {
				return &kept{diskChanged, errors.New("its file changed since it was sent to the server")}
			}
			return nil
		})
	}
	return removeUnchanged(f, func(info fs.FileInfo) error {
		if info.Size() != f.Size || !info.ModTime().Equal(f.ModTime) {
			return &kept{diskChanged, errors.New("a file beside it changed since the scan")}
		}
		return nil
	})
}

// leftover removes a copy that is marked as pruned already. A run that was killed in
// between leaves such a file.
func (d *diskApply) leftover(ctx context.Context, c store.PruneCandidate) error {
	release, err := rawlock.Hold(c.ID)
	if err != nil {
		return err
	}
	defer release()
	now, err := d.store.GetSession(ctx, c.ID)
	if err != nil {
		return err
	}
	if now.PrunedAt == nil || now.RawHash != c.RawHash || now.RawPath != c.RawPath {
		return &kept{diskChanged, errRawChanged}
	}
	if err := confirmRawBytes(c); errors.Is(err, errRawChanged) {
		return &kept{diskChanged, err}
	} else if err != nil {
		return err
	}
	if err := os.Remove(c.RawPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("delete raw: %w", err)
	}
	return nil
}

// removeUnchanged deletes a file of the agent when check passes and nothing touched the
// file meanwhile. It never follows a link.
func removeUnchanged(f disk.File, check func(fs.FileInfo) error) error {
	before, err := os.Lstat(f.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !before.Mode().IsRegular() {
		return &kept{diskChanged, errors.New("its file is not a regular file anymore")}
	}
	if err := check(before); err != nil {
		return err
	}
	after, err := os.Lstat(f.Path)
	if err != nil {
		return err
	}
	if !os.SameFile(before, after) || after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
		return &kept{diskChanged, errors.New("its file changed just now")}
	}
	if err := os.Remove(f.Path); err != nil {
		return fmt.Errorf("remove file of the agent: %w", err)
	}
	// os.Remove refuses a folder with something in it, which ends this.
	for dir := filepath.Dir(f.Path); len(dir) > len(f.Root) && strings.HasPrefix(dir, f.Root+string(filepath.Separator)); dir = filepath.Dir(dir) {
		if os.Remove(dir) != nil {
			break
		}
	}
	return nil
}
