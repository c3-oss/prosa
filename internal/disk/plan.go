package disk

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/c3-oss/prosa/internal/paths"
)

const planVersion = 1

// Plan is what this device keeps of its last scan. The server only knows the numbers of
// the items, so nothing but this says which files they are.
type Plan struct {
	Version   int       `json:"version"`
	Server    string    `json:"server"`
	ScanID    string    `json:"scan_id"`
	URL       string    `json:"url"`
	CreatedAt time.Time `json:"created_at"`
	Items     []Item    `json:"items"` // those with files that can go
}

// NewPlan leaves out the items of which everything stays.
func NewPlan(r *Report, server, scanID, url string, now time.Time) Plan {
	p := Plan{Version: planVersion, Server: server, ScanID: scanID, URL: url, CreatedAt: now}
	for _, item := range r.Items {
		if len(item.Files) > 0 {
			p.Items = append(p.Items, item)
		}
	}
	return p
}

// Save replaces the plan of the scan before.
func (p Plan) Save() error {
	final, err := paths.DiskScanPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(final), 0o700); err != nil {
		return err
	}
	body, err := json.Marshal(p)
	if err != nil {
		return err
	}
	tmp := final + ".tmp"
	if err := os.WriteFile(tmp, body, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, final)
}

// LoadPlan returns the plan of the last scan, or os.ErrNotExist.
func LoadPlan() (Plan, error) {
	path, err := paths.DiskScanPath()
	if err != nil {
		return Plan{}, err
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return Plan{}, err
	}
	var p Plan
	if err := json.Unmarshal(body, &p); err != nil {
		return Plan{}, fmt.Errorf("parse %s: %w", path, err)
	}
	if p.Version != planVersion {
		return Plan{}, fmt.Errorf("%s is from another version of prosa; run `prosa disk scan` again", path)
	}
	return p, nil
}
