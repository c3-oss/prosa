-- Whether a run works in the project itself, whether the end of its conversation
-- is still missing, and where each message begins in that conversation.
ALTER TABLE runs ADD COLUMN IF NOT EXISTS in_place BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE runs ADD COLUMN IF NOT EXISTS unsent BOOLEAN NOT NULL DEFAULT FALSE;

-- The requests that changed a saved run, so that none of them counts twice.
ALTER TABLE runs ADD COLUMN IF NOT EXISTS change_requests TEXT[] NOT NULL DEFAULT '{}';

-- How many turns the session had before the message. -1 while the machine has
-- not counted them, NULL when it does not say.
ALTER TABLE run_messages ADD COLUMN IF NOT EXISTS turns_before BIGINT;
