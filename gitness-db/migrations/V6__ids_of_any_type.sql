-- The ids of a GitLab created before 2024 are still "integer" (namespaces.traversal_ids is
-- integer[]), "bigint" since. These functions work with both, now and if GitLab converts them
-- later: they go down the groups with parent_id, which has an index, instead of comparing arrays.
SET check_function_bodies = on;

-- The groups given, and all their sub-groups.
CREATE OR REPLACE FUNCTION gitness_descendant_groups(gid bigint) RETURNS TABLE (id bigint) LANGUAGE sql STABLE AS $$
  WITH RECURSIVE down(id) AS (
    SELECT n.id::bigint FROM namespaces n WHERE n.id = gid AND n.type = 'Group'
    UNION
    SELECT n.id::bigint FROM down d JOIN namespaces n ON n.parent_id = d.id AND n.type = 'Group')
  SELECT down.id FROM down
$$;

-- The projects a user is a member of, with their role.
CREATE OR REPLACE FUNCTION gitness_member_projects(uid bigint) RETURNS TABLE (id bigint, level integer) LANGUAGE sql STABLE AS $$
  WITH RECURSIVE direct AS (
    SELECT source_type, source_id::bigint AS source_id, access_level FROM members
    WHERE user_id = uid AND requested_at IS NULL AND invite_token IS NULL
      AND (expires_at IS NULL OR expires_at > current_date) AND coalesce(state, 0) = 0),
  groups(id, level) AS (
    SELECT n.id::bigint, d.access_level FROM direct d JOIN namespaces n ON n.id = d.source_id AND n.type = 'Group'
    WHERE d.source_type = 'Namespace'
    UNION
    SELECT n.id::bigint, g.level FROM groups g JOIN namespaces n ON n.parent_id = g.id AND n.type = 'Group'),
  shared(id, level) AS (
    SELECT n.id::bigint, least(g.level, l.group_access::integer) FROM groups g JOIN group_group_links l ON l.shared_with_group_id = g.id
      JOIN namespaces n ON n.id = l.shared_group_id AND n.type = 'Group'
    WHERE l.expires_at IS NULL OR l.expires_at > current_date
    UNION
    SELECT n.id::bigint, s.level FROM shared s JOIN namespaces n ON n.parent_id = s.id AND n.type = 'Group'),
  reach AS (SELECT * FROM groups UNION ALL SELECT * FROM shared)
  SELECT x.id, max(x.level) FROM (
    SELECT source_id AS id, access_level AS level FROM direct WHERE source_type = 'Project'
    UNION ALL SELECT p.id::bigint, r.level FROM reach r JOIN projects p ON p.namespace_id = r.id
    UNION ALL SELECT l.project_id::bigint, least(r.level, l.group_access) FROM reach r JOIN project_group_links l ON l.group_id = r.id
      WHERE l.expires_at IS NULL OR l.expires_at > current_date) x GROUP BY x.id
$$;

-- A member of a group, or of one of its sub-groups.
CREATE OR REPLACE FUNCTION gitness_in_group(uid bigint, gid bigint) RETURNS boolean LANGUAGE sql STABLE AS $$
  SELECT gitness_group_level(uid, gid) >= 10 OR EXISTS (
    SELECT 1 FROM gitness_descendant_groups(gid) d WHERE d.id <> gid AND gitness_group_level(uid, d.id) >= 10)
$$;
