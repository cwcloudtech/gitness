-- The backups made by the API. heartbeat_at tells the running ones from those whose instance died.
CREATE TABLE IF NOT EXISTS gitness_backups (
  id bigserial PRIMARY KEY,
  user_id bigint REFERENCES users(id) ON DELETE SET NULL,
  status text NOT NULL DEFAULT 'running' CHECK (status IN ('running', 'success', 'failed')),
  filename text NOT NULL,
  size bigint,
  error text,
  created_at timestamptz NOT NULL DEFAULT now(),
  heartbeat_at timestamptz NOT NULL DEFAULT now(),
  finished_at timestamptz
);
-- One at a time, whatever the instance.
CREATE UNIQUE INDEX IF NOT EXISTS idx_gitness_backups_running ON gitness_backups (status) WHERE status = 'running';
