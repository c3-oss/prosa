-- The email address of whoever approved the login. It is empty for logins from before.
ALTER TABLE auth_codes ADD COLUMN approved_by TEXT NOT NULL DEFAULT '';
ALTER TABLE device_tokens ADD COLUMN approved_by TEXT NOT NULL DEFAULT '';
