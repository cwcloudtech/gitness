-- The project of a conversation with the code assistant, empty for the others.
ALTER TABLE gitness_ai_conversations ADD COLUMN IF NOT EXISTS project_id bigint REFERENCES projects(id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS idx_gitness_ai_conversations_project ON gitness_ai_conversations (project_id) WHERE project_id IS NOT NULL;
