-- The e-mails. GitLab has their settings in its configuration file, gitness in these tables.

-- The ways of sending, one row for each one which is set. settings holds what isn't secret
-- (address, port, account...), secrets is the encrypted JSON of the key or of the password.
CREATE TABLE IF NOT EXISTS gitness_mail_providers (
  provider text PRIMARY KEY,
  settings jsonb NOT NULL DEFAULT '{}'::jsonb,
  secrets text NOT NULL,
  secrets_iv text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now()
);

-- Who the e-mails come from: one row at most.
CREATE TABLE IF NOT EXISTS gitness_mail_settings (
  id boolean PRIMARY KEY DEFAULT true CHECK (id),
  from_email text NOT NULL DEFAULT '',
  from_name text NOT NULL DEFAULT '',
  reply_to text NOT NULL DEFAULT '',
  updated_at timestamptz NOT NULL DEFAULT now()
);

-- The links sent by e-mail (confirm an address, choose a password): each one works once, and
-- only its SHA-256 is stored. An account has one of a kind at most.
CREATE TABLE IF NOT EXISTS gitness_mail_tokens (
  user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  kind text NOT NULL,
  token_hash text NOT NULL UNIQUE,
  email text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  expires_at timestamptz NOT NULL,
  PRIMARY KEY (user_id, kind)
);
CREATE INDEX IF NOT EXISTS idx_gitness_mail_tokens_expires ON gitness_mail_tokens (expires_at);
