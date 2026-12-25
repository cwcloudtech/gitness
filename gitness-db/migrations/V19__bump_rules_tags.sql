-- A bump rule follows a protected branch, or protected tags whose names are versions.
ALTER TABLE gitness_bump_rules
  -- A name or a pattern with *, as the protected tags. Empty: the rule follows its branch, which is empty otherwise.
  ADD COLUMN IF NOT EXISTS protected_tag text NOT NULL DEFAULT '';
