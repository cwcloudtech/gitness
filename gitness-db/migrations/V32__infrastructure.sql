-- The infrastructure providers, which create the buckets of the scion repositories: one row for each one which is set.
-- settings holds what isn't secret (address...), secrets is the encrypted key.
CREATE TABLE IF NOT EXISTS gitness_infrastructure_providers (
  provider text PRIMARY KEY,
  -- Read the settings and the key of the e-mail provider which has the same name: there are none here.
  reuse_mail boolean NOT NULL DEFAULT false,
  settings jsonb NOT NULL DEFAULT '{}'::jsonb,
  secrets text,
  secrets_iv text,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  CHECK (reuse_mail = (secrets IS NULL) AND (secrets IS NULL) = (secrets_iv IS NULL))
);
