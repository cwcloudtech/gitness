package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"gitness-api/internal/core"
	"gitness-api/internal/crypt"
	"gitness-api/internal/db"
	"gitness-api/internal/gitx"
	"gitness-api/internal/httpx"
	"gitness-api/internal/skills"
)

// The skills of a project are files of its repository, where every agent finds them. Those of a
// group are in the database: they are written in the repositories of its new projects.

const (
	maxGroupSkill = 200 << 10
	skillsTimeout = 50 * time.Second
	skillsMessage = "Update the skills of the AI agents"
)

type groupSkill struct {
	ID, GroupID                int64
	Name, Description, Content string
	FullPath                   string
	UpdatedAt                  time.Time
}

func (v groupSkill) view() M {
	return M{"name": v.Name, "description": v.Description, "group": v.FullPath, "updated_at": httpx.Time(&v.UpdatedAt)}
}

// groupSkills are the skills of some groups, given from the top one: the nearest wins.
func (s *API) groupSkills(ctx context.Context, groups []int64) ([]groupSkill, error) {
	list, err := core.Rows[groupSkill](ctx, s.Pool, `SELECT DISTINCT ON (s.name) s.id, s.group_id, s.name, s.description, s.content, r.path AS full_path, s.updated_at
		FROM gitness_skills s JOIN routes r ON r.source_type = 'Namespace' AND r.source_id = s.group_id
		WHERE s.group_id = ANY($1) ORDER BY s.name, array_position($1, s.group_id) DESC`, groups)
	return list, err
}

// groupConfig is the configuration of the nearest group which has one.
func (s *API) groupConfig(ctx context.Context, groups []int64) (text, from string, err error) {
	type row struct{ Content, FullPath string }
	r, err := core.Row[row](ctx, s.Pool, `SELECT c.content, r.path AS full_path FROM gitness_skill_configs c JOIN routes r ON r.source_type = 'Namespace' AND r.source_id = c.group_id
		WHERE c.group_id = ANY($1) ORDER BY array_position($1, c.group_id) DESC LIMIT 1`, groups)
	if err != nil || r == nil {
		return "", "", err
	}
	return r.Content, r.FullPath, nil
}

// skillErr answers the refusals of the skills.
func skillErr(err error) error {
	var refusal skills.Error
	if errors.As(err, &refusal) {
		return httpx.Invalid(string(refusal))
	}
	return err
}

// fetchSkills reads the skills which a configuration names, with the rights of the caller for
// the projects of this instance, and those of the groups.
func (s *API) fetchSkills(c *C, p *Project, cfg *skills.Config) (list, groups []skills.Found, err error) {
	ctx, cancel := context.WithTimeout(c.R.Context(), skillsTimeout)
	defer cancel()
	for _, r := range cfg.Repos {
		if r.Local() || len(r.Skills) == 0 {
			continue
		}
		var found []skills.Found
		if ref, here := strings.CutPrefix(r.Repo, strings.TrimRight(s.Cfg.ExternalURL, "/")+"/"); here {
			from, err := s.load(c, strings.TrimSuffix(strings.Trim(ref, "/"), ".git"))
			if err != nil || !from.Can(ReadCode) {
				return nil, nil, skills.Error(r.Repo + ": this project doesn't exist, or you can't read its code")
			}
			sha, err := s.Repo(from.Project).Resolve(ctx, r.Revision)
			if err != nil {
				return nil, nil, skills.Error(r.String() + ": this revision doesn't exist")
			}
			found, err = cfg.FromRepo(ctx, r, s.Repo(from.Project), sha)
			if err != nil {
				return nil, nil, err
			}
		} else if found, err = cfg.FromGit(ctx, r, s.Cfg.AIAllowPrivate); err != nil {
			return nil, nil, err
		}
		list = append(list, found...)
	}
	for _, d := range cfg.Discovery {
		found, err := cfg.FromDiscovery(ctx, d, s.Cfg.AIAllowPrivate)
		if err != nil {
			return nil, nil, err
		}
		list = append(list, found...)
	}
	own, err := s.groupSkills(ctx, p.TraversalIDs)
	if err != nil {
		return nil, nil, err
	}
	for _, g := range own {
		k, err := skills.New([]skills.File{{Path: skills.Main, Content: skills.Render(g.Name, g.Description, g.Content, "")}})
		if err != nil {
			return nil, nil, err
		}
		groups = append(groups, skills.Found{Skill: k, Source: "group " + g.FullPath, Dirs: cfg.Dirs()})
	}
	return list, groups, nil
}

