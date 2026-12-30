package disk

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/c3-oss/prosa/internal/paths"
)

const planVersion = 1

// LockPlan keeps a second scan or apply from replacing the active plan. The
// lock must outlive a rename of the plan, so it has a file of its own.
func LockPlan() (func(), error) {
	path, err := paths.DiskScanPath()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errors.New("another disk scan or apply is running on this computer")
		}
		return nil, fmt.Errorf("lock the disk scan: %w", err)
	}
	return func() { _ = f.Close() }, nil
}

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

// Additions finds groups that gained files since the scan. A new subagent
// need not have written to the parent. A retry may already have removed files.
func (r *Report) Additions(chosen []Item) map[int]bool {
	bySession := map[itemKey]int{}
	byPath := map[string]int{}
	for _, item := range chosen {
		key := profileKey{item.Agent, item.Profile}
		bySession[itemKey{key, item.Session}] = item.Number
		for _, f := range slices.Concat(item.Files, item.Stay) {
			bySession[itemKey{key, f.Session}] = item.Number
			byPath[f.Path] = item.Number
		}
	}
	changed := map[int]bool{}
	for _, item := range r.Items {
		key := profileKey{item.Agent, item.Profile}
		// A new import may have joined groups that used to be separate or
		// given a group the name of a previously unknown parent.
		numbers := map[int]bool{}
		if n := bySession[itemKey{key, item.Session}]; n != 0 {
			numbers[n] = true
		}
		for _, f := range slices.Concat(item.Files, item.Stay) {
			numbers[byPath[f.Path]] = true // zero for a new path
			if n := bySession[itemKey{key, f.Session}]; n != 0 {
				numbers[n] = true
			}
		}
		if len(numbers) > 1 {
			delete(numbers, 0)
			maps.Copy(changed, numbers)
		}
	}
	return changed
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
