package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"time"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/cli/render"
	"github.com/c3-oss/prosa/internal/cli/rpc"
	"github.com/c3-oss/prosa/internal/disk"
	"github.com/c3-oss/prosa/internal/paths"
	"github.com/c3-oss/prosa/internal/profiles"
	"github.com/c3-oss/prosa/internal/store"
	"github.com/c3-oss/prosa/pkg/importer"
)

func newDiskCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "disk",
		Short: "Show the disk space that sessions take, and choose what to remove",
		Long: "disk shows how much space each profile takes on this computer, how much of it\n" +
			"the server has too, and how much can go. It reads local files only.\n\n" +
			"To free space:\n" +
			"  1. `prosa disk scan` sends these numbers to the server and prints a link.\n" +
			"  2. In the panel, choose the sessions to remove and confirm.\n" +
			"  3. `prosa disk apply` removes them from this computer.",
		Args: cobra.NoArgs,
		RunE: runDisk,
	}
	cmd.AddCommand(newDiskScanCmd())
	cmd.AddCommand(newDiskApplyCmd())
	return cmd
}

func newDiskScanCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "scan",
		Short: "Send what is on this disk to the server and print a link to choose there",
		Long: "scan sends the size of every session to the server, without the paths of its\n" +
			"files, and prints a link to the panel, where you choose what to remove. Nothing\n" +
			"is removed before you confirm there and run `prosa disk apply` here. A new scan\n" +
			"replaces the last one of this computer.",
		Args: cobra.NoArgs,
		RunE: runDiskScan,
	}
}

// diskProfileJSON is a line of `prosa disk --json` for each profile.
type diskProfileJSON struct {
	Type           string `json:"type"` // always "profile"
	Agent          string `json:"agent"`
	Profile        string `json:"profile"`
	Sessions       int    `json:"sessions"`
	AgentBytes     int64  `json:"agent_bytes"`
	CopyBytes      int64  `json:"copy_bytes"`
	SyncedBytes    int64  `json:"synced_bytes"`
	RemovableBytes int64  `json:"removable_bytes"`
	OnlyHereBytes  int64  `json:"only_here_bytes"` // can go, but the server does not have it
}

// diskTotalJSON is the last line of `prosa disk --json`.
type diskTotalJSON struct {
	Type           string `json:"type"` // always "summary"
	Sessions       int    `json:"sessions"`
	UsedBytes      int64  `json:"used_bytes"`
	AgentBytes     int64  `json:"agent_bytes"`
	CopyBytes      int64  `json:"copy_bytes"`
	DatabaseBytes  int64  `json:"database_bytes"`
	OtherBytes     int64  `json:"other_bytes"`
	SyncedBytes    int64  `json:"synced_bytes"`
	RemovableBytes int64  `json:"removable_bytes"`
	OnlyHereBytes  int64  `json:"only_here_bytes"`
}

// diskScanJSON is what `prosa disk scan --json` prints.
type diskScanJSON struct {
	ID             string `json:"id"`
	URL            string `json:"url"`
	Sessions       int    `json:"sessions"`
	UsedBytes      int64  `json:"used_bytes"`
	SyncedBytes    int64  `json:"synced_bytes"`
	RemovableBytes int64  `json:"removable_bytes"`
	OnlyHereBytes  int64  `json:"only_here_bytes"`
}

// rejectDiskFlags refuses the filters that would be ignored.
func rejectDiskFlags(cmd *cobra.Command, also ...string) error {
	for _, name := range append([]string{"last", "since", "between", "project", "device", "all", "remote"}, also...) {
		if cmd.Flags().Changed(name) {
			return fmt.Errorf("%s does not accept --%s", cmd.CommandPath()[len("prosa "):], name)
		}
	}
	for _, name := range []string{"agent", "profile"} {
		if f := cmd.Flags().Lookup(name); f != nil && f.Changed && f.Value.String() == "" {
			return fmt.Errorf("--%s is empty", name)
		}
	}
	return nil
}

