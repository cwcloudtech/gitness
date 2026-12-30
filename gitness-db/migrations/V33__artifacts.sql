-- Where the container registries and the packages of the groups and of the projects are: the infrastructure
-- provider creates a registry or a bucket for each of them. The images and the packages themselves are in the
-- tables of GitLab (container_repositories, packages_packages, packages_package_files).
CREATE TABLE IF NOT EXISTS gitness_artifact_stores (
  id bigserial PRIMARY KEY,
  kind text NOT NULL CHECK (kind IN ('registry', 'packages')),
  -- Whose setting it is. Neither once the group or the project is deleted: what is still inside stays readable.
  group_id bigint REFERENCES namespaces(id) ON DELETE SET NULL,
  project_id bigint REFERENCES projects(id) ON DELETE SET NULL,
  provider text NOT NULL,
  cloud text NOT NULL DEFAULT '',
  region text NOT NULL,
  -- The address of the registry, or of the S3 API.
  endpoint text NOT NULL,
  -- The real name, which the provider gave.
  name text NOT NULL,
  -- None yet when the provider gave no key. secret_key is encrypted.
  access_key text,
  secret_key text,
  user_id bigint REFERENCES users(id) ON DELETE SET NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  CHECK (num_nonnulls(group_id, project_id) <= 1),
  CHECK ((access_key IS NULL) = (secret_key IS NULL))
);
CREATE UNIQUE INDEX IF NOT EXISTS gitness_artifact_stores_group ON gitness_artifact_stores (group_id, kind);
CREATE UNIQUE INDEX IF NOT EXISTS gitness_artifact_stores_project ON gitness_artifact_stores (project_id, kind);

-- In which registry an image is, and under which name: it stays there when its project moves to another group.
CREATE TABLE IF NOT EXISTS gitness_artifact_images (
  repository_id bigint PRIMARY KEY REFERENCES container_repositories(id) ON DELETE CASCADE,
  store_id bigint NOT NULL REFERENCES gitness_artifact_stores(id),
  path text NOT NULL
);
CREATE INDEX IF NOT EXISTS gitness_artifact_images_store ON gitness_artifact_images (store_id);

-- In which bucket the file of a package is.
CREATE TABLE IF NOT EXISTS gitness_artifact_files (
  file_id bigint PRIMARY KEY REFERENCES packages_package_files(id) ON DELETE CASCADE,
  store_id bigint NOT NULL REFERENCES gitness_artifact_stores(id),
  key text NOT NULL
);
CREATE INDEX IF NOT EXISTS gitness_artifact_files_store ON gitness_artifact_files (store_id);
