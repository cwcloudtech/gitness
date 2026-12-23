-- What the instances of the API share: GitLab does it with Redis and Sidekiq, gitness with
-- these tables. Any number of instances can run on the same database.

-- A lock held by one instance. The holder renews expires_at while it works: an instance
-- which died frees it.
CREATE TABLE IF NOT EXISTS gitness_locks (
  name text PRIMARY KEY,
  token text NOT NULL,
  expires_at timestamptz NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now()
);

-- The background jobs. A row is removed once done. A job which failed for good stays a
-- week with its error.
CREATE TABLE IF NOT EXISTS gitness_jobs (
  id bigserial PRIMARY KEY,
  kind text NOT NULL,
  payload jsonb NOT NULL DEFAULT '{}'::jsonb,
  -- at most one waiting job has a given key
  unique_key text,
  run_at timestamptz NOT NULL DEFAULT now(),
  attempts integer NOT NULL DEFAULT 0,
  max_attempts integer NOT NULL DEFAULT 5,
  locked_by text,
  locked_until timestamptz,
  failed_at timestamptz,
  last_error text,
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_gitness_jobs_run ON gitness_jobs (run_at, id) WHERE failed_at IS NULL;
CREATE UNIQUE INDEX IF NOT EXISTS idx_gitness_jobs_unique ON gitness_jobs (unique_key)
  WHERE unique_key IS NOT NULL AND locked_by IS NULL AND failed_at IS NULL;

-- The periodic tasks: the first instance to move next_run_at runs the task.
CREATE TABLE IF NOT EXISTS gitness_schedules (
  name text PRIMARY KEY,
  next_run_at timestamptz NOT NULL DEFAULT now(),
  last_run_at timestamptz
);
