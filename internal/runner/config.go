// Package runner starts agents on this machine for prosa, inside what its
// owner allows in a local file. It asks the server for work, so it opens no
// port, and it checks every order again by itself.
package runner

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/c3-oss/prosa/internal/paths"
	"github.com/c3-oss/prosa/internal/runs"
)

// Config is what the owner of this machine allows. Nothing that the server
// sends can change it.
type Config struct {
	Folders     []string `json:"folders"`
	Agents      []string `json:"agents,omitempty"` // empty allows every agent found
	Freedom     string   `json:"freedom"`          // the most a run may have
	MaxRunning  int      `json:"max_running"`
	MaxCostRun  float64  `json:"max_cost_run"` // dollars, 0 for no limit
	MaxCostDay  float64  `json:"max_cost_day"`
	FromDevices bool     `json:"from_devices"`
	// Skills are the ones with more than text that agents may bring here.
	Skills []AllowedSkill `json:"skills,omitempty"`
}

// DefaultConfig allows no folder, and agents there only look.
func DefaultConfig() Config {
	return Config{Freedom: runs.Look, MaxRunning: 3, MaxCostRun: 5, MaxCostDay: 25}
}

// ConfigPath is the file with what this machine allows.
func ConfigPath() (string, error) {
	home, err := paths.ConfigHome()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "runner.json"), nil
}

// LoadConfig reads the file. A file that cannot be read allows nothing.
func LoadConfig() (Config, error) {
	path, err := ConfigPath()
	if err != nil {
		return Config{}, err
	}
	body, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return DefaultConfig(), nil
	}
	if err != nil {
		return Config{}, err
	}
	c := DefaultConfig()
	if err := json.Unmarshal(body, &c); err != nil {
		return Config{}, fmt.Errorf("%s cannot be read: %w", path, err)
	}
	if !runs.ValidFreedom(c.Freedom) {
		return Config{}, fmt.Errorf("%s: freedom is look, edit or full, not %q", path, c.Freedom)
	}
	if c.MaxRunning < 1 || c.MaxCostRun < 0 || c.MaxCostDay < 0 {
		return Config{}, fmt.Errorf("%s: a limit is out of range", path)
	}
	for _, f := range c.Folders {
		if err := checkFolder(f); err != nil {
			return Config{}, fmt.Errorf("%s: %w", path, err)
		}
	}
	return c, nil
}

// Save writes the file, for its owner only.
func (c Config) Save() error {
	path, err := ConfigPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return writeJSON(path, c)
}

// Folder makes a folder ready to be allowed: absolute, there, and not so wide
// that it would open everything.
func Folder(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("there is no folder %s", dir)
	}
	if st, err := os.Stat(real); err != nil || !st.IsDir() {
		return "", fmt.Errorf("%s is not a folder", dir)
	}
	return real, checkFolder(real)
}

func checkFolder(dir string) error {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return fmt.Errorf("%q is not a full path", dir)
	}
	home, err := paths.UserHome()
	if err != nil {
		return err
	}
	if real, err := filepath.EvalSymlinks(home); err == nil {
		home = real
	}
	if runs.Below(home, dir) {
		return fmt.Errorf("%s would open your whole home folder to agents. Choose the folder with your projects", dir)
	}
	// Keys, logins and settings live in the hidden folders of a home.
	if rel, err := filepath.Rel(home, dir); err == nil && strings.HasPrefix(rel, ".") && !strings.HasPrefix(rel, "..") {
		return fmt.Errorf("%s is a hidden folder of your home, where keys and settings live. Choose another", dir)
	}
	for _, fn := range []func() (string, error){paths.ConfigHome, paths.Home} {
		if own, err := fn(); err == nil && (runs.Below(dir, own) || runs.Below(own, dir)) {
			return fmt.Errorf("%s holds prosa's own files. Choose another folder", dir)
		}
	}
	return nil
}

// allowed returns the real path of a folder when an allowed one holds it.
func (c Config) allowed(folder string) (string, error) {
	real, err := filepath.EvalSymlinks(folder)
	if err != nil {
		return "", fmt.Errorf("%s is not on this machine any more", folder)
	}
	if slices.ContainsFunc(c.Folders, func(f string) bool { return runs.Below(real, f) }) {
		return real, nil
	}
	return "", fmt.Errorf("%s is not open to prosa on this machine. Run there: prosa runner allow %s", folder, folder)
}

// open says whether a folder is still allowed, also when it is gone.
func (c Config) open(folder string) bool {
	if real, err := filepath.EvalSymlinks(folder); err == nil {
		folder = real
	}
	return slices.ContainsFunc(c.Folders, func(f string) bool { return runs.Below(folder, f) })
}

func (c Config) allowsAgent(name string) bool {
	return len(c.Agents) == 0 || slices.Contains(c.Agents, name)
}

func writeJSON(path string, v any) error {
	body, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(path, append(body, '\n'))
}

// writeFile replaces a file in one step, so a crash leaves the old or the new.
func writeFile(path string, body []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	if _, err = f.Write(body); err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