// changeSkills opens the skills of a branch, changes them and makes a commit. It gives "" when
// nothing changes. A new branch starts from the default one.
func (s *API) changeSkills(c *C, p *Project, branch, message string, change func(w *skills.Workspace) error) (*skills.Workspace, string, error) {
	ctx, repo := c.R.Context(), s.Repo(p.Project)
	head := repo.DefaultBranch(ctx)
	if branch == "" {
		branch = head
	}
	if !repo.ValidRefName(ctx, branch) {
		return nil, "", httpx.Invalid("Invalid branch name")
	}
	old := repo.Ref(ctx, "refs/heads/"+branch)
	parent := old
	if old == "" {
		old, parent = gitx.ZeroSHA, repo.Ref(ctx, "refs/heads/"+head)
	}
	w, err := skills.Open(ctx, repo, parent)
	if err != nil {
		return nil, "", skillErr(err)
	}
	if err := change(w); err != nil {
		return nil, "", skillErr(err)
	}
	sha, err := w.Commit(ctx, message, signature(p.User))
	if errors.Is(err, gitx.ErrEmpty) {
		return w, "", nil
	}
	if err != nil {
		return nil, "", skillErr(err)
	}
	return w, sha, s.updateRef(c, p, "refs/heads/"+branch, old, sha)
}

// installSkills writes the skills of the configuration and of the groups in the repository. A
// nil config leaves the one of the repository.
func (s *API) installSkills(c *C, p *Project, branch, message string, config *string) ([]skills.Change, string, error) {
	var changes []skills.Change
	_, sha, err := s.changeSkills(c, p, branch, message, func(w *skills.Workspace) error {
		if config != nil {
			if err := w.Configure(c.R.Context(), *config); err != nil {
				return err
			}
		}
		list, groups, err := s.fetchSkills(c, p, w.Config)
		if err != nil {
			return err
		}
		changes, err = w.Install(list, groups)
		return err
	})
	return changes, sha, err
}

// firstSkills gives a new project the skills of its groups. A source which doesn't answer never
// prevents a project from being created: the reason is given, and the configuration is there to try again.
func (s *API) firstSkills(c *C, p *Project) string {
	if !c.P.Bool("skills", !s.Repo(p.Project).IsEmpty(c.R.Context()) && c.P.Bool("initialize_with_readme", false)) {
		return ""
	}
	return s.addSkills(c, p)
}

// importedSkills is firstSkills at the end of an import: nobody waits for the answer.
func (s *API) importedSkills(ctx context.Context, project int64, u *core.User) string {
	c := &C{P: httpx.Params{}, CID: strings.ToLower(crypt.RandomToken("", 16)), Auth: &core.Auth{User: u}}
	r, err := http.NewRequestWithContext(core.WithTrail(ctx, &core.Trail{}), http.MethodPost, "/import", nil)
	var p *Project
	if err == nil {
		c.R = r
		p, err = s.load(c, fmt.Sprint(project))
	}
	if err != nil {
		slog.Error("the skills of an imported project aren't written", "cid", c.CID, "project", project, "error", err)
		return "The skills can't be installed, cid = " + c.CID
	}
	return s.addSkills(c, p)
}

func (s *API) addSkills(c *C, p *Project) string {
	ctx := c.R.Context()
	failed := func(err error) string {
		var refusal *httpx.Error
		if errors.As(err, &refusal) {
			if m, ok := refusal.Body.(M); ok {
				if text, ok := m["message"].(string); ok {
					return text
				}
			}
		}
		slog.Error("the skills of a new project aren't written", "cid", c.CID, "project", p.FullPath, "error", err)
		return "The skills can't be installed, cid = " + c.CID
	}
	text, _, err := s.groupConfig(ctx, p.TraversalIDs)
	if err != nil {
		return failed(err)
	}
	config := &text
	if text == "" {
		config = nil // an imported repository may have its own
		list, err := s.groupSkills(ctx, p.TraversalIDs)
		if err != nil {
			return failed(err)
		}
		if len(list) == 0 {
			return ""
		}
	}
	const message = "Add the skills of the AI agents"
	if _, _, err = s.installSkills(c, p, "", message, config); err == nil {
		return ""
	}
	why := failed(err)
	if config != nil {
		if _, _, err := s.changeSkills(c, p, "", message, func(w *skills.Workspace) error { return w.Configure(ctx, text) }); err != nil {
			_ = failed(err)
		}
	}
	return why
}

