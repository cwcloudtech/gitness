-- The scion repositories in an object storage. A project without a row in gitness_scion_places is on
-- the disk, as before.

-- The buckets the groups and the projects have given. The secret is encrypted.
CREATE TABLE IF NOT EXISTS gitness_scion_buckets (
  id bigserial PRIMARY KEY,
  endpoint text NOT NULL,
  region text NOT NULL,
  bucket text NOT NULL,
  folder text NOT NULL DEFAULT '',
  path_style text NOT NULL DEFAULT 'auto' CHECK (path_style IN ('auto', 'true', 'false')),
  access_key text NOT NULL,
  secret_key text NOT NULL,
  updated_at timestamptz NOT NULL DEFAULT now()
);

-- Where the scion repositories must go. The nearest wins: the project, its group, then the ones above.
CREATE TABLE IF NOT EXISTS gitness_scion_storages (
  id bigserial PRIMARY KEY,
  group_id bigint UNIQUE REFERENCES namespaces(id) ON DELETE CASCADE,
  project_id bigint UNIQUE REFERENCES projects(id) ON DELETE CASCADE,
  -- Empty: the disk, whatever the groups above have.
  bucket_id bigint REFERENCES gitness_scion_buckets(id),
  user_id bigint REFERENCES users(id) ON DELETE SET NULL,
  updated_at timestamptz NOT NULL DEFAULT now(),
  CHECK (num_nonnulls(group_id, project_id) = 1)
);
CREATE INDEX IF NOT EXISTS idx_gitness_scion_storages_bucket ON gitness_scion_storages (bucket_id);
CREATE INDEX IF NOT EXISTS idx_gitness_scion_storages_user ON gitness_scion_storages (user_id);

-- Where a repository, or its wiki, is now. The disk of each instance only has a copy of it, which
-- follows the journal up to this version.
CREATE TABLE IF NOT EXISTS gitness_scion_places (
  project_id bigint NOT NULL REFERENCES gitness_scion_repositories(project_id) ON DELETE CASCADE,
  wiki boolean NOT NULL,
  bucket_id bigint NOT NULL REFERENCES gitness_scion_buckets(id),
  prefix text NOT NULL,
  version bigint NOT NULL DEFAULT 0,
  PRIMARY KEY (project_id, wiki)
);
CREATE INDEX IF NOT EXISTS idx_gitness_scion_places_bucket ON gitness_scion_places (bucket_id);

-- What to do to bring a copy from a version to the next one: add the objects of a git pack, then move
-- the references. A row may do it for many versions: the ones up to its own.
CREATE TABLE IF NOT EXISTS gitness_scion_journal (
  project_id bigint NOT NULL,
  wiki boolean NOT NULL,
  version bigint NOT NULL,
  -- The references are all the ones of the repository: the others go.
  complete boolean NOT NULL DEFAULT false,
  -- The pack: its name in the bucket, or its content when it's small.
  pack text,
  data bytea,
  size bigint NOT NULL DEFAULT 0,
  -- {"refs/heads/main": "<sha>", "refs/tags/old": null, "HEAD": "ref: refs/heads/main"}
  refs jsonb NOT NULL DEFAULT '{}',
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (project_id, wiki, version),
  FOREIGN KEY (project_id, wiki) REFERENCES gitness_scion_places(project_id, wiki) ON DELETE CASCADE
);

-- A move between the disk and a bucket has the lock and the task of the conversions.
ALTER TABLE gitness_conversions DROP CONSTRAINT IF EXISTS gitness_conversions_target_check;
ALTER TABLE gitness_conversions ADD CONSTRAINT gitness_conversions_target_check CHECK (target IN ('git', 'scion', 'storage'));
