-- The skills which a group gives to its new projects, where they become files. A project has no
-- skill here: its own are in its repository.
CREATE TABLE IF NOT EXISTS gitness_skills (
  id bigserial PRIMARY KEY,
  group_id bigint NOT NULL REFERENCES namespaces(id) ON DELETE CASCADE,
  name text NOT NULL,
  description text NOT NULL,
  content text NOT NULL,
  updated_by_id bigint REFERENCES users(id) ON DELETE SET NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (group_id, name)
);
CREATE INDEX IF NOT EXISTS idx_gitness_skills_updated_by ON gitness_skills (updated_by_id);

-- The .gitness/skills.yml which the new projects of a group start with.
CREATE TABLE IF NOT EXISTS gitness_skill_configs (
  group_id bigint PRIMARY KEY REFERENCES namespaces(id) ON DELETE CASCADE,
  content text NOT NULL,
  updated_at timestamptz NOT NULL DEFAULT now()
);
