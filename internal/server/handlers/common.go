package handlers

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"connectrpc.com/connect"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/server/auth"
	"github.com/c3-oss/prosa/internal/server/rawstore"
)

// storageError answers for the place of the raw files. A client stops and tries
// again at its next sync when the code is Unavailable. Only who runs the server hears
// where that place is.
func storageError(caller auth.Caller, doing string, err error) error {
	var p *rawstore.Problem
	switch {
	case errors.As(err, &p) && p.Kind != rawstore.Other:
		if !caller.Founder {
			return troubled(connect.CodeUnavailable, fmt.Errorf("the server cannot %s now. Whoever runs it can see why under Settings, Storage", doing), &prosav1.StorageTrouble{Kind: string(p.Kind)})
		}
		return troubled(connect.CodeUnavailable, fmt.Errorf("the server cannot %s. %w", doing, p), troubleProto(p))
	case errors.Is(err, rawstore.ErrNotFound):
		return troubled(connect.CodeDataLoss, errors.New("the raw file is missing from the storage of the server"), &prosav1.StorageTrouble{Kind: "missing"})
	case errors.Is(err, rawstore.ErrDamaged):
		return troubled(connect.CodeDataLoss, errors.New("the raw file on the server is damaged"), &prosav1.StorageTrouble{Kind: "damaged"})
	}
	if !caller.Founder {
		slog.Error("storage: "+doing, "err", err)
		return connect.NewError(connect.CodeInternal, fmt.Errorf("the server could not %s", doing))
	}
	return connect.NewError(connect.CodeInternal, fmt.Errorf("%s: %w", doing, err))
}

// hidePlace leaves of the address of a raw file only its name in the storage, for all
// but who runs the server.
func hidePlace(caller auth.Caller, sessions ...*prosav1.Session) {
	if caller.Founder {
		return
	}
	for _, s := range sessions {
		_, name, found := strings.Cut(s.RawUri, "/"+s.DeviceId+"/")
		if s.RawUri = ""; found {
			s.RawUri = s.DeviceId + "/" + name
		}
	}
}

// troubled is an error with what is wrong as a detail, so that the panel can say it in
// the language of its reader.
func troubled(code connect.Code, err error, t *prosav1.StorageTrouble) error {
	out := connect.NewError(code, err)
	if detail, e := connect.NewErrorDetail(t); e == nil {
		out.AddDetail(detail)
	}
	return out
}

// missingFields returns an error listing required fields the caller omitted.
func missingFields(fields ...string) error {
	return errors.New("missing required fields: " + strings.Join(fields, ", "))
}

// noSession is the answer for a session that is not there and for one that the
// caller may not read, which must look the same.
func noSession(id string) error {
	return connect.NewError(connect.CodeNotFound, fmt.Errorf("no session %s", id))
}

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// containsPattern is the LIKE pattern for text that contains s as written.
func containsPattern(s string) string { return "%" + likeEscaper.Replace(s) + "%" }

// chosenDevices are the devices a request asks for. The list goes before the
// single value.
func chosenDevices(msg interface {
	GetDeviceNames() []string
	GetDeviceName() string
},
) []string {
	if names := msg.GetDeviceNames(); len(names) > 0 {
		return names
	}
	if name := msg.GetDeviceName(); name != "" {
		return []string{name}
	}
	return nil
}

// deviceCond matches the sessions of devices given by ID or by name. A value
// that is an ID means that device only, also when another one is named so.
func deviceCond(arg int) string {
	return fmt.Sprintf(`s.device_id IN (
		SELECT id FROM devices WHERE id = ANY($%[1]d)
		UNION
		SELECT id FROM devices WHERE friendly_name = ANY($%[1]d) AND friendly_name NOT IN (SELECT id FROM devices)
	)`, arg)
}
