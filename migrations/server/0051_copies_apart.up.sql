-- A file that another device had sent before the one in use. Its turns may be nowhere else, so
-- only a clean takes it away.
ALTER TABLE storage_copies ADD COLUMN apart BOOLEAN NOT NULL DEFAULT FALSE;
