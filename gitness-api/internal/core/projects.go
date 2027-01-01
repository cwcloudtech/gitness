package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/crypt"
	"gitness-api/internal/db"
	"gitness-api/internal/files"
	"gitness-api/internal/gitx"
	"gitness-api/internal/scion"
)

// Visibility levels.
const (
	Private, Internal, Public = 0, 10, 20
)

// VisibilityName and VisibilityLevel convert the levels of the API.
func VisibilityName(l int) string {
	switch {
	case l >= Public:
		return "public"
	case l >= Internal:
		return "internal"
	}
	return "private"
}

func VisibilityLevel(name string, fallback int) int {
	switch name {
	case "public":
		return Public
	case "internal":
		return Internal
	case "private":
		return Private
	}
	return fallback
}

// Namespace is a group, a user's namespace, or a project's.
type Namespace struct {
	ID                int64
	Name, Path, Type  string
	Description       *string
	OwnerID, ParentID *int64
	// integer[] in the databases of GitLab created before 2024, bigint[] in the others: a query
	// compares it with a parameter ("traversal_ids @> $1"), which takes the type of the column.
	TraversalIDs            []int64 `db:"traversal_ids"`
	FullPath, FullName      string
	VisibilityLevel         int
	Avatar                  *string
	RequestAccessEnabled    bool
	ProjectCreationLevel    *int
	SubgroupCreationLevel   *int
	AutoDevopsEnabled       *bool
	SharedRunnersEnabled    bool
	LfsEnabled              *bool
	ShareWithGroupLock      bool
	RunnersTokenEncrypted   *string
	DefaultBranchProtection *int
	OrganizationID          *int64
	CreatedAt, UpdatedAt    *time.Time

	RequireTwoFactorAuthentication bool
	TwoFactorGracePeriod           int
}

const nsColumns = `n.id, n.name, n.path, coalesce(n.type, 'User') AS type, nd.description, n.owner_id, n.parent_id, n.traversal_ids, r.path full_path, coalesce(r.name, n.name) full_name,
	n.visibility_level, n.avatar, n.request_access_enabled, n.project_creation_level, n.subgroup_creation_level, n.auto_devops_enabled, n.shared_runners_enabled,
	n.lfs_enabled, coalesce(n.share_with_group_lock, false) share_with_group_lock, n.runners_token_encrypted, n.default_branch_protection, n.organization_id, n.created_at, n.updated_at,
	n.require_two_factor_authentication, n.two_factor_grace_period`

const nsFrom = ` FROM namespaces n JOIN routes r ON r.source_id = n.id AND r.source_type = 'Namespace' LEFT JOIN namespace_details nd ON nd.namespace_id = n.id `

// Namespaces lists groups and users' namespaces.
func (a *App) Namespaces(ctx context.Context, w *Where, tail string) ([]Namespace, error) {
	return Rows[Namespace](ctx, a.Pool, "SELECT "+nsColumns+nsFrom+"WHERE "+w.SQL()+" "+tail, w.Args...)
}

// NamespaceByRef finds a namespace by id or full path.
func (a *App) NamespaceByRef(ctx context.Context, ref string) (*Namespace, error) {
	cond, arg := "lower(r.path) = lower($1)", any(ref)
	if id, ok := numeric(ref); ok {
		cond, arg = "n.id = $1", id
	}
	return Row[Namespace](ctx, a.Pool, "SELECT "+nsColumns+nsFrom+"WHERE n.type IN ('Group', 'User') AND "+cond, arg)
}

func numeric(s string) (int64, bool) {
	var n int64
	if s == "" || len(s) > 18 {
		return 0, false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, false
		}
		n = n*10 + int64(r-'0')
	}
	return n, true
}

