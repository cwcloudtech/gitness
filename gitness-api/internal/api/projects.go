package api

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/core"
	"gitness-api/internal/db"
	"gitness-api/internal/httpx"
	"gitness-api/internal/scion"
)

func levelName(n int) string {
	switch {
	case n >= 30:
		return "public"
	case n >= 20:
		return "enabled"
	case n >= 10:
		return "private"
	}
	return "disabled"
}

func (s *API) namespaceView(id int64, name, path, kind, full string, ownerID *int64) M {
	m := M{"id": id, "name": name, "path": lastPart(path), "kind": kind, "full_path": full, "parent_id": nil, "avatar_url": nil, "web_url": s.WebURL("%s", full)}
	if kind == "group" {
		m["web_url"] = s.WebURL("groups/%s", full)
	}
	return m
}

func lastPart(p string) string { return p[strings.LastIndex(p, "/")+1:] }

// simpleProject is the short form of a project.
func (s *API) simpleProject(ctx context.Context, p *core.Project) M {
	branch := any(nil)
	repo := s.Repo(p)
	if repo.Exists() {
		branch = repo.DefaultBranch(ctx)
	}
	return M{"id": p.ID, "description": p.Description, "name": p.Name, "name_with_namespace": p.FullName, "path": p.Path, "path_with_namespace": p.FullPath, "created_at": httpx.Time(p.CreatedAt),
		"default_branch": branch, "tag_list": p.Topics, "topics": p.Topics, "ssh_url_to_repo": s.Cfg.SSHURL(p.FullPath), "http_url_to_repo": s.WebURL("%s.git", p.FullPath), "web_url": s.WebURL("%s", p.FullPath),
		"readme_url": s.WebURL("%s/-/blob/%v/README.md", p.FullPath, branch), "forks_count": 0, "avatar_url": s.ProjectAvatar(p), "star_count": p.StarCount, "last_activity_at": httpx.Time(p.LastActivityAt),
		"visibility": core.VisibilityName(p.VisibilityLevel), "namespace": s.namespaceView(p.NamespaceID, p.NamespaceName, p.NamespacePath, p.NamespaceKind, p.NamespacePath, p.NamespaceOwnerID)}
}

func autoCancel(n int) string {
	if n == 1 {
		return "enabled"
	}
	return "disabled"
}

func (s *API) projectView(ctx context.Context, p *Project) M {
	m := s.simpleProject(ctx, p.Project)
	method := "merge"
	if p.FfOnly {
		method = "ff"
	} else if p.RebaseMerge {
		method = "rebase_merge"
	}
	squash := []string{"never", "always", "default_on", "default_off"}[min(max(int(core.Deref(p.SquashOption)), 0), 3)]
	if p.SquashOption == nil {
		squash = "default_off"
	}
	strategy := []string{"continuous", "manual", "timed_incremental"}[min(max(core.Deref(p.AutoDevopsStrategy), 0), 2)]
	depth := 20
	if p.DefaultGitDepth != nil {
		depth = *p.DefaultGitDepth
	}
	api := s.WebURL("api/v4/projects/%d", p.ID)
	merge(m, M{"empty_repo": s.Repo(p.Project).IsEmpty(ctx), "archived": p.Archived, "creator_id": p.CreatorID, "updated_at": httpx.Time(p.UpdatedAt), "container_registry_enabled": true, "packages_enabled": true,
		"issues_enabled": p.IssuesAccess > 0, "merge_requests_enabled": p.MergeRequestsAccess > 0, "wiki_enabled": p.WikiAccess > 0, "jobs_enabled": p.BuildsAccess > 0, "snippets_enabled": p.SnippetsAccess > 0,
		"issues_access_level": levelName(p.IssuesAccess), "merge_requests_access_level": levelName(p.MergeRequestsAccess), "wiki_access_level": levelName(p.WikiAccess), "builds_access_level": levelName(p.BuildsAccess),
		"repository_access_level": levelName(p.RepositoryAccess), "snippets_access_level": levelName(p.SnippetsAccess), "releases_access_level": levelName(p.ReleasesAccess), "environments_access_level": levelName(p.EnvironmentsAccess), "pages_access_level": levelName(p.PagesAccess),
		"forking_access_level": "enabled", "can_create_merge_request_in": p.User != nil && p.Can(ReadMRs), "shared_runners_enabled": p.SharedRunnersEnabled, "group_runners_enabled": p.GroupRunnersEnabled, "lfs_enabled": p.LfsEnabled == nil || *p.LfsEnabled,
		"public_jobs": p.PublicBuilds, "build_timeout": p.BuildTimeout, "build_git_strategy": map[bool]string{true: "fetch", false: "clone"}[p.BuildAllowGitFetch], "auto_cancel_pending_pipelines": autoCancel(p.AutoCancelPending),
		"ci_config_path": core.Deref(p.CiConfigPath), "ci_default_git_depth": depth, "keep_latest_artifact": p.KeepLatestArtifact, "only_allow_merge_if_pipeline_succeeds": p.OnlyIfPipelineSucceeds,
		"only_allow_merge_if_all_discussions_are_resolved": p.OnlyIfDiscussionsResolved, "remove_source_branch_after_merge": p.RemoveSourceBranch, "request_access_enabled": p.RequestAccessEnabled, "merge_method": method, "squash_option": squash,
		"auto_devops_enabled": p.AutoDevops != nil && *p.AutoDevops, "auto_devops_deploy_strategy": strategy, "merge_commit_template": p.MergeCommitTemplate, "squash_commit_template": p.SquashCommitTemplate, "import_status": importStatus(p),
		"repository_type": p.RepositoryType(), "repository_converting": p.Converting, "_links": M{"self": api, "issues": api + "/issues", "merge_requests": api + "/merge_requests", "repo_branches": api + "/repository/branches", "labels": api + "/labels", "events": api + "/events", "members": api + "/members"}})
	if p.Scion {
		m["scion_url"] = s.Cfg.ScionURL
	}
	var own any
	if p.Level > 0 {
		own = M{"access_level": p.Level, "notification_level": 3}
	}
	m["permissions"] = M{"project_access": own, "group_access": nil}
	forks, _ := core.One[int](ctx, s.Pool, `SELECT count(*) FROM fork_network_members WHERE forked_from_project_id = $1`, p.ID)
	issues, _ := core.One[int](ctx, s.Pool, `SELECT count(*) FROM issues WHERE project_id = $1 AND state_id = 1`, p.ID)
	m["forks_count"], m["open_issues_count"] = forks, issues
	if p.ForkedFromID != nil {
		if f, err := s.ProjectByID(ctx, *p.ForkedFromID); err == nil && f != nil {
			if l, _ := s.ProjectAccess(ctx, p.User, f); (&Project{Project: f, Level: l, User: p.User}).Can(ReadProject) {
				m["forked_from_project"] = s.simpleProject(ctx, f)
			}
		}
	}
	return m
}

