-- CWCloud as the infrastructure provider of the instance, which creates the buckets of the scion repositories: one at most.
CREATE TABLE IF NOT EXISTS gitness_cwcloud (
  id smallint PRIMARY KEY DEFAULT 1 CHECK (id = 1),
  -- Read the address and the key of the e-mail provider: there are none here.
  reuse_mail boolean NOT NULL DEFAULT false,
  url text NOT NULL DEFAULT '',
  secret text,
  secret_iv text,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  CHECK (reuse_mail = (secret IS NULL) AND (secret IS NULL) = (secret_iv IS NULL))
);
