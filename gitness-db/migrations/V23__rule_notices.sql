-- The events which GitLab's integrations table doesn't have: the bumps and the mirrors, told to a chat by default.
CREATE TABLE IF NOT EXISTS gitness_integration_events (
  integration_id bigint PRIMARY KEY REFERENCES integrations(id) ON DELETE CASCADE,
  bump_events boolean NOT NULL DEFAULT true,
  mirror_events boolean NOT NULL DEFAULT true
);
