package panel

import (
	"cmp"
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"connectrpc.com/connect"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/i18n"
)

// deviceNames maps the ID of each device to the name it was given.
type deviceNames map[string]string

func (p *Panel) loadDeviceNames(ctx context.Context) (deviceNames, error) {
	devices, err := p.listDevices(ctx)
	if err != nil {
		return nil, err
	}
	return newDeviceNames(devices), nil
}

// allDeviceNames is for a session, whoever it is of.
func (p *Panel) allDeviceNames(ctx context.Context) (deviceNames, error) {
	resp, err := p.clients.Devices.List(ctx, connect.NewRequest(&prosav1.DevicesServiceListRequest{}))
	if err != nil {
		return nil, err
	}
	return newDeviceNames(resp.Msg.Devices), nil
}

// listDevices has the devices of the people that a page is about.
func (p *Panel) listDevices(ctx context.Context) ([]*prosav1.Device, error) {
	resp, err := p.clients.Devices.List(ctx, connect.NewRequest(&prosav1.DevicesServiceListRequest{}))
	if err != nil {
		return nil, err
	}
	v := viewerFrom(ctx)
	people, _ := v.about(v.Who)
	return slices.DeleteFunc(resp.Msg.Devices, func(d *prosav1.Device) bool {
		return d.PersonId != "" && len(people) > 0 && !slices.Contains(people, d.PersonId)
	}), nil
}

func newDeviceNames(devices []*prosav1.Device) deviceNames {
	out := make(deviceNames, len(devices))
	for _, d := range devices {
		out[d.Id] = firstNonEmpty(d.FriendlyName, d.Hostname, d.Id)
	}
	return out
}

// deviceNames is loadDeviceNames for pages that can do without the names.
func (p *Panel) deviceNames(r *http.Request) deviceNames {
	names, err := p.loadDeviceNames(r.Context())
	if err != nil {
		slog.Warn("devices.list failed", "path", r.URL.Path, "err", err)
	}
	return names
}

// withDevices returns the names for a page, and its request with IDs in the
// place of names, so that every part of the page means the same devices.
func (p *Panel) withDevices(r *http.Request) (*http.Request, deviceNames) {
	names, q := p.deviceNames(r), r.URL.Query()
	if len(pickDeviceNames(q)) == 0 {
		return r, names
	}
	names.resolve(q)
	r = r.Clone(r.Context())
	r.URL.RawQuery = q.Encode()
	return r, names
}

// of names a device. Two devices with one name are told apart by their ID.
func (d deviceNames) of(id string) string {
	name := firstNonEmpty(d[id], id)
	for other, n := range d {
		if n == name && other != id && name != id {
			return name + " (" + id[:min(8, len(id))] + ")"
		}
	}
	return name
}

func (d deviceNames) compare(a, b string) int {
	return cmp.Or(strings.Compare(d.of(a), d.of(b)), strings.Compare(a, b))
}

// byName orders ids by the names of their devices, in the order of a language.
func (d deviceNames) byName(l *i18n.Locale) func(a, b string) int {
	return func(a, b string) int { return cmp.Or(l.Compare(d.of(a), d.of(b)), strings.Compare(a, b)) }
}

// ids are the devices a filter means. A link may carry a name, which counts
// when no device has it as ID.
func (d deviceNames) ids(chosen []string) []string {
	var out []string
	for _, c := range chosen {
		n := len(out)
		if _, known := d[c]; !known {
			for id, name := range d {
				if name == c {
					out = append(out, id)
				}
			}
		}
		if len(out) == n {
			out = append(out, c)
		}
	}
	slices.SortFunc(out, d.compare)
	return slices.Compact(out)
}

// resolve puts IDs in the place of names in the query of a page.
func (d deviceNames) resolve(q url.Values) {
	if chosen := pickDeviceNames(q); len(chosen) > 0 {
		q["device"] = d.ids(chosen)
	}
}

func (d deviceNames) all() []string {
	out := make([]string, 0, len(d))
	for id := range d {
		out = append(out, id)
	}
	slices.SortFunc(out, d.compare)
	return out
}
