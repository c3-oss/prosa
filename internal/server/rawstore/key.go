package rawstore

import (
	"crypto/rand"
	"path"
	"time"
)

// NewKey is a key that no other file has. A place puts its id in front of the last part:
//
//	<device-id>/<agent>/<YYYY>/<MM>/<session-id>/<random>.<ext>
func NewKey(device, agent, session string, started time.Time) string {
	if started.IsZero() {
		started = time.Now()
	}
	return path.Join(device, agent, started.UTC().Format("2006/01"), session, rand.Text()+extension(agent))
}

func extension(agent string) string {
	switch agent {
	case "claude-code", "codex", "hermes", "grok-build", "opencode":
		return ".jsonl"
	case "gemini":
		return ".json"
	case "cursor", "antigravity":
		return ".db"
	}
	return ".bin"
}
