package rawstore

import (
	"context"
	"io"
	"os"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

// storing does something once, when the first file is there and before its session
// has it.
type storing struct {
	Backend
	do *sync.Once
	is func()
}

func (s storing) Put(ctx context.Context, key string, r io.ReadSeeker, size int64) error {
	err := s.Backend.Put(ctx, key, r, size)
	s.do.Do(s.is)
	return err
}

// Somebody deletes the sessions of a person while they move.
func TestASessionThatGoesDuringAMoveLeavesNothing(t *testing.T) {
	h := newHouse(t, 1)
	p := h.place(h.files, "new")
	old := h.text(`SELECT raw_uri FROM sessions`)
	p.backend = storing{p.backend, &sync.Once{}, func() {
		h.exec(`WITH gone AS (DELETE FROM sessions RETURNING raw_uri) INSERT INTO raw_removals(uri) SELECT raw_uri FROM gone`)
	}}
	require.Zero(t, h.do(h.files.Move(t.Context(), p, false)).Failed)
	require.Equal(t, "0", h.text(`SELECT count(*)::text FROM storage_copies`), "it is no copy of anything")
	h.files.removals().Now(t.Context(), []string{old})
	require.Equal(t, "0", h.text(`SELECT count(*)::text FROM raw_removals`))
	require.Zero(t, inside(t, h.old)+inside(t, h.new))
}

// A place that is away can come back, so its files wait for it and are not tried.
func TestFilesOfAPlaceThatIsAwayWaitForIt(t *testing.T) {
	h := newHouse(t, 1)
	p := h.files.places[0]
	text := `SELECT tries || ' ' || (next_at > NOW())::text FROM raw_removals`
	uri := h.text(`WITH gone AS (DELETE FROM sessions RETURNING raw_uri), noted AS (INSERT INTO raw_removals(uri) SELECT raw_uri FROM gone) SELECT raw_uri FROM gone`)
	require.NoError(t, os.Rename(h.old, h.old+"-disk"))
	list := h.files.removals()
	require.Equal(t, 1, list.Now(t.Context(), []string{uri}))
	require.Equal(t, "0 true", h.text(text))
	p.look(t.Context())
	h.exec(`UPDATE raw_removals SET next_at = NOW()`)
	require.False(t, list.Due(t.Context()))
	require.Equal(t, "0 false", h.text(text), "nobody asks a place that is away")

	require.NoError(t, os.Rename(h.old+"-disk", h.old))
	p.look(t.Context())
	list.Due(t.Context())
	require.Equal(t, "0", h.text(`SELECT count(*)::text FROM raw_removals`))
	require.Zero(t, inside(t, h.old))
}
