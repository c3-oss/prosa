ALTER TABLE run_messages DROP COLUMN IF EXISTS released_via;
ALTER TABLE run_messages DROP COLUMN IF EXISTS released_by;
ALTER TABLE run_messages DROP COLUMN IF EXISTS released_at;
ALTER TABLE runs DROP COLUMN IF EXISTS change_requests;
