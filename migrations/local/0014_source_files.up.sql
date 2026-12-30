-- What each source file looked like when an import last read it, so that sync can skip
-- one that did not change without reading it again.
CREATE TABLE source_files (
  path       TEXT PRIMARY KEY,
  inode      INTEGER NOT NULL,
  size       INTEGER NOT NULL,
  mtime_ns   INTEGER NOT NULL,
  session_id TEXT NOT NULL,
  hash       TEXT NOT NULL
) WITHOUT ROWID;
