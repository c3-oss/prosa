-- Keeps every session, device and app token. The version before shows all of
-- them to every address in PROSA_OWNER_EMAILS.
DROP TRIGGER IF EXISTS prosa_sessions_owner ON sessions;
DROP FUNCTION IF EXISTS prosa_session_owner();

ALTER TABLE sessions DROP COLUMN private, DROP COLUMN person_id, DROP COLUMN organization_id;
ALTER TABLE devices DROP COLUMN private_before, DROP COLUMN person_id, DROP COLUMN organization_id;
ALTER TABLE app_tokens DROP COLUMN person_id, DROP COLUMN organization_id;
ALTER TABLE auth_codes DROP COLUMN private_before, DROP COLUMN person_id, DROP COLUMN organization_id;

DROP TABLE organization_activity, invitations, team_access, team_people, teams, organization_people, organizations, person_emails, people;
