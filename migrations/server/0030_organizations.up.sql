-- People, organizations, teams, and who sees whose sessions.
-- docs/architecture/access.md has the rules.

CREATE TABLE people (
  id         TEXT PRIMARY KEY,
  name       TEXT NOT NULL DEFAULT '',
  founder    BOOLEAN NOT NULL DEFAULT FALSE,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE UNIQUE INDEX people_founder_idx ON people(founder) WHERE founder;
CREATE INDEX people_name_idx ON people(lower(name)); -- to tell two with one name apart

CREATE TABLE person_emails (
  email     TEXT PRIMARY KEY CHECK (email = lower(email) AND email <> ''),
  person_id TEXT NOT NULL REFERENCES people(id) ON DELETE CASCADE,
  added_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX person_emails_person_idx ON person_emails(person_id);

-- seen_version goes up when sessions leave the sight of someone in a way that
-- the rules do not show.
CREATE TABLE organizations (
  id           TEXT PRIMARY KEY,
  name         TEXT NOT NULL DEFAULT '',
  seen_version BIGINT NOT NULL DEFAULT 0,
  started_by   TEXT REFERENCES people(id) ON DELETE SET NULL, -- to count them
  created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX organizations_started_idx ON organizations(started_by);

-- The row of someone who left stays, because their sessions do. email is the
-- address they came with, the only one that this organization is shown.
CREATE TABLE organization_people (
  organization_id TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  person_id       TEXT NOT NULL REFERENCES people(id) ON DELETE CASCADE,
  email           TEXT,
  role            TEXT NOT NULL CHECK (role IN ('owner', 'admin', 'member')),
  joined_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  left_at         TIMESTAMPTZ,
  PRIMARY KEY (organization_id, person_id)
);
CREATE INDEX organization_people_person_idx ON organization_people(person_id);

CREATE TABLE teams (
  id              TEXT PRIMARY KEY,
  organization_id TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  name            TEXT NOT NULL,
  created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  UNIQUE (organization_id, id)
);
CREATE UNIQUE INDEX teams_name_idx ON teams(organization_id, lower(name));

-- The organization in these keys makes a rule across two of them impossible.
CREATE TABLE team_people (
  organization_id TEXT NOT NULL,
  team_id         TEXT NOT NULL,
  person_id       TEXT NOT NULL,
  PRIMARY KEY (team_id, person_id),
  FOREIGN KEY (organization_id, team_id) REFERENCES teams(organization_id, id) ON DELETE CASCADE,
  FOREIGN KEY (organization_id, person_id) REFERENCES organization_people(organization_id, person_id) ON DELETE CASCADE
);
CREATE INDEX team_people_person_idx ON team_people(organization_id, person_id);

-- The people of viewer_team see the sessions of those of seen_team, or only
-- their figures. A team with itself is the rule inside it. No row is nothing.
CREATE TABLE team_access (
  organization_id TEXT NOT NULL,
  viewer_team     TEXT NOT NULL,
  seen_team       TEXT NOT NULL,
  level           TEXT NOT NULL CHECK (level IN ('figures', 'sessions')),
  PRIMARY KEY (viewer_team, seen_team),
  FOREIGN KEY (organization_id, viewer_team) REFERENCES teams(organization_id, id) ON DELETE CASCADE,
  FOREIGN KEY (organization_id, seen_team) REFERENCES teams(organization_id, id) ON DELETE CASCADE
);

-- viewer_id sees more of person_id than before, and person_id has not put the
-- notice of it away. Seeing the sessions of someone is a row for each level.
CREATE TABLE new_viewers (
  id              BIGINT GENERATED ALWAYS AS IDENTITY,
  organization_id TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  person_id       TEXT NOT NULL REFERENCES people(id) ON DELETE CASCADE,
  viewer_id       TEXT NOT NULL REFERENCES people(id) ON DELETE CASCADE,
  level           TEXT NOT NULL CHECK (level IN ('figures', 'sessions')),
  by_id           TEXT NOT NULL REFERENCES people(id) ON DELETE CASCADE,
  at              TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  PRIMARY KEY (organization_id, person_id, viewer_id, level)
);

-- secret is the end of the link to it. It says who invited whom and opens nothing.
CREATE TABLE invitations (
  id              TEXT PRIMARY KEY,
  secret          TEXT NOT NULL UNIQUE DEFAULT gen_random_uuid(),
  organization_id TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  email           TEXT NOT NULL CHECK (email = lower(email) AND email <> ''),
  role            TEXT NOT NULL CHECK (role IN ('owner', 'admin', 'member')),
  team_ids        TEXT[] NOT NULL DEFAULT '{}',
  invited_by      TEXT NOT NULL REFERENCES people(id) ON DELETE CASCADE,
  created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  UNIQUE (organization_id, email)
);
CREATE INDEX invitations_email_idx ON invitations(email);

-- What is sent again after somebody deleted it here is only for its person.
CREATE TABLE deleted_sessions (
  id         TEXT PRIMARY KEY,
  deleted_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- Raw files that no session names any more, until the object storage says that
-- they are gone.
CREATE TABLE raw_removals (
  uri     TEXT PRIMARY KEY,
  since   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  tries   INTEGER NOT NULL DEFAULT 0,
  next_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- detail keeps the names as they were.
CREATE TABLE organization_activity (
  id              BIGSERIAL PRIMARY KEY,
  organization_id TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  at              TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
  person_id       TEXT REFERENCES people(id) ON DELETE SET NULL,
  action          TEXT NOT NULL,
  detail          JSONB NOT NULL DEFAULT '{}'
);
CREATE INDEX organization_activity_idx ON organization_activity(organization_id, id DESC);

-- All there is belongs to the founder: the person in PROSA_OWNER_EMAILS, who
-- gets an address and a name at the next sign-in.
INSERT INTO people(id, founder) VALUES ('person-1', TRUE);
INSERT INTO organizations(id) VALUES ('org-1');
INSERT INTO organization_people(organization_id, person_id, role) VALUES ('org-1', 'person-1', 'owner');

ALTER TABLE devices ADD COLUMN organization_id TEXT NOT NULL DEFAULT 'org-1';
ALTER TABLE devices ADD COLUMN person_id TEXT NOT NULL DEFAULT 'person-1';
ALTER TABLE devices ADD COLUMN private_before TIMESTAMPTZ;
ALTER TABLE devices ADD FOREIGN KEY (organization_id, person_id) REFERENCES organization_people(organization_id, person_id);
CREATE UNIQUE INDEX devices_owner_idx ON devices(organization_id, person_id, machine_id, id);

ALTER TABLE app_tokens ADD COLUMN organization_id TEXT NOT NULL DEFAULT 'org-1';
ALTER TABLE app_tokens ADD COLUMN person_id TEXT NOT NULL DEFAULT 'person-1';
ALTER TABLE app_tokens ADD FOREIGN KEY (organization_id, person_id) REFERENCES organization_people(organization_id, person_id) ON DELETE CASCADE;

ALTER TABLE auth_codes ADD COLUMN organization_id TEXT;
ALTER TABLE auth_codes ADD COLUMN person_id TEXT;
ALTER TABLE auth_codes ADD COLUMN private_before TIMESTAMPTZ;
UPDATE auth_codes SET organization_id = 'org-1', person_id = 'person-1' WHERE state = 'APPROVED';

-- The defaults fill the rows without writing the table again. They go, so that
-- a session never lands with the founder by mistake.
ALTER TABLE sessions ADD COLUMN organization_id TEXT NOT NULL DEFAULT 'org-1';
ALTER TABLE sessions ADD COLUMN person_id TEXT NOT NULL DEFAULT 'person-1';
ALTER TABLE sessions ADD COLUMN private BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE sessions ALTER COLUMN organization_id DROP DEFAULT;
ALTER TABLE sessions ALTER COLUMN person_id DROP DEFAULT;
ALTER TABLE sessions ADD FOREIGN KEY (organization_id, person_id) REFERENCES organization_people(organization_id, person_id);
CREATE INDEX sessions_owner_started_idx ON sessions(organization_id, person_id, started_at DESC, id);