// Project is a row of projects, with its features.
type Project struct {
	ID                        int64
	Name, Path                string
	Description               *string
	FullPath, FullName        string
	NamespaceID               int64
	ProjectNamespaceID        int64
	NamespacePath             string
	NamespaceName             string
	NamespaceKind             string
	NamespaceOwnerID          *int64
	TraversalIDs              []int64 `db:"traversal_ids"`
	CreatorID                 *int64
	VisibilityLevel           int
	Archived                  bool
	PendingDelete             bool
	StorageVersion            *int
	Avatar                    *string
	StarCount                 int
	CreatedAt, UpdatedAt      *time.Time
	LastActivityAt            *time.Time
	CiConfigPath              *string
	BuildTimeout              int
	BuildAllowGitFetch        bool
	PublicBuilds              bool
	SharedRunnersEnabled      bool
	LfsEnabled                *bool
	RequestAccessEnabled      bool
	AutoCancelPending         int
	OnlyIfPipelineSucceeds    bool
	OnlyIfDiscussionsResolved bool
	FfOnly, RebaseMerge       bool
	RemoveSourceBranch        *bool
	RunnersTokenEncrypted     *string
	IssuesAccess              int
	MergeRequestsAccess       int
	WikiAccess                int
	SnippetsAccess            int
	BuildsAccess              int
	RepositoryAccess          int
	ReleasesAccess            int
	EnvironmentsAccess        int
	PagesAccess               int
	DefaultGitDepth           *int
	ForkedFromID              *int64
	SquashOption              *int16
	AutoDevops                *bool
	AutoDevopsStrategy        *int
	GroupRunnersEnabled       bool
	KeepLatestArtifact        bool
	Topics                    []string
	MergeCommitTemplate       *string
	SquashCommitTemplate      *string
	OrganizationID            *int64
	// Scion is a project whose repository follows the scion protocol.
	Scion bool
	// ScionSince is when it became a scion project.
	ScionSince *time.Time
	// ScionBucket is where the packs of the repository are. Empty: on the disk.
	ScionBucket *int64
	// ScionStore and ScionWiki are the repository and its wiki, in the database.
	ScionStore, ScionWiki *int64
	// Converting: its type is changing, its branches and its tags can't.
	Converting bool
	// Import is the state of the copy from another server, when it was the last thing done to the repository.
	Import *string
}

const projectColumns = `p.id, coalesce(p.name, '') AS name, coalesce(p.path, '') path, p.description, r.path full_path, coalesce(r.name, p.name) full_name, p.namespace_id, p.project_namespace_id,
	nr.path namespace_path, n.name namespace_name, CASE WHEN n.type = 'Group' THEN 'group' ELSE 'user' END namespace_kind, n.owner_id namespace_owner_id, n.traversal_ids,
	p.creator_id, p.visibility_level, p.archived, coalesce(p.pending_delete, false) pending_delete, p.storage_version, p.avatar, p.star_count, p.created_at, p.updated_at, p.last_activity_at,
	p.ci_config_path, p.build_timeout, p.build_allow_git_fetch, p.public_builds, p.shared_runners_enabled, p.lfs_enabled, p.request_access_enabled, p.auto_cancel_pending_pipelines auto_cancel_pending,
	coalesce(p.only_allow_merge_if_pipeline_succeeds, false) only_if_pipeline_succeeds, coalesce(p.only_allow_merge_if_all_discussions_are_resolved, false) only_if_discussions_resolved,
	p.merge_requests_ff_only_enabled ff_only, p.merge_requests_rebase_enabled rebase_merge, p.remove_source_branch_after_merge remove_source_branch, p.runners_token_encrypted,
	coalesce(f.issues_access_level, 20) issues_access, coalesce(f.merge_requests_access_level, 20) merge_requests_access, coalesce(f.wiki_access_level, 20) wiki_access,
	coalesce(f.snippets_access_level, 20) snippets_access, coalesce(f.builds_access_level, 20) builds_access, coalesce(f.repository_access_level, 20) repository_access,
	coalesce(f.releases_access_level, 20) releases_access, coalesce(f.environments_access_level, 20) environments_access, coalesce(f.pages_access_level, 10) pages_access,
	cs.default_git_depth, coalesce(cs.group_runners_enabled, true) group_runners_enabled, coalesce(cs.keep_latest_artifact, true) keep_latest_artifact,
	(SELECT forked_from_project_id FROM fork_network_members WHERE project_id = p.id LIMIT 1) forked_from_id,
	ps.squash_option, ps.merge_commit_template, ps.squash_commit_template, ad.enabled auto_devops, ad.deploy_strategy auto_devops_strategy,
	ARRAY(SELECT t.name FROM project_topics pt JOIN topics t ON t.id = pt.topic_id WHERE pt.project_id = p.id ORDER BY pt.id) topics, p.organization_id,
	ss.id IS NOT NULL AND coalesce(cv.target, '') NOT IN ('scion', 'import') scion, cv.target IS NOT NULL converting,
	(SELECT status FROM gitness_conversions i WHERE i.project_id = p.id AND i.target = 'import') AS import,
	(SELECT sr.created_at FROM gitness_scion_repositories sr WHERE sr.project_id = p.id) scion_since,
	ss.bucket_id scion_bucket, ss.id scion_store, sw.id scion_wiki`

