-- Agents that somebody made, and what they know. Versions never change, so a
-- run can say what it was told.
CREATE TABLE skills (
  id         TEXT PRIMARY KEY, -- the name in its SKILL.md
  version    INTEGER NOT NULL,
  removed_at TIMESTAMPTZ
);
CREATE TABLE skill_versions (
  skill_id    TEXT NOT NULL REFERENCES skills(id),
  version     INTEGER NOT NULL,
  description TEXT NOT NULL,
  files       JSONB NOT NULL,
  hash        TEXT NOT NULL,
  scripts     BOOLEAN NOT NULL, -- it has more than text
  made_by     TEXT NOT NULL,
  made_via    TEXT NOT NULL,
  created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  PRIMARY KEY (skill_id, version)
);

CREATE TABLE agents (
  id         TEXT PRIMARY KEY,
  version    INTEGER NOT NULL,
  removed_at TIMESTAMPTZ
);
CREATE TABLE agent_versions (
  agent_id   TEXT NOT NULL REFERENCES agents(id),
  version    INTEGER NOT NULL,
  name       TEXT NOT NULL,
  face       TEXT NOT NULL,
  runs_on    TEXT NOT NULL,
  profile    TEXT NOT NULL DEFAULT '',
  model      TEXT NOT NULL DEFAULT '',
  effort     TEXT NOT NULL DEFAULT '',
  freedom    TEXT NOT NULL CHECK (freedom IN ('look', 'edit', 'full')),
  about      TEXT NOT NULL DEFAULT '',
  prompt     TEXT NOT NULL DEFAULT '',
  skills     TEXT[] NOT NULL DEFAULT '{}',
  mcp        JSONB NOT NULL DEFAULT '[]', -- for later, always empty now
  made_by    TEXT NOT NULL,
  made_via   TEXT NOT NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  PRIMARY KEY (agent_id, version)
);

CREATE TABLE boards (
  id         TEXT PRIMARY KEY, -- short and readable, part of addresses
  request_id TEXT UNIQUE,
  name       TEXT NOT NULL,
  device_id  TEXT REFERENCES devices(id) ON DELETE SET NULL,
  folder     TEXT NOT NULL DEFAULT '',
  remote     TEXT NOT NULL DEFAULT '',
  last_card  INTEGER NOT NULL DEFAULT 0,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  removed_at TIMESTAMPTZ
);

CREATE TABLE cards (
  id            BIGSERIAL PRIMARY KEY,
  request_id    TEXT UNIQUE,
  board_id      TEXT NOT NULL REFERENCES boards(id) ON DELETE CASCADE,
  number        INTEGER NOT NULL,
  title         TEXT NOT NULL,
  body          TEXT NOT NULL DEFAULT '',
  version       INTEGER NOT NULL DEFAULT 1, -- of the title and the body
  col           TEXT NOT NULL CHECK (col IN ('backlog', 'todo', 'doing', 'blocked', 'done')),
  place         DOUBLE PRECISION NOT NULL,
  made_by       TEXT NOT NULL,
  made_by_agent TEXT REFERENCES agents(id),
  made_by_run   TEXT REFERENCES runs(id) ON DELETE SET NULL,
  -- The card whose turns and money this one uses, when an agent made it and it
  -- was let to start.
  root_id       BIGINT REFERENCES cards(id),
  -- What its owner allows here.
  freedom       TEXT NOT NULL DEFAULT 'edit' CHECK (freedom IN ('look', 'edit', 'full')),
  max_usd       DOUBLE PRECISION NOT NULL DEFAULT 2,
  max_turns     INTEGER NOT NULL DEFAULT 8,
  may_ask       BOOLEAN NOT NULL DEFAULT TRUE,
  may_start     BOOLEAN NOT NULL DEFAULT FALSE,
  live          BOOLEAN NOT NULL DEFAULT FALSE, -- started, and not stopped or settled since
  -- The start whose work goes on: the newest message before it, and what it found
  -- here, for when it is taken back before anybody began.
  start         JSONB,
  placed_by_you BOOLEAN NOT NULL DEFAULT FALSE, -- moved by a person since the last start
  -- What waits for a person: '', 'stuck', 'failed', 'limit'. Questions and changes
  -- are read from where they are.
  halt          TEXT NOT NULL DEFAULT '',
  halt_text     TEXT NOT NULL DEFAULT '',
  halt_agent    TEXT REFERENCES agents(id),
  -- The one copy of the project that its agents work in.
  branch        TEXT NOT NULL DEFAULT '',
  review        TEXT NOT NULL DEFAULT '' CHECK (review IN ('', 'open', 'kept', 'branched', 'discarded')),
  settling      TEXT NOT NULL DEFAULT '',
  problem       TEXT NOT NULL DEFAULT '', -- why the last decision about the changes did not work
  files_changed INTEGER NOT NULL DEFAULT 0,
  lines_added   INTEGER NOT NULL DEFAULT 0,
  lines_removed INTEGER NOT NULL DEFAULT 0,
  changes       JSONB,
  copy_on       TEXT REFERENCES devices(id) ON DELETE SET NULL, -- the machine that all of this is about
  seq           BIGINT NOT NULL DEFAULT 0,                      -- of its last report
  created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  moved_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  removed_at    TIMESTAMPTZ,
  UNIQUE (board_id, number)
);
CREATE INDEX cards_board_idx ON cards(board_id, col, place) WHERE removed_at IS NULL;
CREATE INDEX cards_root_idx ON cards(root_id) WHERE root_id IS NOT NULL;

