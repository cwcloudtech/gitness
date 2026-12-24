-- Where the archive of a backup is, with the values of GitLab's file_store: 1 the disk, 2 the bucket.
ALTER TABLE gitness_backups ADD COLUMN IF NOT EXISTS file_store smallint NOT NULL DEFAULT 1;

-- The moves of the files between the disk and the bucket. kind and last_id are the last file which
-- was looked at: a move goes on from there, whatever the instance.
CREATE TABLE IF NOT EXISTS gitness_file_moves (
  id bigserial PRIMARY KEY,
  user_id bigint REFERENCES users(id) ON DELETE SET NULL,
  status text NOT NULL DEFAULT 'running' CHECK (status IN ('running', 'success', 'failed')),
  kind smallint NOT NULL DEFAULT 0,
  last_id bigint NOT NULL DEFAULT 0,
  moved bigint NOT NULL DEFAULT 0,
  bytes bigint NOT NULL DEFAULT 0,
  missing bigint NOT NULL DEFAULT 0,
  failed bigint NOT NULL DEFAULT 0,
  error text,
  created_at timestamptz NOT NULL DEFAULT now(),
  finished_at timestamptz
);
-- One at a time, whatever the instance.
CREATE UNIQUE INDEX IF NOT EXISTS idx_gitness_file_moves_running ON gitness_file_moves (status) WHERE status = 'running';