const projectFrom = ` FROM projects p JOIN routes r ON r.source_id = p.id AND r.source_type = 'Project'
	JOIN namespaces n ON n.id = p.namespace_id JOIN routes nr ON nr.source_id = n.id AND nr.source_type = 'Namespace'
	LEFT JOIN project_features f ON f.project_id = p.id LEFT JOIN project_ci_cd_settings cs ON cs.project_id = p.id
	LEFT JOIN project_settings ps ON ps.project_id = p.id LEFT JOIN project_auto_devops ad ON ad.project_id = p.id
	LEFT JOIN gitness_scion_stores ss ON ss.project_id = p.id AND NOT ss.wiki LEFT JOIN gitness_scion_stores sw ON sw.project_id = p.id AND sw.wiki
	LEFT JOIN gitness_conversions cv ON cv.project_id = p.id AND cv.status = 'running' `

// Projects lists projects.
func (a *App) Projects(ctx context.Context, w *Where, tail string) ([]Project, error) {
	return Rows[Project](ctx, a.Pool, "SELECT "+projectColumns+projectFrom+"WHERE "+w.SQL()+" "+tail, w.Args...)
}

// CountProjects counts the projects of a condition.
func (a *App) CountProjects(ctx context.Context, w *Where) (int, error) {
	return One[int](ctx, a.Pool, "SELECT count(*)"+projectFrom+"WHERE "+w.SQL(), w.Args...)
}

func (a *App) ProjectByID(ctx context.Context, id int64) (*Project, error) {
	return Row[Project](ctx, a.Pool, "SELECT "+projectColumns+projectFrom+"WHERE p.id = $1", id)
}

// ProjectByRef finds a project by id or full path, following the renamed ones.
func (a *App) ProjectByRef(ctx context.Context, ref string) (*Project, error) {
	if id, ok := numeric(ref); ok {
		return a.ProjectByID(ctx, id)
	}
	p, err := Row[Project](ctx, a.Pool, "SELECT "+projectColumns+projectFrom+"WHERE lower(r.path) = lower($1)", ref)
	if p != nil || err != nil {
		return p, err
	}
	return Row[Project](ctx, a.Pool, "SELECT "+projectColumns+projectFrom+`WHERE p.id = (SELECT source_id FROM redirect_routes
		WHERE source_type = 'Project' AND lower(path) = lower($1) LIMIT 1)`, ref)
}

// ProjectAccess is the highest role of a user on a project: 0 without any.
// The administrators are owners everywhere.
func (a *App) ProjectAccess(ctx context.Context, u *User, p *Project) (int, error) {
	if u == nil {
		return 0, nil
	}
	if u.Admin || (p.NamespaceOwnerID != nil && *p.NamespaceOwnerID == u.ID && p.NamespaceKind == "user") {
		return Owner, nil
	}
	return One[int](ctx, a.Pool, `SELECT coalesce(max(level), 0) FROM (
		SELECT access_level AS level FROM members WHERE user_id = $1 AND source_type = 'Project' AND source_id = $2 AND `+activeMember+`
		UNION ALL SELECT least(gitness_group_level($1, g.group_id), g.group_access) FROM project_group_links g
			WHERE g.project_id = $2 AND (g.expires_at IS NULL OR g.expires_at > current_date)
		UNION ALL SELECT gitness_group_level($1, $3)) x`, u.ID, p.ID, p.NamespaceID)
}

