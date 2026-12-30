package handlers

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
	"github.com/c3-oss/prosa/internal/diskchoice"
	"github.com/c3-oss/prosa/internal/server/auth"
)

var (
	diskParts    = []string{"agent", "copy", "extra"}
	diskOutcomes = []string{"removed", "changed", "recent", "not_held", "failed"}
)

// chosenBytes is what an item of the scan c frees with the parts chosen there.
const chosenBytes = `(CASE WHEN 'agent' = ANY(c.parts) THEN i.agent_bytes ELSE 0 END
	+ CASE WHEN 'copy' = ANY(c.parts) THEN i.copy_bytes ELSE 0 END
	+ CASE WHEN 'extra' = ANY(c.parts) THEN i.extra_bytes ELSE 0 END)`

// DiskHandler implements DiskService: the last disk scan of every device, and what the
// owner chose to remove there.
type DiskHandler struct {
	prosav1connect.UnimplementedDiskServiceHandler
	Pool         *pgxpool.Pool
	PanelBaseURL string
}

func NewDiskHandler(pool *pgxpool.Pool, panelBaseURL string) *DiskHandler {
	return &DiskHandler{Pool: pool, PanelBaseURL: strings.TrimRight(panelBaseURL, "/")}
}

func (h *DiskHandler) pageOf(deviceID string) string {
	return h.PanelBaseURL + "/devices/" + url.PathEscape(deviceID) + "/disk"
}

func onlyDevice(ctx context.Context) (string, error) {
	id, ok := auth.DeviceFromContext(ctx)
	if !ok {
		return "", connect.NewError(connect.CodePermissionDenied, errors.New("only a device can do this"))
	}
	return id, nil
}

func onlyOwner(ctx context.Context) error {
	if !auth.IsOwner(ctx) {
		return connect.NewError(connect.CodePermissionDenied, errors.New("only the owner can do this, in the panel"))
	}
	return nil
}

func checkDiskScan(scan *prosav1.DiskScan) error {
	if scan == nil {
		return missingFields("scan")
	}
	seen := make(map[int32]bool, len(scan.Items))
	for _, i := range scan.Items {
		switch {
		case i.Number <= 0 || seen[i.Number]:
			return fmt.Errorf("item number %d is not unique or not positive", i.Number)
		case i.Agent == "" || i.Profile == "" || i.SessionId == "":
			return fmt.Errorf("item %d: %w", i.Number, missingFields("agent", "profile", "session_id"))
		case min(i.Sessions, i.AgentBytes, i.CopyBytes, i.ExtraBytes, i.KeptBytes) < 0:
			return fmt.Errorf("item %d has a negative size", i.Number)
		}
		seen[i.Number] = true
	}
	return nil
}

