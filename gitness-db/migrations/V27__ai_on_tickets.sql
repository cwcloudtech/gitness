-- The issue of a conversation which began with !ai-ask, !ai-code or !ai-spec in a comment, empty for the others.
ALTER TABLE gitness_ai_conversations ADD COLUMN IF NOT EXISTS issue_id bigint REFERENCES issues(id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS idx_gitness_ai_conversations_issue ON gitness_ai_conversations (issue_id, user_id) WHERE issue_id IS NOT NULL;

-- The code harnesses of other people which a user accepted: they get a token with the user's rights.
CREATE TABLE IF NOT EXISTS gitness_ai_accepted (
  user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  connection_id bigint NOT NULL REFERENCES gitness_ai_connections(id) ON DELETE CASCADE,
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, connection_id)
);
CREATE INDEX IF NOT EXISTS idx_gitness_ai_accepted_connection ON gitness_ai_accepted (connection_id);
