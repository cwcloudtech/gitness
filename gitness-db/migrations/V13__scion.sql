-- The projects of the scion type (https://github.com/CarterT27/scion), beside GitLab's tables:
-- a project without a row here is a git project, as before. The files and the commits are also
-- in the git repository of the project, which everything else keeps reading.
CREATE TABLE IF NOT EXISTS gitness_scion_repositories (
  project_id bigint PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE,
  created_at timestamptz NOT NULL DEFAULT now()
);

-- The blobs, the trees and the metas. An id is the 34 bytes of the protocol.
CREATE TABLE IF NOT EXISTS gitness_scion_objects (
  project_id bigint NOT NULL REFERENCES gitness_scion_repositories(project_id) ON DELETE CASCADE,
  id bytea NOT NULL,
  -- The same content in the git repository. A meta has none, nor a tree which no changeset uses yet.
  git_sha text,
  size bigint NOT NULL,
  -- The canonical form. Empty for a blob: its content is only in the git repository.
  data bytea,
  PRIMARY KEY (project_id, id)
);
CREATE INDEX IF NOT EXISTS index_gitness_scion_objects_on_git_sha ON gitness_scion_objects (project_id, git_sha);

CREATE TABLE IF NOT EXISTS gitness_scion_changesets (
  project_id bigint NOT NULL REFERENCES gitness_scion_repositories(project_id) ON DELETE CASCADE,
  id bytea NOT NULL,
  git_sha text NOT NULL,
  -- What the revisions of a change have in common.
  change_id bytea NOT NULL,
  generation bigint NOT NULL,
  encoded bytea NOT NULL,
  -- Who sent it with a scion client. Empty: made by gitness, or converted from git.
  user_id bigint REFERENCES users(id) ON DELETE SET NULL,
  created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  PRIMARY KEY (project_id, id),
  UNIQUE (project_id, git_sha)
);
CREATE INDEX IF NOT EXISTS index_gitness_scion_changesets_on_change_id ON gitness_scion_changesets (project_id, change_id);

-- The branches.
CREATE TABLE IF NOT EXISTS gitness_scion_refs (
  project_id bigint NOT NULL REFERENCES gitness_scion_repositories(project_id) ON DELETE CASCADE,
  name text NOT NULL,
  target bytea NOT NULL,
  version bigint NOT NULL,
  updated_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (project_id, name)
);

CREATE TABLE IF NOT EXISTS gitness_scion_ref_log (
  project_id bigint NOT NULL REFERENCES gitness_scion_repositories(project_id) ON DELETE CASCADE,
  name text NOT NULL,
  version bigint NOT NULL,
  old_target bytea,
  -- Empty: the branch was deleted.
  new_target bytea,
  principal text NOT NULL,
  user_id bigint REFERENCES users(id) ON DELETE SET NULL,
  at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (project_id, name, version)
);

-- The changes which landed on a branch: the revision which was sent, and the one which is there.
CREATE TABLE IF NOT EXISTS gitness_scion_landed (
  project_id bigint NOT NULL REFERENCES gitness_scion_repositories(project_id) ON DELETE CASCADE,
  ref text NOT NULL,
  change_id bytea NOT NULL,
  source bytea NOT NULL,
  result bytea NOT NULL,
  version bigint NOT NULL,
  PRIMARY KEY (project_id, ref, change_id)
);

-- The sessions of the scion clients. The rights are read again at each call.
CREATE TABLE IF NOT EXISTS gitness_scion_sessions (
  token_sha256 text PRIMARY KEY,
  project_id bigint NOT NULL REFERENCES gitness_scion_repositories(project_id) ON DELETE CASCADE,
  user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  -- What it was made from: once this is revoked or finished, the session is over.
  access_token_id bigint,
  job_id bigint,
  read_only boolean NOT NULL DEFAULT false,
  expires_at timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS index_gitness_scion_sessions_on_project_id ON gitness_scion_sessions (project_id);
CREATE INDEX IF NOT EXISTS index_gitness_scion_sessions_on_expires_at ON gitness_scion_sessions (expires_at);

-- The sign-ins which wait for an approval in the browser.
CREATE TABLE IF NOT EXISTS gitness_scion_devices (
  device_sha256 text PRIMARY KEY,
  user_code text NOT NULL UNIQUE,
  user_id bigint REFERENCES users(id) ON DELETE CASCADE,
  project_id bigint REFERENCES gitness_scion_repositories(project_id) ON DELETE CASCADE,
  refused boolean NOT NULL DEFAULT false,
  expires_at timestamptz NOT NULL
);