// GroupAccess is the highest role of a user on a group.
func (a *App) GroupAccess(ctx context.Context, u *User, groupID int64) (int, error) {
	if u == nil {
		return 0, nil
	}
	if u.Admin {
		return Owner, nil
	}
	return One[int](ctx, a.Pool, `SELECT coalesce(gitness_group_level($1, $2), 0)`, u.ID, groupID)
}

const activeMember = `requested_at IS NULL AND invite_token IS NULL AND (expires_at IS NULL OR expires_at > current_date) AND coalesce(state, 0) = 0`

// VisibleProjects narrows a list to what a user may see: nil is an anonymous visitor.
func VisibleProjects(w *Where, u *User) {
	w.Add("NOT coalesce(p.pending_delete, false)")
	switch {
	case u == nil:
		w.Add("p.visibility_level = 20")
	case u.Admin:
	default:
		level := Internal
		if u.External {
			level = Public
		}
		w.Add(`p.visibility_level >= ? OR (n.type <> 'Group' AND n.owner_id = ?) OR p.id IN (SELECT id FROM gitness_member_projects(?))`, level, u.ID, u.ID)
	}
}

// MemberProjects narrows a list to the projects a user takes part in.
func MemberProjects(w *Where, u *User, minLevel int) {
	w.Add(`(n.type <> 'Group' AND n.owner_id = ?) OR p.id IN (SELECT id FROM gitness_member_projects(?) WHERE level >= ?)`, u.ID, u.ID, minLevel)
}

type nsRow struct {
	Name, Path, Type, FullPath, FullName string
	Description                          string
	OwnerID, ParentID                    *int64
	Visibility                           int
}

func insertNamespace(ctx context.Context, tx pgx.Tx, n nsRow) (int64, error) {
	var id int64
	now := Now()
	if err := tx.QueryRow(ctx, `INSERT INTO namespaces (name, path, type, owner_id, parent_id, visibility_level, organization_id, created_at, updated_at, traversal_ids)
		VALUES ($1, $2, $3, $4, $5, $6, 1, $7, $7, '{}') RETURNING id`, n.Name, n.Path, n.Type, n.OwnerID, n.ParentID, n.Visibility, now).Scan(&id); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx, `UPDATE namespaces SET traversal_ids = coalesce((SELECT traversal_ids::bigint[] FROM namespaces WHERE id = $2), '{}') || $1::bigint WHERE id = $1`, id, n.ParentID); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO namespace_settings (namespace_id, created_at, updated_at) VALUES ($1, $2, $2) ON CONFLICT DO NOTHING`, id, now); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO namespace_details (namespace_id, description, creator_id, created_at, updated_at) VALUES ($1, $2, $3, $4, $4)
		ON CONFLICT (namespace_id) DO UPDATE SET description = excluded.description`, id, n.Description, n.OwnerID, now); err != nil {
		return 0, err
	}
	if n.Type == "Project" {
		return id, nil // its route is the project's
	}
	_, err := tx.Exec(ctx, `INSERT INTO routes (source_id, source_type, path, name, namespace_id, created_at, updated_at) VALUES ($1::bigint, 'Namespace', $2, $3, $1::bigint, $4, $4)`,
		id, n.FullPath, n.FullName, now)
	return id, err
}

// InputError is a refusal whose text is shown to the user.
type InputError string

func (e InputError) Error() string { return string(e) }

// NewGroup is what a group is created with.
type NewGroup struct {
	Name, Path, Description string
	Parent                  *Namespace
	Visibility              int
}

