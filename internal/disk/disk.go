// Package disk measures what the sessions of this device take up, and tells which of
// their files can go because the server has the same bytes. It only reads.
package disk

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/c3-oss/prosa/internal/paths"
	"github.com/c3-oss/prosa/internal/profiles"
	"github.com/c3-oss/prosa/internal/store"
	"github.com/c3-oss/prosa/pkg/importer"
	"github.com/c3-oss/prosa/pkg/session"
)

// InUse is how long after its last change a session still counts as in use. Such a
// session stays as a whole.
const InUse = 24 * time.Hour

// Part says whose file it is, which is what the owner chooses by.
type Part string

const (
	Agent Part = "agent" // the transcript that the agent wrote
	Copy  Part = "copy"  // prosa's own copy of it
	Extra Part = "extra" // what else the agent keeps with a session; the server does not have it
)

// Parts are all of them, in the order they are shown.
var Parts = []Part{Agent, Copy, Extra}

// Why a file of a session stays.
const (
	Unsynced = "unsynced" // the server does not have these bytes
	Recent   = "recent"   // in use
	NoUsage  = "no_usage" // no tokens were counted, so prosa does not keep the session
)

// File is one file that can go.
type File struct {
	Path    string    `json:"path"`
	Root    string    `json:"root,omitempty"` // folders left empty go too, up to this one
	Part    Part      `json:"part"`
	Session string    `json:"session"`
	Hash    string    `json:"hash,omitempty"` // expected bytes of a synced transcript or copy
	Size    int64     `json:"size"`
	ModTime time.Time `json:"mod_time"`
}

// Item is a session with its subagents, in one profile. They go together.
type Item struct {
	Number       int       `json:"number"`
	Agent        string    `json:"agent"`
	Profile      string    `json:"profile"`
	Session      string    `json:"session"`
	Sessions     int       `json:"sessions"` // with the subagents
	LastActivity time.Time `json:"last_activity"`
	Files        []File    `json:"files"`
	Stay         []File    `json:"stay,omitempty"` // files of the agent that stay; they show whether it is in use
	Kept         int64     `json:"kept"`           // bytes that stay
	Why          string    `json:"why,omitempty"`
}

// Free is how much of one part can go.
func (i Item) Free(part Part) int64 {
	var n int64
	for _, f := range i.Files {
		if f.Part == part {
			n += f.Size
		}
	}
	return n
}

// Profile is what one profile of an agent takes up.
type Profile struct {
	Agent, Name string
	Configured  bool  // unset when only prosa's copies are left of it
	Removable   bool  // each session has a file of its own, so the agent's files can go too
	Sessions    int   // with subagents
	AgentBytes  int64 // everything in its folders
	CopyBytes   int64
	SyncedBytes int64 // of both, what the server has
	FreeBytes   int64 // of that, what can go
	ExtraBytes  int64 // of AgentBytes, what can go although the server does not have it
}

// Report is what Measure found.
type Report struct {
	Profiles      []Profile
	Items         []Item // biggest first
	DatabaseBytes int64  // prosa's store; unset when only some profiles were measured
	OtherBytes    int64  // what else is in prosa's folder; the same
	Problems      []string
}

// Totals adds up the profiles.
func (r *Report) Totals() Profile {
	var sum Profile
	for _, p := range r.Profiles {
		sum.Sessions += p.Sessions
		sum.AgentBytes += p.AgentBytes
		sum.CopyBytes += p.CopyBytes
		sum.SyncedBytes += p.SyncedBytes
		sum.FreeBytes += p.FreeBytes
		sum.ExtraBytes += p.ExtraBytes
	}
	return sum
}

// Used is everything that was measured.
func (r *Report) Used() int64 {
	sum := r.Totals()
	return sum.AgentBytes + sum.CopyBytes + r.DatabaseBytes + r.OtherBytes
}

// Input is what to measure.
type Input struct {
	Importers []importer.Importer
	Profiles  profiles.Config
	Sessions  []store.DiskSession
	// NoUsage reports whether prosa left a session out because it has no tokens.
	NoUsage func(ctx context.Context, sessionID string) (bool, error)
	Home    string // prosa's own folder
	Now     time.Time

	OnlyAgent, OnlyProfile string // empty for all
	Recheck                []Item // when set, only look for changes in the chosen profiles
}

