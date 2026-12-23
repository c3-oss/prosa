-- Keeps every session. The version before shows all of them to every address in
-- PROSA_OWNER_EMAILS and forgets which were deleted, so with other people, private
-- or deleted sessions this stops, until
-- SET prosa.show_everything = 'yes' in the same connection says that it is meant.
LOCK TABLE sessions, raw_removals; -- a server may still be running

DO $$
BEGIN
  IF COALESCE(current_setting('prosa.show_everything', TRUE), '') <> 'yes' AND (
    EXISTS (SELECT 1 FROM sessions WHERE private OR person_id <> 'person-1' OR organization_id <> 'org-1')
    OR EXISTS (SELECT 1 FROM organization_people WHERE person_id <> 'person-1' OR organization_id <> 'org-1')
    OR EXISTS (SELECT 1 FROM deleted_sessions)
  ) THEN
    RAISE EXCEPTION 'going back shows the sessions of everyone to the owner of the server'
      USING HINT = 'SET prosa.show_everything = ''yes'' to do it anyway';
  END IF;
  -- Nothing else knows which files of deleted sessions are still in the storage.
  IF EXISTS (SELECT 1 FROM raw_removals) THEN
    RAISE EXCEPTION 'raw files of deleted or replaced sessions still wait to be removed from the storage'
      USING HINT = 'Let the server run until raw_removals is empty, or remove the files it lists yourself and empty it.';
  END IF;
END $$;

-- That version lets a token read everything, so only those of the owner stay.
DELETE FROM device_tokens WHERE device_id IN (SELECT id FROM devices WHERE person_id <> 'person-1');
UPDATE devices SET revoked_at = NOW() WHERE revoked_at IS NULL AND person_id <> 'person-1';
DELETE FROM app_tokens WHERE person_id <> 'person-1';
DELETE FROM auth_codes WHERE person_id <> 'person-1';

DROP TRIGGER IF EXISTS prosa_sessions_owner ON sessions;
DROP FUNCTION IF EXISTS prosa_session_owner();

ALTER TABLE sessions DROP COLUMN private, DROP COLUMN person_id, DROP COLUMN organization_id;
ALTER TABLE devices DROP COLUMN private_before, DROP COLUMN person_id, DROP COLUMN organization_id;
ALTER TABLE app_tokens DROP COLUMN person_id, DROP COLUMN organization_id;
ALTER TABLE auth_codes DROP COLUMN private_before, DROP COLUMN person_id, DROP COLUMN organization_id;

DROP TABLE raw_removals, deleted_sessions, organization_activity, invitations, team_access, team_people, teams, organization_people, organizations, person_emails, people;
