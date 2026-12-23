-- The wrong second factors of an account, for the limit of attempts.
CREATE TABLE IF NOT EXISTS gitness_mfa_failures (
  user_id bigint PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  failures integer NOT NULL DEFAULT 0,
  since timestamptz NOT NULL DEFAULT now()
);

-- The sign-ins under way at a provider, each used once by any instance. flow is encrypted: it
-- holds the state, the nonce and the PKCE verifier.
CREATE TABLE IF NOT EXISTS gitness_oidc_flows (
  token_hash text PRIMARY KEY,
  flow text NOT NULL,
  flow_iv text NOT NULL,
  expires_at timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_gitness_oidc_flows_expires ON gitness_oidc_flows (expires_at);

-- The accounts opened by a visitor: nothing proved their address, so a sign-in provider is not
-- linked to them.
CREATE TABLE IF NOT EXISTS gitness_unverified_emails (
  user_id bigint PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE
);

-- GitLab's access tokens end on a day: the temporary ones of the assistant need an hour.
CREATE TABLE IF NOT EXISTS gitness_token_expirations (
  token_id bigint PRIMARY KEY REFERENCES personal_access_tokens(id) ON DELETE CASCADE,
  expires_at timestamptz NOT NULL
);

-- The AI subscriptions. settings holds what isn't secret (LiteLLM, OIDC), secrets is the
-- encrypted JSON of the key, the credentials and the extra headers.
CREATE TABLE IF NOT EXISTS gitness_ai_connections (
  id bigserial PRIMARY KEY,
  user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  name text NOT NULL,
  provider text NOT NULL,
  base_url text NOT NULL,
  model text NOT NULL DEFAULT '',
  max_tokens integer NOT NULL DEFAULT 4096,
  settings jsonb NOT NULL DEFAULT '{}'::jsonb,
  secrets text NOT NULL,
  secrets_iv text NOT NULL,
  position integer NOT NULL DEFAULT 0,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_gitness_ai_connections_user ON gitness_ai_connections (user_id, position);

-- Who else may use a subscription: a user, or a whole group.
CREATE TABLE IF NOT EXISTS gitness_ai_shares (
  id bigserial PRIMARY KEY,
  connection_id bigint NOT NULL REFERENCES gitness_ai_connections(id) ON DELETE CASCADE,
  user_id bigint REFERENCES users(id) ON DELETE CASCADE,
  group_id bigint REFERENCES namespaces(id) ON DELETE CASCADE,
  created_at timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT gitness_ai_shares_target CHECK (num_nonnulls(user_id, group_id) = 1)
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_gitness_ai_shares_user ON gitness_ai_shares (connection_id, user_id) WHERE user_id IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS idx_gitness_ai_shares_group ON gitness_ai_shares (connection_id, group_id) WHERE group_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_gitness_ai_shares_by_user ON gitness_ai_shares (user_id);
CREATE INDEX IF NOT EXISTS idx_gitness_ai_shares_by_group ON gitness_ai_shares (group_id);

-- A member of a group, or of one of its sub-groups.
CREATE OR REPLACE FUNCTION gitness_in_group(uid bigint, gid bigint) RETURNS boolean LANGUAGE sql STABLE AS $$
  SELECT gitness_group_level(uid, gid) >= 10 OR EXISTS (
    SELECT 1 FROM namespaces n WHERE n.type = 'Group' AND n.id <> gid AND n.traversal_ids @> ARRAY[gid]
      AND gitness_group_level(uid, n.id) >= 10)
$$;

CREATE TABLE IF NOT EXISTS gitness_ai_conversations (
  id bigserial PRIMARY KEY,
  user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  title text NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_gitness_ai_conversations_user ON gitness_ai_conversations (user_id, updated_at DESC);

CREATE TABLE IF NOT EXISTS gitness_ai_exchanges (
  id bigserial PRIMARY KEY,
  conversation_id bigint NOT NULL REFERENCES gitness_ai_conversations(id) ON DELETE CASCADE,
  question text NOT NULL,
  answer text NOT NULL,
  provider text NOT NULL DEFAULT '',
  model text NOT NULL DEFAULT '',
  connection text NOT NULL DEFAULT '',
  usage jsonb NOT NULL DEFAULT '{}'::jsonb,
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_gitness_ai_exchanges_conversation ON gitness_ai_exchanges (conversation_id, id);

-- The changes the assistant prepared, until the user agrees: prompt is the question which
-- prepared it, which can't confirm it too.
CREATE TABLE IF NOT EXISTS gitness_ai_confirmations (
  token text PRIMARY KEY,
  user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  conversation_id bigint REFERENCES gitness_ai_conversations(id) ON DELETE CASCADE,
  prompt text NOT NULL,
  method text NOT NULL,
  target text NOT NULL,
  body text NOT NULL,
  expires_at timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_gitness_ai_confirmations_user ON gitness_ai_confirmations (user_id);
