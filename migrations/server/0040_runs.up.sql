-- Machines that take runs, the runs, and what was asked of them.
CREATE TABLE runners (
  device_id  TEXT PRIMARY KEY REFERENCES devices(id) ON DELETE CASCADE,
  offer      JSONB NOT NULL,
  last_seen  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE runs (
  id                 TEXT PRIMARY KEY,
  request_id         TEXT UNIQUE,
  device_id          TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
  title              TEXT NOT NULL,
  agent              TEXT NOT NULL,
  profile            TEXT NOT NULL DEFAULT '',
  folder             TEXT NOT NULL,
  project_remote     TEXT NOT NULL DEFAULT '',
  model              TEXT NOT NULL DEFAULT '',
  effort             TEXT NOT NULL DEFAULT '',
  freedom            TEXT NOT NULL CHECK (freedom IN ('look', 'edit', 'full')),
  own_copy           BOOLEAN NOT NULL DEFAULT FALSE,
  in_place           BOOLEAN NOT NULL DEFAULT FALSE,
  limit_usd          DOUBLE PRECISION NOT NULL DEFAULT 0,
  state              TEXT NOT NULL CHECK (state IN ('saved', 'queued', 'running', 'waiting', 'done', 'failed', 'stopped', 'interrupted')),
  session_id         TEXT NOT NULL DEFAULT '',
  unsent             BOOLEAN NOT NULL DEFAULT FALSE,
  resume_session_id  TEXT NOT NULL DEFAULT '',
  context_session_id TEXT NOT NULL DEFAULT '',
  activity           TEXT NOT NULL DEFAULT '',
  live_text          TEXT NOT NULL DEFAULT '',
  question           JSONB,
  error              TEXT NOT NULL DEFAULT '',
  cost_usd           DOUBLE PRECISION NOT NULL DEFAULT 0,
  branch             TEXT NOT NULL DEFAULT '',
  review             TEXT NOT NULL DEFAULT '' CHECK (review IN ('', 'open', 'kept', 'branched', 'discarded')),
  files_changed      INTEGER NOT NULL DEFAULT 0,
  lines_added        INTEGER NOT NULL DEFAULT 0,
  lines_removed      INTEGER NOT NULL DEFAULT 0,
  changes            JSONB,
  asked_by           TEXT NOT NULL,
  asked_via          TEXT NOT NULL,
  seen               BOOLEAN NOT NULL DEFAULT TRUE,
  seq                BIGINT NOT NULL DEFAULT 0,
  created_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  started_at         TIMESTAMPTZ,
  finished_at        TIMESTAMPTZ,
  updated_at         TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX runs_updated_idx ON runs(updated_at DESC);
CREATE INDEX runs_session_idx ON runs(session_id) WHERE session_id <> '';
CREATE INDEX runs_device_state_idx ON runs(device_id, state);

-- Every start, with who asked for it. An unsent row is the queue.
CREATE TABLE run_messages (
  id          BIGSERIAL PRIMARY KEY,
  request_id  TEXT UNIQUE,
  run_id      TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
  body        TEXT NOT NULL,
  freedom     TEXT NOT NULL CHECK (freedom IN ('look', 'edit', 'full')),
  asked_by    TEXT NOT NULL,
  asked_via   TEXT NOT NULL,
  held        BOOLEAN NOT NULL DEFAULT FALSE,
  created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  sent_at     TIMESTAMPTZ,
  started_at  TIMESTAMPTZ,
  finished_at TIMESTAMPTZ,
  outcome     TEXT NOT NULL DEFAULT '',
  error       TEXT NOT NULL DEFAULT '',
  cost_usd    DOUBLE PRECISION NOT NULL DEFAULT 0
);
CREATE INDEX run_messages_run_idx ON run_messages(run_id, id);
CREATE INDEX run_messages_open_idx ON run_messages(id) WHERE outcome = '';

-- Stop, answer, keep, branch and discard, until the machine has done them.
CREATE TABLE run_orders (
  id         BIGSERIAL PRIMARY KEY,
  run_id     TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
  kind       TEXT NOT NULL CHECK (kind IN ('stop', 'answer', 'keep', 'branch', 'discard')),
  answer     JSONB,
  asked_by   TEXT NOT NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  done_at    TIMESTAMPTZ
);
CREATE INDEX run_orders_open_idx ON run_orders(id) WHERE done_at IS NULL;