// CreateGroup creates a group, whose creator is the owner.
func (a *App) CreateGroup(ctx context.Context, u *User, g NewGroup) (*Namespace, error) {
	if g.Path == "" {
		g.Path = PathOf(g.Name)
	}
	if g.Name == "" || !ValidPath(g.Path, g.Parent == nil) {
		return nil, InputError("Failed to save group {:path=>[\"can contain only letters, digits, '_', '-' and '.'\"]}")
	}
	row := nsRow{Name: g.Name, Path: g.Path, Type: "Group", FullPath: g.Path, FullName: g.Name, Description: g.Description, Visibility: g.Visibility}
	if g.Parent != nil {
		if g.Visibility > g.Parent.VisibilityLevel {
			return nil, InputError("visibility_level is not allowed: the parent group has a more restrictive one")
		}
		row.ParentID, row.FullPath, row.FullName = &g.Parent.ID, g.Parent.FullPath+"/"+g.Path, g.Parent.FullName+" / "+g.Name
	}
	var id int64
	err := a.Tx(ctx, func(tx pgx.Tx) (err error) {
		if err := pathFree(ctx, tx, row.FullPath); err != nil {
			return err
		}
		if id, err = insertNamespace(ctx, tx, row); err != nil {
			return err
		}
		return AddMember(ctx, tx, "Namespace", id, id, u.ID, Owner, nil, &u.ID)
	})
	if err != nil {
		return nil, err
	}
	return a.NamespaceByRef(ctx, fmt.Sprint(id))
}

func pathFree(ctx context.Context, tx pgx.Tx, full string) error {
	taken, err := One[bool](ctx, tx, `SELECT EXISTS (SELECT 1 FROM routes WHERE lower(path) = lower($1))`, full)
	if err == nil && taken {
		return ErrTaken
	}
	return err
}

// AddMember adds a user or changes their role.
func AddMember(ctx context.Context, q db.Q, sourceType string, sourceID, namespaceID, userID int64, level int, expires *time.Time, by *int64) error {
	kind := "ProjectMember"
	if sourceType == "Namespace" {
		kind = "GroupMember"
	}
	tag, err := q.Exec(ctx, `UPDATE members SET access_level = $4, expires_at = $5, requested_at = NULL, updated_at = $6 WHERE source_type = $1 AND source_id = $2 AND user_id = $3`,
		sourceType, sourceID, userID, level, expires, Now())
	if err != nil || tag.RowsAffected() > 0 {
		return err
	}
	_, err = q.Exec(ctx, `INSERT INTO members (type, source_type, source_id, member_namespace_id, user_id, access_level, notification_level, expires_at, created_by_id, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, 3, $7, $8, $9, $9)`, kind, sourceType, sourceID, namespaceID, userID, level, expires, by, Now())
	return err
}

// NewProject is what a project is created with.
type NewProject struct {
	Name, Path, Description string
	Namespace               *Namespace
	Visibility              int
	DefaultBranch           string
	Readme                  bool
	ImportURL               string
	ForkedFrom              *Project
	CIConfigPath            string
	// Scion makes a repository of the scion type. A fork has the type of its origin.
	Scion bool
	// ScionStorage writes the storage which was chosen for this project. nil: the one of its groups.
	ScionStorage func(ctx context.Context, project int64) error
	// Skills writes the ones of the groups at the end of an import.
	Skills bool
}

// LinkFork writes that a project is a fork of another, and gives it the LFS objects which its commits need.
func LinkFork(ctx context.Context, tx pgx.Tx, id, origin int64) error {
	batch := &pgx.Batch{}
	batch.Queue(`INSERT INTO fork_networks (root_project_id, organization_id) SELECT $1::bigint, 1 WHERE NOT EXISTS (SELECT 1 FROM fork_network_members WHERE project_id = $1)`, origin)
	batch.Queue(`INSERT INTO fork_network_members (fork_network_id, project_id) SELECT id, root_project_id FROM fork_networks WHERE root_project_id = $1 ON CONFLICT DO NOTHING`, origin)
	batch.Queue(`INSERT INTO fork_network_members (fork_network_id, project_id, forked_from_project_id) SELECT fork_network_id, $1, $2::bigint FROM fork_network_members WHERE project_id = $2 LIMIT 1`, id, origin)
	batch.Queue(`INSERT INTO lfs_objects_projects (lfs_object_id, project_id, oid, created_at, updated_at) SELECT DISTINCT o.lfs_object_id, $1::bigint, o.oid, now(), now() FROM lfs_objects_projects o
		WHERE o.project_id = $2 AND NOT EXISTS (SELECT 1 FROM lfs_objects_projects WHERE lfs_object_id = o.lfs_object_id AND project_id = $1)`, id, origin)
	return tx.SendBatch(ctx, batch).Close()
}

