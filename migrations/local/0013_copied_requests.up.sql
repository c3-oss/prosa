-- A forked Claude Code session begins with a copy of the transcript it came from,
-- the ids and times of its requests included. A request belongs to the session that was
-- here first.
CREATE INDEX idx_session_requests_id ON session_requests(json_extract(payload, '$.ID'));

CREATE TEMP TABLE copied_requests AS
SELECT session_id, ordinal FROM (
  SELECT r.session_id, r.ordinal, ROW_NUMBER() OVER (
    PARTITION BY json_extract(r.payload, '$.ID'), json_extract(r.payload, '$.Timestamp')
    ORDER BY s.rowid, r.ordinal
  ) AS n
  FROM session_requests r JOIN sessions s ON s.id = r.session_id
  WHERE s.agent = 'claude-code' AND json_extract(r.payload, '$.ID') NOT LIKE 'line:%'
) WHERE n > 1;

DELETE FROM session_requests
WHERE (session_id, ordinal) IN (SELECT session_id, ordinal FROM copied_requests);

DELETE FROM session_usage
WHERE session_id IN (SELECT session_id FROM copied_requests)
  AND session_id NOT IN (SELECT session_id FROM session_requests);

UPDATE session_usage SET (
  total_tokens, input_tokens, output_tokens,
  cached_tokens, cache_read_tokens, cache_creation_tokens
) = (
  SELECT SUM(json_extract(payload, '$.Usage.TotalTokens')),
         SUM(json_extract(payload, '$.Usage.InputTokens')),
         SUM(json_extract(payload, '$.Usage.OutputTokens')),
         SUM(json_extract(payload, '$.Usage.CachedTokens')),
         SUM(json_extract(payload, '$.Usage.CacheReadTokens')),
         SUM(json_extract(payload, '$.Usage.CacheCreationTokens'))
  FROM session_requests r WHERE r.session_id = session_usage.session_id
)
WHERE session_id IN (SELECT session_id FROM copied_requests);

-- A newer projection than the one on the server, so that the next sync sends them again.
UPDATE sessions SET
  projection_version = 16,
  request_coverage = CASE
    WHEN id IN (SELECT session_id FROM session_requests) THEN request_coverage ELSE 'none'
  END
WHERE id IN (SELECT session_id FROM copied_requests);

DROP TABLE copied_requests;
