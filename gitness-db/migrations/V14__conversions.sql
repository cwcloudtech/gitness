-- The last conversion of the repository of a project, from git to scion or back. While it runs,
-- nobody changes the branches nor the tags of the project: this row is the lock.
CREATE TABLE IF NOT EXISTS gitness_conversions (
  project_id bigint PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE,
  target text NOT NULL CHECK (target IN ('git', 'scion')),
  status text NOT NULL DEFAULT 'running' CHECK (status IN ('running', 'success', 'failed')),
  error text,
  -- The commits to convert, to show how far it is.
  total bigint NOT NULL DEFAULT 0,
  user_id bigint REFERENCES users(id) ON DELETE SET NULL,
  started_at timestamptz NOT NULL DEFAULT now(),
  finished_at timestamptz
);
CREATE INDEX IF NOT EXISTS idx_gitness_conversions_running ON gitness_conversions (started_at) WHERE status = 'running';
CREATE INDEX IF NOT EXISTS idx_gitness_conversions_user ON gitness_conversions (user_id);