type profileKey struct{ agent, name string }

type itemKey struct {
	profileKey
	session string
}

// found is a file and what is known about it.
type found struct {
	File
	why    string // it stays
	synced bool
}

type group struct {
	files    []found
	sessions map[string]bool
	last     time.Time
}

type measurer struct {
	Input
	byID     map[string]store.DiskSession
	parents  map[itemKey]string // subagent relationships not yet imported
	profiles map[profileKey]*Profile
	order    []profileKey
	items    map[itemKey]*group
	seen     map[string]bool // files by their real path; two profiles can share a folder
	seenIn   map[string]profileKey
	report   *Report
}

// Measure walks the folders of every profile and prosa's own.
func Measure(ctx context.Context, in Input) (*Report, error) {
	m := &measurer{
		Input: in, byID: make(map[string]store.DiskSession, len(in.Sessions)),
		parents: map[itemKey]string{}, profiles: map[profileKey]*Profile{}, items: map[itemKey]*group{},
		seen: map[string]bool{}, seenIn: map[string]profileKey{}, report: &Report{},
	}
	for _, s := range in.Sessions {
		m.byID[s.ID] = s
	}
	chosen := map[profileKey]bool{}
	for _, item := range in.Recheck {
		chosen[profileKey{item.Agent, item.Profile}] = true
	}
	for _, imp := range in.Importers {
		if in.OnlyAgent != "" && in.OnlyAgent != imp.Name() {
			continue
		}
		for _, p := range in.Profiles.Resolve(imp.Name(), imp) {
			if in.Recheck != nil && !chosen[profileKey{imp.Name(), p.Name}] {
				continue
			}
			if in.OnlyProfile != "" && in.OnlyProfile != p.Name {
				continue
			}
			if err := m.agentFiles(ctx, imp, p); err != nil {
				return nil, err
			}
		}
	}
	m.copies(chosen)
	if in.Recheck == nil && in.OnlyAgent == "" && in.OnlyProfile == "" {
		if err := m.own(); err != nil {
			return nil, err
		}
	}
	m.settle()
	return m.report, nil
}

func (m *measurer) profile(key profileKey) *Profile {
	p := m.profiles[key]
	if p == nil {
		p = &Profile{Agent: key.agent, Name: key.name}
		m.profiles[key] = p
		m.order = append(m.order, key)
	}
	return p
}

func (m *measurer) problem(err error) { m.report.Problems = append(m.report.Problems, err.Error()) }

// agentFiles measures the folders of one profile. A folder that cannot be read is
// reported and left out.
func (m *measurer) agentFiles(ctx context.Context, imp importer.Importer, p profiles.Resolved) error {
	key := profileKey{imp.Name(), p.Name}
	sum := m.profile(key)
	sum.Configured = true
	holds, removable := imp.(importer.SessionFiles)
	sum.Removable = removable

	var files []found
	for _, root := range p.Roots {
		// The importers do not follow a root that is a link, so neither does this.
		if info, err := os.Lstat(root); err != nil || !info.IsDir() {
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				m.problem(err)
			}
			continue
		}
		real, err := filepath.EvalSymlinks(root)
		if err != nil {
			m.problem(err)
			continue
		}
		transcripts := map[string]bool{}
		known := removable
		if removable {
			found, err := imp.Walk(ctx, real)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil { // without the transcripts, nobody can tell what is only beside them
				m.problem(fmt.Errorf("find the sessions of %s: %w", imp.Name(), err))
				known = false
			}
			for _, path := range found {
				transcripts[path] = true
			}
		}
		err = filepath.WalkDir(real, func(path string, d fs.DirEntry, err error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil {
				if !errors.Is(err, fs.ErrNotExist) {
					m.problem(err)
				}
				return nil
			}
			if !d.Type().IsRegular() || m.seen[path] {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return nil // gone since the folder was read
			}
			m.seen[path] = true
			sum.AgentBytes += info.Size()
			if !known {
				return nil
			}
			f := File{Path: path, Root: real, Size: info.Size(), ModTime: info.ModTime().UTC()}
			one, err := m.agentFile(ctx, key, holds, f, transcripts[path])
			if one.Session != "" {
				files = append(files, one)
			}
			return err
		})
		if err != nil {
			return err
		}
	}
	// A subagent can appear in the walk before its own parent.
	for _, f := range files {
		m.add(key, m.top(key, f.Session), f)
	}
	return nil
}

