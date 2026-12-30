CREATE INDEX turns_session_time_idx ON turns(session_id, ts, id);
DROP INDEX turns_session_idx;
