-- Where raw files are kept. docs/architecture/storage.md explains the tables.

-- A place is known by the id in its prosa-place.json. raw_uri begins with base,
-- which stays when the place gets another address. Going back leaves this table, so that
-- these places are still known the next time.
CREATE TABLE IF NOT EXISTS storage_places (
  id       TEXT PRIMARY KEY,
  base     TEXT NOT NULL UNIQUE,
  address  TEXT NOT NULL,
  name     TEXT NOT NULL,
  added_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  seen_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- The place that the owner chose for new files.
CREATE TABLE storage_choice (
  one      BOOLEAN PRIMARY KEY DEFAULT TRUE CHECK (one),
  place_id TEXT NOT NULL REFERENCES storage_places(id)
);

CREATE TABLE storage_jobs (
  id           BIGSERIAL PRIMARY KEY,
  kind         TEXT NOT NULL CHECK (kind IN ('move', 'check', 'clean')),
  state        TEXT NOT NULL DEFAULT 'running' CHECK (state IN ('running', 'paused', 'done', 'stopped')),
  place_id     TEXT REFERENCES storage_places(id) ON DELETE SET NULL,
  remove_old   BOOLEAN NOT NULL DEFAULT FALSE,
  reads        TEXT NOT NULL DEFAULT 'all' CHECK (reads IN ('all', 'near', 'none')),
  cause        TEXT NOT NULL DEFAULT 'person' CHECK (cause IN ('person', 'routine', 'accept')),
  cursor       TEXT NOT NULL DEFAULT '',
  total_files  BIGINT NOT NULL DEFAULT 0,
  total_bytes  BIGINT NOT NULL DEFAULT 0,
  done_files   BIGINT NOT NULL DEFAULT 0,
  done_bytes   BIGINT NOT NULL DEFAULT 0,
  failed_files BIGINT NOT NULL DEFAULT 0,
  fixed_files  BIGINT NOT NULL DEFAULT 0,
  kept_files   BIGINT NOT NULL DEFAULT 0,
  unread_files BIGINT NOT NULL DEFAULT 0,
  lost_files   BIGINT NOT NULL DEFAULT 0,
  missed_files BIGINT NOT NULL DEFAULT 0,
  note         TEXT NOT NULL DEFAULT '',
  note_kind    TEXT NOT NULL DEFAULT '',
  runner       TEXT NOT NULL DEFAULT '',
  lease_until  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  busy_seconds DOUBLE PRECISION NOT NULL DEFAULT 0,
  finished_at  TIMESTAMPTZ
);
CREATE UNIQUE INDEX storage_jobs_one_at_a_time ON storage_jobs ((TRUE)) WHERE state IN ('running', 'paused');

-- When a check begins by itself, and which files it reads whole. Without a row it is every
-- month, and it reads what is near.
CREATE TABLE storage_routine (
  one   BOOLEAN PRIMARY KEY DEFAULT TRUE CHECK (one),
  every TEXT NOT NULL CHECK (every IN ('week', 'month', 'never')),
  reads TEXT NOT NULL CHECK (reads IN ('all', 'near'))
);

-- Sessions whose file is missing, cannot be read or is not what the agent wrote. told_at is
-- when their device first heard so, asked_at when it heard it again in a later sync, and
-- accepted_at when the owner took the loss.
CREATE TABLE storage_problems (
  session_id  TEXT PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE,
  kind        TEXT NOT NULL CHECK (kind IN ('missing', 'damaged', 'unreadable', 'unset')),
  uri         TEXT NOT NULL,
  detail      TEXT NOT NULL DEFAULT '',
  found_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  told_at     TIMESTAMPTZ,
  asked_at    TIMESTAMPTZ,
  accepted_at TIMESTAMPTZ
);

-- Good files that a move or a repair has left where they were. job_id is the clean that
-- takes them away. What no session has waits in raw_removals.
CREATE TABLE storage_copies (
  uri        TEXT PRIMARY KEY,
  session_id TEXT NOT NULL,
  raw_hash   TEXT NOT NULL,
  size       BIGINT NOT NULL,
  job_id     BIGINT,
  copied_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- The files themselves, when the place is Postgres. The data is packed already.
CREATE TABLE storage_blobs (
  key  TEXT NOT NULL,
  part INTEGER NOT NULL,
  size BIGINT NOT NULL,
  data BYTEA NOT NULL,
  PRIMARY KEY (key, part)
);
ALTER TABLE storage_blobs ALTER COLUMN data SET STORAGE EXTERNAL;

-- What a file takes where it is. NULL is the same as raw_size.
ALTER TABLE sessions ADD COLUMN raw_stored BIGINT;
