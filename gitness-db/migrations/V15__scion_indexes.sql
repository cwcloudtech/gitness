-- PostgreSQL thinks that a project has a single row as long as the statistics don't know it. It then
-- read all the objects of the project to find one, with any index which begins with the project.
-- Only the primary keys begin with it from here on.
DROP INDEX IF EXISTS index_gitness_scion_objects_on_git_sha;
CREATE INDEX IF NOT EXISTS idx_gitness_scion_objects_git_sha ON gitness_scion_objects (git_sha, project_id);

DROP INDEX IF EXISTS index_gitness_scion_changesets_on_change_id;
CREATE INDEX IF NOT EXISTS idx_gitness_scion_changesets_change_id ON gitness_scion_changesets (change_id, project_id);

ALTER TABLE gitness_scion_changesets DROP CONSTRAINT IF EXISTS gitness_scion_changesets_project_id_git_sha_key;
CREATE UNIQUE INDEX IF NOT EXISTS idx_gitness_scion_changesets_git_sha ON gitness_scion_changesets (git_sha, project_id);