func orNil(text string) any {
	if text == "" {
		return nil
	}
	return text
}

func skillView(k skills.Local) M {
	m := M{"name": k.Name, "description": k.Description, "path": k.Path + "/" + skills.Main, "source": nil, "revision": nil, "error": nil}
	if k.From != nil {
		m["source"], m["revision"] = k.From.Source, k.From.Revision
	}
	if k.Broken != "" {
		m["error"] = k.Broken
	}
	return m
}

const skillFields = "description* string When the agents should use it, 1024 characters at most\ncontent* string Text, in Markdown. A whole SKILL.md is accepted: its head then gives the name and the description\n"

// readSkill reads the parameters of a skill over its last version.
func readSkill(c *C, name, description, content string) (string, string, string, error) {
	if c.P.Has("content") {
		m, body, ok, err := skills.Split(c.P.Str("content"))
		if err != nil {
			return "", "", "", skillErr(err)
		}
		if content = strings.TrimSpace(body); ok {
			if m.Name != "" {
				name = m.Name
			}
			if m.Description != "" {
				description = m.Description
			}
		}
	}
	if v := c.P.Str("name"); v != "" {
		name = v
	}
	if v := c.P.Str("description"); v != "" {
		description = v
	}
	switch {
	case name == "":
		return "", "", "", httpx.Missing("name")
	case strings.TrimSpace(description) == "":
		return "", "", "", httpx.Missing("description")
	case content == "":
		return "", "", "", httpx.Missing("content")
	}
	for _, err := range []error{skills.CheckName(name), skills.CheckDescription(description), skills.CheckText(description), skills.CheckText(content)} {
		if err != nil {
			return "", "", "", skillErr(err)
		}
	}
	return name, strings.TrimSpace(description), content, nil
}

// SkillRoutes adds the skills of the AI agents.
func (s *API) SkillRoutes() {
	s.projectSkillRoutes()
	s.groupSkillRoutes()
}