func (m *measurer) agentFile(ctx context.Context, key profileKey, holds importer.SessionFiles, f File, transcript bool) (found, error) {
	rel, err := filepath.Rel(f.Root, f.Path)
	if err != nil {
		return found{}, err
	}
	beside := holds.SessionOf(rel)
	if !transcript {
		// Another .jsonl may be a transcript in a form that prosa does not know.
		if _, known := m.byID[beside]; known && filepath.Ext(f.Path) != ".jsonl" {
			f.Part, f.Session = Extra, beside
			return found{File: f}, nil
		}
		return found{}, nil
	}

	f.Part = Agent
	var parent string
	if f.Session, parent, err = holds.SessionIn(f.Path); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return found{}, nil
		}
		m.problem(err)
		f.Session = strings.TrimSuffix(filepath.Base(f.Path), filepath.Ext(f.Path))
	}
	s, known := m.byID[f.Session]
	if !known && parent == "" {
		parent = beside
	}
	if parent != "" && parent != f.Session && s.ParentID == "" {
		m.parents[itemKey{key, f.Session}] = parent
	}
	if err != nil {
		return found{File: f, why: Unsynced}, nil
	}
	if !known {
		skipped, err := m.NoUsage(ctx, f.Session)
		if err != nil {
			return found{}, err
		}
		why := Unsynced
		if skipped {
			why = NoUsage
		}
		return found{File: f, why: why}, nil
	}
	one := found{File: f, synced: s.Synced() && f.Size == s.RawSize}
	if one.synced {
		one.Hash = s.RawHash
	} else {
		one.why = Unsynced
	}
	return one, nil
}

// top is the session that a subagent works for, or the session itself. prosa may not have
// that one yet.
func (m *measurer) top(key profileKey, id string) string {
	for range len(m.byID) + len(m.parents) { // a parent can lead back to its own subagent
		parent := m.byID[id].ParentID
		if parent == "" {
			parent = m.parents[itemKey{key, id}]
		}
		if parent == "" {
			break
		}
		id = parent
	}
	return id
}

func (m *measurer) add(key profileKey, top string, f found) {
	at := itemKey{key, top}
	g := m.items[at]
	if g == nil {
		g = &group{sessions: map[string]bool{}, last: m.byID[top].LastActivityAt}
		m.items[at] = g
	}
	g.files = append(g.files, f)
	g.sessions[f.Session] = true
	if f.Part == Agent {
		if _, ok := m.seenIn[f.Session]; !ok {
			m.seenIn[f.Session] = key
		}
	}
	last := m.byID[f.Session].LastActivityAt
	if last.IsZero() {
		last = f.ModTime
	}
	if last.After(g.last) {
		g.last = last
	}
}

// copies adds the raw files that prosa keeps. A copy goes with the agent's file of the
// same session, also when that one is in another profile by now.
func (m *measurer) copies(chosen map[profileKey]bool) {
	for _, s := range m.Sessions {
		if s.Pruned || m.OnlyAgent != "" && m.OnlyAgent != s.Agent {
			continue
		}
		key := profileKey{s.Agent, cmp.Or(s.Profile, session.DefaultProfile)}
		if at, ok := m.seenIn[s.ID]; ok && m.items[itemKey{key, m.top(key, s.ID)}] == nil {
			key = at
		}
		if m.Recheck != nil && !chosen[key] {
			continue
		}
		if m.OnlyProfile != "" && m.OnlyProfile != key.name {
			continue
		}
		info, err := os.Lstat(s.RawPath)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		m.profile(key).CopyBytes += info.Size()
		f := found{synced: s.Synced(), File: File{
			Path: s.RawPath, Part: Copy, Session: s.ID, Hash: s.RawHash, Size: info.Size(), ModTime: info.ModTime().UTC(),
		}}
		if !f.synced {
			f.why = Unsynced
		}
		m.add(key, m.top(key, s.ID), f)
	}
}

