package render

import "strings"

// DeviceLabel translates a device fingerprint into the human label
// used in the timeline / search rows. When the caller has a populated
// map (id → friendly_name), the mapped value wins — trimmed to its
// first dot segment so FQDN-style hostnames ("ip-10-0-0-1.ec2.internal")
// read like `hostname -s`. Otherwise we fall back to the first 7 hex
// chars + "…", which at least signals the shape of the id while
// staying narrow enough for the row layout.
//
// The fallback should never be hit in practice — `prosa sync`
// upserts a device row before any session writes — but we keep it
// defensive for sessions loaded from external stores.
func DeviceLabel(m map[string]string, id string) string {
	if name, ok := m[id]; ok && name != "" {
		if i := strings.IndexByte(name, '.'); i > 0 {
			name = name[:i]
		}
		return Visible(name)
	}
	if len(id) <= 7 {
		return Visible(id)
	}
	return Visible(id[:7]) + "…"
}
