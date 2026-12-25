-- The roles which GitLab doesn't have. They are read before GitLab's own columns.
-- An external reporter opens issues on the public projects, and nothing else out of the projects
-- and of the groups which it's a member of.
CREATE TABLE IF NOT EXISTS gitness_user_roles (
  user_id bigint PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  role text NOT NULL CHECK (role IN ('external_reporter')),
  created_at timestamptz NOT NULL DEFAULT now()
);

-- What a new account gets. Empty: the settings of GitLab decide.
CREATE TABLE IF NOT EXISTS gitness_sign_up (
  id boolean PRIMARY KEY DEFAULT true CHECK (id),
  role text CHECK (role IN ('external_reporter')),
  updated_at timestamptz NOT NULL DEFAULT now()
);