// projectDetail is the view of a single project, with the registration token of its runners for its maintainers.
func (s *API) projectDetail(ctx context.Context, p *Project) M {
	m := s.projectView(ctx, p)
	if p.User != nil && p.Can(Maintain) {
		if token := s.runnersToken(ctx, "projects", p.ID); token != nil {
			m["runners_token"] = token
		}
	}
	return m
}

func (s *API) listProjects(c *C, w *core.Where) error {
	ctx, u := c.R.Context(), core.AuthOf(c).User
	core.VisibleProjects(w, u)
	if v := c.P.Str("search"); v != "" {
		w.Add("p.name ILIKE ? OR p.path ILIKE ? OR r.path ILIKE ? OR p.description ILIKE ?", core.Like(v), core.Like(v), core.Like(v), core.Like(v))
	}
	if v := c.P.Str("visibility"); v != "" {
		w.Add("p.visibility_level = ?", core.VisibilityLevel(v, 0))
	}
	if c.P.Has("archived") {
		w.Add("p.archived = ?", c.P.Bool("archived", false))
	}
	if v := c.P.List("topic"); len(v) > 0 {
		w.Add("(SELECT count(DISTINCT t.name) FROM project_topics pt JOIN topics t ON t.id = pt.topic_id WHERE pt.project_id = p.id AND t.name = ANY(?)) = ?", v, len(v))
	}
	if u != nil {
		if c.P.Bool("membership", false) {
			core.MemberProjects(w, u, core.Guest)
		}
		if c.P.Bool("owned", false) {
			core.MemberProjects(w, u, core.Owner)
		}
		if n := c.P.Int("min_access_level", 0); n > 0 && !u.Admin {
			core.MemberProjects(w, u, n)
		}
		if c.P.Bool("starred", false) {
			w.Add("p.id IN (SELECT project_id FROM users_star_projects WHERE user_id = ?)", u.ID)
		}
	}
	switch c.P.Str("repository_type") {
	case core.ScionRepository:
		w.Add("p.id IN (SELECT project_id FROM gitness_scion_repositories)")
	case core.GitRepository:
		w.Add("p.id NOT IN (SELECT project_id FROM gitness_scion_repositories)")
	}
	if v := c.P.Int64("id_after", 0); v > 0 {
		w.Add("p.id > ?", v)
	}
	if v := c.P.Int64("id_before", 0); v > 0 {
		w.Add("p.id < ?", v)
	}
	order := map[string]string{"id": "p.id", "name": "lower(p.name)", "path": "lower(p.path)", "created_at": "p.created_at", "updated_at": "p.updated_at", "last_activity_at": "p.last_activity_at", "star_count": "p.star_count"}[c.P.Str("order_by")]
	if order == "" {
		order = "p.created_at"
	}
	dir := "DESC"
	if c.P.Str("sort") == "asc" {
		dir = "ASC"
	}
	total, err := s.CountProjects(ctx, w)
	if err != nil {
		return err
	}
	pg := c.Page()
	list, err := s.Projects(ctx, w, fmt.Sprintf("ORDER BY %s %s NULLS LAST, p.id %s LIMIT %d OFFSET %d", order, dir, dir, pg.PerPage, pg.Offset()))
	if err != nil {
		return err
	}
	out := []M{}
	for i := range list {
		if c.P.Bool("simple", false) || u == nil {
			out = append(out, s.simpleProject(ctx, &list[i]))
			continue
		}
		l, err := s.ProjectAccess(ctx, u, &list[i])
		if err != nil {
			return err
		}
		out = append(out, s.projectView(ctx, &Project{Project: &list[i], Level: l, User: u}))
	}
	return c.Paginated(pg, total, out)
}

