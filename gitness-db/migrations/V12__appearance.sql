-- How the instance looks by default. Its title and its logos are in GitLab's own table, appearances.
CREATE TABLE IF NOT EXISTS gitness_appearance (
  id boolean PRIMARY KEY DEFAULT true CHECK (id),
  -- The numbers of GitLab, as in users. Empty: no choice, those of gitness.
  theme_id smallint,
  color_mode_id smallint,
  color_scheme_id smallint,
  dark_color_scheme_id smallint,
  custom_css text NOT NULL DEFAULT '',
  updated_at timestamptz NOT NULL DEFAULT now()
);

-- What each user chose: GitLab's columns always have a value, chosen or not.
CREATE TABLE IF NOT EXISTS gitness_user_appearance (
  user_id bigint PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  chosen text[] NOT NULL DEFAULT '{}'
);
