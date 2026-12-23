-- Flyway runs this file before the migrations, each time.
--
-- V1 is GitLab's schema: it's only for an empty database. The database of a GitLab begins after
-- it (baselineVersion=1), and gitness never adds nor changes anything in GitLab's own tables, so
-- that this GitLab can still be upgraded. All the tables gitness uses exist since GitLab 19.0.
DO $$
BEGIN
  IF to_regclass('public.schema_migrations') IS NULL THEN
    IF to_regclass('public.flyway_schema_history') IS NOT NULL THEN
      IF EXISTS (SELECT 1 FROM flyway_schema_history WHERE version = '1' AND type = 'BASELINE') THEN
        RAISE EXCEPTION 'gitness: this database is not empty, and it is not the one of a GitLab. Use an empty database: nothing was changed.';
      END IF;
    END IF;
    RETURN;
  END IF;
  -- The first migration of GitLab 19.0
  IF NOT EXISTS (SELECT 1 FROM schema_migrations WHERE version = '20260312120000') THEN
    RAISE EXCEPTION 'gitness: this GitLab database is older than GitLab 19.0 (last migration: %). Upgrade GitLab to any 19.x version first: nothing was changed.',
      (SELECT max(version) FROM schema_migrations);
  END IF;
END
$$;
