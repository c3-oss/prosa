package auth

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Scope is what one caller may read: their own sessions in one organization, and
// something of other people's there. The zero value reads nothing.
type Scope struct {
	Organization string
	Person       string // the caller, who also reads what is private
	Own          bool   // whether their own sessions are in it
	Read         []string
	Figures      []string // seen without text, folder, device or profile
}

// Only narrows the scope to some people. No IDs means no change.
func (s Scope) Only(people []string) Scope {
	if len(people) == 0 {
		return s
	}
	other := func(id string) bool { return !slices.Contains(people, id) }
	s.Own = s.Own && !other(s.Person)
	s.Read = slices.DeleteFunc(slices.Clone(s.Read), other)
	s.Figures = slices.DeleteFunc(slices.Clone(s.Figures), other)
	return s
}

// Querier is a pool or a transaction.
type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Reader runs queries in which the tables with sessions hold only what the scope
// allows. It puts a common table expression in the place of each one, so that a
// filter, an order or a count cannot tell anything about the rest.
type Reader struct {
	db    Querier
	scope Scope
}

// Reader reads from db within the scope.
func (s Scope) Reader(db Querier) Reader { return Reader{db: db, scope: s} }

func (r Reader) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	sql, args = r.scope.narrow(sql, args)
	return r.db.Query(ctx, sql, args...)
}

func (r Reader) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	sql, args = r.scope.narrow(sql, args)
	return r.db.QueryRow(ctx, sql, args...)
}

// Attempt runs read so that its failure does not end the transaction around it.
func (r Reader) Attempt(ctx context.Context, read func(Reader) error) error {
	tx, ok := r.db.(pgx.Tx)
	if !ok {
		return read(r)
	}
	return pgx.BeginFunc(ctx, tx, func(tx pgx.Tx) error { return read(r.scope.Reader(tx)) })
}

// openColumns are those that figures have too.
const openColumns = `id, agent, started_at, last_activity_at, model, project_marker,
	parent_session_id, request_coverage, projection_version, organization_id, person_id, private`

// readableColumns are empty for those who only see figures.
var readableColumns = []struct{ name, empty string }{
	{"device_id", "''"},
	{"project_path", "NULL"},
	{"first_prompt", "NULL"},
	{"raw_uri", "''"},
	{"raw_hash", "''"},
	{"raw_size", "0"},
	{"profile", "''"},
	{"project_remote", publicRemote},
}

// publicRemote is the address of a repository without the user and password that
// can be in it, and nothing when it is a folder of a computer.
const publicRemote = `CASE
	WHEN project_remote ~* '^(https?|ssh|git)://' THEN regexp_replace(project_remote, '^([A-Za-z]+://)([^/]*@)?([^?#]*).*$', '\1\3')
	WHEN project_remote ~ '^([^/@:]+@)?[A-Za-z0-9.-]{2,}:[^\\]' AND project_remote !~* '^[a-z]+://' THEN project_remote
END`

// narrow puts the scope before a query. Inside an expression its own name still
// means the table.
func (s Scope) narrow(query string, args []any) (string, []any) {
	args = slices.Clone(args)
	arg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}
	all := slices.Concat(s.Read, s.Figures)
	if s.Own {
		all = append(all, s.Person)
	}
	org, people, me := arg(s.Organization), arg(notNil(all)), arg(s.Person)
	readable := "TRUE"
	if len(s.Figures) > 0 {
		readable = "NOT person_id = ANY(" + arg(s.Figures) + ")"
	}

	var b strings.Builder
	fmt.Fprintf(&b, `WITH sessions AS NOT MATERIALIZED (SELECT %s, %s AS readable`, openColumns, readable)
	for _, c := range readableColumns {
		if readable == "TRUE" {
			b.WriteString(", " + c.name)
		} else {
			fmt.Fprintf(&b, ", CASE WHEN %s THEN %s ELSE %s END AS %s", readable, c.name, c.empty, c.name)
		}
	}
	fmt.Fprintf(&b, ` FROM sessions WHERE organization_id = %s AND person_id = ANY(%s)`, org, people)
	if len(s.Read)+len(s.Figures) > 0 {
		fmt.Fprintf(&b, ` AND (person_id = %s OR NOT private)`, me)
	} else {
		fmt.Fprintf(&b, ` AND person_id = %s`, me)
	}
	b.WriteString(")")
	for _, table := range []string{"session_usage", "session_requests", "sync_state"} {
		fmt.Fprintf(&b, `, %[1]s AS NOT MATERIALIZED (SELECT * FROM %[1]s WHERE session_id IN (SELECT id FROM sessions))`, table)
	}
	for _, table := range []string{"turns", "session_tools", "session_kinds"} {
		fmt.Fprintf(&b, `, %[1]s AS NOT MATERIALIZED (SELECT * FROM %[1]s WHERE session_id IN (SELECT id FROM sessions WHERE readable))`, table)
	}
	fmt.Fprintf(&b, `, devices AS NOT MATERIALIZED (SELECT * FROM devices WHERE organization_id = %s AND person_id = ANY(%s) AND %s)`, org, people, readable)

	query = strings.TrimSpace(query)
	if rest, ok := strings.CutPrefix(query, "WITH "); ok {
		return b.String() + ", " + rest, args
	}
	return b.String() + " " + query, args
}

func notNil(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}
