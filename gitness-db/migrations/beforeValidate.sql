-- Flyway runs this file before it reads what was already migrated.
--
-- Gitness 0.0.4 began at 0 on the database of a GitLab, and V1 refused the ones older than 19.8.
-- When nothing was migrated, begin after V1 like now. Only tables of gitness are changed.
DO $$
BEGIN
  IF to_regclass('public.schema_migrations') IS NULL OR to_regclass('public.flyway_schema_history') IS NULL THEN
    RETURN;
  END IF;
  IF EXISTS (SELECT 1 FROM flyway_schema_history WHERE version = '0' AND type = 'BASELINE')
     AND NOT EXISTS (SELECT 1 FROM flyway_schema_history WHERE success AND version IS DISTINCT FROM '0') THEN
    DELETE FROM flyway_schema_history WHERE NOT success;
    UPDATE flyway_schema_history SET version = '1' WHERE version = '0' AND type = 'BASELINE';
    DROP TABLE IF EXISTS gitness_baseline_relations;
  END IF;
END
$$;
