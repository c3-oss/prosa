package panel

import (
	"math/rand/v2"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestLargestWorksPrefersWrittenPrompts(t *testing.T) {
	t.Parallel()
	at := time.Now().Add(-5 * time.Hour)
	small, large, silent := testFact("small", "", at.Add(time.Hour), 0, 5), testFact("large", "", at.Add(2*time.Hour), 0, 50), testFact("silent", "", at, 0, 900)
	small.Prompt, large.Prompt, silent.Prompt = "fix the map", "write the calendar", ""
	works, rest := largestWorks([]*fact{large, small, silent}, 3, en, func(f *fact) string { return f.ID })
	require.Len(t, works, 2)
	require.Equal(t, 1, rest)
	require.Equal(t, []string{"small", "large"}, []string{works[0].URL, works[1].URL}, "in the order they started")
}

// A list cut from ranked sessions keeps the same ones as one looked up anew.
func TestRanksTellWhoStandsForWhom(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewPCG(1, 2))
	for range 200 {
		var every []*fact
		for i := range 30 {
			f := &fact{ID: strconv.Itoa(i)}
			if up := rng.IntN(40); up < 30 { // also itself, and in circles
				f.Parent = strconv.Itoa(up)
			}
			every = append(every, f)
		}
		up := lineageOf(every)
		some := func(in []*fact) []*fact {
			return slices.DeleteFunc(slices.Clone(in), func(*fact) bool { return rng.IntN(3) == 0 })
		}
		listed := some(every)
		ranked := up.rank(listed)
		for range 5 {
			part := some(listed)
			require.Equal(t, ids(standing(part, up)), ids(ranked.standing(part)))
		}
	}
}

// Each session of a long chain may be a block of its own, and drawing four
// times as many must not take sixteen times as long. Not parallel: it compares
// times.
func TestCalendarFollowsALongChainOnce(t *testing.T) {
	at := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	chain := func(count int) func() time.Duration {
		facts := make([]*fact, count)
		for i := range facts {
			f := testFact(strconv.Itoa(i), "github.com/a/x", at.Add(time.Duration(i)*40*time.Minute), time.Minute, 1)
			if i > 0 {
				f.Parent = strconv.Itoa(i - 1)
			}
			facts[count-1-i] = f
		}
		up := lineageOf(facts)
		return func() time.Duration {
			began := time.Now()
			w := newCalWork(facts, up, time.Time{})
			w.segments(at.AddDate(0, 0, -1), at.AddDate(3, 0, 0))
			took := time.Since(began)
			require.Len(t, w.Blocks, count)
			return took
		}
	}
	drawFew, drawMany := chain(3000), chain(12_000)
	few, many := time.Hour, time.Hour
	// A busy machine only makes a run longer, so the shortest ones compare.
	for run := 0; run < 4 || run < 20 && many >= 10*few; run++ {
		few, many = min(few, drawFew()), min(many, drawMany())
	}
	require.Less(t, many, 10*few, "%s, then %s", few, many)
}