// CreateDiskScan implements DiskService.
func (h *DiskHandler) CreateDiskScan(ctx context.Context, req *connect.Request[prosav1.CreateDiskScanRequest]) (*connect.Response[prosav1.CreateDiskScanResponse], error) {
	deviceID, err := onlyDevice(ctx)
	if err != nil {
		return nil, err
	}
	scan := req.Msg.Scan
	if err := checkDiskScan(scan); err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}
	id := strings.ToLower(rand.Text())
	err = pgx.BeginFunc(ctx, h.Pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM disk_scans WHERE device_id = $1`, deviceID); err != nil {
			return err
		}
		if _, err := tx.Exec(
			ctx, `INSERT INTO disk_scans (id, device_id, database_bytes, other_bytes) VALUES ($1, $2, $3, $4)`,
			id, deviceID, scan.DatabaseBytes, scan.OtherBytes,
		); err != nil {
			return err
		}
		if _, err := tx.CopyFrom(
			ctx, pgx.Identifier{"disk_scan_profiles"},
			[]string{"scan_id", "position", "agent", "profile", "configured", "removable", "sessions", "agent_bytes", "copy_bytes", "synced_bytes"},
			pgx.CopyFromSlice(len(scan.Profiles), func(n int) ([]any, error) {
				p := scan.Profiles[n]
				return []any{id, n, p.Agent, p.Profile, p.Configured, p.Removable, p.Sessions, p.AgentBytes, p.CopyBytes, p.SyncedBytes}, nil
			}),
		); err != nil {
			return err
		}
		_, err := tx.CopyFrom(
			ctx, pgx.Identifier{"disk_scan_items"},
			[]string{"scan_id", "number", "agent", "profile", "session_id", "sessions", "last_activity_at", "agent_bytes", "copy_bytes", "extra_bytes", "kept_bytes", "kept_reason"},
			pgx.CopyFromSlice(len(scan.Items), func(n int) ([]any, error) {
				i := scan.Items[n]
				var last *time.Time
				if i.LastActivityAt != nil {
					at := i.LastActivityAt.AsTime()
					last = &at
				}
				return []any{id, i.Number, i.Agent, i.Profile, i.SessionId, i.Sessions, last, i.AgentBytes, i.CopyBytes, i.ExtraBytes, i.KeptBytes, i.KeptReason}, nil
			}),
		)
		return err
	})
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("keep disk scan: %w", err))
	}
	return connect.NewResponse(&prosav1.CreateDiskScanResponse{Id: id, Url: h.pageOf(deviceID)}), nil
}

// GetDiskScan implements DiskService.
func (h *DiskHandler) GetDiskScan(ctx context.Context, req *connect.Request[prosav1.GetDiskScanRequest]) (*connect.Response[prosav1.GetDiskScanResponse], error) {
	caller, isDevice := auth.DeviceFromContext(ctx)
	target := req.Msg.DeviceId
	if isDevice && (target == "" || target == "self") {
		target = caller
	}
	if !auth.IsOwner(ctx) && (!isDevice || target != caller) {
		return nil, connect.NewError(connect.CodePermissionDenied, errors.New("a device can only read its own disk scan"))
	}
	if target == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, missingFields("device_id"))
	}
	scan, err := h.lastScan(ctx, target)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("read disk scan: %w", err))
	}
	return connect.NewResponse(&prosav1.GetDiskScanResponse{Scan: scan, Url: h.pageOf(target)}), nil
}

func (h *DiskHandler) lastScan(ctx context.Context, deviceID string) (*prosav1.DiskScan, error) {
	scan := &prosav1.DiskScan{DeviceId: deviceID}
	// One snapshot, so that the choices fit the state of the scan.
	err := pgx.BeginTxFunc(ctx, h.Pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		var created time.Time
		var confirmed, started, finished *time.Time
		err := tx.QueryRow(ctx, `
			SELECT id, created_at, database_bytes, other_bytes, parts, confirmed_at, started_at, finished_at
			FROM disk_scans WHERE device_id = $1`, deviceID).
			Scan(&scan.Id, &created, &scan.DatabaseBytes, &scan.OtherBytes, &scan.Parts, &confirmed, &started, &finished)
		if err != nil {
			return err
		}
		scan.CreatedAt = timestamppb.New(created)
		scan.ConfirmedAt, scan.StartedAt, scan.FinishedAt = whenProto(confirmed), whenProto(started), whenProto(finished)

		rows, err := tx.Query(ctx, `
			SELECT agent, profile, configured, removable, sessions, agent_bytes, copy_bytes, synced_bytes
			FROM disk_scan_profiles WHERE scan_id = $1 ORDER BY position`, scan.Id)
		if err != nil {
			return err
		}
		scan.Profiles, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (*prosav1.DiskProfile, error) {
			p := &prosav1.DiskProfile{}
			return p, row.Scan(&p.Agent, &p.Profile, &p.Configured, &p.Removable, &p.Sessions, &p.AgentBytes, &p.CopyBytes, &p.SyncedBytes)
		})
		if err != nil {
			return err
		}
		rows, err = tx.Query(ctx, `
			SELECT number, agent, profile, session_id, sessions, last_activity_at, agent_bytes, copy_bytes,
			       extra_bytes, kept_bytes, kept_reason, chosen, outcome, freed_bytes
			FROM disk_scan_items WHERE scan_id = $1 ORDER BY number`, scan.Id)
		if err != nil {
			return err
		}
		scan.Items, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (*prosav1.DiskItem, error) {
			i := &prosav1.DiskItem{}
			var last *time.Time
			err := row.Scan(&i.Number, &i.Agent, &i.Profile, &i.SessionId, &i.Sessions, &last, &i.AgentBytes, &i.CopyBytes,
				&i.ExtraBytes, &i.KeptBytes, &i.KeptReason, &i.Chosen, &i.Outcome, &i.FreedBytes)
			i.LastActivityAt = whenProto(last)
			return i, err
		})
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return scan, err
}

// diskState is how far a scan is.
type diskState struct {
	device    string
	confirmed *time.Time
	started   bool
}

// withScan runs change while nothing else changes the scan.
func (h *DiskHandler) withScan(ctx context.Context, id string, change func(pgx.Tx, diskState) error) error {
	if id == "" {
		return connect.NewError(connect.CodeInvalidArgument, missingFields("scan_id"))
	}
	err := pgx.BeginFunc(ctx, h.Pool, func(tx pgx.Tx) error {
		var at diskState
		err := tx.QueryRow(ctx, `
			SELECT device_id, confirmed_at, started_at IS NOT NULL
			FROM disk_scans WHERE id = $1 FOR UPDATE`, id).Scan(&at.device, &at.confirmed, &at.started)
		if errors.Is(err, pgx.ErrNoRows) {
			return connect.NewError(connect.CodeNotFound, errors.New("the device has a newer disk scan"))
		}
		if err != nil {
			return err
		}
		return change(tx, at)
	})
	if err != nil && !errors.As(err, new(*connect.Error)) {
		return connect.NewError(connect.CodeInternal, fmt.Errorf("change disk scan: %w", err))
	}
	return err
}

func (d diskState) open() error {
	if d.confirmed != nil {
		return connect.NewError(connect.CodeFailedPrecondition, errors.New("this disk scan is confirmed already"))
	}
	return nil
}

// ChooseDiskItems implements DiskService.
func (h *DiskHandler) ChooseDiskItems(ctx context.Context, req *connect.Request[prosav1.ChooseDiskItemsRequest]) (*connect.Response[prosav1.ChooseDiskItemsResponse], error) {
	if err := onlyOwner(ctx); err != nil {
		return nil, err
	}
	err := h.withScan(ctx, req.Msg.ScanId, func(tx pgx.Tx, at diskState) error {
		if err := at.open(); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `
			UPDATE disk_scan_items SET chosen = $3
			WHERE scan_id = $1 AND number = ANY($2) AND agent_bytes + copy_bytes + extra_bytes > 0`,
			req.Msg.ScanId, req.Msg.Numbers, req.Msg.Chosen)
		return err
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&prosav1.ChooseDiskItemsResponse{}), nil
}

// ChooseDiskParts implements DiskService.
func (h *DiskHandler) ChooseDiskParts(ctx context.Context, req *connect.Request[prosav1.ChooseDiskPartsRequest]) (*connect.Response[prosav1.ChooseDiskPartsResponse], error) {
	if err := onlyOwner(ctx); err != nil {
		return nil, err
	}
	parts := []string{}
	for _, part := range diskParts {
		if slices.Contains(req.Msg.Parts, part) {
			parts = append(parts, part)
		}
	}
	for _, part := range req.Msg.Parts {
		if !slices.Contains(diskParts, part) {
			return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("unknown part %q", part))
		}
	}
	err := h.withScan(ctx, req.Msg.ScanId, func(tx pgx.Tx, at diskState) error {
		if err := at.open(); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE disk_scans SET parts = $2 WHERE id = $1`, req.Msg.ScanId, parts)
		return err
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&prosav1.ChooseDiskPartsResponse{}), nil
}

