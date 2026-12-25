-- The GitOps bump rules: once a pipeline is green, the version of the project is written in another
-- repository, the one which its deployment follows.
CREATE TABLE IF NOT EXISTS gitness_bump_rules (
  id bigserial PRIMARY KEY,
  project_id bigint NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  name text NOT NULL,
  enabled boolean NOT NULL DEFAULT true,
  -- A name or a pattern with *, as the protected branches.
  branch text NOT NULL,
  version_file text NOT NULL DEFAULT 'VERSION',
  -- Written before the version: ee- makes ee-1.2.3.
  prefix text NOT NULL DEFAULT '',
  protocol text NOT NULL DEFAULT 'git' CHECK (protocol IN ('git', 'scion')),
  -- https://$$CREDS@git.example.com/infra.git: $$CREDS is the value of the CI/CD variable.
  git text NOT NULL,
  variable text NOT NULL,
  -- Empty: the default one.
  target_branch text NOT NULL DEFAULT '',
  -- The YAML file which has the tags.
  file text NOT NULL DEFAULT '',
  tags text[] NOT NULL DEFAULT '{}',
  -- [{"source": "db/migrations", "target": "roles/app/files/migrations", "keep": false}]
  folders jsonb NOT NULL DEFAULT '[]',
  -- What the last bump did.
  last_status text CHECK (last_status IN ('running', 'success', 'unchanged', 'failed')),
  last_version text,
  last_commit text,
  last_error text,
  last_ref text,
  last_sha text,
  -- None when the bump was started by hand on a commit without a pipeline.
  last_pipeline_id bigint,
  -- The newest pipeline when this bump was asked: an older one, which ends later, doesn't take the version back.
  last_turn bigint NOT NULL DEFAULT 0,
  last_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (project_id, name)
);