func (s *API) projectSkillRoutes() {
	const tag = "Skills"
	const where = "branch string Branch of the commit, the default one without it. A new one starts from the default one\ncommit_message string Message of the commit\n"
	open := func(c *C, p *Project) (*skills.Workspace, error) {
		ctx, repo := c.R.Context(), s.Repo(p.Project)
		sha := ""
		if !repo.IsEmpty(ctx) {
			var err error
			if sha, err = repo.Resolve(ctx, s.ref(c, p, "ref")); err != nil {
				return nil, httpx.NotFound("Ref")
			}
		}
		w, err := skills.Open(ctx, repo, sha)
		return w, skillErr(err)
	}
	const ref = "ref string Branch, tag or commit, the default branch without it"
	s.Add("GET", "/v1/projects/:id/skills", tag, "The skills which the repository gives to the AI agents: its own and the installed ones", ref, "Skill[]", s.project(ReadCode, func(c *C, p *Project) error {
		w, err := open(c, p)
		if err != nil {
			return err
		}
		return httpx.Slice(c, views(w.Skills, skillView))
	}))
	one := func(c *C, w *skills.Workspace, name string) (M, error) {
		k, text, err := w.Find(c.R.Context(), name)
		if err != nil {
			return nil, skillErr(err)
		}
		if k == nil {
			return nil, httpx.NotFound("Skill")
		}
		_, body, _, _ := skills.Split(text) // Broken tells what is wrong
		return merge(skillView(*k), M{"content": body}), nil
	}
	s.Add("GET", "/v1/projects/:id/skills/:name", tag, "A skill of the repository, with its text", ref, "SkillText", s.project(ReadCode, func(c *C, p *Project) error {
		w, err := open(c, p)
		if err != nil {
			return err
		}
		m, err := one(c, w, c.Param("name"))
		if err != nil {
			return err
		}
		return c.OK(m)
	}))
	message := func(c *C, standard string) string {
		if m := strings.TrimSpace(c.P.Str("commit_message")); m != "" {
			return m
		}
		return standard
	}
	save := func(create bool) httpx.Handler {
		return s.project(Develop, func(c *C, p *Project) error {
			old, name := c.Param("name"), ""
			if create {
				old = ""
			}
			ctx := c.R.Context()
			verb := map[bool]string{true: "Add", false: "Update"}[create]
			known, _ := c.P["name"].(string)
			if known == "" {
				known = old
			}
			w, sha, err := s.changeSkills(c, p, c.P.Str("branch"), message(c, strings.TrimSpace(verb+" the skill "+known)), func(w *skills.Workspace) error {
				k, text, err := w.Find(ctx, old)
				if err != nil {
					return err
				}
				description, body := "", ""
				if k != nil {
					_, body, _, _ = skills.Split(text)
					description = k.Description
				} else if !create {
					return httpx.NotFound("Skill")
				}
				if name, description, body, err = readSkill(c, old, description, body); err != nil {
					return err
				}
				return w.Save(ctx, old, name, description, body)
			})
			if err != nil {
				return err
			}
			i := slices.IndexFunc(w.Skills, func(k skills.Local) bool { return k.Name == name })
			return c.JSON(map[bool]int{true: 201, false: 200}[create], merge(skillView(w.Skills[i]), M{"commit_id": orNil(sha)}))
		})
	}
	s.Add("POST", "/v1/projects/:id/skills", tag, "Write a skill in the repository, and the links to it in AGENTS.md, CLAUDE.md and the other files which the AI agents read", "name* string Name: lowercase letters, digits and hyphens\n"+skillFields+where, "SkillCommit", save(true))
	s.Add("PUT", "/v1/projects/:id/skills/:name", tag, "Change a skill of the repository. An installed one becomes the project's own", "name string New name\n"+strings.ReplaceAll(skillFields, "* ", " ")+where, "SkillCommit", save(false))
	s.Add("DELETE", "/v1/projects/:id/skills/:name", tag, "Delete a skill of the repository, and the links to it", where, "", s.project(Develop, func(c *C, p *Project) error {
		name := c.Param("name")
		if _, _, err := s.changeSkills(c, p, c.P.Str("branch"), message(c, "Delete the skill "+name), func(w *skills.Workspace) error {
			if !w.Remove(name) {
				return httpx.NotFound("Skill")
			}
			return nil
		}); err != nil {
			return err
		}
		return c.NoContent()
	}))
	s.Add("GET", "/v1/projects/:id/skills-config", tag, "The pollen.yaml of the repository, which tells where the installed skills come from", ref, "SkillConfig", s.project(ReadCode, func(c *C, p *Project) error {
		ctx, repo := c.R.Context(), s.Repo(p.Project)
		groups, err := s.groupSkills(ctx, p.TraversalIDs)
		if err != nil {
			return err
		}
		out := M{"path": nil, "content": "", "group_skills": len(groups)}
		if repo.IsEmpty(ctx) {
			return c.OK(out)
		}
		sha, err := repo.Resolve(ctx, s.ref(c, p, "ref"))
		if err != nil {
			return httpx.NotFound("Ref")
		}
		for _, name := range skills.ConfigPaths { // even an invalid one, to correct it
			raw, err := repo.ReadFile(ctx, sha, name, skills.MaxConfig)
			if err == nil {
				out["path"], out["content"] = name, string(raw)
				break
			}
		}
		return c.OK(out)
	}))
	s.Add("POST", "/v1/projects/:id/skills-sync", tag, "Install the skills which pollen.yaml and the groups of the project name, at their present version. The project's own aren't touched",
		"config string New text of pollen.yaml, in the version 2 of its format\n"+where, "SkillSync", s.project(Develop, func(c *C, p *Project) error {
			changes, sha, err := s.installSkills(c, p, c.P.Str("branch"), message(c, skillsMessage), c.P.StrPtr("config"))
			if err != nil {
				return err
			}
			return c.OK(M{"commit_id": orNil(sha), "skills": changes})
		}))
}

