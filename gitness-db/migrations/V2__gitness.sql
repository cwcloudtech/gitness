-- The tables gitness adds next to GitLab's. All of them start with gitness_.

-- Web sessions: only the SHA-256 of the token is stored.
CREATE TABLE IF NOT EXISTS gitness_sessions (
  id bigserial PRIMARY KEY,
  user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  token_hash text NOT NULL UNIQUE,
  mfa_pending boolean NOT NULL DEFAULT false,
  ip text,
  user_agent text,
  data jsonb NOT NULL DEFAULT '{}'::jsonb,
  created_at timestamptz NOT NULL DEFAULT now(),
  last_seen_at timestamptz NOT NULL DEFAULT now(),
  expires_at timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_gitness_sessions_user ON gitness_sessions (user_id);
CREATE INDEX IF NOT EXISTS idx_gitness_sessions_expires ON gitness_sessions (expires_at);

-- What GitLab creates outside of its migrations, on a new database only.
INSERT INTO organizations (id, name, path, visibility_level, created_at, updated_at)
  SELECT 1, 'Default', 'default', 20, now(), now()
  WHERE NOT EXISTS (SELECT 1 FROM organizations WHERE id = 1);
SELECT setval('organizations_id_seq', greatest((SELECT max(id) FROM organizations), 1000));

-- The highest role of a user on a group: their own membership, one inherited from a parent
-- group, or one given by an invited group.
CREATE OR REPLACE FUNCTION gitness_group_level(uid bigint, gid bigint) RETURNS integer LANGUAGE sql STABLE AS $$
  WITH g AS (SELECT unnest(traversal_ids) AS id FROM namespaces WHERE id = gid),
  direct AS (
    SELECT source_id, access_level FROM members
    WHERE user_id = uid AND source_type = 'Namespace' AND requested_at IS NULL AND invite_token IS NULL
      AND (expires_at IS NULL OR expires_at > current_date) AND coalesce(state, 0) = 0)
  SELECT max(level) FROM (
    SELECT access_level AS level FROM direct WHERE source_id IN (SELECT id FROM g)
    UNION ALL
    SELECT least(d.access_level, l.group_access) FROM group_group_links l
      JOIN namespaces w ON w.id = l.shared_with_group_id JOIN direct d ON d.source_id = ANY (w.traversal_ids)
      WHERE l.shared_group_id IN (SELECT id FROM g) AND (l.expires_at IS NULL OR l.expires_at > current_date)) x
$$;

-- The projects a user is a member of, with their role.
CREATE OR REPLACE FUNCTION gitness_member_projects(uid bigint) RETURNS TABLE (id bigint, level integer) LANGUAGE sql STABLE AS $$
  WITH direct AS (
    SELECT source_type, source_id, access_level FROM members
    WHERE user_id = uid AND requested_at IS NULL AND invite_token IS NULL
      AND (expires_at IS NULL OR expires_at > current_date) AND coalesce(state, 0) = 0),
  groups AS (
    SELECT n.id, d.access_level AS level FROM direct d JOIN namespaces n ON n.traversal_ids @> ARRAY[d.source_id::bigint] AND n.type = 'Group'
    WHERE d.source_type = 'Namespace'),
  shared AS (
    SELECT n.id, least(g.level, l.group_access) AS level FROM groups g JOIN group_group_links l ON l.shared_with_group_id = g.id
      JOIN namespaces n ON n.traversal_ids @> ARRAY[l.shared_group_id] AND n.type = 'Group'
    WHERE l.expires_at IS NULL OR l.expires_at > current_date),
  reach AS (SELECT * FROM groups UNION ALL SELECT * FROM shared)
  SELECT x.id, max(x.level) FROM (
    SELECT source_id AS id, access_level AS level FROM direct WHERE source_type = 'Project'
    UNION ALL SELECT p.id, r.level FROM reach r JOIN projects p ON p.namespace_id = r.id
    UNION ALL SELECT l.project_id, least(r.level, l.group_access) FROM reach r JOIN project_group_links l ON l.group_id = r.id
      WHERE l.expires_at IS NULL OR l.expires_at > current_date) x GROUP BY x.id
$$;

-- The second factor (TOTP) of an account. The secret is encrypted like GitLab's tokens.
CREATE TABLE IF NOT EXISTS gitness_mfa (
  id bigserial PRIMARY KEY,
  user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  name text NOT NULL DEFAULT '',
  secret_encrypted text NOT NULL,
  recovery_hashes text[] NOT NULL DEFAULT '{}',
  last_step bigint NOT NULL DEFAULT 0,
  confirmed_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_gitness_mfa_user ON gitness_mfa (user_id);
