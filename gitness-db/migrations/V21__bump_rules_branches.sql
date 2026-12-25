-- A bump rule changes one or several branches of the other repository. Empty: the default one.
-- target_branch stays for the instances which still run the previous version: it has the first one.
ALTER TABLE gitness_bump_rules
  ADD COLUMN IF NOT EXISTS target_branches text[] NOT NULL DEFAULT '{}';
UPDATE gitness_bump_rules SET target_branches = ARRAY[target_branch] WHERE target_branch <> '' AND target_branches = '{}';
