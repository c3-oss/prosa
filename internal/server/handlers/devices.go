package handlers

import (
	"context"
	"errors"
	"fmt"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
	"github.com/c3-oss/prosa/internal/server/auth"
)

// DevicesHandler implements the DevicesService Connect interface.
type DevicesHandler struct {
	prosav1connect.UnimplementedDevicesServiceHandler
	Pool *pgxpool.Pool
}

func NewDevicesHandler(pool *pgxpool.Pool) *DevicesHandler {
	return &DevicesHandler{Pool: pool}
}

// List returns the devices of the caller, also the revoked ones, and the names
// of those with a session of someone else that the caller may read.
func (h *DevicesHandler) List(ctx context.Context, _ *connect.Request[prosav1.DevicesServiceListRequest]) (*connect.Response[prosav1.DevicesServiceListResponse], error) {
	caller := auth.CallerFrom(ctx)
	rows, err := caller.Scope.Reader(h.Pool).Query(ctx, `
		SELECT d.id, d.hostname, d.friendly_name, d.fingerprinted_at, d.last_sync,
		       COALESCE(s.cnt, 0) AS sessions,
		       d.revoked_at IS NOT NULL AS revoked, d.person_id
		FROM devices d
		LEFT JOIN (
			SELECT device_id, COUNT(*) AS cnt FROM sessions WHERE readable GROUP BY device_id
		) s ON s.device_id = d.id
		WHERE d.person_id = $1 OR s.cnt > 0
		ORDER BY d.fingerprinted_at DESC NULLS LAST, d.id
	`, caller.Person)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	devices, err := pgx.CollectRows(rows, scanDevice)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	for i, d := range devices {
		if d.PersonId != caller.Person {
			devices[i] = &prosav1.Device{Id: d.Id, FriendlyName: d.FriendlyName, PersonId: d.PersonId}
		}
	}
	return connect.NewResponse(&prosav1.DevicesServiceListResponse{Devices: devices}), nil
}

func scanDevice(row pgx.CollectableRow) (*prosav1.Device, error) {
	var (
		d             prosav1.Device
		fingerprinted time.Time
		lastSync      *time.Time
	)
	if err := row.Scan(&d.Id, &d.Hostname, &d.FriendlyName, &fingerprinted, &lastSync, &d.Sessions, &d.Revoked, &d.PersonId); err != nil {
		return nil, err
	}
	d.FingerprintedAt = timestamppb.New(fingerprinted)
	if lastSync != nil {
		d.LastSync = timestamppb.New(*lastSync)
	}
	return &d, nil
}

// targetDevice is the device that a call is about. A device may only name
// itself, and a person only their own ones.
func targetDevice(caller auth.Caller, id string) (string, error) {
	if caller.Device == "" {
		if id == "" || id == "self" {
			return "", connect.NewError(connect.CodeInvalidArgument, missingFields("id"))
		}
		return id, nil
	}
	if id != "" && id != "self" && id != caller.Device {
		return "", connect.NewError(connect.CodePermissionDenied, errors.New("a device can only change itself"))
	}
	return caller.Device, nil
}

func noDevice(id string) error {
	return connect.NewError(connect.CodeNotFound, fmt.Errorf("no device %s", id))
}

// Rename sets devices.friendly_name. Accepts id="self" → caller's id.
func (h *DevicesHandler) Rename(ctx context.Context, req *connect.Request[prosav1.RenameRequest]) (*connect.Response[prosav1.RenameResponse], error) {
	caller := auth.CallerFrom(ctx)
	target, err := targetDevice(caller, req.Msg.Id)
	if err != nil {
		return nil, err
	}
	if req.Msg.FriendlyName == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, missingFields("friendly_name"))
	}
	rows, err := h.Pool.Query(ctx, `
		UPDATE devices SET friendly_name = $1 WHERE id = $2 AND organization_id = $3 AND person_id = $4
		RETURNING id, hostname, friendly_name, fingerprinted_at, last_sync,
		          (SELECT COUNT(*) FROM sessions s WHERE s.device_id = devices.id), revoked_at IS NOT NULL, person_id`,
		req.Msg.FriendlyName, target, caller.Organization, caller.Person)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	d, err := pgx.CollectExactlyOneRow(rows, scanDevice)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, noDevice(target)
	}
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	return connect.NewResponse(&prosav1.RenameResponse{Device: d}), nil
}

// Revoke marks all device_tokens for the target as revoked and stamps
// devices.revoked_at.
func (h *DevicesHandler) Revoke(ctx context.Context, req *connect.Request[prosav1.RevokeRequest]) (*connect.Response[prosav1.RevokeResponse], error) {
	caller := auth.CallerFrom(ctx)
	target, err := targetDevice(caller, req.Msg.Id)
	if err != nil {
		return nil, err
	}
	err = pgx.BeginFunc(ctx, h.Pool, func(tx pgx.Tx) error {
		if err := auth.Hold(ctx, tx, caller.Organization, caller.Person); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE devices SET revoked_at = NOW() WHERE id = $1 AND organization_id = $2 AND person_id = $3`,
			target, caller.Organization, caller.Person)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return noDevice(target)
		}
		_, err = tx.Exec(ctx, `UPDATE device_tokens SET revoked_at = NOW() WHERE device_id = $1 AND revoked_at IS NULL`, target)
		return err
	})
	if err != nil {
		return nil, asConnect(err)
	}
	return connect.NewResponse(&prosav1.RevokeResponse{}), nil
}
