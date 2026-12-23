package i18n

import (
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type golden struct {
	Months, ShortMonths, Days, ShortDays, Initials []string
	FirstDay                                       int
	Dates, Ranges, Whole, Decimal, Percent, USD    map[string]string
	Compact, Words, Plural                         map[string]string
	List                                           string
	Sorted                                         []string
}

// spaces compares the words and not the kind of space between them.
var spaces = strings.NewReplacer("\u202f", " ", "\u00a0", " ", "\u2009", " ")

func TestFormatsFollowCLDR(t *testing.T) {
	raw, err := os.ReadFile("testdata/cldr.json")
	require.NoError(t, err)
	var all struct{ Locales map[string]golden }
	require.NoError(t, json.Unmarshal(raw, &all))
	at := time.Date(2026, 12, 3, 15, 4, 5, 0, time.UTC)
	number := func(s string) float64 {
		v, err := strconv.ParseFloat(s, 64)
		require.NoError(t, err)
		return v
	}

	for _, l := range All {
		want, ok := all.Locales[l.Tag]
		require.True(t, ok, "add %s with scripts/cldr.mjs", l.Tag)
		same := func(want, got string, what ...string) {
			t.Helper()
			require.Equal(t, spaces.Replace(want), spaces.Replace(got), "%s %v", l.Tag, what)
		}
		require.Equal(t, want.Months, l.Dates.Months[:])
		require.Equal(t, want.ShortMonths, l.Dates.ShortMonths[:])
		require.Equal(t, want.Days, l.Dates.Days[:])
		require.Equal(t, want.ShortDays, l.Dates.ShortDays[:])
		require.Equal(t, want.Initials, l.Dates.Initials[:])
		require.Equal(t, want.FirstDay, int(l.FirstDay))
		for name, text := range want.Dates {
			if name == "Stamp" {
				same(text, l.Stamp(l.Format(at, l.Dates.DayYear), l.Format(at, l.Dates.Clock)), name)
				continue
			}
			same(text, l.Format(at, reflect.ValueOf(l.Dates).FieldByName(name).String()), name)
		}
		date := func(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }
		tight := func(s string) string { return strings.ReplaceAll(spaces.Replace(s), " – ", "–") }
		require.Equal(t, tight(want.Ranges["month"]), tight(l.Between(date(2026, 12, 3), date(2026, 12, 9))))
		require.Equal(t, tight(want.Ranges["year"]), tight(l.Between(date(2026, 11, 29), date(2026, 12, 9))))
		require.Equal(t, tight(want.Ranges["years"]), tight(l.Between(date(2025, 12, 29), date(2026, 1, 4))))

		for v, text := range want.Whole {
			same(text, l.Int(int64(number(v))), "whole", v)
		}
		for v, text := range want.Decimal {
			same(text, l.Decimal(number(v), 1), "decimal", v)
		}
		for v, text := range want.Percent {
			same(text, l.Percent(number(v), 1), "percent", v)
		}
		for v, text := range want.USD {
			same(text, l.USD(number(v)), "usd", v)
		}
		for v, text := range want.Compact {
			same(text, l.Compact(int64(number(v))), "compact", v)
		}
		for v, text := range want.Words {
			same(text, l.InWords(int64(number(v))).Text, "words", v)
		}
		for v, category := range want.Plural {
			require.Equal(t, category == "one", l.Plural(number(v), false) == 0, "%s plural of %s", l.Tag, v)
		}
		require.Equal(t, want.List, l.List([]string{"a", "b"}))
		sorted := slices.SortedFunc(slices.Values(want.Sorted), l.Compare)
		require.Equal(t, want.Sorted, sorted, l.Tag)
	}
}

func TestEveryLanguageHasItsFormats(t *testing.T) {
	for _, l := range All {
		require.NotNil(t, l.Plural, l.Tag)
		require.NotNil(t, l.Join, l.Tag)
		for _, group := range []any{l.Numbers, l.Dates, l.Lengths} {
			v := reflect.ValueOf(group)
			for i := range v.NumField() {
				require.False(t, v.Field(i).IsZero(), "%s has no %s", l.Tag, v.Type().Field(i).Name)
			}
		}
	}
}
