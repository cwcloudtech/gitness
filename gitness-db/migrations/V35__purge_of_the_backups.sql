-- When a later backup deleted the file of this one.
ALTER TABLE gitness_backups ADD COLUMN IF NOT EXISTS deleted_at timestamptz;
