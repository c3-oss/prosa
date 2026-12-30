CREATE TABLE session_refs (
  session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
  kind       TEXT NOT NULL CHECK (kind IN ('branch', 'pr')),
  ref        TEXT NOT NULL,
  PRIMARY KEY (session_id, kind, ref)
);
CREATE INDEX session_refs_lookup ON session_refs(kind, ref, session_id);
