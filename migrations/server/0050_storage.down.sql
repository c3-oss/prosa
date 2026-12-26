-- The version before this one reads whole files from one S3 bucket and nothing else.
-- Dropping the tables would delete what is in Postgres and lose track of the rest.
-- A place that got another address keeps its base, so there raw_uri is not the address.
DO $$
BEGIN
  IF EXISTS (SELECT 1 FROM storage_blobs WHERE key <> 'prosa-place.json') OR EXISTS (
    SELECT 1 FROM sessions s WHERE raw_uri <> '' AND (
      raw_uri NOT LIKE 's3://%' OR raw_uri LIKE '%.zst'
      OR EXISTS (SELECT 1 FROM storage_places p WHERE starts_with(s.raw_uri, p.base) AND rtrim(split_part(p.address, '?', 1), '/') || '/' <> p.base)))
    -- That version removes only from the bucket, and forgets no file.
    OR EXISTS (
    SELECT 1 FROM raw_removals r WHERE uri NOT LIKE 's3://%'
      OR EXISTS (SELECT 1 FROM storage_places p WHERE starts_with(r.uri, p.base) AND rtrim(split_part(p.address, '?', 1), '/') || '/' <> p.base))
    -- Two services can each have a bucket with this name.
    OR (SELECT count(DISTINCT (split_part(s.uri, '/', 3), (
          SELECT substring(p.address FROM 'endpoint=([^&]*)') FROM storage_places p
          WHERE starts_with(s.uri, p.base) ORDER BY length(p.base) DESC LIMIT 1)))
        FROM (SELECT raw_uri FROM sessions WHERE raw_uri <> '' UNION ALL SELECT uri FROM raw_removals) AS s(uri)) > 1
  THEN
    RAISE EXCEPTION 'raw files are where the version before cannot read them'
      USING HINT = 'Move every file to the bucket of PROSA_S3_BUCKET, remove the old copies, let the server empty raw_removals, and try again.';
  END IF;
END $$;

ALTER TABLE sessions DROP COLUMN raw_stored;
DROP TABLE storage_blobs, storage_copies, storage_problems, storage_jobs, storage_routine, storage_choice;
-- storage_places stays. The mark in a bucket stays too, and without its row the next
-- upgrade would take the bucket for the one of another prosa. The mark of this one is gone.
DELETE FROM storage_places WHERE base LIKE 'postgres:%';
