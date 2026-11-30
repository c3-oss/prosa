package opencode

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/c3-oss/prosa/internal/importers/importerutil"
	"github.com/c3-oss/prosa/pkg/session"
)

type tokenCounts struct {
	Input      int64
	Output     int64
	Reasoning  int64
	CacheRead  int64
	CacheWrite int64
	Total      int64
	Cost       float64
}

func (t tokenCounts) positive() bool {
	return t.Input > 0 || t.Output > 0 || t.Reasoning > 0 || t.CacheRead > 0 || t.CacheWrite > 0 || t.Total > 0
}

func (t tokenCounts) add(o tokenCounts) tokenCounts {
	t.Input += o.Input
	t.Output += o.Output
	t.Reasoning += o.Reasoning
	t.CacheRead += o.CacheRead
	t.CacheWrite += o.CacheWrite
	t.Total += o.Total
	return t
}

func (t tokenCounts) usage() session.TokenUsage {
	in := t.Input + t.CacheRead + t.CacheWrite
	out := t.Output + t.Reasoning
	total := in + out
	if total == 0 && t.Total > 0 {
		total = t.Total
	}
	return session.TokenUsage{
		TotalTokens:         total,
		InputTokens:         in,
		OutputTokens:        out,
		CachedTokens:        t.CacheRead,
		CacheReadTokens:     t.CacheRead,
		CacheCreationTokens: t.CacheWrite,
	}
}

type sourceSession struct {
	id        string
	parent    string
	directory string
	model     string
	created   int64
	updated   int64
	row       tokenCounts
	messages  []sourceMessage
	malformed int
	firstBad  string
}

type sourceMessage struct {
	id      string
	typ     string
	seq     int64
	created int64
	data    json.RawMessage
	parts   []sourcePart
}

type sourcePart struct {
	ordinal int64
	typ     string
	data    json.RawMessage
}

func readDatabase(ctx context.Context, path string) ([]sourceSession, error) {
	db, err := importerutil.OpenSQLiteReadOnly(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()

	tables, err := tableSet(ctx, db)
	if err != nil {
		return nil, err
	}

	var out []sourceSession
	seen := map[string]struct{}{}
	if tables["session_v2"] {
		rows, err := loadLayout(ctx, db, true)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			seen[row.id] = struct{}{}
		}
		out = append(out, rows...)
	}
	if tables["session"] && tables["message"] {
		rows, err := loadLayout(ctx, db, false)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			if _, ok := seen[row.id]; ok {
				continue
			}
			out = append(out, row)
		}
	}
	return out, nil
}