// CreateProject creates the project and its repository.
func (a *App) CreateProject(ctx context.Context, u *User, n NewProject) (*Project, error) {
	if n.Path == "" {
		n.Path = PathOf(n.Name)
	}
	if n.Name == "" {
		n.Name = n.Path
	}
	if !ValidPath(n.Path, false) {
		return nil, InputError("path can contain only letters, digits, '_', '-' and '.'. It cannot start with '-', end in '.', '.git' or '.atom'")
	}
	if n.DefaultBranch == "" {
		n.DefaultBranch = "main"
	}
	if n.Namespace.Type == "Group" && n.Visibility > n.Namespace.VisibilityLevel {
		return nil, InputError("visibility_level: " + VisibilityName(n.Visibility) + " is not allowed in a " + VisibilityName(n.Namespace.VisibilityLevel) + " group")
	}
	if n.ForkedFrom != nil {
		if c, err := a.Conversion(ctx, n.ForkedFrom.ID); err != nil {
			return nil, err
		} else if c != nil && c.Status == "running" && c.Target == Importing {
			return nil, ErrImporting
		}
		n.Scion = n.ForkedFrom.Scion
	}
	if n.Scion && !scion.ValidRef(n.DefaultBranch) {
		return nil, InputError("default_branch: a branch of a scion project has lowercase letters, digits, '.', '_', '-' and '/' only")
	}
	var id int64
	full := n.Namespace.FullPath + "/" + n.Path
	err := a.Tx(ctx, func(tx pgx.Tx) error {
		if err := pathFree(ctx, tx, full); err != nil {
			return err
		}
		now := Now()
		nsID, err := insertNamespace(ctx, tx, nsRow{Name: n.Name, Path: n.Path, Type: "Project", ParentID: &n.Namespace.ID, Visibility: n.Visibility, FullPath: full, Description: n.Description})
		if err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO projects (name, path, description, namespace_id, project_namespace_id, creator_id, visibility_level, storage_version, repository_storage,
			ci_config_path, organization_id, merge_requests_ff_only_enabled, shared_runners_enabled, lfs_enabled, runners_token_encrypted, remove_source_branch_after_merge, created_at, updated_at, last_activity_at, last_repository_updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, 2, 'default', nullif($8, ''), 1, false, true, true, $9, true, $10, $10, $10, $10) RETURNING id`,
			n.Name, n.Path, n.Description, n.Namespace.ID, nsID, u.ID, n.Visibility, n.CIConfigPath, a.Box.EncryptToken(crypt.RandomToken("GR1348941", 20)), now).Scan(&id); err != nil {
			return err
		}
		batch := &pgx.Batch{}
		batch.Queue(`INSERT INTO routes (source_id, source_type, path, name, namespace_id, created_at, updated_at) VALUES ($1, 'Project', $2, $3, $4, $5, $5)`,
			id, full, n.Namespace.FullName+" / "+n.Name, nsID, now)
		batch.Queue(`INSERT INTO project_features (project_id, pages_access_level, model_experiments_access_level, model_registry_access_level, issues_access_level, merge_requests_access_level,
			wiki_access_level, snippets_access_level, builds_access_level, created_at, updated_at) VALUES ($1, $3, 20, 20, 20, 20, 20, 20, 20, $2, $2) ON CONFLICT DO NOTHING`, id, now, map[bool]int{true: 20, false: 10}[n.Visibility == Public])
		batch.Queue(`INSERT INTO project_settings (project_id, created_at, updated_at) VALUES ($1, $2, $2) ON CONFLICT DO NOTHING`, id, now)
		batch.Queue(`INSERT INTO project_ci_cd_settings (project_id, default_git_depth) VALUES ($1, 20) ON CONFLICT DO NOTHING`, id)
		batch.Queue(`INSERT INTO project_statistics (project_id, namespace_id, created_at, updated_at) VALUES ($1, $2, $3, $3) ON CONFLICT DO NOTHING`, id, n.Namespace.ID, now)
		if err := tx.SendBatch(ctx, batch).Close(); err != nil {
			return err
		}
		if n.ImportURL != "" { // nobody changes the repository until it's filled
			if _, err := tx.Exec(ctx, `INSERT INTO gitness_conversions (project_id, target, user_id) VALUES ($1, $2, $3)`, id, Importing, u.ID); err != nil {
				return err
			}
		} else if n.Scion {
			if err := SetScion(ctx, tx, id); err != nil {
				return err
			}
		}
		if n.ForkedFrom != nil {
			if err := LinkFork(ctx, tx, id, n.ForkedFrom.ID); err != nil {
				return err
			}
		}
		level := Maintainer
		if n.Namespace.Type != "Group" {
			level = Owner
		}
		return AddMember(ctx, tx, "Project", id, nsID, u.ID, level, nil, &u.ID)
	})
	if err != nil {
		if db.UniqueViolation(err) {
			return nil, ErrTaken
		}
		return nil, err
	}
	p, err := a.ProjectByID(ctx, id)
	if err != nil {
		return nil, err
	}
	repo := a.Repo(p)
	fail := func(err error) (*Project, error) {
		// A project without its repository is useless: nothing is kept.
		return nil, errors.Join(err, a.DestroyProject(context.WithoutCancel(ctx), p))
	}
	if n.Scion && n.ScionStorage != nil {
		if err := n.ScionStorage(ctx, p.ID); err != nil {
			return fail(err)
		}
	}
	switch {
	case n.ImportURL != "":
		err, n.Readme = a.startImport(ctx, p, u, n), false
	case n.Scion:
		var made *Project
		made, err = a.createScion(ctx, p, u, n)
		if err == nil {
			p, repo = made, a.Repo(made)
		}
	case n.ForkedFrom != nil:
		src := a.Repo(n.ForkedFrom)
		switch {
		case !src.Exists():
			_, err = gitx.Init(ctx, repo.Dir, n.DefaultBranch)
		case src.Native != nil:
			_, err = src.Export(ctx, repo.Dir, "refs/heads/", "refs/tags/")
		default:
			_, err = gitx.CloneInto(ctx, src.Dir, repo.Dir)
		}
	default:
		_, err = gitx.Init(ctx, repo.Dir, n.DefaultBranch)
	}
	if err != nil {
		return fail(err)
	}
	if n.Readme {
		sig := gitx.Signature{Name: u.Name, Email: u.GitEmail()}
		text := "# " + n.Name + "\n"
		if n.Description != "" {
			text += "\n" + n.Description + "\n"
		}
		parent, old := "", gitx.ZeroSHA
		if n.Scion { // it already has its first, empty changeset
			parent = repo.Ref(ctx, "refs/heads/"+n.DefaultBranch)
			old = parent
		}
		sha, err := repo.CommitActions(ctx, parent, "Initial commit", sig, sig, []gitx.Action{{Action: "create", FilePath: "README.md", Content: text}})
		if err != nil {
			return fail(err)
		}
		if err := a.WriteRef(ctx, p, u, "refs/heads/"+n.DefaultBranch, old, sha); err != nil {
			return fail(err)
		}
	} else if n.ImportURL == "" && (n.ForkedFrom != nil || n.Scion) {
		a.protectDefault(ctx, p)
	}
	_ = a.Event(ctx, a.Pool, Event{Project: &p.ID, Author: u.ID, Action: ActionCreated})
	return p, nil
}

// createScion makes the repository of a new scion project.
func (a *App) createScion(ctx context.Context, p *Project, u *User, n NewProject) (*Project, error) {
	if n.ForkedFrom != nil {
		if src := a.Repo(n.ForkedFrom); src.Exists() {
			return a.Scion.Create(ctx, p, u, n.DefaultBranch, &src)
		}
	}
	return a.Scion.Create(ctx, p, u, n.DefaultBranch, nil)
}

// DestroyProject deletes a project for good, with its files.
func (a *App) DestroyProject(ctx context.Context, p *Project) error {
	if _, err := a.Pool.Exec(ctx, `UPDATE projects SET pending_delete = true WHERE id = $1`, p.ID); err != nil {
		return err
	}
	if a.Scion != nil {
		if err := a.Scion.Forget(ctx, p); err != nil {
			return err
		}
	}
	// First what may fail with the object storage: the next attempt needs the project.
	if err := errors.Join(a.eraseUploads(ctx, p), a.eraseLFS(ctx, p.ID)); err != nil {
		return err
	}
	// What GitLab deletes from its models, for the tables without a foreign key.
	err := a.Tx(ctx, func(tx pgx.Tx) error {
		if a.OnDestroy != nil {
			if err := a.OnDestroy(ctx, tx, p.ID); err != nil {
				return err
			}
		}
		for _, sql := range []string{
			`DELETE FROM members WHERE source_type = 'Project' AND source_id = $1`, `DELETE FROM routes WHERE source_type = 'Project' AND source_id = $1`,
			`DELETE FROM redirect_routes WHERE source_type = 'Project' AND source_id = $1`,
			`DELETE FROM notes WHERE project_id = $1`, `DELETE FROM merge_requests WHERE target_project_id = $1`,
			`DELETE FROM ci_pending_builds WHERE project_id = $1`, `DELETE FROM ci_running_builds WHERE project_id = $1`, `DELETE FROM ci_runner_projects WHERE project_id = $1`,
			`DELETE FROM ci_variables WHERE project_id = $1`, `DELETE FROM ci_triggers WHERE project_id = $1`, `DELETE FROM ci_pipeline_schedules WHERE project_id = $1`,
			`DELETE FROM p_ci_job_artifacts WHERE project_id = $1`, `DELETE FROM p_ci_builds WHERE project_id = $1`, `DELETE FROM p_ci_stages WHERE project_id = $1`,
			`DELETE FROM p_ci_pipelines WHERE project_id = $1`, `DELETE FROM ci_refs WHERE project_id = $1`, `DELETE FROM web_hooks WHERE project_id = $1`,
			`DELETE FROM label_links WHERE target_type = 'Issue' AND target_id IN (SELECT id FROM issues WHERE project_id = $1)`,
			`DELETE FROM projects WHERE id = $1`,
		} {
			if _, err := tx.Exec(ctx, sql, p.ID); err != nil {
				return fmt.Errorf("%s: %w", sql[:min(60, len(sql))], err)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	jobs := filepath.ToSlash(HashedDir("", p.ID))
	return errors.Join(os.RemoveAll(a.GitDir(p, ".git")), os.RemoveAll(a.GitDir(p, ".import")), os.RemoveAll(a.GitDir(p, ".wiki.git")),
		a.Files.Artifacts.In(files.Disk).RemoveAll(ctx, jobs), a.Files.Artifacts.In(files.Bucket).RemoveAll(ctx, jobs))
}

// RenameNamespace changes a path and all the ones below. The old ones keep answering.
func (a *App) RenameNamespace(ctx context.Context, tx pgx.Tx, oldPath, newPath, oldName, newName string) error {
	if !strings.EqualFold(oldPath, newPath) {
		if err := pathFree(ctx, tx, newPath); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO redirect_routes (source_id, source_type, path, namespace_id, created_at, updated_at)
			SELECT source_id, source_type, path, namespace_id, $2, $2 FROM routes WHERE lower(path) = lower($1) OR lower(path) LIKE lower($3) ON CONFLICT DO NOTHING`,
			oldPath, Now(), strings.TrimSuffix(Like(oldPath+"/"), "%")[1:]+"%"); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM redirect_routes WHERE lower(path) = lower($1)`, newPath); err != nil {
			return err
		}
	}
	_, err := tx.Exec(ctx, `UPDATE routes SET path = $2 || substr(path, length($1) + 1),
		name = CASE WHEN name = $3 OR name LIKE $6 THEN $4 || substr(name, length($3) + 1) ELSE name END, updated_at = now()
		WHERE lower(path) = lower($1) OR lower(path) LIKE lower($5)`,
		oldPath, newPath, oldName, newName, strings.TrimSuffix(Like(oldPath+"/"), "%")[1:]+"%", strings.TrimSuffix(Like(oldName+" / "), "%")[1:]+"%")
	return err
}
