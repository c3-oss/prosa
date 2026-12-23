-- The version before this one reads whole files from one S3 bucket and nothing else.
-- Dropping the tables would delete what is in Postgres and lose track of the rest.
DO $$
BEGIN
  IF EXISTS (SELECT 1 FROM storage_blobs) OR EXISTS (
    SELECT 1 FROM sessions s WHERE raw_uri <> '' AND (
      raw_uri NOT LIKE 's3://%' OR raw_uri LIKE '%.zst'
      OR EXISTS (SELECT 1 FROM storage_places p WHERE p.base LIKE '%~______/' AND starts_with(s.raw_uri, p.base))))
    OR (SELECT count(DISTINCT split_part(raw_uri, '/', 3)) FROM sessions WHERE raw_uri <> '') > 1
  THEN
    RAISE EXCEPTION 'raw files are where the version before cannot read them'
      USING HINT = 'Move every file to the bucket of PROSA_S3_BUCKET, remove the old copies, and try again.';
  END IF;
END $$;

ALTER TABLE sessions DROP COLUMN raw_stored;
DROP TABLE storage_blobs, storage_copies, storage_problems, storage_jobs, storage_choice, storage_places;