func measureDisk(ctx context.Context, recheck []disk.Item) (*disk.Report, error) {
	cfg, err := profiles.Load()
	if err != nil {
		return nil, fmt.Errorf("load profiles: %w", err)
	}
	home, err := paths.Home()
	if err != nil {
		return nil, err
	}
	in := disk.Input{
		Importers: registeredImporters(), Profiles: cfg, Home: home, Now: time.Now(),
		OnlyAgent: g.Agent, OnlyProfile: g.Profile, Recheck: recheck,
		NoUsage: func(context.Context, string) (bool, error) { return false, nil },
	}
	storePath, err := paths.StorePath()
	if err != nil {
		return nil, err
	}
	s, err := store.OpenReadOnly(ctx, storePath)
	switch {
	case errors.Is(err, store.ErrStoreNotInitialized): // nothing was imported yet
	case err != nil:
		return nil, err
	default:
		defer func() { _ = s.Close() }()
		if in.Sessions, err = s.ListDiskSessions(ctx); err != nil {
			return nil, err
		}
		in.NoUsage = func(ctx context.Context, id string) (bool, error) {
			hash, _, err := s.LastImportSkip(ctx, id, importer.SkipReasonNoUsage)
			return hash != "", err
		}
	}
	report, err := disk.Measure(ctx, in)
	if err != nil {
		return nil, err
	}
	const shown = 5
	for i, problem := range report.Problems {
		if i == shown {
			fmt.Fprintf(os.Stderr, "and %d more could not be read\n", len(report.Problems)-shown)
			break
		}
		fmt.Fprintln(os.Stderr, "not counted:", render.Visible(problem))
	}
	if g.Profile != "" && len(report.Profiles) == 0 {
		return nil, fmt.Errorf("no profile is called %q; `prosa profiles list` shows them", g.Profile)
	}
	return report, nil
}

func runDisk(cmd *cobra.Command, _ []string) error {
	if err := rejectDiskFlags(cmd); err != nil {
		return err
	}
	report, err := measureDisk(rpc.ContextOrBackground(cmd.Context()), nil)
	if err != nil {
		return err
	}
	if g.JSON {
		return writeDiskJSON(os.Stdout, report)
	}
	if err := writeDiskTable(os.Stdout, report, IsInteractive()); err != nil {
		return err
	}
	sum := report.Totals()
	if sum.ExtraBytes > 0 {
		fmt.Fprintf(os.Stderr, "%s more can go, such as saved tool output, but the server does not have it.\n", humanBytes(sum.ExtraBytes))
	}
	switch {
	case sum.FreeBytes > 0:
		fmt.Fprintln(os.Stderr, "Run `prosa disk scan` to choose what to remove.")
	case sum.SyncedBytes == 0 && sum.Sessions > 0:
		fmt.Fprintln(os.Stderr, "Only sessions on a server can go. Run `prosa login --server <URL>`, then `prosa sync`.")
	}
	return nil
}

func writeDiskJSON(w io.Writer, r *disk.Report) error {
	enc := json.NewEncoder(w)
	for _, p := range r.Profiles {
		if err := enc.Encode(diskProfileJSON{
			Type: "profile", Agent: p.Agent, Profile: p.Name, Sessions: p.Sessions, AgentBytes: p.AgentBytes, CopyBytes: p.CopyBytes,
			SyncedBytes: p.SyncedBytes, RemovableBytes: p.FreeBytes, OnlyHereBytes: p.ExtraBytes,
		}); err != nil {
			return err
		}
	}
	sum := r.Totals()
	return enc.Encode(diskTotalJSON{
		Type: "summary", Sessions: sum.Sessions, UsedBytes: r.Used(), AgentBytes: sum.AgentBytes, CopyBytes: sum.CopyBytes,
		DatabaseBytes: r.DatabaseBytes, OtherBytes: r.OtherBytes, SyncedBytes: sum.SyncedBytes,
		RemovableBytes: sum.FreeBytes, OnlyHereBytes: sum.ExtraBytes,
	})
}

func writeDiskTable(w io.Writer, r *disk.Report, interactive bool) error {
	cols := []render.TableColumn{
		{Header: "AGENT"},
		{Header: "PROFILE"},
		{Header: "SESSIONS", Right: true},
		{Header: "AGENT FILES", Right: true},
		{Header: "PROSA FILES", Right: true},
		{Header: "ON SERVER", Right: true},
		{Header: "CAN GO", Right: true},
	}
	size := func(n int64) render.TableCell {
		if n == 0 {
			return render.TableCell{Text: "-", Style: render.StyleMuted}
		}
		return render.Cell(humanBytes(n))
	}
	row := func(agent, profile string, p disk.Profile) []render.TableCell {
		free := size(p.FreeBytes)
		if p.FreeBytes > 0 {
			free.Style = render.StyleAccent
		}
		sessions := size(0)
		if p.Sessions > 0 {
			sessions = render.Cell(strconv.Itoa(p.Sessions))
		}
		return []render.TableCell{
			render.Cell(agent), render.Cell(profile), sessions, size(p.AgentBytes), size(p.CopyBytes), size(p.SyncedBytes), free,
		}
	}
	var rows [][]render.TableCell
	for _, p := range r.Profiles {
		if p.AgentBytes+p.CopyBytes > 0 {
			rows = append(rows, row(p.Agent, p.Name, p))
		}
	}
	if r.DatabaseBytes > 0 {
		rows = append(rows, row("prosa", "(database)", disk.Profile{CopyBytes: r.DatabaseBytes}))
	}
	if r.OtherBytes > 0 {
		rows = append(rows, row("prosa", "(other files)", disk.Profile{CopyBytes: r.OtherBytes}))
	}
	if len(rows) == 0 {
		fmt.Fprintln(os.Stderr, "No sessions on this computer.")
		return nil
	}
	sum := r.Totals()
	sum.CopyBytes += r.DatabaseBytes + r.OtherBytes
	rows = append(rows, row("total", "", sum))
	return render.Table(w, cols, rows, interactive)
}

