package codex

import (
	"encoding/json"
	"time"

	"github.com/c3-oss/prosa/pkg/session"
)

// copyGap is longer than any pause in the burst that copies a history, and shorter than
// the wait for a first answer.
const copyGap = time.Second

// fork separates what a session used from what it took over from the session it was
// forked from. Depending on its version, Codex copies the history with its counters, goes
// on from the counter without a copy, or copies the history without the counters.
type fork struct {
	forked  bool
	copying bool // the records still come from the other session
	id      string
	last    time.Time
	before  *session.TokenUsage // the counter when the session itself began
}

// meta reads a session_meta payload. Versions without forked_from_id still copy the
// session_meta of the other session, right after the one of the fork.
func (f *fork) meta(payload json.RawMessage, counted bool) {
	var p struct {
		ID           string `json:"id"`
		ForkedFromID string `json:"forked_from_id"`
	}
	_ = json.Unmarshal(payload, &p)
	if p.ID == "" {
		return
	}
	first := f.id == ""
	if first {
		f.id = p.ID
	}
	if !f.forked && !counted && (first && p.ForkedFromID != "" || p.ID != f.id) {
		f.forked, f.copying = true, true
	}
}

func (f *fork) at(t time.Time) {
	if !f.last.IsZero() && t.Sub(f.last) >= copyGap {
		f.copying = false
	}
	f.last = t
}

// turn ends the copy when a turn began after the session. Both ids are UUIDv7, which
// sort by time.
func (f *fork) turn(id string) {
	if isUUIDv7(id) && isUUIDv7(f.id) && id > f.id {
		f.copying = false
	}
}

func isUUIDv7(id string) bool { return len(id) == 36 && id[14] == '7' }

// start returns the counter that the first request of the session adds to. seen is the
// last one that was copied, if any.
func (f *fork) start(seen, total session.TokenUsage, last *tokenUsageJSON) session.TokenUsage {
	if !f.forked || f.before != nil {
		return seen
	}
	if seen == (session.TokenUsage{}) && last != nil {
		seen = total.Sub(last.canonical())
	}
	f.before = &seen
	return seen
}