func tableSet(ctx context.Context, db *sql.DB) (map[string]bool, error) {
	rows, err := db.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'table'`)
	if err != nil {
		return nil, fmt.Errorf("list tables: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("scan table: %w", err)
		}
		out[name] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate tables: %w", err)
	}
	return out, nil
}

func columnSet(ctx context.Context, db *sql.DB, table string) (map[string]bool, error) {
	rows, err := db.QueryContext(ctx, "PRAGMA table_info("+table+")")
	if err != nil {
		return nil, fmt.Errorf("inspect %s: %w", table, err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]bool{}
	for rows.Next() {
		var cid int
		var name, ctype string
		var notNull, pk int
		var dflt any
		if err := rows.Scan(&cid, &name, &ctype, &notNull, &dflt, &pk); err != nil {
			return nil, fmt.Errorf("scan %s column: %w", table, err)
		}
		out[name] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate %s columns: %w", table, err)
	}
	return out, nil
}

func colExpr(cols map[string]bool, name, fallback string) string {
	if cols[name] {
		return name
	}
	return fallback + " AS " + name
}

func loadLayout(ctx context.Context, db *sql.DB, v2 bool) ([]sourceSession, error) {
	sessionTable := "session"
	messageTable := "message"
	partTable := "part"
	if v2 {
		sessionTable = "session_v2"
		messageTable = "session_message"
		partTable = "session_part"
	}

	sessionCols, err := columnSet(ctx, db, sessionTable)
	if err != nil {
		return nil, err
	}
	if !sessionCols["id"] {
		return nil, fmt.Errorf("%s has no id column", sessionTable)
	}

	sessions, err := loadSessionRows(ctx, db, sessionTable, sessionCols)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]*sourceSession, len(sessions))
	for i := range sessions {
		byID[sessions[i].id] = &sessions[i]
	}

	msgCols, err := columnSet(ctx, db, messageTable)
	if err != nil {
		return nil, err
	}
	if err := loadMessages(ctx, db, messageTable, msgCols, v2, byID); err != nil {
		return nil, err
	}

	partCols, err := columnSet(ctx, db, partTable)
	if err != nil {
		return nil, err
	}
	if partCols["message_id"] && partCols["data"] {
		if err := loadParts(ctx, db, partTable, partCols, v2, byID); err != nil {
			return nil, err
		}
	}
	return sessions, nil
}

func loadSessionRows(ctx context.Context, db *sql.DB, table string, cols map[string]bool) ([]sourceSession, error) {
	query := "SELECT id, " +
		colExpr(cols, "parent_id", "NULL") + ", " +
		colExpr(cols, "directory", "NULL") + ", " +
		colExpr(cols, "model", "NULL") + ", " +
		colExpr(cols, "time_created", "0") + ", " +
		colExpr(cols, "time_updated", "NULL") + ", " +
		colExpr(cols, "cost", "NULL") + ", " +
		colExpr(cols, "tokens_input", "0") + ", " +
		colExpr(cols, "tokens_output", "0") + ", " +
		colExpr(cols, "tokens_reasoning", "0") + ", " +
		colExpr(cols, "tokens_cache_read", "0") + ", " +
		colExpr(cols, "tokens_cache_write", "0") +
		" FROM " + table + " ORDER BY time_created, id"
	if !cols["time_created"] {
		query = strings.Replace(query, "ORDER BY time_created, id", "ORDER BY id", 1)
	}
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("query %s: %w", table, err)
	}
	defer func() { _ = rows.Close() }()

	var out []sourceSession
	for rows.Next() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var (
			id, parent, directory, model sql.NullString
			created                      any
			updated                      any
			cost                         sql.NullFloat64
			in, outTok, reasoning        any
			cacheRead, cacheWrite        any
		)
		if err := rows.Scan(&id, &parent, &directory, &model, &created, &updated, &cost, &in, &outTok, &reasoning, &cacheRead, &cacheWrite); err != nil {
			return nil, fmt.Errorf("scan %s: %w", table, err)
		}
		row := sourceSession{
			id:        strings.TrimSpace(id.String),
			parent:    strings.TrimSpace(parent.String),
			directory: strings.TrimSpace(directory.String),
			model:     strings.TrimSpace(model.String),
			created:   asInt64(created),
			updated:   asInt64(updated),
			row: tokenCounts{
				Input:      asInt64(in),
				Output:     asInt64(outTok),
				Reasoning:  asInt64(reasoning),
				CacheRead:  asInt64(cacheRead),
				CacheWrite: asInt64(cacheWrite),
				Cost:       cost.Float64,
			},
		}
		if row.id == "" {
			continue
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate %s: %w", table, err)
	}
	return out, nil
}

func loadMessages(ctx context.Context, db *sql.DB, table string, cols map[string]bool, v2 bool, byID map[string]*sourceSession) error {
	if !cols["id"] || !cols["session_id"] || !cols["data"] {
		return fmt.Errorf("%s is missing id, session_id, or data", table)
	}
	order := "session_id, id"
	if v2 && cols["seq"] {
		order = "session_id, seq, id"
	} else if cols["time_created"] {
		order = "session_id, time_created, id"
	}
	query := "SELECT id, session_id, " +
		colExpr(cols, "type", "''") + ", " +
		colExpr(cols, "seq", "0") + ", " +
		colExpr(cols, "time_created", "0") + ", data FROM " + table +
		" ORDER BY " + order
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return fmt.Errorf("query %s: %w", table, err)
	}
	defer func() { _ = rows.Close() }()

	seqFallback := map[string]int64{}
	for rows.Next() {
		if err := ctx.Err(); err != nil {
			return err
		}
		var (
			id, sessionID, typ sql.NullString
			seq                any
			created            any
			data               sql.NullString
		)
		if err := rows.Scan(&id, &sessionID, &typ, &seq, &created, &data); err != nil {
			return fmt.Errorf("scan %s: %w", table, err)
		}
		sess := byID[strings.TrimSpace(sessionID.String)]
		if sess == nil {
			continue
		}
		raw := strings.TrimSpace(data.String)
		if raw == "" || !json.Valid([]byte(raw)) {
			sess.malformed++
			if sess.firstBad == "" {
				sess.firstBad = strings.TrimSpace(id.String)
			}
			continue
		}
		msg := sourceMessage{
			id:      strings.TrimSpace(id.String),
			typ:     strings.TrimSpace(typ.String),
			seq:     asInt64(seq),
			created: asInt64(created),
			data:    json.RawMessage(raw),
		}
		if msg.typ == "" {
			msg.typ = roleOf(msg.data)
		}
		if !v2 {
			msg.seq = seqFallback[sess.id]
			seqFallback[sess.id]++
		}
		sess.messages = append(sess.messages, msg)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate %s: %w", table, err)
	}
	return nil
}

func loadParts(ctx context.Context, db *sql.DB, table string, cols map[string]bool, v2 bool, byID map[string]*sourceSession) error {
	order := "session_id, message_id, id"
	if v2 && cols["ordinal"] {
		order = "session_id, message_id, ordinal"
	} else if cols["time_created"] {
		order = "session_id, message_id, time_created, id"
	}
	idExpr := "'' AS id"
	if cols["id"] {
		idExpr = "id"
	}
	query := "SELECT " + idExpr + ", message_id, session_id, " +
		colExpr(cols, "ordinal", "0") + ", " +
		colExpr(cols, "type", "''") + ", data FROM " + table +
		" ORDER BY " + order
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return fmt.Errorf("query %s: %w", table, err)
	}
	defer func() { _ = rows.Close() }()

	msgIndex := map[string]map[string]int{}
	for id, sess := range byID {
		msgIndex[id] = map[string]int{}
		for i := range sess.messages {
			msgIndex[id][sess.messages[i].id] = i
		}
	}
	ordinalFallback := map[string]int64{}
	for rows.Next() {
		if err := ctx.Err(); err != nil {
			return err
		}
		var (
			id, messageID, sessionID, typ sql.NullString
			ordinal                       any
			data                          sql.NullString
		)
		if err := rows.Scan(&id, &messageID, &sessionID, &ordinal, &typ, &data); err != nil {
			return fmt.Errorf("scan %s: %w", table, err)
		}
		sid := strings.TrimSpace(sessionID.String)
		sess := byID[sid]
		if sess == nil {
			continue
		}
		mid := strings.TrimSpace(messageID.String)
		idx, ok := msgIndex[sid][mid]
		if !ok {
			continue
		}
		raw := strings.TrimSpace(data.String)
		if raw == "" || !json.Valid([]byte(raw)) {
			sess.malformed++
			if sess.firstBad == "" {
				label := strings.TrimSpace(id.String)
				if label == "" {
					label = mid
				}
				sess.firstBad = label
			}
			continue
		}
		part := sourcePart{
			ordinal: asInt64(ordinal),
			typ:     strings.TrimSpace(typ.String),
			data:    json.RawMessage(raw),
		}
		if part.typ == "" {
			part.typ = typeOf(part.data)
		}
		if !v2 || !cols["ordinal"] {
			part.ordinal = ordinalFallback[sid+"\x00"+mid]
			ordinalFallback[sid+"\x00"+mid]++
		}
		sess.messages[idx].parts = append(sess.messages[idx].parts, part)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate %s: %w", table, err)
	}
	return nil
}
