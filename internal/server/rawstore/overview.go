package rawstore

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// Trouble is a session whose file is missing or damaged.
type Trouble struct {
	SessionID, Kind, Detail, URI string
	Found                        time.Time
}

const troublesShown = 200

// Troubles returns the newest ones, and how many there are.
func (f *Files) Troubles(ctx context.Context) (list []Trouble, total int64, err error) {
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM storage_problems`).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count the problems: %w", err)
	}
	rows, err := f.pool.Query(ctx, `SELECT session_id, kind, detail, uri, found_at FROM storage_problems ORDER BY found_at DESC, session_id LIMIT $1`, troublesShown)
	if err != nil {
		return nil, 0, fmt.Errorf("read the problems: %w", err)
	}
	list, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (t Trouble, err error) {
		return t, r.Scan(&t.SessionID, &t.Kind, &t.Detail, &t.URI, &t.Found)
	})
	return list, total, err
}

// ByID finds the place with an id, or nil.
func (f *Files) ByID(id string) *Place { return f.byID(id) }