// ConfirmDiskScan implements DiskService.
func (h *DiskHandler) ConfirmDiskScan(ctx context.Context, req *connect.Request[prosav1.ConfirmDiskScanRequest]) (*connect.Response[prosav1.ConfirmDiskScanResponse], error) {
	if err := onlyOwner(ctx); err != nil {
		return nil, err
	}
	err := h.withScan(ctx, req.Msg.ScanId, func(tx pgx.Tx, at diskState) error {
		if !req.Msg.Confirmed {
			if at.started {
				return connect.NewError(connect.CodeFailedPrecondition, errors.New("the device has begun to remove files"))
			}
			_, err := tx.Exec(ctx, `UPDATE disk_scans SET confirmed_at = NULL WHERE id = $1`, req.Msg.ScanId)
			return err
		}
		if err := at.open(); err != nil {
			return err
		}
		var parts []string
		var numbers []int32
		var bytes int64
		err := tx.QueryRow(ctx, `
			SELECT c.parts, array_agg(i.number), SUM(`+chosenBytes+`)::BIGINT
			FROM disk_scan_items i JOIN disk_scans c ON c.id = i.scan_id
			WHERE i.scan_id = $1 AND i.chosen AND `+chosenBytes+` > 0
			GROUP BY c.id`, req.Msg.ScanId).Scan(&parts, &numbers, &bytes)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return connect.NewError(connect.CodeFailedPrecondition, errors.New("nothing is chosen"))
		case err != nil:
			return err
		case int64(len(numbers)) != req.Msg.Items || bytes != req.Msg.Bytes || diskchoice.Selection(parts, numbers) != req.Msg.Selection:
			return connect.NewError(connect.CodeAborted, errors.New("the choice has changed since it was shown"))
		}
		_, err = tx.Exec(ctx, `UPDATE disk_scans SET confirmed_at = NOW() WHERE id = $1`, req.Msg.ScanId)
		return err
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&prosav1.ConfirmDiskScanResponse{}), nil
}