ALTER TABLE runs
  ADD COLUMN card_id       BIGINT REFERENCES cards(id) ON DELETE SET NULL,
  ADD COLUMN agent_id      TEXT REFERENCES agents(id),
  ADD COLUMN agent_version INTEGER NOT NULL DEFAULT 0,
  ADD COLUMN skills        JSONB; -- names, versions and hashes
CREATE INDEX runs_card_idx ON runs(card_id) WHERE card_id IS NOT NULL;

ALTER TABLE run_messages
  ADD COLUMN by_run     TEXT REFERENCES runs(id) ON DELETE SET NULL, -- the run that asked for this one
  ADD COLUMN comes_back BOOLEAN NOT NULL DEFAULT FALSE,              -- the answer goes to that run
  ADD COLUMN notes      INTEGER NOT NULL DEFAULT 0;                  -- comments its agent wrote

-- Who is on a card. An agent has one conversation there at a time.
CREATE TABLE card_agents (
  card_id  BIGINT NOT NULL REFERENCES cards(id) ON DELETE CASCADE,
  agent_id TEXT NOT NULL REFERENCES agents(id),
  position INTEGER NOT NULL,
  starts   TEXT NOT NULL CHECK (starts IN ('now', 'after', 'asked')),
  waits    BOOLEAN NOT NULL DEFAULT FALSE, -- for the ones before it, in this start
  run_id   TEXT REFERENCES runs(id) ON DELETE SET NULL,
  PRIMARY KEY (card_id, agent_id)
);

-- Comments, and everything else that happened to a card.
CREATE TABLE card_notes (
  id         BIGSERIAL PRIMARY KEY,
  request_id TEXT UNIQUE,
  card_id    BIGINT NOT NULL REFERENCES cards(id) ON DELETE CASCADE,
  kind       TEXT NOT NULL CHECK (kind IN ('comment', 'made', 'moved', 'edited', 'started', 'asked', 'ended', 'stopped', 'halted', 'settled', 'limits')),
  by_kind    TEXT NOT NULL CHECK (by_kind IN ('person', 'agent', 'prosa')),
  by_name    TEXT NOT NULL,
  agent_id   TEXT REFERENCES agents(id),
  run_id     TEXT REFERENCES runs(id) ON DELETE SET NULL,
  via        TEXT NOT NULL DEFAULT '',
  body       TEXT NOT NULL DEFAULT '',
  data       JSONB NOT NULL DEFAULT '{}',
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX card_notes_card_idx ON card_notes(card_id, id);

-- What to do with the changes of a card, until its machine has done it.
CREATE TABLE card_orders (
  id         BIGSERIAL PRIMARY KEY,
  card_id    BIGINT NOT NULL REFERENCES cards(id) ON DELETE CASCADE,
  device_id  TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
  kind       TEXT NOT NULL CHECK (kind IN ('keep', 'branch', 'discard')),
  asked_by   TEXT NOT NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  done_at    TIMESTAMPTZ
);
CREATE UNIQUE INDEX card_orders_open_idx ON card_orders(card_id) WHERE done_at IS NULL;

-- What lets the agent of a run reach its board, for one message.
CREATE TABLE run_keys (
  hash       TEXT PRIMARY KEY,
  run_id     TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
  message_id BIGINT NOT NULL REFERENCES run_messages(id) ON DELETE CASCADE
);
CREATE INDEX run_keys_run_idx ON run_keys(run_id);
