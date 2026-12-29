-- Whether the search engines are asked not to index the instance. NULL: GITNESS_NOINDEX decides.
ALTER TABLE gitness_appearance ADD COLUMN IF NOT EXISTS noindex boolean;