// ReportDiskScan implements DiskService.
func (h *DiskHandler) ReportDiskScan(ctx context.Context, req *connect.Request[prosav1.ReportDiskScanRequest]) (*connect.Response[prosav1.ReportDiskScanResponse], error) {
	deviceID, err := onlyDevice(ctx)
	if err != nil {
		return nil, err
	}
	numbers, outcomes, freed := []int32{}, []string{}, []int64{}
	for _, r := range req.Msg.Results {
		if !slices.Contains(diskOutcomes, r.Outcome) || r.FreedBytes < 0 {
			return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("item %d has an unknown outcome", r.Number))
		}
		numbers, outcomes, freed = append(numbers, r.Number), append(outcomes, r.Outcome), append(freed, r.FreedBytes)
	}
	err = h.withScan(ctx, req.Msg.ScanId, func(tx pgx.Tx, at diskState) error {
		if at.device != deviceID {
			return connect.NewError(connect.CodePermissionDenied, errors.New("this disk scan is of another device"))
		}
		if at.confirmed == nil {
			return connect.NewError(connect.CodeFailedPrecondition, errors.New("this disk scan is not confirmed"))
		}
		if acted := req.Msg.ConfirmedAt; acted == nil || !acted.AsTime().Equal(*at.confirmed) {
			return connect.NewError(connect.CodeAborted, errors.New("the choice was changed and confirmed again since the device read it"))
		}
		if _, err := tx.Exec(ctx, `
			UPDATE disk_scans SET started_at = COALESCE(started_at, NOW()),
			       finished_at = CASE WHEN $2 THEN COALESCE(finished_at, NOW()) ELSE finished_at END
			WHERE id = $1`, req.Msg.ScanId, req.Msg.Finished); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `
			UPDATE disk_scan_items i SET outcome = r.outcome, freed_bytes = r.freed
			FROM unnest($2::INTEGER[], $3::TEXT[], $4::BIGINT[]) AS r(number, outcome, freed)
			WHERE i.scan_id = $1 AND i.number = r.number AND i.chosen`, req.Msg.ScanId, numbers, outcomes, freed)
		return err
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&prosav1.ReportDiskScanResponse{}), nil
}