func (s *API) groupSkillRoutes() {
	const tag = "Skills"
	s.Add("GET", "/v1/groups/:id/skills", tag, "The skills which the group gives to its new projects, with those of the groups above", "", "GroupSkill[]", s.group(0, func(c *C, g *Group) error {
		list, err := s.groupSkills(c.R.Context(), g.TraversalIDs)
		if err != nil {
			return err
		}
		return httpx.Slice(c, views(list, groupSkill.view))
	}))
	s.Add("GET", "/v1/groups/:id/skills/:name", tag, "A skill of the group or of one above, with its text", "", "GroupSkillText", s.group(0, func(c *C, g *Group) error {
		list, err := s.groupSkills(c.R.Context(), g.TraversalIDs)
		if err != nil {
			return err
		}
		for _, k := range list {
			if k.Name == c.Param("name") {
				return c.OK(merge(k.view(), M{"content": k.Content}))
			}
		}
		return httpx.NotFound("Skill")
	}))
	save := func(create bool) httpx.Handler {
		return s.group(core.Maintainer, func(c *C, g *Group) error {
			ctx, old := c.R.Context(), groupSkill{}
			if !create {
				k, err := core.Row[groupSkill](ctx, s.Pool, `SELECT id, group_id, name, description, content, '' AS full_path, updated_at FROM gitness_skills WHERE group_id = $1 AND name = $2`, g.ID, c.Param("name"))
				if err != nil {
					return err
				}
				if k == nil {
					return httpx.NotFound("Skill")
				}
				old = *k
			}
			name, description, content, err := readSkill(c, old.Name, old.Description, old.Content)
			if err != nil {
				return err
			}
			if len(content) > maxGroupSkill {
				return httpx.Invalid("the text of a skill of a group has 200 KiB at most")
			}
			sql, args, status := `INSERT INTO gitness_skills (group_id, name, description, content, updated_by_id) VALUES ($1, $2, $3, $4, $5) RETURNING *`, []any{g.ID, name, description, content, g.User.ID}, 201
			if !create {
				sql, args, status = `UPDATE gitness_skills SET name = $2, description = $3, content = $4, updated_by_id = $5, updated_at = now() WHERE group_id = $1 AND id = $6 RETURNING *`, append(args, old.ID), 200
			}
			k, err := core.Row[groupSkill](ctx, s.Pool, `WITH k AS (`+sql+`) SELECT id, group_id, name, description, content, $`+map[bool]string{true: "6", false: "7"}[create]+`::text AS full_path, updated_at FROM k`, append(args, g.FullPath)...)
			if db.UniqueViolation(err) {
				return httpx.Invalid(M{"name": []string{"(" + name + ") has already been taken"}})
			}
			if err != nil {
				return err
			}
			if k == nil {
				return httpx.NotFound("Skill")
			}
			return c.JSON(status, merge(k.view(), M{"content": k.Content}))
		})
	}
	s.Add("POST", "/v1/groups/:id/skills", tag, "Create a skill which the new projects of the group get", "name* string Name: lowercase letters, digits and hyphens\n"+skillFields, "GroupSkillText", save(true))
	s.Add("PUT", "/v1/groups/:id/skills/:name", tag, "Change a skill of the group. The projects which have it get the change when their skills are updated", "name string New name\n"+strings.ReplaceAll(skillFields, "* ", " "), "GroupSkillText", save(false))
	s.Add("DELETE", "/v1/groups/:id/skills/:name", tag, "Delete a skill of the group", "", "", s.group(core.Maintainer, func(c *C, g *Group) error {
		return s.deleted(c, "Skill", `DELETE FROM gitness_skills WHERE group_id = $1 AND name = $2`, g.ID, c.Param("name"))
	}))
	view := func(c *C, g *Group) error {
		text, from, err := s.groupConfig(c.R.Context(), g.TraversalIDs)
		if err != nil {
			return err
		}
		return c.OK(M{"content": text, "group": orNil(from)})
	}
	s.Add("GET", "/v1/groups/:id/skills-config", tag, "The pollen.yaml which the new projects of the group start with, its own or the one of a group above", "", "GroupSkillConfig", s.group(0, view))
	s.Add("PUT", "/v1/groups/:id/skills-config", tag, "Change the pollen.yaml which the new projects of the group start with", "content* string Text, in the version 2 of the format of pollen", "GroupSkillConfig", s.group(core.Maintainer, func(c *C, g *Group) error {
		text, err := need(c, "content")
		if err != nil {
			return err
		}
		if _, err := skills.ParseConfig([]byte(text)); err != nil {
			return skillErr(err)
		}
		if _, err := s.Pool.Exec(c.R.Context(), `INSERT INTO gitness_skill_configs (group_id, content) VALUES ($1, $2) ON CONFLICT (group_id) DO UPDATE SET content = $2, updated_at = now()`, g.ID, text); err != nil {
			return err
		}
		return view(c, g)
	}))
	s.Add("DELETE", "/v1/groups/:id/skills-config", tag, "Go back to the pollen.yaml of the group above, or to none", "", "", s.group(core.Maintainer, func(c *C, g *Group) error {
		return s.deleted(c, "Configuration", `DELETE FROM gitness_skill_configs WHERE group_id = $1`, g.ID)
	}))
}
