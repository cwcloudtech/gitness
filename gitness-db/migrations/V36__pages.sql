-- The websites which the jobs publish: they are in a bucket, as the packages. Their rows are the ones of GitLab
-- (pages_deployments, pages_domains).
ALTER TABLE gitness_artifact_stores DROP CONSTRAINT IF EXISTS gitness_artifact_stores_kind_check;
ALTER TABLE gitness_artifact_stores ADD CONSTRAINT gitness_artifact_stores_kind_check CHECK (kind IN ('registry', 'packages', 'pages'));

-- In which bucket a site is, and in which folder. The deployments of GitLab itself have no row here.
CREATE TABLE IF NOT EXISTS gitness_pages (
  deployment_id bigint PRIMARY KEY REFERENCES pages_deployments(id) ON DELETE CASCADE,
  store_id bigint NOT NULL REFERENCES gitness_artifact_stores(id),
  key text NOT NULL
);
CREATE INDEX IF NOT EXISTS gitness_pages_store ON gitness_pages (store_id);

-- Why the last site of a project wasn't published: its job had already succeeded.
CREATE TABLE IF NOT EXISTS gitness_pages_problems (
  project_id bigint PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE,
  job_id bigint NOT NULL,
  message text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now()
);
