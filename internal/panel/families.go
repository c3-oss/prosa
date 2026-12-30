package panel

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
)

const (
	familiesPrefKey = "atlas.families"
	familyCount     = 8
	toneCount       = 7
	// rankedTones is how many of a region's busiest places get tones in turn
	// instead of by hash, so the largest neighbours never share one.
	rankedTones = 14
)

// families holds the colors in use: a family per region, and the tone of the
// busiest places. Both only ever grow, so a color never moves to another place.
type families struct {
	regions map[string]int // 1..familyCount, 0 is neutral
	tones   map[string]int // by slug, 1..toneCount
	order   []string       // regions in the order they were added
	saved   bool           // read from the preferences, so changes may be written back
}

func newFamilies() *families {
	return &families{regions: map[string]int{regionUnscoped: 0}, tones: map[string]int{}}
}

// land returns the classes that paint a place: its family and its own tone.
func (f *families) land(p place) string {
	tone, ok := f.tones[p.Slug]
	if !ok {
		tone = p.tone()
	}
	return fmt.Sprintf("f%d t%d", f.regions[p.Region], tone)
}

func (f *families) region(name string) string {
	return fmt.Sprintf("f%d t0", f.regions[name])
}

// parseFamilies reads "region<tab>family" and "<tab>slug<tab>tone" lines.
func parseFamilies(s string) *families {
	f := newFamilies()
	for line := range strings.Lines(s) {
		parts := strings.Split(strings.TrimRight(line, "\r\n"), "\t")
		n, err := strconv.Atoi(parts[len(parts)-1])
		switch {
		case err != nil || n < 0:
		case len(parts) == 2 && n <= familyCount:
			f.regions[parts[0]] = n
			f.order = append(f.order, parts[0])
		case len(parts) == 3 && parts[0] == "" && n >= 1 && n <= toneCount:
			f.tones[parts[1]] = n
		}
	}
	return f
}

func (f *families) encode() string {
	var b strings.Builder
	for _, name := range f.order {
		fmt.Fprintf(&b, "%s\t%d\n", name, f.regions[name])
	}
	for _, slug := range sortedKeys(f.tones) {
		fmt.Fprintf(&b, "\t%s\t%d\n", slug, f.tones[slug])
	}
	return b.String()
}

// add gives each new region the least used family, in the order passed.
func (f *families) add(regions []string) (changed bool) {
	for _, name := range regions {
		if _, ok := f.regions[name]; ok {
			continue
		}
		f.regions[name] = f.leastUsed()
		f.order = append(f.order, name)
		changed = true
	}
	return changed
}

func (f *families) rankTones(ranked []*regionSum) {
	for _, rs := range ranked {
		for i, ps := range rs.Places[:min(rankedTones, len(rs.Places))] {
			f.tones[ps.Slug] = i%toneCount + 1
		}
	}
}

func (f *families) leastUsed() int {
	var used [familyCount + 1]int
	for _, n := range f.regions {
		used[n]++
	}
	best := 1
	for n := 2; n <= familyCount; n++ {
		if used[n] < used[best] {
			best = n
		}
	}
	return best
}

func (f *families) clone() *families {
	out := newFamilies()
	for k, v := range f.regions {
		out.regions[k] = v
	}
	for k, v := range f.tones {
		out.tones[k] = v
	}
	return out
}

// familiesFor returns the owner's colors, adding the regions not seen before.
// Pass only regions that sessions have: a color stays for good.
func (p *Panel) familiesFor(r *http.Request, regions []string) *families {
	s, _ := p.cookie.FromRequest(r)
	p.familyMu.Lock()
	defer p.familyMu.Unlock()
	fam := p.families[s.Email]
	if fam == nil || !fam.saved {
		prefs, err := p.preferencesFor(r.Context(), s.Email)
		switch {
		case err == nil:
			fam = parseFamilies(prefs[familiesPrefKey])
			fam.saved = true
		case fam == nil:
			fam = newFamilies()
		}
		if err != nil {
			slog.Warn("preferences.get failed", "email", s.Email, "err", err)
		}
		if p.families == nil {
			p.families = map[string]*families{}
		}
		p.families[s.Email] = fam
	}
	changed := false
	if len(fam.tones) == 0 {
		ranked := p.memory(r.Context()).index.regionRank()
		names := make([]string, 0, len(ranked)+len(regions))
		for _, rs := range ranked {
			names = append(names, rs.Name)
		}
		regions = append(names, regions...)
		fam.rankTones(ranked)
		changed = len(fam.tones) > 0
	}
	changed = fam.add(regions) || changed
	if changed && fam.saved && s.Email != "" {
		p.setPreference(context.WithoutCancel(r.Context()), s.Email, familiesPrefKey, fam.encode())
	}
	return fam.clone()
}
