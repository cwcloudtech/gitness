-- The scion projects without a git repository. Their commits, their files and their references are here, and
-- gitness speaks the protocol of git from them. A project without a row in gitness_scion_stores still has the
-- git repository of the versions before: the end of this file plans its conversion.

CREATE TABLE IF NOT EXISTS gitness_scion_stores (
  id bigserial PRIMARY KEY,
  project_id bigint NOT NULL REFERENCES gitness_scion_repositories(project_id) ON DELETE CASCADE,
  wiki boolean NOT NULL,
  -- Where its packs are. Empty: in the directory of the repositories.
  bucket_id bigint REFERENCES gitness_scion_buckets(id),
  prefix text NOT NULL UNIQUE,
  created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (project_id, wiki)
);
CREATE INDEX IF NOT EXISTS idx_gitness_scion_stores_bucket ON gitness_scion_stores (bucket_id);

-- The files which have many objects. They are packs in the format of git, and never change.
CREATE TABLE IF NOT EXISTS gitness_scion_packs (
  id bigserial PRIMARY KEY,
  store_id bigint NOT NULL REFERENCES gitness_scion_stores(id) ON DELETE CASCADE,
  name text NOT NULL,
  size bigint NOT NULL,
  -- False until what is in it is in gitness_scion_contents: it's deleted if this never comes.
  used boolean NOT NULL DEFAULT false,
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_gitness_scion_packs_store ON gitness_scion_packs (store_id);
CREATE INDEX IF NOT EXISTS idx_gitness_scion_packs_unused ON gitness_scion_packs (created_at) WHERE NOT used;

-- The objects, by the id git gives them.
CREATE TABLE IF NOT EXISTS gitness_scion_contents (
  store_id bigint NOT NULL REFERENCES gitness_scion_stores(id) ON DELETE CASCADE,
  sha bytea NOT NULL,
  -- 1: a commit, 2: a directory, 3: a file, 4: a tag.
  kind smallint NOT NULL,
  size bigint NOT NULL,
  -- The parents of a commit, 20 bytes each.
  parents bytea,
  -- The content is here, compressed, or in a pack. With a base, it's what changes from this other object.
  data bytea,
  pack_id bigint REFERENCES gitness_scion_packs(id),
  position bigint,
  length bigint,
  base bytea,
  PRIMARY KEY (store_id, sha),
  CHECK ((data IS NULL) = (pack_id IS NOT NULL))
);
-- The content is compressed already.
ALTER TABLE gitness_scion_contents ALTER COLUMN data SET STORAGE EXTERNAL;
-- What the next pack takes.
CREATE INDEX IF NOT EXISTS idx_gitness_scion_contents_loose ON gitness_scion_contents (store_id) WHERE data IS NOT NULL AND kind IN (2, 3);
CREATE INDEX IF NOT EXISTS idx_gitness_scion_contents_pack ON gitness_scion_contents (pack_id) WHERE pack_id IS NOT NULL;

-- The references of git: the branches, the tags, the ones of the merge requests and of the pipelines, and HEAD.
CREATE TABLE IF NOT EXISTS gitness_scion_names (
  store_id bigint NOT NULL REFERENCES gitness_scion_stores(id) ON DELETE CASCADE,
  name text COLLATE "C" NOT NULL,
  target text NOT NULL,
  PRIMARY KEY (store_id, name)
);

-- The commits of the changes which were sent, but the ones another change is on: is one on no branch?
CREATE TABLE IF NOT EXISTS gitness_scion_waiting (
  project_id bigint NOT NULL REFERENCES gitness_scion_repositories(project_id) ON DELETE CASCADE,
  sha text NOT NULL,
  PRIMARY KEY (project_id, sha)
);


-- The scion projects which exist have a git repository: from here on they are git projects, and each one is
-- converted again, as someone would do it in its settings. Its branches and its tags can't change until the
-- end. This begins in a few minutes: the instances of the version before must have stopped.
DO $$
DECLARE names text;
BEGIN
  SELECT string_agg(coalesce(r.path, s.project_id::text), ', ' ORDER BY r.path) INTO names
    FROM (SELECT DISTINCT project_id FROM gitness_scion_places) s LEFT JOIN routes r ON r.source_type = 'Project' AND r.source_id = s.project_id;
  IF names IS NOT NULL THEN
    RAISE EXCEPTION 'These scion projects are in an object storage, in the format of the version before: %', names
      USING HINT = 'With the version before, convert them to git (Settings > General > Type of repository), then update gitness, and convert them back to scion. Nothing was changed.';
  END IF;
END $$;

WITH projects AS (
  INSERT INTO gitness_conversions AS c (project_id, target) SELECT project_id, 'scion' FROM gitness_scion_repositories
  ON CONFLICT (project_id) DO UPDATE SET target = 'scion', user_id = NULL, status = 'running', error = NULL, total = 0, started_at = now(), finished_at = NULL
  RETURNING c.project_id
)
INSERT INTO gitness_jobs (kind, payload, run_at) SELECT 'convert_repository', jsonb_build_object('project', project_id), now() + interval '5 minutes' FROM projects;