// namespaceFor finds where a project may be created.
func (s *API) namespaceFor(c *C, u *core.User, ref string) (*core.Namespace, error) {
	ctx := c.R.Context()
	if ref == "" {
		ref = u.Username
	}
	n, err := s.NamespaceByRef(ctx, ref)
	if err != nil {
		return nil, err
	}
	if n == nil {
		return nil, httpx.NotFound("Namespace")
	}
	if n.Type != "Group" {
		if u.Admin {
			return n, nil
		}
		if n.OwnerID == nil || *n.OwnerID != u.ID {
			return nil, httpx.Forbidden("")
		}
		if !u.OwnsProjects() {
			return nil, httpx.Forbidden("you can't have projects in your own namespace")
		}
		return n, nil
	}
	level, err := s.GroupAccess(ctx, u, n.ID)
	if err != nil {
		return nil, err
	}
	// 0: nobody, 1: maintainers, 2: developers, 3: administrators, 4: owners.
	required := map[int]int{0: 100, 1: core.Maintainer, 2: core.Developer, 3: 100, 4: core.Owner}[core.Deref(n.ProjectCreationLevel)]
	if n.ProjectCreationLevel == nil {
		required = core.Developer
	}
	if level < required && !u.Admin {
		return nil, httpx.Forbidden("")
	}
	return n, nil
}

const listParams = "search string Name, path or description\nvisibility public|internal|private Visibility\nmembership boolean Only my projects\nowned boolean Only the ones I own\nstarred boolean Only my stars\narchived boolean Archived or not\nmin_access_level integer Lowest role\nsimple boolean Short form\nrepository_type git|scion Type of the repository\ntopic string[] Topics\norder_by id|name|path|created_at|updated_at|last_activity_at|star_count Order\nsort asc|desc Direction"

const projectParams = "description string Description\nvisibility public|internal|private Visibility\ndefault_branch string Default branch\nissues_access_level disabled|private|enabled Issues\nmerge_requests_access_level disabled|private|enabled Merge requests\nbuilds_access_level disabled|private|enabled CI/CD\nwiki_access_level disabled|private|enabled Wiki\nrepository_access_level disabled|private|enabled Repository\nreleases_access_level disabled|private|enabled Releases\npages_access_level disabled|private|enabled|public Website of Pages: private for the members only, enabled for who sees the project, public for everyone\nsnippets_access_level disabled|private|enabled Snippets\nshared_runners_enabled boolean Instance runners\ngroup_runners_enabled boolean Group runners\nci_config_path string CI/CD file\nci_default_git_depth integer Clone depth\nbuild_timeout integer Job timeout in seconds\nbuild_git_strategy fetch|clone How the jobs get the sources\npublic_jobs boolean Pipelines visible by those who see the project\nauto_cancel_pending_pipelines enabled|disabled Cancel the outdated pipelines\nauto_devops_enabled boolean Auto DevOps\nauto_devops_deploy_strategy continuous|manual|timed_incremental Auto DevOps strategy\nmerge_method merge|rebase_merge|ff How the merge requests are merged\nsquash_option never|always|default_on|default_off Squash\nonly_allow_merge_if_pipeline_succeeds boolean Merge only with a green pipeline\nonly_allow_merge_if_all_discussions_are_resolved boolean Merge only without open threads\nremove_source_branch_after_merge boolean Delete the merged branches\nrequest_access_enabled boolean Access requests\nlfs_enabled boolean Git LFS\navatar binary Picture, 200 KiB at most: an empty one removes it\nkeep_latest_artifact boolean Keep the last artifacts\nmerge_commit_template string Merge commit message\nsquash_commit_template string Squash commit message\ntopics string[] Topics"

