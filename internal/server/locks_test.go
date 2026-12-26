package server

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// An advisory lock is only a number, and two uses of one wait for each other for no
// reason. The table in the documentation gives each number its meaning.
func TestEachAdvisoryLockHasOneMeaning(t *testing.T) {
	t.Parallel()
	used := map[string][]string{} // the packages, by number
	taken := regexp.MustCompile(`pg_(?:try_)?advisory_(?:xact_)?lock(?:_shared)?\((\d+),`)
	require.NoError(t, filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		source, err := os.ReadFile(path)
		for _, m := range taken.FindAllStringSubmatch(string(source), -1) {
			if pkg := filepath.Base(filepath.Dir(path)); !slices.Contains(used[m[1]], pkg) {
				used[m[1]] = append(used[m[1]], pkg)
			}
		}
		return err
	}))
	require.Equal(t, map[string][]string{
		"1": {"handlers"}, "2": {"auth"}, "3": {"handlers"}, "4": {"handlers"}, "5": {"auth", "handlers"}, "6": {"handlers"},
		"7": {"rawstore"}, "8": {"rawstore"}, "9": {"storage"},
	}, used, "a new use takes a new number, and a row in docs/architecture/storage.md")

	doc, err := os.ReadFile("../../docs/architecture/storage.md")
	require.NoError(t, err)
	about := map[string]string{}
	for _, row := range regexp.MustCompile("(?m)^\\| `\\((\\d+), (\\w+)\\)`").FindAllStringSubmatch(string(doc), -1) {
		require.Contains(t, []string{"", row[2]}, about[row[1]], "lock %s has two meanings", row[1])
		about[row[1]] = row[2]
	}
	require.Len(t, about, len(used), "a lock has no row, or a row no lock")
}
