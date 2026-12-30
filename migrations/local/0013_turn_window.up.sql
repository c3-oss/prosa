CREATE INDEX idx_turns_session_ts_id ON turns(session_id, ts, id);
DROP INDEX idx_turns_session;
