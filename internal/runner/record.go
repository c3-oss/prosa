package runner

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
)

// record is what this machine remembers about a run. It is on the disk before
// anything starts, so a restart knows what was going on.
type record struct {
	Run  *runJSON  `json:"run"`
	Work workspace `json:"work"`
	// Started are the messages that were handed to an agent, or are about to
	// be. One of them never starts a second time.
	Started []int64 `json:"started"`
	Message int64   `json:"message"`
	// Before is what the session had cost before this run, and AtStart before
	// this message.
	Before   float64 `json:"before"`
	AtStart  float64 `json:"at_start"`
	Measured bool    `json:"measured"`
	// TurnsBefore is how many turns the session had before this message: -1 until
	// the agent gets it, and nil when nobody knows.
	TurnsBefore *int64 `json:"turns_before,omitempty"`
	Found       bool   `json:"found"` // the agent has a file for the conversation
	// Touched is when the agent of this run wrote to the conversation last.
	Touched  time.Time `json:"touched"`
	Process  process   `json:"process"`
	Order    string    `json:"order,omitempty"`   // to keep, branch or discard, not done yet
	Decided  string    `json:"decided,omitempty"` // the last of these orders that was taken, by its key
	Children []string  `json:"children,omitempty"`
	Rules    []rule    `json:"rules,omitempty"`
	// LastWords are what an agent on a card said last, when it was done.
	LastWords string `json:"last_words,omitempty"`
	Synced    bool   `json:"synced"`   // the server has the whole conversation
	Reported  bool   `json:"reported"` // the server knows how it stands
}

type runJSON struct{ *prosav1.Run }

func (r runJSON) MarshalJSON() ([]byte, error) { return protojson.Marshal(r.Run) }

func (r *runJSON) UnmarshalJSON(body []byte) error {
	r.Run = &prosav1.Run{}
	return (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(body, r.Run)
}

// disk is the folder with the records and the files around them.
type disk struct{ dir string }

func (d disk) path(parts ...string) string {
	return filepath.Join(append([]string{d.dir}, parts...)...)
}

func (d disk) prepare() error {
	for _, dir := range []string{"runs", "cards"} {
		if err := os.MkdirAll(d.path(dir), 0o700); err != nil {
			return err
		}
	}
	return nil
}

func (d disk) save(r *record) error { return writeJSON(d.path("runs", r.Run.Id+".json"), r) }

// files are the records of a kind. Any character may be in the path to them, so
// it is no pattern.
func (d disk) files(kind string) ([]string, error) {
	list, err := os.ReadDir(d.path(kind))
	if err != nil {
		return nil, err
	}
	var out []string
	for _, f := range list {
		if name := f.Name(); strings.HasSuffix(name, ".json") && !strings.Contains(name, ".shim.") {
			out = append(out, d.path(kind, name))
		}
	}
	return out, nil
}

func (d disk) load() ([]*record, error) {
	files, err := d.files("runs")
	if err != nil {
		return nil, err
	}
	var out []*record
	for _, f := range files {
		body, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		r := &record{}
		if json.Unmarshal(body, r) != nil || r.Run == nil || r.Run.Id == "" {
			continue
		}
		out = append(out, r)
	}
	return out, nil
}

// Entry is one line of the log of this machine, which nobody else can change.
type Entry struct {
	At      time.Time `json:"at"`
	Event   string    `json:"event"` // "start", "refuse", "allow", "deny", "end" or an order
	Run     string    `json:"run"`
	Card    string    `json:"card,omitempty"`
	By      string    `json:"by,omitempty"`
	Via     string    `json:"via,omitempty"`
	Agent   string    `json:"agent,omitempty"`
	Folder  string    `json:"folder,omitempty"`
	Freedom string    `json:"freedom,omitempty"`
	Text    string    `json:"text,omitempty"`
	// Skill is the one that was refused.
	Skill *AllowedSkill `json:"skill,omitempty"`
}

const maxLog = 5 << 20

func (d disk) log(e Entry) {
	e.At = time.Now().UTC().Truncate(time.Second)
	if r := []rune(e.Text); len(r) > 500 {
		e.Text = string(r[:500]) + "…"
	}
	path := d.path("log.jsonl")
	if st, err := os.Stat(path); err == nil && st.Size() > maxLog {
		_ = os.Rename(path, d.path("log.1.jsonl"))
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_ = json.NewEncoder(f).Encode(e)
}

// ReadLog returns the last lines of the log, the newest first.
func ReadLog(dir string, most int) ([]Entry, error) {
	var out []Entry
	for _, name := range []string{"log.jsonl", "log.1.jsonl"} {
		body, err := os.ReadFile(filepath.Join(dir, name))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		lines := strings.Split(strings.TrimSpace(string(body)), "\n")
		slices.Reverse(lines)
		for _, line := range lines {
			var e Entry
			if json.Unmarshal([]byte(line), &e) == nil && len(out) < most {
				out = append(out, e)
			}
		}
	}
	return out, nil
}

// spent is what this machine spent today, kept here so that the limit of a
// day holds without the server.
type spent struct {
	Day string  `json:"day"`
	USD float64 `json:"usd"`
}

func (d disk) spentToday() float64 {
	var s spent
	body, err := os.ReadFile(d.path("spent.json"))
	if err != nil || json.Unmarshal(body, &s) != nil || s.Day != time.Now().Format(time.DateOnly) {
		return 0
	}
	return s.USD
}

func (d disk) spend(usd float64) {
	if usd > 0 {
		_ = writeJSON(d.path("spent.json"), spent{Day: time.Now().Format(time.DateOnly), USD: d.spentToday() + usd})
	}
}

// Status is the last thing the runner said about itself.
type Status struct {
	At      time.Time `json:"at"`
	Problem string    `json:"problem,omitempty"`
	// Agents are what the runner found, allowed or not. A terminal may have
	// another PATH and find others. An empty list says that it found none, and nil
	// that it has not said yet.
	Agents []*prosav1.MachineAgent `json:"agents"`
}

// ReadStatus tells how the runner of this machine is doing. On says whether
// one is running now.
func ReadStatus(dir string) (s Status, on bool) {
	path := filepath.Join(dir, "lock")
	lock, err := lockFile(path)
	if err == nil {
		_ = lock.Close()
	}
	on = errors.Is(err, ErrAlreadyOn)
	if body, err := os.ReadFile(filepath.Join(dir, "status.json")); err == nil {
		_ = json.Unmarshal(body, &s)
	}
	if since, err := os.Stat(path); on && err == nil && s.At.Before(since.ModTime()) {
		return Status{}, on
	}
	return s, on
}
