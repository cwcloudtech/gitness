-- The key which signs what gitness says in SAML, as a service provider and as an identity provider.
CREATE TABLE IF NOT EXISTS gitness_saml_keys (
  id smallint PRIMARY KEY DEFAULT 1 CHECK (id = 1),
  private_key text NOT NULL,
  private_key_iv text NOT NULL,
  certificate text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now()
);

-- The applications which sign their users in with gitness over SAML. The ones of OAuth2 and OpenID Connect
-- are in oauth_applications, the table of GitLab.
CREATE TABLE IF NOT EXISTS gitness_saml_applications (
  id bigserial PRIMARY KEY,
  name text NOT NULL,
  entity_id text NOT NULL UNIQUE,
  acs_url text NOT NULL,
  -- What identifies a user: persistent (their id), email or username.
  name_id text NOT NULL DEFAULT 'persistent' CHECK (name_id IN ('persistent', 'email', 'username')),
  -- In PEM: the assertions are then encrypted for it.
  certificate text,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now()
);
