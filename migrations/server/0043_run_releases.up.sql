-- The requests that changed a saved run, so that none of them counts twice.
ALTER TABLE runs ADD COLUMN IF NOT EXISTS change_requests TEXT[] NOT NULL DEFAULT '{}';

-- Who let a saved message start, and when. It keeps who asked for it.
ALTER TABLE run_messages ADD COLUMN IF NOT EXISTS released_at TIMESTAMPTZ;
ALTER TABLE run_messages ADD COLUMN IF NOT EXISTS released_by TEXT;
ALTER TABLE run_messages ADD COLUMN IF NOT EXISTS released_via TEXT;
