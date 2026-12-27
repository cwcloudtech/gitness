-- The merge request of a conversation which began with !ai-ask, !ai-code or !ai-spec in a comment, empty for the others.
ALTER TABLE gitness_ai_conversations ADD COLUMN IF NOT EXISTS merge_request_id bigint REFERENCES merge_requests(id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS idx_gitness_ai_conversations_merge ON gitness_ai_conversations (merge_request_id, user_id) WHERE merge_request_id IS NOT NULL;