// own measures what is in prosa's folder beside the copies.
func (m *measurer) own() error {
	copies := map[string]bool{}
	for _, s := range m.Sessions {
		if !s.Pruned {
			copies[s.RawPath] = true
		}
	}
	// With the dot, a folder that is a link is followed.
	return filepath.WalkDir(m.Home+string(filepath.Separator)+".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				m.problem(err)
			}
			return nil
		}
		if !d.Type().IsRegular() || copies[path] {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		if filepath.Dir(path) == filepath.Clean(m.Home) && strings.HasPrefix(d.Name(), paths.StoreName) {
			m.report.DatabaseBytes += info.Size()
		} else {
			m.report.OtherBytes += info.Size()
		}
		return nil
	})
}

// settle decides what can go, once every file of a session is known.
func (m *measurer) settle() {
	for key, g := range m.items {
		p := m.profile(key.profileKey)
		p.Sessions += len(g.sessions)
		item := Item{Agent: key.agent, Profile: key.name, Session: m.named(key.session, g), Sessions: len(g.sessions), LastActivity: g.last}

		inUse := m.Now.Sub(g.last) < InUse || slices.ContainsFunc(g.files, func(f found) bool {
			return f.Part != Copy && m.Now.Sub(f.ModTime) < InUse
		})
		stays := inUse || slices.ContainsFunc(g.files, func(f found) bool { return f.why != "" })
		reasons := map[string]bool{}
		for _, f := range g.files {
			if f.synced {
				p.SyncedBytes += f.Size
			}
			if f.why != "" {
				reasons[f.why] = true
			} else if inUse {
				reasons[Recent] = true
			}
			// Without the server's copy of the session, nothing would be left to go back to.
			if f.why != "" || inUse || f.Part == Extra && (stays || !m.byID[key.session].Synced()) {
				item.Kept += f.Size
				if f.Part != Copy {
					item.Stay = append(item.Stay, f.File)
				}
				continue
			}
			item.Files = append(item.Files, f.File)
			if f.Part == Extra {
				p.ExtraBytes += f.Size
			} else {
				p.FreeBytes += f.Size
			}
		}
		for _, why := range []string{Recent, Unsynced, NoUsage} {
			if reasons[why] {
				item.Why = why
				break
			}
		}
		if item.Why == "" && item.Kept > 0 {
			item.Why = Unsynced
		}
		m.report.Items = append(m.report.Items, item)
	}

	slices.SortFunc(m.report.Items, func(a, b Item) int {
		return cmp.Or(
			cmp.Compare(b.size(), a.size()), cmp.Compare(a.Agent, b.Agent),
			cmp.Compare(a.Profile, b.Profile), cmp.Compare(a.Session, b.Session),
		)
	})
	for i := range m.report.Items {
		m.report.Items[i].Number = i + 1
	}
	for _, key := range m.order {
		m.report.Profiles = append(m.report.Profiles, *m.profiles[key])
	}
	at := func(agent string) int {
		return slices.IndexFunc(m.Importers, func(imp importer.Importer) bool { return imp.Name() == agent })
	}
	slices.SortStableFunc(m.report.Profiles, func(a, b Profile) int { return cmp.Compare(at(a.Agent), at(b.Agent)) })
}

// named is the session that an item goes by: one that prosa has, if there is any.
func (m *measurer) named(top string, g *group) string {
	if _, known := m.byID[top]; known {
		return top
	}
	for _, id := range slices.Sorted(maps.Keys(g.sessions)) {
		if _, known := m.byID[id]; known {
			return id
		}
	}
	return top
}

func (i Item) size() int64 {
	n := i.Kept
	for _, f := range i.Files {
		n += f.Size
	}
	return n
}
