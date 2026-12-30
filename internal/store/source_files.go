package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/c3-oss/prosa/pkg/importer"
)

// Without this the importers would silently read every file again.
var _ importer.SourceFiles = (*Store)(nil)

// SourceFile returns what the file at path looked like when an import last read it.
func (s *Store) SourceFile(ctx context.Context, path string) (importer.SourceFile, bool, error) {
	var (
		file         importer.SourceFile
		inode, mtime int64
	)
	err := s.db.QueryRowContext(ctx,
		`SELECT inode, size, mtime_ns, session_id, hash FROM source_files WHERE path = ?`, path,
	).Scan(&inode, &file.Size, &mtime, &file.SessionID, &file.Hash)
	if errors.Is(err, sql.ErrNoRows) {
		return importer.SourceFile{}, false, nil
	}
	if err != nil {
		return importer.SourceFile{}, false, err
	}
	file.Inode, file.ModTime = uint64(inode), time.Unix(0, mtime)
	return file, true, nil
}

// RecordSourceFile remembers a file that an import has read.
func (s *Store) RecordSourceFile(ctx context.Context, path string, file importer.SourceFile) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO source_files (path, inode, size, mtime_ns, session_id, hash)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(path) DO UPDATE SET
			inode      = excluded.inode,
			size       = excluded.size,
			mtime_ns   = excluded.mtime_ns,
			session_id = excluded.session_id,
			hash       = excluded.hash
	`, path, int64(file.Inode), file.Size, file.ModTime.UnixNano(), file.SessionID, file.Hash)
	return err
}
