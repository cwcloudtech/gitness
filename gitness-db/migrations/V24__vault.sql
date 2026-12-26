-- The HashiCorp Vault or the OpenBao of the instance: one at most.
CREATE TABLE IF NOT EXISTS gitness_vault (
  id smallint PRIMARY KEY DEFAULT 1 CHECK (id = 1),
  url text NOT NULL,
  token text NOT NULL,
  token_iv text NOT NULL,
  -- Accept a certificate which can't be checked.
  insecure boolean NOT NULL DEFAULT false,
  -- Let the maintainers write paths in their variables, and not only the administrators.
  maintainers boolean NOT NULL DEFAULT false,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now()
);

-- The CI/CD variables whose value is a path in it: they stay in the tables of GitLab, unchanged.
CREATE TABLE IF NOT EXISTS gitness_vault_variables (
  id bigserial PRIMARY KEY,
  vault_id smallint NOT NULL DEFAULT 1 REFERENCES gitness_vault(id) ON DELETE CASCADE,
  project_variable_id bigint UNIQUE REFERENCES ci_variables(id) ON DELETE CASCADE,
  group_variable_id bigint UNIQUE REFERENCES ci_group_variables(id) ON DELETE CASCADE,
  instance_variable_id bigint UNIQUE REFERENCES ci_instance_variables(id) ON DELETE CASCADE,
  CHECK (num_nonnulls(project_variable_id, group_variable_id, instance_variable_id) = 1)
);
