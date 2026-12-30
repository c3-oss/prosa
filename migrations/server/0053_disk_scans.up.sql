-- What `prosa disk scan` found on a device, and what the owner chose to remove there.
-- Each device has only its last scan.
CREATE TABLE disk_scans (
  id             TEXT        PRIMARY KEY,
  device_id      TEXT        NOT NULL UNIQUE REFERENCES devices(id) ON DELETE CASCADE,
  created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  database_bytes BIGINT      NOT NULL DEFAULT 0,
  other_bytes    BIGINT      NOT NULL DEFAULT 0,
  parts          TEXT[]      NOT NULL DEFAULT '{agent,copy}',
  confirmed_at   TIMESTAMPTZ,
  started_at     TIMESTAMPTZ,
  finished_at    TIMESTAMPTZ
);

CREATE TABLE disk_scan_profiles (
  scan_id      TEXT    NOT NULL REFERENCES disk_scans(id) ON DELETE CASCADE,
  position     INTEGER NOT NULL,
  agent        TEXT    NOT NULL,
  profile      TEXT    NOT NULL,
  configured   BOOLEAN NOT NULL,
  removable    BOOLEAN NOT NULL,
  sessions     BIGINT  NOT NULL,
  agent_bytes  BIGINT  NOT NULL,
  copy_bytes   BIGINT  NOT NULL,
  synced_bytes BIGINT  NOT NULL,
  PRIMARY KEY (scan_id, position)
);

CREATE TABLE disk_scan_items (
  scan_id          TEXT    NOT NULL REFERENCES disk_scans(id) ON DELETE CASCADE,
  number           INTEGER NOT NULL,
  agent            TEXT    NOT NULL,
  profile          TEXT    NOT NULL,
  session_id       TEXT    NOT NULL,
  sessions         BIGINT  NOT NULL,
  last_activity_at TIMESTAMPTZ,
  agent_bytes      BIGINT  NOT NULL,
  copy_bytes       BIGINT  NOT NULL,
  extra_bytes      BIGINT  NOT NULL,
  kept_bytes       BIGINT  NOT NULL,
  kept_reason      TEXT    NOT NULL DEFAULT '',
  chosen           BOOLEAN NOT NULL DEFAULT FALSE,
  outcome          TEXT    NOT NULL DEFAULT '',
  freed_bytes      BIGINT  NOT NULL DEFAULT 0,
  PRIMARY KEY (scan_id, number)
);