// loadDiskAuth is for the commands that need the server.
func loadDiskAuth() (rpc.AuthFile, error) {
	a, err := rpc.LoadAuth()
	if errors.Is(err, os.ErrNotExist) {
		return a, errors.New("this needs a server, where you choose what to remove — run `prosa login --server <URL>` first")
	}
	return a, err
}

func diskServerError(server, doing string, err error) error {
	switch {
	case connect.CodeOf(err) == connect.CodeUnimplemented:
		return fmt.Errorf("the server at %s is older than this prosa and cannot do this; update it first", server)
	case isRemoteUnavailable(err):
		return fmt.Errorf("server unavailable at %s: %s", server, rpc.ConnectError(err))
	}
	return fmt.Errorf("%s: %s", doing, rpc.ConnectError(err))
}

func runDiskScan(cmd *cobra.Command, _ []string) error {
	ctx := rpc.ContextOrBackground(cmd.Context())
	if err := rejectDiskFlags(cmd); err != nil {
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
	report, err := measureDisk(ctx, nil)
	if err != nil {
		return err
	}
	if len(report.Items) == 0 {
		return errors.New("no sessions on this computer")
	}
	server := rpc.NormalizeServerURL(a.Server)
	made, err := rpc.Disk(server, a.Token).CreateDiskScan(ctx, connect.NewRequest(&prosav1.CreateDiskScanRequest{Scan: diskScanProto(report)}))
	if err != nil {
		return diskServerError(server, "send the scan", err)
	}
	if err := disk.NewPlan(report, server, made.Msg.Id, made.Msg.Url, time.Now().UTC()).Save(); err != nil {
		return fmt.Errorf("keep the scan for `prosa disk apply`: %w", err)
	}

	sum := report.Totals()
	if g.JSON {
		return json.NewEncoder(os.Stdout).Encode(diskScanJSON{
			ID: made.Msg.Id, URL: made.Msg.Url, Sessions: sum.Sessions, UsedBytes: report.Used(),
			SyncedBytes: sum.SyncedBytes, RemovableBytes: sum.FreeBytes, OnlyHereBytes: sum.ExtraBytes,
		})
	}
	fmt.Fprintf(os.Stderr, "%d sessions · %s used · %s on the server · %s can go\n",
		sum.Sessions, humanBytes(report.Used()), humanBytes(sum.SyncedBytes), humanBytes(sum.FreeBytes))
	unsynced := 0
	for _, item := range report.Items {
		if item.Why == disk.Unsynced {
			unsynced++
		}
	}
	if unsynced > 0 {
		fmt.Fprintf(os.Stderr, "%d sessions stay because the server does not have their latest version. To include them, run `prosa sync` and scan again.\n", unsynced)
	}
	fmt.Fprintln(os.Stderr, "Choose what to remove here, then run `prosa disk apply`:")
	fmt.Fprintln(os.Stdout, made.Msg.Url)
	return nil
}

// diskScanProto is the report without the path of any file.
func diskScanProto(r *disk.Report) *prosav1.DiskScan {
	out := &prosav1.DiskScan{DatabaseBytes: r.DatabaseBytes, OtherBytes: r.OtherBytes}
	for _, p := range r.Profiles {
		if p.AgentBytes+p.CopyBytes == 0 {
			continue
		}
		out.Profiles = append(out.Profiles, &prosav1.DiskProfile{
			Agent: p.Agent, Profile: p.Name, Configured: p.Configured, Removable: p.Removable, Sessions: int64(p.Sessions),
			AgentBytes: p.AgentBytes, CopyBytes: p.CopyBytes, SyncedBytes: p.SyncedBytes,
		})
	}
	for _, i := range r.Items {
		item := &prosav1.DiskItem{
			Number: int32(i.Number), Agent: i.Agent, Profile: i.Profile, SessionId: i.Session, Sessions: int64(i.Sessions),
			AgentBytes: i.Free(disk.Agent), CopyBytes: i.Free(disk.Copy), ExtraBytes: i.Free(disk.Extra), KeptBytes: i.Kept, KeptReason: i.Why,
		}
		if !i.LastActivity.IsZero() {
			item.LastActivityAt = timestamppb.New(i.LastActivity)
		}
		out.Items = append(out.Items, item)
	}
	return out
}
