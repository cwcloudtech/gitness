-- The mirror rules: once a pipeline of a protected branch is green, its commit is pushed to another repository.
CREATE TABLE IF NOT EXISTS gitness_mirror_rules (
  id bigserial PRIMARY KEY,
  project_id bigint NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  enabled boolean NOT NULL DEFAULT true,
  -- A name or a pattern with *, as the protected branches.
  branch text NOT NULL,
  protocol text NOT NULL DEFAULT 'git' CHECK (protocol IN ('git', 'scion')),
  -- https://$$CREDS@git.example.com/team/shop.git: $$CREDS is the value of the CI/CD variable.
  git text NOT NULL,
  variable text NOT NULL,
  -- Empty: the one which has the same name.
  target_branches text[] NOT NULL DEFAULT '{}',
  -- What the last mirror did.
  last_status text CHECK (last_status IN ('running', 'success', 'unchanged', 'failed')),
  last_error text,
  last_ref text,
  last_sha text,
  -- None when the mirror was started by hand on a commit without a pipeline.
  last_pipeline_id bigint,
  -- For each branch, the newest pipeline when its mirror was asked: an older one, which ends later, doesn't take it back.
  turns jsonb NOT NULL DEFAULT '{}',
  last_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (project_id, branch, git)
);
