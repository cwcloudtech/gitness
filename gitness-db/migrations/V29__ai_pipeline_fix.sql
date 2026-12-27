-- "AI pipeline fix": a code harness looks at the failed pipelines. The nearest row wins: the project, its group, then
-- the ones above.
CREATE TABLE IF NOT EXISTS gitness_ai_fixers (
  id bigserial PRIMARY KEY,
  group_id bigint UNIQUE REFERENCES namespaces(id) ON DELETE CASCADE,
  project_id bigint UNIQUE REFERENCES projects(id) ON DELETE CASCADE,
  enabled boolean NOT NULL,
  -- The owner who switched it on: their subscription, and their rights.
  user_id bigint REFERENCES users(id) ON DELETE SET NULL,
  updated_at timestamptz NOT NULL DEFAULT now(),
  CHECK (num_nonnulls(group_id, project_id) = 1)
);
CREATE INDEX IF NOT EXISTS idx_gitness_ai_fixers_user ON gitness_ai_fixers (user_id);

-- What was tried for each failed pipeline.
CREATE TABLE IF NOT EXISTS gitness_ai_fixes (
  id bigserial PRIMARY KEY,
  project_id bigint NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  pipeline_id bigint NOT NULL,
  sha text NOT NULL,
  user_id bigint REFERENCES users(id) ON DELETE SET NULL,
  status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'running', 'success', 'failed')),
  answer text NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL DEFAULT now(),
  finished_at timestamptz
);
CREATE INDEX IF NOT EXISTS idx_gitness_ai_fixes_pipeline ON gitness_ai_fixes (pipeline_id);
CREATE INDEX IF NOT EXISTS idx_gitness_ai_fixes_commit ON gitness_ai_fixes (project_id, sha, created_at);
CREATE INDEX IF NOT EXISTS idx_gitness_ai_fixes_user ON gitness_ai_fixes (user_id);

-- The branches whose last push comes from such a work: their own failures aren't looked at, or it would never end.
CREATE TABLE IF NOT EXISTS gitness_ai_fixer_branches (
  project_id bigint NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  branch text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (project_id, branch)
);
