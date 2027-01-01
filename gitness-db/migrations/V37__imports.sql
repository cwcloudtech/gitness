-- The copy of the repository of another server, for a new project. It has the lock and the follow-up of a
-- conversion: nobody changes the repository while it's being filled.
ALTER TABLE gitness_conversions DROP CONSTRAINT IF EXISTS gitness_conversions_target_check;
ALTER TABLE gitness_conversions ADD CONSTRAINT gitness_conversions_target_check CHECK (target IN ('git', 'scion', 'storage', 'import'));