// importStatus is the one of GitLab. An import which has ended has its details in its own route.
func importStatus(p *Project) string {
	switch core.Deref(p.Import) {
	case "running":
		return "started"
	case "success":
		return "finished"
	case "failed":
		return "failed"
	default:
		return "none"
	}
}

// ProjectRoutes adds the projects.
func (s *API) ProjectRoutes() {
	s.FirstSkills = s.importedSkills
	s.Add("GET", "/projects/:id/import", "Projects", "How far the copy of the repository of the project is, for an import or a fork", "", "ProjectImport", s.project(ReadProject, func(c *C, p *Project) error {
		m := M{"id": p.ID, "name": p.Name, "path": p.Path, "path_with_namespace": p.FullPath, "description": p.Description, "created_at": httpx.Time(p.CreatedAt), "import_type": nil,
			"import_status": "none", "import_error": nil, "total": 0, "done": 0, "started_at": nil, "finished_at": nil}
		i, err := s.Conversion(c.R.Context(), p.ID)
		if err != nil {
			return err
		}
		if i == nil || i.Target != core.Importing {
			return c.OK(m)
		}
		done, err := s.Changesets.Converted(c.R.Context(), p.ID)
		if err != nil {
			return err
		}
		var kind any = "git"
		if p.ForkedFromID != nil { // as GitLab
			kind = nil
		}
		return c.OK(merge(m, M{"import_type": kind, "import_status": importStatus(p), "import_error": i.Error, "total": i.Total, "done": min(done, i.Total), "started_at": httpx.Time(&i.StartedAt), "finished_at": httpx.Time(i.FinishedAt)}))
	}))
	s.Add("GET", "/projects", "Projects", "List the visible projects", listParams, "Project[]", func(c *C) error { return s.listProjects(c, &core.Where{}) })
	s.Add("GET", "/users/:id/projects", "Projects", "The projects of a user", listParams, "Project[]", func(c *C) error {
		ref := c.Param("id")
		u, err := s.UserByUsername(c.R.Context(), ref)
		if u == nil && err == nil {
			u, err = s.userParam(c)
		}
		if err != nil {
			return err
		}
		w := &core.Where{}
		w.Add("n.type <> 'Group' AND n.owner_id = ?", u.ID)
		return s.listProjects(c, w)
	})
	s.Add("POST", "/projects", "Projects", "Create a project", "name string Name (or path)\npath string Path (or name)\nnamespace_id integer Group or user's namespace\ninitialize_with_readme boolean Create a README\nimport_url string Repository to copy, in the background: nobody can change the one of the project until import_status is finished or failed\nrepository_type git|scion Type of the repository (default: git)\nscion_storage object Where a scion repository is kept, with the fields of PUT /projects/:id/scion_storage. Only an owner of the group can choose it (default: as its groups)\nskills boolean Write the skills of the groups in the repository (default: when it starts with a README)\n"+projectParams, "Project", s.signedIn(func(c *C, u *core.User) error {
		n, err := s.namespaceFor(c, u, c.P.Str("namespace_id"))
		if err != nil {
			return err
		}
		if c.P.Str("name") == "" && c.P.Str("path") == "" {
			return httpx.Missing("name, path")
		}
		url := c.P.Str("import_url")
		if url != "" {
			if err := checkRemote(url); err != nil {
				return err
			}
		}
		kind := c.P.Str("repository_type")
		if kind != "" && kind != core.GitRepository && kind != core.ScionRepository {
			return httpx.Invalid("repository_type: git or scion")
		}
		var storage func(context.Context, int64) error
		if in := c.P.Map("scion_storage"); in != nil {
			if kind != core.ScionRepository {
				return httpx.Invalid("scion_storage: only for a scion repository")
			}
			if storage, err = s.firstStorage(c.R.Context(), u, n, in); err != nil {
				return err
			}
			if newBucket(in) {
				untilTheEnd(c)
			}
		}
		picture, err := avatarOf(c)
		if err != nil {
			return err
		}
		p, err := s.CreateProject(c.R.Context(), u, core.NewProject{Scion: kind == core.ScionRepository, ScionStorage: storage, Name: c.P.Str("name"), Path: c.P.Str("path"), Description: c.P.Str("description"), Namespace: n, Visibility: core.VisibilityLevel(c.P.Str("visibility"), core.Private),
			DefaultBranch: c.P.Str("default_branch"), Readme: c.P.Bool("initialize_with_readme", false), ImportURL: url, Skills: url != "" && c.P.Bool("skills", false), CIConfigPath: c.P.Str("ci_config_path")})
		if err != nil {
			return asHTTP(err)
		}
		pr, err := s.load(c, fmt.Sprint(p.ID))
		if err != nil {
			return err
		}
		if err := s.updateProject(c, pr, true); err != nil {
			return err
		}
		if err := s.saveAvatar(c.R.Context(), "project", p.ID, picture); err != nil {
			return err
		}
		if pr, err = s.load(c, fmt.Sprint(p.ID)); err != nil {
			return err
		}
		s.Notify(fmt.Sprintf(":package: project created, id = %d, user = %s", p.ID, u.Username))
		refused := ""
		if url == "" {
			refused = s.firstSkills(c, pr)
		}
		view := s.projectDetail(c.R.Context(), pr)
		if refused != "" {
			view["skills_error"] = refused
		}
		return c.Created(view)
	}))
	s.Add("GET", "/projects/:id", "Projects", "A project, by id or by path (group%2Fproject)", "license boolean With the license, read from the LICENSE file", "Project", s.project(ReadProject, func(c *C, p *Project) error {
		m := s.projectDetail(c.R.Context(), p)
		shared, err := s.sharedWith(c.R.Context(), "project_group_links", "project_id", "group_id", p.ID)
		m["shared_with_groups"] = shared
		if err != nil {
			return err
		}
		if c.P.Bool("license", false) {
			s.withLicense(c.R.Context(), p, m)
		}
		return c.OK(m)
	}))
	s.Add("PUT", "/projects/:id", "Projects", "Change a project", "name string Name\npath string Path\n"+projectParams, "Project", s.project(Maintain, func(c *C, p *Project) error {
		a, err := avatarOf(c)
		if err != nil {
			return err
		}
		if err := s.updateProject(c, p, false); err != nil {
			return err
		}
		if err := s.saveAvatar(c.R.Context(), "project", p.ID, a); err != nil {
			return err
		}
		p, err = s.load(c, fmt.Sprint(p.ID))
		if err != nil {
			return err
		}
		return c.OK(s.projectDetail(c.R.Context(), p))
	}))
	s.Add("GET", "/projects/:id/avatar", "Projects", "Download the picture of a project", "", "File", s.project(ReadProject, func(c *C, p *Project) error {
		return s.sendAvatar(c, "project", p.ID, p.Avatar)
	}))
	s.Add("DELETE", "/projects/:id", "Projects", "Delete a project: its files are removed in the background", "", "Message", s.project(Own, func(c *C, p *Project) error {
		if _, err := s.Pool.Exec(c.R.Context(), `UPDATE projects SET pending_delete = true WHERE id = $1`, p.ID); err != nil {
			return err
		}
		s.LaterDelete(c.R.Context(), "project_delete", core.Task{Project: p.ID})
		s.Notify(fmt.Sprintf(":wastebasket: project deleted, id = %d, user = %s", p.ID, p.User.Username))
		return c.JSON(202, M{"message": "202 Accepted"})
	}))
	for action, archived := range map[string]bool{"archive": true, "unarchive": false} {
		s.Add("POST", "/projects/:id/"+action, "Projects", strings.ToUpper(action[:1])+action[1:]+" a project", "", "Project", s.project(Own, func(c *C, p *Project) error {
			if _, err := s.Pool.Exec(c.R.Context(), `UPDATE projects SET archived = $2, updated_at = now() WHERE id = $1`, p.ID, archived); err != nil {
				return err
			}
			p, err := s.load(c, fmt.Sprint(p.ID))
			if err != nil {
				return err
			}
			return c.Created(s.projectDetail(c.R.Context(), p))
		}))
	}
	s.Add("POST", "/projects/:id/fork", "Projects", "Fork a project. Its repository is copied in the background: nobody can change it until import_status is finished or failed", "name string Name\npath string Path\nnamespace_id integer Destination, by id\nnamespace_path string Destination, by path\nvisibility public|internal|private Visibility", "Project", s.project(ReadCode, func(c *C, p *Project) error {
		ref := c.P.Str("namespace_id")
		for _, k := range []string{"namespace_path", "namespace"} {
			if ref == "" {
				ref = c.P.Str(k)
			}
		}
		n, err := s.namespaceFor(c, p.User, ref)
		if err != nil {
			return err
		}
		pick := func(a, b string) string {
			if a != "" {
				return a
			}
			return b
		}
		vis := min(core.VisibilityLevel(c.P.Str("visibility"), p.VisibilityLevel), p.VisibilityLevel)
		if n.Type == "Group" {
			vis = min(vis, n.VisibilityLevel)
		}
		f, err := s.CreateProject(c.R.Context(), p.User, core.NewProject{Name: pick(c.P.Str("name"), p.Name), Path: pick(c.P.Str("path"), p.Path), Description: core.Deref(p.Description), Namespace: n, Visibility: vis, ForkedFrom: p.Project, CIConfigPath: core.Deref(p.CiConfigPath)})
		if err == core.ErrTaken {
			return httpx.Conflict("Path has already been taken")
		}
		if err != nil {
			return asHTTP(err)
		}
		pr, err := s.load(c, fmt.Sprint(f.ID))
		if err != nil {
			return err
		}
		return c.Created(s.projectDetail(c.R.Context(), pr))
	}))
	s.Add("GET", "/projects/:id/forks", "Projects", "The forks of a project", listParams, "Project[]", s.project(ReadProject, func(c *C, p *Project) error {
		w := &core.Where{}
		w.Add("p.id IN (SELECT project_id FROM fork_network_members WHERE forked_from_project_id = ?)", p.ID)
		return s.listProjects(c, w)
	}))
	star := func(on bool) func(c *C, p *Project) error {
		return func(c *C, p *Project) error {
			sql := `DELETE FROM users_star_projects WHERE project_id = $1 AND user_id = $2`
			if on {
				sql = `INSERT INTO users_star_projects (project_id, user_id, created_at, updated_at) SELECT $1::bigint, $2::bigint, now(), now() WHERE NOT EXISTS (SELECT 1 FROM users_star_projects WHERE project_id = $1 AND user_id = $2)`
			}
			tag, err := s.Pool.Exec(c.R.Context(), sql, p.ID, p.User.ID)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				c.W.WriteHeader(304)
				return nil
			}
			if err := s.Pool.QueryRow(c.R.Context(), `UPDATE projects SET star_count = (SELECT count(*) FROM users_star_projects WHERE project_id = $1) WHERE id = $1 RETURNING star_count`, p.ID).Scan(&p.StarCount); err != nil {
				return err
			}
			return c.Created(s.projectDetail(c.R.Context(), p))
		}
	}
	s.Add("POST", "/projects/:id/star", "Projects", "Star a project", "", "Project", s.project(ReadProject, star(true)))
	s.Add("POST", "/projects/:id/unstar", "Projects", "Remove a star", "", "Project", s.project(ReadProject, star(false)))
	s.Add("PUT", "/projects/:id/transfer", "Projects", "Move a project to another namespace", "namespace* string Destination, by id or path", "Project", s.project(Own, func(c *C, p *Project) error {
		ref, err := need(c, "namespace")
		if err != nil {
			return err
		}
		n, err := s.namespaceFor(c, p.User, ref)
		if err != nil {
			return err
		}
		if n.ID == p.NamespaceID {
			return httpx.Invalid("Transfer failed: the project is already in this namespace")
		}
		if n.Type == "Group" && p.VisibilityLevel > n.VisibilityLevel {
			return httpx.Invalid("Transfer failed: the destination has a more restrictive visibility")
		}
		ctx := c.R.Context()
		oldDir := s.Repo(p.Project).Dir
		err = s.Tx(ctx, func(tx pgx.Tx) error {
			if err := s.RenameNamespace(ctx, tx, p.FullPath, n.FullPath+"/"+p.Path, p.FullName, n.FullName+" / "+p.Name); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE projects SET namespace_id = $2, updated_at = now() WHERE id = $1`, p.ID, n.ID); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `UPDATE namespaces SET parent_id = $2, traversal_ids = $3::bigint[] || id::bigint WHERE id = $1`, p.ProjectNamespaceID, n.ID, n.TraversalIDs)
			return err
		})
		if err != nil {
			return asHTTP(err)
		}
		if p, err = s.load(c, fmt.Sprint(p.ID)); err != nil {
			return err
		}
		if err := s.moveLegacyRepo(oldDir, p.Project); err != nil {
			return err
		}
		return c.OK(s.projectDetail(ctx, p))
	}))
	s.Add("GET", "/projects/:id/languages", "Projects", "The languages of a project, in percent", "", "object", s.project(ReadCode, func(c *C, p *Project) error {
		out := M{}
		for _, l := range s.languages(c.R.Context(), p.Project) {
			out[l.Name] = l.Share
		}
		return c.OK(out)
	}))
	s.Add("GET", "/projects/:id/users", "Projects", "The members of a project, as users", "search string Name or username", "User[]", s.project(ReadProject, func(c *C, p *Project) error {
		w := &core.Where{}
		w.Add(`u.id IN (SELECT user_id FROM members WHERE requested_at IS NULL AND ((source_type = 'Project' AND source_id = ?) OR (source_type = 'Namespace' AND source_id = ANY(?)))) OR u.id = ?`, p.ID, p.TraversalIDs, core.Deref(p.NamespaceOwnerID))
		if v := c.P.Str("search"); v != "" {
			w.Add("u.name ILIKE ? OR u.username ILIKE ?", core.Like(v), core.Like(v))
		}
		list, err := s.FindUsers(c.R.Context(), w, "ORDER BY u.id")
		if err != nil {
			return err
		}
		return httpx.Slice(c, views(list, func(u core.User) M { return s.UserView(&u) }))
	}))
}

// updateProject applies the parameters which were given.
func (s *API) updateProject(c *C, p *Project, created bool) error {
	ctx := c.R.Context()
	name, path := p.Name, p.Path
	if !created {
		if v := strings.TrimSpace(c.P.Str("name")); v != "" {
			name = v
		}
		if v := strings.TrimSpace(c.P.Str("path")); v != "" {
			path = v
		}
	}
	if path != p.Path && p.Level < core.Owner {
		return httpx.Forbidden("only an owner can change the path")
	}
	if !core.ValidPath(path, false) {
		return httpx.Invalid(M{"path": []string{"can contain only letters, digits, '_', '-' and '.'"}})
	}
	vis := core.VisibilityLevel(c.P.Str("visibility"), p.VisibilityLevel)
	if vis != p.VisibilityLevel {
		if p.Level < core.Owner && !created {
			return httpx.Forbidden("only an owner can change the visibility")
		}
		if p.NamespaceKind == "group" {
			if g, err := s.NamespaceByRef(ctx, fmt.Sprint(p.NamespaceID)); err != nil || g == nil || vis > g.VisibilityLevel {
				if err != nil {
					return err
				}
				return httpx.Invalid(M{"visibility_level": []string{core.VisibilityName(vis) + " is not allowed in this group"}})
			}
		}
	}
	oldDir := s.Repo(p.Project).Dir
	err := s.Tx(ctx, func(tx pgx.Tx) error {
		if name != p.Name || path != p.Path {
			if err := s.RenameNamespace(ctx, tx, p.FullPath, p.NamespacePath+"/"+path, p.FullName, strings.TrimSuffix(p.FullName, p.Name)+name); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE namespaces SET name = $2, path = $3, updated_at = now() WHERE id = $1`, p.ProjectNamespaceID, name, path); err != nil {
				return err
			}
		}
		set := setter{table: "projects", key: "id", id: p.ID}
		set.add("name", name)
		set.add("path", path)
		set.add("visibility_level", vis)
		set.str(c, "description", "description")
		set.str(c, "ci_config_path", "ci_config_path")
		set.str(c, "merge_requests_template", "merge_requests_template")
		set.str(c, "issues_template", "issues_template")
		set.bool(c, "shared_runners_enabled", "shared_runners_enabled")
		set.bool(c, "public_jobs", "public_builds")
		set.bool(c, "public_builds", "public_builds")
		set.bool(c, "lfs_enabled", "lfs_enabled")
		set.bool(c, "request_access_enabled", "request_access_enabled")
		set.bool(c, "only_allow_merge_if_pipeline_succeeds", "only_allow_merge_if_pipeline_succeeds")
		set.bool(c, "only_allow_merge_if_all_discussions_are_resolved", "only_allow_merge_if_all_discussions_are_resolved")
		set.bool(c, "remove_source_branch_after_merge", "remove_source_branch_after_merge")
		if v := c.P.Int("build_timeout", 0); v >= 600 {
			set.add("build_timeout", v)
		}
		if v := c.P.Str("build_git_strategy"); v != "" {
			set.add("build_allow_git_fetch", v == "fetch")
		}
		if v := c.P.Str("auto_cancel_pending_pipelines"); v != "" {
			set.add("auto_cancel_pending_pipelines", map[bool]int{true: 1, false: 0}[v == "enabled"])
		}
		if v := c.P.Str("merge_method"); v != "" {
			set.add("merge_requests_ff_only_enabled", v == "ff")
			set.add("merge_requests_rebase_enabled", v == "rebase_merge")
		}
		set.add("updated_at", core.Now())
		if err := set.run(ctx, tx); err != nil {
			return err
		}
		f := setter{table: "project_features", key: "project_id", id: p.ID}
		for param, col := range map[string]string{"issues": "issues", "merge_requests": "merge_requests", "wiki": "wiki", "builds": "builds", "snippets": "snippets", "repository": "repository", "releases": "releases", "environments": "environments", "pages": "pages"} {
			if v := c.P.Str(param + "_access_level"); v != "" {
				f.add(col+"_access_level", map[string]int{"disabled": 0, "private": 10, "enabled": 20, "public": 30}[v])
			} else if old := map[string]string{"builds": "jobs"}[param]; c.P.Has(param+"_enabled") || old != "" && c.P.Has(old+"_enabled") {
				key := param + "_enabled"
				if !c.P.Has(key) {
					key = old + "_enabled"
				}
				f.add(col+"_access_level", map[bool]int{true: 20, false: 0}[c.P.Bool(key, true)])
			}
		}
		if err := f.run(ctx, tx); err != nil {
			return err
		}
		cs := setter{table: "project_ci_cd_settings", key: "project_id", id: p.ID}
		cs.bool(c, "group_runners_enabled", "group_runners_enabled")
		cs.bool(c, "keep_latest_artifact", "keep_latest_artifact")
		cs.bool(c, "ci_push_repository_for_job_token_allowed", "push_repository_for_job_token_allowed")
		if c.P.Has("ci_default_git_depth") {
			cs.add("default_git_depth", c.P.Int("ci_default_git_depth", 20))
		}
		if err := cs.run(ctx, tx); err != nil {
			return err
		}
		ps := setter{table: "project_settings", key: "project_id", id: p.ID}
		ps.str(c, "merge_commit_template", "merge_commit_template")
		ps.str(c, "squash_commit_template", "squash_commit_template")
		if v, ok := map[string]int{"never": 0, "always": 1, "default_on": 2, "default_off": 3}[c.P.Str("squash_option")]; ok {
			ps.add("squash_option", v)
		}
		if err := ps.run(ctx, tx); err != nil {
			return err
		}
		if c.P.Has("auto_devops_enabled") || c.P.Has("auto_devops_deploy_strategy") {
			strategy := map[string]int{"continuous": 0, "manual": 1, "timed_incremental": 2}[c.P.Str("auto_devops_deploy_strategy")]
			enabled := c.P.Bool("auto_devops_enabled", core.Deref(p.AutoDevops))
			if _, err := tx.Exec(ctx, `INSERT INTO project_auto_devops (project_id, enabled, deploy_strategy, created_at, updated_at) VALUES ($1, $2, $3, now(), now())
				ON CONFLICT (project_id) DO UPDATE SET enabled = excluded.enabled, deploy_strategy = excluded.deploy_strategy, updated_at = now()`, p.ID, enabled, strategy); err != nil {
				return err
			}
		}
		for _, k := range []string{"topics", "tag_list"} {
			if c.P.Has(k) {
				if err := setTopics(ctx, tx, p.ID, c.P.List(k)); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		if err == core.ErrTaken || db.UniqueViolation(err) {
			return httpx.Invalid(M{"path": []string{"has already been taken"}})
		}
		return err
	}
	if v := c.P.Str("default_branch"); v != "" && !created {
		repo := s.Repo(p.Project)
		if repo.Ref(ctx, "refs/heads/"+v) == "" {
			return httpx.Invalid(M{"base": []string{"Could not change HEAD: branch '" + v + "' does not exist"}})
		}
		if p.Scion && !scion.ValidRef(v) {
			return httpx.Invalid(M{"base": []string{"Could not change HEAD: a branch of a scion project has lowercase letters, digits, '.', '_', '-' and '/' only"}})
		}
		if err := s.Writable(ctx, p.ID); err != nil {
			return asHTTP(err)
		}
		if err := repo.SetDefaultBranch(ctx, v); err != nil {
			return err
		}
	}
	if path != p.Path {
		n, err := s.ProjectByID(ctx, p.ID)
		if err != nil {
			return err
		}
		return s.moveLegacyRepo(oldDir, n)
	}
	return nil
}

func setTopics(ctx context.Context, tx pgx.Tx, projectID int64, names []string) error {
	if _, err := tx.Exec(ctx, `DELETE FROM project_topics WHERE project_id = $1`, projectID); err != nil {
		return err
	}
	for _, n := range names {
		id, err := core.One[int64](ctx, tx, `SELECT id FROM topics WHERE lower(name) = lower($1) AND organization_id = 1`, n)
		if err == nil && id == 0 {
			id, err = core.One[int64](ctx, tx, `INSERT INTO topics (name, title, organization_id, created_at, updated_at) VALUES ($1, $1, 1, now(), now()) RETURNING id`, n)
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO project_topics (project_id, topic_id, created_at, updated_at) VALUES ($1, $2, now(), now()) ON CONFLICT DO NOTHING`, projectID, id); err != nil {
			return err
		}
	}
	return nil
}

// setter builds an UPDATE with the columns which change.
type setter struct {
	table, key string
	id         int64
	cols       []string
	args       []any
}

func (s *setter) add(col string, v any) {
	s.args = append(s.args, v)
	s.cols = append(s.cols, fmt.Sprintf("%s = $%d", col, len(s.args)+1))
}

func (s *setter) str(c *C, param, col string) {
	if c.P.Has(param) {
		s.add(col, c.P.Str(param))
	}
}

func (s *setter) bool(c *C, param, col string) {
	if c.P.Has(param) && c.P.Str(param) != "" {
		s.add(col, c.P.Bool(param, false))
	}
}

func (s *setter) date(c *C, param, col string) {
	if c.P.Has(param) {
		s.add(col, httpx.ParseTime(c.P.Str(param)))
	}
}

func (s *setter) run(ctx context.Context, q db.Q) error {
	if len(s.cols) == 0 {
		return nil
	}
	_, err := q.Exec(ctx, "UPDATE "+s.table+" SET "+strings.Join(s.cols, ", ")+" WHERE "+s.key+" = $1", append([]any{s.id}, s.args...)...)
	return err
}
