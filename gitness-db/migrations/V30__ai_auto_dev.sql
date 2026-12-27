-- "AI auto dev": a code harness works on the open issues which have the label "todo". The nearest row wins, as in
-- gitness_ai_fixers.
CREATE TABLE IF NOT EXISTS gitness_ai_devs (
  id bigserial PRIMARY KEY,
  group_id bigint UNIQUE REFERENCES namespaces(id) ON DELETE CASCADE,
  project_id bigint UNIQUE REFERENCES projects(id) ON DELETE CASCADE,
  enabled boolean NOT NULL,
  -- The owner who switched it on: their subscription, and their rights.
  user_id bigint REFERENCES users(id) ON DELETE SET NULL,
  updated_at timestamptz NOT NULL DEFAULT now(),
  CHECK (num_nonnulls(group_id, project_id) = 1)
);
CREATE INDEX IF NOT EXISTS idx_gitness_ai_devs_user ON gitness_ai_devs (user_id);

-- The labels already seen. One which is removed, then put back, has another link: the work begins again.
CREATE TABLE IF NOT EXISTS gitness_ai_dev_links (
  link_id bigint PRIMARY KEY,
  issue_id bigint NOT NULL REFERENCES issues(id) ON DELETE CASCADE,
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_gitness_ai_dev_links_issue ON gitness_ai_dev_links (issue_id);

-- The issue which the token of a code harness was made for: its merge request changes the label.
CREATE TABLE IF NOT EXISTS gitness_ai_issue_tokens (
  token_id bigint PRIMARY KEY REFERENCES personal_access_tokens(id) ON DELETE CASCADE,
  issue_id bigint NOT NULL REFERENCES issues(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_gitness_ai_issue_tokens_issue ON gitness_ai_issue_tokens (issue_id);
