-- A container registry may be in a bucket: gitness itself then answers docker and helm. endpoint and name are the ones
-- of the bucket. The infrastructure provider creates it when it has no registries, or an owner gives an existing one, as
-- for the packages: provider is then empty.
ALTER TABLE gitness_artifact_stores
  ADD COLUMN IF NOT EXISTS on_bucket boolean NOT NULL DEFAULT false,
  ADD COLUMN IF NOT EXISTS folder text NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS path_style text NOT NULL DEFAULT 'auto' CHECK (path_style IN ('auto', 'true', 'false'));
