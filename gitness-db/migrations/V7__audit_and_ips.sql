-- The audit trail and the addresses of the visitors, as in cwcloud.

-- data: {"geo": {"country", "city", ...}, "ban": {"reason", "by", "at"}}. Banned: data has a ban.
CREATE TABLE IF NOT EXISTS gitness_ips (
  ip text PRIMARY KEY,
  data jsonb NOT NULL DEFAULT '{}'::jsonb,
  created_at timestamptz NOT NULL DEFAULT now(),
  last_seen_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_gitness_ips_seen ON gitness_ips (last_seen_at);
CREATE INDEX IF NOT EXISTS idx_gitness_ips_banned ON gitness_ips (ip) WHERE data->'ban' IS NOT NULL;

-- The accounts seen behind an address. days: on how many different days.
CREATE TABLE IF NOT EXISTS gitness_ip_users (
  ip text NOT NULL REFERENCES gitness_ips(ip) ON DELETE CASCADE,
  user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  days integer NOT NULL DEFAULT 1,
  created_at timestamptz NOT NULL DEFAULT now(),
  last_seen_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (ip, user_id)
);
CREATE INDEX IF NOT EXISTS idx_gitness_ip_users_user ON gitness_ip_users (user_id);

-- Who changed what. action is the method and the route, data holds the rest of the request:
-- {"path", "status", "cid", "username", "as", "via", "target", "fields", "details", "ms"}.
CREATE TABLE IF NOT EXISTS gitness_audit (
  id bigserial PRIMARY KEY,
  user_id bigint REFERENCES users(id) ON DELETE SET NULL,
  action text NOT NULL,
  ip text,
  data jsonb NOT NULL DEFAULT '{}'::jsonb,
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_gitness_audit_created ON gitness_audit (created_at);
CREATE INDEX IF NOT EXISTS idx_gitness_audit_user ON gitness_audit (user_id, id);
CREATE INDEX IF NOT EXISTS idx_gitness_audit_ip ON gitness_audit (ip, id);

-- The open sessions already tell the addresses of the accounts, those of the administrators above all.
INSERT INTO gitness_ips (ip, created_at, last_seen_at)
  SELECT ip, min(created_at), max(last_seen_at) FROM gitness_sessions
  WHERE NOT mfa_pending AND ip ~ '^[0-9a-f.:]+$' GROUP BY ip
  ON CONFLICT DO NOTHING;
INSERT INTO gitness_ip_users (ip, user_id, days, created_at, last_seen_at)
  SELECT ip, user_id, count(DISTINCT created_at::date), min(created_at), max(last_seen_at) FROM gitness_sessions
  WHERE NOT mfa_pending AND ip ~ '^[0-9a-f.:]+$' GROUP BY ip, user_id
  ON CONFLICT DO NOTHING;
