-- The other instances, GitLab or gitness, whose groups and projects are copied here.
CREATE TABLE IF NOT EXISTS gitness_remotes (
  id bigserial PRIMARY KEY,
  name text NOT NULL,
  url text NOT NULL,
  -- The access token, encrypted.
  token text NOT NULL,
  token_iv text NOT NULL,
  -- Only this group, with its subgroups. Empty: all that the token sees.
  group_path text NOT NULL DEFAULT '',
  verify_tls boolean NOT NULL DEFAULT true,
  -- The new accounts get a link to choose their password.
  send_mails boolean NOT NULL DEFAULT true,
  created_by_id bigint REFERENCES users(id) ON DELETE SET NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_gitness_remotes_created_by ON gitness_remotes (created_by_id);

CREATE TABLE IF NOT EXISTS gitness_remote_imports (
  id bigserial PRIMARY KEY,
  remote_id bigint NOT NULL REFERENCES gitness_remotes(id) ON DELETE CASCADE,
  user_id bigint REFERENCES users(id) ON DELETE SET NULL,
  status text NOT NULL DEFAULT 'running' CHECK (status IN ('running', 'success', 'failed', 'stopped')),
  -- Whether the token was the one of an administrator.
  admin boolean NOT NULL DEFAULT false,
  -- What is being copied, how many of each kind, and what couldn't be.
  current text NOT NULL DEFAULT '',
  steps jsonb NOT NULL DEFAULT '{}',
  problems jsonb NOT NULL DEFAULT '[]',
  error text,
  created_at timestamptz NOT NULL DEFAULT now(),
  finished_at timestamptz
);
-- One at a time for an instance.
CREATE UNIQUE INDEX IF NOT EXISTS idx_gitness_remote_imports_running ON gitness_remote_imports (remote_id) WHERE status = 'running';
CREATE INDEX IF NOT EXISTS idx_gitness_remote_imports_remote ON gitness_remote_imports (remote_id, id);
CREATE INDEX IF NOT EXISTS idx_gitness_remote_imports_user ON gitness_remote_imports (user_id);

-- The projects an import has to copy, as the other instance describes them.
CREATE TABLE IF NOT EXISTS gitness_remote_queue (
  import_id bigint NOT NULL REFERENCES gitness_remote_imports(id) ON DELETE CASCADE,
  position integer NOT NULL,
  project jsonb NOT NULL,
  done boolean NOT NULL DEFAULT false,
  PRIMARY KEY (import_id, position)
);

-- What was copied: its id there, and here. A next import updates it.
CREATE TABLE IF NOT EXISTS gitness_remote_items (
  remote_id bigint NOT NULL REFERENCES gitness_remotes(id) ON DELETE CASCADE,
  kind text NOT NULL,
  item_id bigint NOT NULL,
  local_id bigint NOT NULL,
  -- A project: when its last whole copy began. A project or a group: a print of what has no date there (the
  -- description, the labels, the members...), to see what changed.
  synced_at timestamptz,
  seen jsonb NOT NULL DEFAULT '{}',
  PRIMARY KEY (remote_id, kind, item_id)
);

CREATE INDEX IF NOT EXISTS idx_gitness_remote_items_local ON gitness_remote_items (kind, local_id);

-- The branches and the tags which were changed on both sides: someone decides.
CREATE TABLE IF NOT EXISTS gitness_remote_conflicts (
  id bigserial PRIMARY KEY,
  remote_id bigint NOT NULL REFERENCES gitness_remotes(id) ON DELETE CASCADE,
  project_id bigint NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  wiki boolean NOT NULL DEFAULT false,
  ref text NOT NULL,
  local_sha text NOT NULL,
  remote_sha text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (remote_id, project_id, wiki, ref)
);
CREATE INDEX IF NOT EXISTS idx_gitness_remote_conflicts_project ON gitness_remote_conflicts (project_id);
