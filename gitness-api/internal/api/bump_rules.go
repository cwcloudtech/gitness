package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"

	"gitness-api/internal/bump"
	"gitness-api/internal/core"
	"gitness-api/internal/db"
	"gitness-api/internal/gitx"
	"gitness-api/internal/httpx"
	"gitness-api/internal/scion"
	"gitness-api/internal/scionclient"
)

const (
	bumpKind     = "bump"
	bumpAttempts = 3
	bumpTimeout  = 15 * time.Minute
	maxBumpFile  = 20 << 20
	maxBumpFiles = 5000
	parentSource = 12 // the pipelines started by another one
)

// bumpRule writes the version of a project in another repository, once a pipeline is green.
type bumpRule struct {
	ID, ProjectID           int64
	Name, Branch            string
	ProtectedTag            string // followed in place of a branch
	Enabled                 bool
	VersionFile, Prefix     string
	Protocol                string // git or scion
	Git, Variable           string
	TargetBranches          []string // the default one without any
	File                    string
	Tags                    []string
	Folders                 []bump.Folder
	LastStatus, LastVersion *string
	LastCommit, LastError   *string
	LastRef                 *string
	LastSHA                 *string `db:"last_sha"`
	LastPipelineID          *int64
	LastTurn                int64
	LastAt                  *time.Time
	CreatedAt, UpdatedAt    time.Time
}

const bumpColumns = `id, project_id, name, branch, protected_tag, enabled, version_file, prefix, protocol, git, variable, target_branches, file, tags, folders, last_status, last_version, last_commit, last_error, last_ref, last_sha, last_pipeline_id, last_turn, last_at, created_at, updated_at`

// config is what a file of rules has.
func (r *bumpRule) config() M {
	return M{"name": r.Name, "enabled": r.Enabled, "branch": r.Branch, "protected_tag": r.ProtectedTag, "version_file": r.VersionFile, "prefix": r.Prefix, "protocol": r.Protocol, "git": r.Git, "variable": r.Variable, "target_branches": append([]string{}, r.TargetBranches...),
		"file": r.File, "tags": append([]string{}, r.Tags...), "folders": append([]bump.Folder{}, r.Folders...)}
}

// bumpRun is a commit whose version is written elsewhere.
type bumpRun struct {
	Ref, SHA string
	Tag      bool
	Pipeline int64 // none on a commit which has no pipeline
	Turn     int64 // a run never undoes one which has a later turn
	Manual   bool
}

// String is what the notices say of it.
func (x bumpRun) String() string {
	kind, pipeline := "branch", "none"
	if x.Tag {
		kind = "tag"
	}
	if x.Pipeline != 0 {
		pipeline = fmt.Sprintf("#%d", x.Pipeline)
	}
	return fmt.Sprintf("%s = %s, commit = %.8s, pipeline = %s", kind, x.Ref, x.SHA, pipeline)
}

func (r *bumpRule) view() M {
	v := r.config()
	merge(v, M{"id": r.ID, "last_status": r.LastStatus, "last_version": r.LastVersion, "last_commit": r.LastCommit, "last_error": r.LastError, "last_ref": r.LastRef, "last_sha": r.LastSHA, "last_pipeline_id": r.LastPipelineID,
		"last_at": httpx.Time(r.LastAt), "created_at": httpx.Time(&r.CreatedAt), "updated_at": httpx.Time(&r.UpdatedAt)})
	return v
}

// ref is the branch or the tag which the rule follows, maybe a pattern.
func (r *bumpRule) ref() (name string, tag bool) {
	if r.ProtectedTag != "" {
		return r.ProtectedTag, true
	}
	return r.Branch, false
}

// follows reports a branch or a tag which bumps. The name of a tag has to be a version.
func (r *bumpRule) follows(name string, tag bool) bool {
	pattern, wanted := r.ref()
	if tag != wanted || !core.WildcardMatch(pattern, name) {
		return false
	}
	_, version := bump.TagVersion(name)
	return !tag || version
}

// read takes the parameters over what the rule has.
func (r *bumpRule) read(p httpx.Params) error {
	for name, field := range map[string]*string{"name": &r.Name, "branch": &r.Branch, "protected_tag": &r.ProtectedTag, "version_file": &r.VersionFile, "prefix": &r.Prefix, "protocol": &r.Protocol, "git": &r.Git, "variable": &r.Variable, "file": &r.File} {
		if p.Has(name) {
			*field = strings.TrimSpace(p.Str(name))
		}
	}
	switch { // giving one takes the place of the other
	case r.Branch != "" && !p.Has("protected_tag") && p.Has("branch"):
		r.ProtectedTag = ""
	case r.ProtectedTag != "" && !p.Has("branch") && p.Has("protected_tag"):
		r.Branch = ""
	}
	r.Enabled = p.Bool("enabled", r.Enabled)
	if p.Has("tags") {
		r.Tags = p.List("tags")
	}
	if p.Has("target_branches") {
		r.TargetBranches = p.List("target_branches")
	} else if p.Has("target_branch") { // the exports of the first versions
		r.TargetBranches = nil
		if b := strings.TrimSpace(p.Str("target_branch")); b != "" {
			r.TargetBranches = []string{b}
		}
	}
	if p.Has("folders") {
		r.Folders = nil
		for _, f := range p.Maps("folders") {
			r.Folders = append(r.Folders, bump.Folder{Source: f.Str("source"), Target: f.Str("target"), Keep: f.Bool("keep", false)})
		}
	}
	return r.check()
}

func (r *bumpRule) check() (err error) {
	switch {
	case r.Name == "" || len(r.Name) > 255:
		return httpx.Invalid("name: give the rule a name")
	case r.Branch != "" && r.ProtectedTag != "":
		return httpx.Invalid("protected_tag: a rule follows a branch or a tag, not both")
	case r.Branch == "" && r.ProtectedTag == "" || len(r.Branch) > 255:
		return httpx.Invalid("branch: a branch or a protected_tag, or a pattern with *")
	case len(r.ProtectedTag) > 255:
		return httpx.Invalid("protected_tag: a tag, or a pattern with *")
	case r.ProtectedTag != "" && !strings.Contains(r.ProtectedTag, "*") && !r.follows(r.ProtectedTag, true):
		return httpx.Invalid("protected_tag: " + notVersion(r.ProtectedTag))
	case !keyRe.MatchString(r.Variable):
		return httpx.Invalid("variable: the name of the CI/CD variable which has the credentials")
	case !bump.ValidPrefix(r.Prefix):
		return httpx.Invalid("prefix: letters, digits, '.', '_', '+' and '-' only")
	}
	if r.TargetBranches, err = branchNames(r.TargetBranches); err != nil {
		return err
	}
	if r.Protocol, err = protocolOf(r.Protocol); err != nil {
		return err
	}
	if r.Git, err = bump.Address(r.Git, r.Protocol == core.ScionRepository); err != nil {
		return httpx.Invalid("git: " + err.Error())
	}
	if r.VersionFile == "" {
		r.VersionFile = "VERSION"
	}
	if r.VersionFile, err = bump.CleanPath(r.VersionFile); err != nil {
		return httpx.Invalid("version_file: " + err.Error())
	}
	tags := []string{}
	for _, t := range r.Tags {
		if !bump.ValidTag(t) {
			return httpx.Invalid("tags: " + t + " isn't the name of a key")
		}
		if !slices.Contains(tags, t) {
			tags = append(tags, t)
		}
	}
	r.Tags = tags
	folders := []bump.Folder{}
	for _, f := range r.Folders {
		if f.Source, err = bump.CleanPath(f.Source); err == nil {
			f.Target, err = bump.CleanPath(f.Target)
		}
		if err != nil {
			return httpx.Invalid("folders: " + err.Error())
		}
		folders = append(folders, f)
	}
	r.Folders = folders
	if len(tags) == 0 && len(folders) == 0 {
		return httpx.Invalid("a rule needs at least a tag or a folder")
	}
	if r.File != "" || len(tags) > 0 {
		if r.File, err = bump.CleanPath(r.File); err != nil {
			return httpx.Invalid("file: the path of the YAML file which has the tags")
		}
	}
	return nil
}

// branchNames checks the branches of the other repository.
func branchNames(list []string) ([]string, error) {
	out := []string{}
	for _, b := range list {
		if strings.HasPrefix(b, "-") || strings.ContainsAny(b, " :*?[\\^~\x00\n") {
			return nil, httpx.Invalid("target_branches: " + b + " isn't the name of a branch")
		}
		if !slices.Contains(out, b) {
			out = append(out, b)
		}
	}
	return out, nil
}

func protocolOf(name string) (string, error) {
	switch name {
	case "":
		return core.GitRepository, nil
	case core.GitRepository, core.ScionRepository:
		return name, nil
	}
	return "", httpx.Invalid("protocol: git or scion")
}

func (s *API) saveBumpRule(ctx context.Context, r *bumpRule) (*bumpRule, error) {
	folders, err := json.Marshal(r.Folders)
	if err != nil {
		return nil, err
	}
	args := []any{r.ProjectID, r.Name, r.Branch, r.Enabled, r.VersionFile, r.Prefix, r.Git, r.Variable, r.TargetBranches, r.File, r.Tags, folders, r.Protocol, r.ProtectedTag}
	sql := `INSERT INTO gitness_bump_rules (project_id, name, branch, enabled, version_file, prefix, git, variable, target_branches, target_branch, file, tags, folders, protocol, protected_tag) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9::text[], coalesce(($9::text[])[1], ''), $10, $11, $12, $13, $14) RETURNING ` + bumpColumns
	if r.ID != 0 {
		sql = `UPDATE gitness_bump_rules SET name = $2, branch = $3, enabled = $4, version_file = $5, prefix = $6, git = $7, variable = $8, target_branches = $9::text[], target_branch = coalesce(($9::text[])[1], ''), file = $10, tags = $11, folders = $12, protocol = $13, protected_tag = $14, updated_at = now() WHERE project_id = $1 AND id = $15 RETURNING ` + bumpColumns
		args = append(args, r.ID)
	}
	saved, err := core.Row[bumpRule](ctx, s.Pool, sql, args...)
	if db.UniqueViolation(err) {
		return nil, httpx.Conflict("A bump rule has this name already")
	}
	if err == nil && saved == nil {
		return nil, httpx.NotFound("Bump rule")
	}
	return saved, err
}

// BumpRoutes adds the GitOps bump rules.
func (s *API) BumpRoutes() {
	const (
		tag    = "GitOps bump rules"
		base   = "/v1/projects/:id/bump-rules"
		fields = "protocol git|scion The protocol of the repository to change, git by default\nenabled boolean Bumps, true by default\nprotected_tag string Protected tag to follow in place of a branch, * is a wildcard. Its name is the version: 1.2.3 or v1.2.3, the other tags don't bump\nversion_file string The file which has the version, VERSION by default. Not read with a protected_tag\nprefix string Written before the version: ee- makes ee-1.2.3\n" +
			"target_branches string[] The branches to change there, each one with its own commit. Optional: the default branch of the repository, such as main, without any\nfile string The YAML file which has the tags\ntags string[] The keys which get the version. image.tag is the key tag of image\n" +
			"folders object[] The folders to copy, {source, target, keep}: their files replace the ones of the other repository, except the versioned migrations of Flyway (V1__name.sql), which are only added. With keep, no file is ever replaced"
		git = "Address of the repository to change, over HTTPS, or of a scion server. $$CREDS stands for the credentials, and is added when it isn't there"
	)
	list := func(ctx context.Context, p *Project) ([]bumpRule, error) {
		return core.Rows[bumpRule](ctx, s.Pool, `SELECT `+bumpColumns+` FROM gitness_bump_rules WHERE project_id = $1 ORDER BY name, id`, p.ID)
	}
	find := func(c *C, p *Project) (*bumpRule, error) {
		r, err := core.Row[bumpRule](c.R.Context(), s.Pool, `SELECT `+bumpColumns+` FROM gitness_bump_rules WHERE project_id = $1 AND id::text = $2`, p.ID, c.Param("rule_id"))
		if err == nil && r == nil {
			err = httpx.NotFound("Bump rule")
		}
		return r, err
	}
	s.Add("GET", base, tag, "The rules which write the version of the project in other repositories, once a pipeline of the branch or of the tag is all green", "", "BumpRule[]", s.project(Maintain, func(c *C, p *Project) error {
		rules, err := list(c.R.Context(), p)
		if err != nil {
			return err
		}
		return httpx.Slice(c, views(rules, func(r bumpRule) M { return r.view() }))
	}))
	s.Add("GET", base+"/:rule_id", tag, "A bump rule", "", "BumpRule", s.project(Maintain, func(c *C, p *Project) error {
		r, err := find(c, p)
		if err != nil {
			return err
		}
		return c.OK(r.view())
	}))
	s.Add("POST", base, tag, "Add a bump rule", "name* string Name, unique in the project\nbranch string Protected branch, * is a wildcard. This or protected_tag is required\ngit* string "+git+"\nvariable* string The CI/CD variable which has the credentials, as USERNAME:PASSWORD\n"+fields, "BumpRule", s.project(Maintain, func(c *C, p *Project) error {
		r := &bumpRule{ProjectID: p.ID, Enabled: true}
		if err := r.read(c.P); err != nil {
			return err
		}
		if err := s.allowBump(c.R.Context(), p.Project, r); err != nil {
			return err
		}
		r, err := s.saveBumpRule(c.R.Context(), r)
		if err != nil {
			return err
		}
		return c.Created(r.view())
	}))
	s.Add("PUT", base+"/:rule_id", tag, "Change a bump rule", "name string Name\nbranch string Protected branch, * is a wildcard\ngit string "+git+"\nvariable string The CI/CD variable which has the credentials, as USERNAME:PASSWORD\n"+fields, "BumpRule", s.project(Maintain, func(c *C, p *Project) error {
		r, err := find(c, p)
		if err != nil {
			return err
		}
		if err := r.read(c.P); err != nil {
			return err
		}
		if c.P.Has("branch") || c.P.Has("protected_tag") || c.P.Has("variable") || c.P.Bool("enabled", false) {
			if err := s.allowBump(c.R.Context(), p.Project, r); err != nil {
				return err
			}
		}
		if r, err = s.saveBumpRule(c.R.Context(), r); err != nil {
			return err
		}
		return c.OK(r.view())
	}))
	s.Add("POST", base+"/:rule_id/run", tag, "Bump now, from the last commit of the branch, or from the latest version of the tags, even when the rule is disabled. When the pipeline of this commit isn't all green, or is missing, the answer is 409 with ref, pipeline_id and pipeline_status, unless force is given", "force boolean Bump even so\nref string Branch or tag, when the one of the rule is a pattern. By default, the branch of the last bump, or the tag which has the latest version. An older tag takes the version back", "BumpRule", s.project(Maintain, func(c *C, p *Project) error {
		r, err := find(c, p)
		if err != nil {
			return err
		}
		pattern, tag := r.ref()
		ref := pattern
		if given := strings.TrimSpace(c.P.Str("ref")); given != "" {
			ref = given
		} else if tag && strings.Contains(ref, "*") {
			if ref, err = s.latestTag(c.R.Context(), p.Project, r); err != nil {
				return err
			}
		} else if strings.Contains(ref, "*") && r.LastRef != nil {
			ref = *r.LastRef
		}
		switch {
		case r.follows(ref, tag) && !strings.Contains(ref, "*"):
		case tag && core.WildcardMatch(pattern, ref):
			return httpx.Invalid("ref: " + notVersion(ref))
		case tag:
			return httpx.Invalid("ref: a tag which matches " + pattern)
		default:
			return httpx.Invalid("ref: a branch which matches " + pattern)
		}
		run, err := s.manualBump(c.R.Context(), p.Project, r, ref, c.P.Bool("force", false))
		if err != nil {
			return err
		}
		if r, err = core.Row[bumpRule](c.R.Context(), s.Pool, `UPDATE gitness_bump_rules SET last_status = 'running', last_at = now(), last_error = NULL WHERE id = $1 RETURNING `+bumpColumns, r.ID); err != nil {
			return err
		}
		if r == nil {
			return httpx.NotFound("Bump rule")
		}
		if err := s.queueBump(c.R.Context(), p.Project, r.ID, run); err != nil {
			return err
		}
		return c.OK(r.view())
	}))
	s.Add("DELETE", base+"/:rule_id", tag, "Delete a bump rule", "", "", s.project(Maintain, func(c *C, p *Project) error {
		return s.deleted(c, "Bump rule", `DELETE FROM gitness_bump_rules WHERE project_id = $1 AND id::text = $2`, p.ID, c.Param("rule_id"))
	}))
	s.Add("GET", "/v1/projects/:id/bump-rules-branches", tag, "The branches of the repository to bump: the protected ones, when its server tells which they are (GitLab and Gitness, with an access token)", "git* string Address of the repository, as in the rule\nprotocol git|scion Its protocol, git by default\nvariable* string CI/CD variable which replaces $$CREDS", "BumpRuleBranches", s.project(Maintain, func(c *C, p *Project) error {
		q := c.R.URL.Query()
		r := &bumpRule{Git: q.Get("git"), Variable: q.Get("variable"), Protocol: q.Get("protocol")}
		scion := r.Protocol == core.ScionRepository
		link, err := bump.Address(r.Git, scion)
		if err != nil {
			return httpx.Invalid("git: " + err.Error())
		}
		ctx, cancel := context.WithTimeout(c.R.Context(), 30*time.Second)
		defer cancel()
		user, password, err := s.credentials(ctx, p.Project, r.Variable)
		if err != nil {
			return httpx.Invalid(targetProblem(err, r.Variable, "bump"))
		}
		names, head, known, err := s.targetBranches(ctx, bump.Link(link), user, password, scion)
		if err != nil {
			return httpx.Invalid(targetProblem(err, r.Variable, "bump"))
		}
		return c.OK(M{"branches": names, "default_branch": head, "protected": known})
	}))
	s.Add("GET", "/v1/projects/:id/bump-rules-export", tag, "The rules as a JSON file, to import in this project or in another one. It has the names of the variables, never their values", "ids integer[] Only these rules", "BumpRuleExport", s.project(Maintain, func(c *C, p *Project) error {
		rules, err := list(c.R.Context(), p)
		if err != nil {
			return err
		}
		ids, out := c.P.Ints("ids"), []M{}
		for i := range rules {
			if len(ids) == 0 || slices.Contains(ids, rules[i].ID) {
				out = append(out, rules[i].config())
			}
		}
		c.W.Header().Set("Content-Disposition", `attachment; filename="gitness_bump_rules.json"`)
		return c.OK(M{"kind": "gitness_bump_rules", "bump_rules": out})
	}))
	s.Add("POST", "/v1/projects/:id/bump-rules-import", tag, "Add the rules of an export. One which has the name of a rule of the project replaces it", "bump_rules* object[] The rules of the file", "BumpRuleImport", s.project(Maintain, func(c *C, p *Project) error {
		if _, ok := c.P["bump_rules"].([]any); !ok {
			return httpx.Invalid("bump_rules: this isn't an export of bump rules")
		}
		ctx := c.R.Context()
		rules, err := list(ctx, p)
		if err != nil {
			return err
		}
		created, replaced, refused := []string{}, []string{}, []M{}
		for i, x := range c.P.Maps("bump_rules") {
			r, name := &bumpRule{ProjectID: p.ID, Enabled: true}, strings.TrimSpace(x.Str("name"))
			for _, old := range rules {
				if old.Name == name {
					r.ID = old.ID
				}
			}
			was := r.ID
			if err = r.read(x); err == nil {
				err = s.allowBump(ctx, p.Project, r)
			}
			if err == nil {
				r, err = s.saveBumpRule(ctx, r)
			}
			var e *httpx.Error
			switch {
			case errors.As(err, &e):
				body, _ := e.Body.(M)
				refused = append(refused, M{"index": i, "name": name, "error": body["message"]})
			case err != nil:
				return err
			case was != 0:
				replaced = append(replaced, name)
			default:
				created, rules = append(created, name), append(rules, *r)
			}
		}
		return c.OK(M{"created": created, "replaced": replaced, "errors": refused})
	}))
	s.HandleSlow(bumpKind, func(ctx context.Context, t core.Task, p *core.Project, _ *core.User) error {
		ctx, cancel := context.WithTimeout(ctx, bumpTimeout)
		defer cancel()
		var run bumpRun
		if err := json.Unmarshal(t.Data, &run); err != nil {
			return core.Final{Err: err}
		}
		return s.bump(ctx, p, t.ID, run)
	})
}

func notVersion(tag string) string {
	return tag + " isn't a version: the name of the tag must be like 1.2.3 or v1.2.3"
}

// latestTag is the protected tag of a rule which has the latest version.
func (s *API) latestTag(ctx context.Context, p *core.Project, r *bumpRule) (string, error) {
	tags, err := s.Repo(p).Refs(ctx, "refs/tags", "", "")
	if err != nil {
		return "", err
	}
	best, version := "", ""
	for _, t := range tags {
		v, _ := bump.TagVersion(t.Name)
		if !r.follows(t.Name, true) || best != "" && !bump.Newer(v, version) {
			continue
		}
		if ok, err := s.ProtectedRef(ctx, p, t.Name, true); err != nil {
			return "", err
		} else if ok {
			best, version = t.Name, v
		}
	}
	if best == "" {
		return "", httpx.Invalid("There is no protected tag like 1.2.3 or v1.2.3 which matches " + r.ProtectedTag)
	}
	return best, nil
}

// queueBumps starts the rules of a branch or of a tag when its pipeline is all green: a job which failed counts,
// even when it was allowed to.
func (s *API) queueBumps(ctx context.Context, p *core.Project, x *pipeline) error {
	if !x.Protected || x.MergeRequestID != nil || x.Source == parentSource {
		return nil
	}
	rules, err := core.Rows[bumpRule](ctx, s.Pool, `SELECT `+bumpColumns+` FROM gitness_bump_rules WHERE project_id = $1 AND enabled ORDER BY id`, p.ID)
	if err != nil {
		return err
	}
	rules = slices.DeleteFunc(rules, func(r bumpRule) bool { return !r.follows(x.Ref, x.Tag) })
	if len(rules) == 0 {
		return nil
	}
	if green, err := s.allGreen(ctx, x); err != nil || !green {
		return err
	}
	for _, r := range rules {
		if err := s.queueBump(ctx, p, r.ID, bumpRun{Ref: x.Ref, Tag: x.Tag, SHA: x.SHA, Pipeline: x.ID, Turn: x.ID}); err != nil {
			return err
		}
	}
	return nil
}

func (s *API) queueBump(ctx context.Context, p *core.Project, id int64, run bumpRun) error {
	return s.Enqueue(ctx, s.Pool, bumpKind, core.Task{Project: p.ID, ID: id}.With(run), core.Options{Key: fmt.Sprintf("bump:%d:%d:%s:%s:%t", id, run.Turn, run.Ref, run.SHA, run.Manual), Attempts: bumpAttempts})
}

func (s *API) allGreen(ctx context.Context, x *pipeline) (bool, error) {
	if x.Status != "success" {
		return false, nil
	}
	red, err := core.One[int](ctx, s.Pool, `SELECT count(*)::int FROM p_ci_builds WHERE commit_id = $1 AND partition_id = $2 AND NOT coalesce(retried, false) AND status IN ('failed', 'canceled')`, x.ID, x.PartitionID)
	return red == 0, err
}

// manualBump is a run on the last commit of a branch, or on a tag. Without force, it refuses a commit whose pipeline isn't all
// green, or isn't there: the caller asks a confirmation.
func (s *API) manualBump(ctx context.Context, p *core.Project, r *bumpRule, ref string, force bool) (run bumpRun, err error) {
	if err := s.allowBump(ctx, p, r); err != nil {
		return run, err
	}
	run = bumpRun{Ref: ref, Tag: r.ProtectedTag != "", Manual: true}
	full, missing, what := "refs/heads/"+ref, "There is no branch "+ref, "The last commit of "+ref
	if run.Tag {
		full, missing, what = "refs/tags/"+ref, "There is no tag "+ref, "The tag "+ref
	}
	if run.SHA, err = s.Repo(p).Resolve(ctx, full); errors.Is(err, gitx.ErrNotFound) {
		return run, httpx.Invalid(missing)
	} else if err != nil {
		return run, err
	}
	latest := int64(0)
	run.Pipeline, latest, err = s.greenCommit(ctx, p, run, force, what, "bump")
	run.Turn = max(latest, r.LastTurn)
	return run, err
}

// greenCommit gives the pipeline of the commit of a run, 0 without any, and the latest one of the project. Without
// force, a pipeline which isn't all green or isn't there is a conflict.
func (s *API) greenCommit(ctx context.Context, p *core.Project, run bumpRun, force bool, what, verb string) (id, latest int64, err error) {
	if latest, err = core.One[int64](ctx, s.Pool, `SELECT coalesce(max(id), 0) FROM p_ci_pipelines WHERE project_id = $1`, p.ID); err != nil {
		return 0, 0, err
	}
	x, err := core.Row[pipeline](ctx, s.Pool, pipelineSelect+`WHERE p.project_id = $1 AND p.ref = $2 AND p.sha = $3 AND coalesce(p.tag, false) = $5 AND p.merge_request_id IS NULL AND p.source IS DISTINCT FROM $4 ORDER BY p.id DESC LIMIT 1`, p.ID, run.Ref, run.SHA, parentSource, run.Tag)
	if err != nil {
		return 0, latest, err
	}
	if x == nil {
		if latest > 0 && !force {
			return 0, latest, &httpx.Error{Status: http.StatusConflict, Body: M{"message": what + " has no pipeline: " + verb + " with force to do it even so", "ref": run.Ref, "pipeline_id": nil, "pipeline_status": nil}}
		}
		return 0, latest, nil
	}
	green, err := s.allGreen(ctx, x)
	if err != nil || green || force {
		return x.ID, latest, err
	}
	status := x.Status
	if status == "success" {
		status = "warning" // a job failed, and was allowed to
	}
	return x.ID, latest, &httpx.Error{Status: http.StatusConflict, Body: M{"message": fmt.Sprintf("%s has a pipeline which isn't all green, #%d: %s with force to do it even so", what, x.ID, verb), "ref": run.Ref, "pipeline_id": x.ID, "pipeline_status": status}}
}

// ruleStarted tells the chats that a rule begins. The next tries say nothing.
func (s *API) ruleStarted(ctx context.Context, p *core.Project, tag, about string) {
	if n, _ := core.Try(ctx); n <= 1 {
		s.tellRule(ctx, p, strings.ToLower(tag)+"_events", "["+tag+"] :rocket: started, "+about)
	}
}

// ruleEnded tells them its result: a failure once there is no other try.
func (s *API) ruleEnded(ctx context.Context, p *core.Project, tag string, err error, status, why, about string) {
	if n, most := core.Try(ctx); err != nil && !final(err) && n < most {
		return
	}
	mark := map[string]string{"success": ":white_check_mark:", "failed": ":fire:"}[status]
	if mark == "" {
		mark = ":zzz:"
	}
	text := "[" + tag + "] " + mark + " ended, result = " + status + ", " + about
	if why != "" {
		text += ", error = " + strings.ReplaceAll(why, "\n", " / ")
	}
	s.tellRule(ctx, p, strings.ToLower(tag)+"_events", text)
}

// bump does a rule for a commit, and writes down what became of it.
func (s *API) bump(ctx context.Context, p *core.Project, id int64, x bumpRun) error {
	// The pipelines may end in another order than their commits: an older one doesn't take the version back.
	// Those of the tags are all done: their versions tell which one is the latest, see runBump.
	r, err := core.Row[bumpRule](ctx, s.Pool, `UPDATE gitness_bump_rules SET last_status = 'running', last_pipeline_id = nullif($2, 0::bigint), last_turn = $3, last_ref = $4, last_sha = $5, last_at = now(), last_error = NULL, last_commit = NULL, last_version = NULL
		WHERE id = $1 AND (enabled OR $6) AND (protected_tag <> '') = $7 AND ($7 OR last_turn <= $3) RETURNING `+bumpColumns, id, x.Pipeline, x.Turn, x.Ref, x.SHA, x.Manual, x.Tag)
	if err != nil || r == nil {
		return err
	}
	about := fmt.Sprintf("project = %s, rule = %s, %s, to = %s", p.FullPath, r.Name, x, bump.Link(r.Git))
	s.ruleStarted(ctx, p, "BUMP", about)
	version, commit, err := s.runBump(ctx, p, r, x)
	status, why := "success", ""
	switch {
	case errors.Is(err, errSuperseded):
		s.ruleEnded(ctx, p, "BUMP", nil, "superseded by a newer pipeline", "", about)
		return nil
	case err != nil:
		status, why = "failed", targetProblem(err, r.Variable, "bump")
	case commit == "":
		status = "unchanged"
	}
	after, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	if _, e := s.Pool.Exec(after, `UPDATE gitness_bump_rules SET last_status = $3, last_version = nullif($4, ''), last_commit = nullif($5, ''), last_error = nullif($6, ''), last_at = now() WHERE id = $1 AND last_turn = $2 AND last_sha = $7 AND last_ref = $8`,
		r.ID, x.Turn, status, version, commit, why, x.SHA, x.Ref); e != nil {
		return e
	}
	if version != "" {
		about += ", version = " + version
	}
	s.ruleEnded(ctx, p, "BUMP", err, status, why, about)
	if final(err) {
		return core.Final{Err: err} // another try would say the same thing
	}
	return err
}

// branchError is why a branch of the other repository wasn't bumped, when the rule has several ones.
type branchError struct {
	branch string
	err    error
}

func (e branchError) Error() string { return e.branch + ": " + e.err.Error() }

// branchErrors are the ones of a bump. The branches which aren't there have it.
type branchErrors []branchError

func (l branchErrors) Error() string {
	return strings.Join(views(l, func(e branchError) string { return e.Error() }), ", ")
}

// final reports what another try wouldn't change.
func final(err error) bool {
	var list branchErrors
	if errors.As(err, &list) {
		return !slices.ContainsFunc(list, func(e branchError) bool { return !final(e.err) })
	}
	return errors.As(err, new(core.InputError))
}

var errSuperseded = errors.New("a newer pipeline does this bump")

// targetProblem is what the settings show of a bump or of a mirror. git never has the credentials in its messages.
func targetProblem(err error, variable, verb string) string {
	var said core.InputError
	var e *gitx.Error
	var x *scionclient.Error
	var list branchErrors
	switch {
	case errors.As(err, &list):
		return strings.Join(views(list, func(e branchError) string { return e.branch + ": " + targetProblem(e.err, variable, verb) }), "\n")
	case errors.As(err, &said):
		return string(said)
	case scionclient.Is(err, scion.Unauthenticated):
		return "The repository refuses the credentials of the variable " + variable
	case errors.As(err, &x):
		return "scion: " + clean(x.Error())
	case errors.As(err, &e) && (strings.Contains(e.Stderr, "could not read Username") || strings.Contains(e.Stderr, "Authentication failed") || strings.Contains(e.Stderr, "error: 401")):
		return "The repository refuses the credentials of the variable " + variable
	case errors.As(err, &e) && strings.Contains(e.Stderr, "error: 403"):
		return "The repository refuses the change with the credentials of the variable " + variable + remoteSays(e.Stderr)
	case errors.As(err, &e) && strings.Contains(e.Stderr, "[remote rejected]"): // by a protected branch, or a hook
		return "The repository refuses the push" + remoteSays(e.Stderr)
	case errors.As(err, &e):
		if errors.As(gitProblem(err), &said) {
			return string(said)
		}
	}
	return "The " + verb + " failed: the logs of the server tell more"
}

// remoteSays is the first line of the server in what git printed.
func remoteSays(stderr string) string {
	for line := range strings.Lines(stderr) {
		if said, ok := strings.CutPrefix(line, "remote: "); ok && strings.TrimSpace(said) != "" {
			return ": " + clean(strings.TrimSpace(said))
		}
	}
	return ""
}

// credentials reads the variable of a rule: the one of the project, of its groups or of the instance, as a job
// of a protected branch gets it.
func (s *API) credentials(ctx context.Context, p *core.Project, name string) (user, password string, err error) {
	run := &ciRun{s: s, project: p, pipe: &pipeline{Protected: true}}
	if run.instance, err = s.InstanceVariables(ctx); err != nil {
		return "", "", err
	}
	for _, id := range p.TraversalIDs {
		list, err := s.Variables(ctx, "group_id", id)
		if err != nil {
			return "", "", err
		}
		run.groups = append(run.groups, list)
	}
	if run.own, err = s.Variables(ctx, "project_id", p.ID); err != nil {
		return "", "", err
	}
	list := run.secrets("")
	for i := range list {
		list[i].vault = list[i].vault && list[i].Key == name // the others aren't needed
	}
	if err := s.fromVault(ctx, list); err != nil {
		return "", "", err
	}
	value, known := list.expanded().hash()[name]
	if !known {
		return "", "", core.InputError("The CI/CD variable " + name + " doesn't exist for all the environments, in the project, its groups or the instance")
	}
	user, password, ok := bump.Credentials(value)
	if !ok {
		return "", "", core.InputError("The value of the CI/CD variable " + name + " must be USERNAME:PASSWORD")
	}
	return user, password, nil
}

// allowBump checks what a rule needs around it: a protected branch or tag, and the credentials.
func (s *API) allowBump(ctx context.Context, p *core.Project, r *bumpRule) error {
	name, tag := r.ref()
	if ok, err := s.ProtectedRef(ctx, p, name, tag); err != nil {
		return err
	} else if !ok && tag {
		return httpx.Invalid("protected_tag: " + name + " isn't protected. Only a protected tag can bump: protect it first")
	} else if !ok {
		return httpx.Invalid("branch: " + r.Branch + " isn't protected. Only a protected branch can bump: protect it first")
	}
	_, _, err := s.credentials(ctx, p, r.Variable)
	var why core.InputError
	if errors.As(err, &why) {
		return httpx.Invalid("variable: " + string(why))
	}
	return err
}

// bumpVersion is the name of the tag, or what the version file of the branch says.
func (s *API) bumpVersion(ctx context.Context, p *core.Project, repo gitx.Repo, r *bumpRule, x bumpRun) (string, error) {
	ok, err := s.ProtectedRef(ctx, p, x.Ref, x.Tag)
	switch {
	case err != nil:
		return "", err
	case !ok && x.Tag:
		return "", core.InputError("The tag " + x.Ref + " isn't protected")
	case !ok:
		return "", core.InputError("The branch " + x.Ref + " isn't protected")
	}
	if x.Tag {
		version, ok := bump.TagVersion(x.Ref)
		if !ok {
			return "", core.InputError(notVersion(x.Ref))
		}
		return version, nil
	}
	raw, err := repo.ReadFile(ctx, x.SHA, r.VersionFile, 1<<16)
	if errors.Is(err, gitx.ErrNotFound) {
		return "", core.InputError("There is no file " + r.VersionFile + " in the commit")
	}
	if err != nil {
		return "", err
	}
	version, err := bump.Version(raw)
	if err != nil {
		return "", core.InputError(r.VersionFile + ": " + err.Error())
	}
	return version, nil
}

// runBump gives the version, and the commits it made, one by branch: none when the other repository is up to date.
func (s *API) runBump(ctx context.Context, p *core.Project, r *bumpRule, x bumpRun) (version, commit string, err error) {
	repo := s.Repo(p)
	if version, err = s.bumpVersion(ctx, p, repo, r, x); err != nil {
		return "", "", err
	}
	version = r.Prefix + version
	user, password, err := s.credentials(ctx, p, r.Variable)
	if err != nil {
		return version, "", err
	}
	by := gitx.Signature{Name: "gitness", Email: "noreply@localhost"}
	if u, err := url.Parse(s.Cfg.ExternalURL); err == nil && u.Hostname() != "" {
		by.Email = "noreply@" + u.Hostname()
	}
	from := s.WebURL("%s/-/commit/%s", p.FullPath, x.SHA)
	if x.Pipeline != 0 {
		from = s.WebURL("%s/-/pipelines/%d", p.FullPath, x.Pipeline)
	}
	message := fmt.Sprintf("Bump %s to %s\n\n%s\n", p.Path, version, from)
	one := func(branch string) (string, error) {
		var other bumpTarget
		var err error
		if r.Protocol == core.ScionRepository {
			other, err = s.scionTarget(ctx, bump.Link(r.Git), user, password, branch)
		} else {
			other, err = s.gitTarget(ctx, bump.Link(r.Git), user, password, branch)
		}
		if err != nil {
			return "", err
		}
		defer other.close()
		return s.bumpBranch(ctx, repo, r, x, other, version, by, message)
	}
	if len(r.TargetBranches) < 2 {
		commit, err = one(strings.Join(r.TargetBranches, ""))
		return version, commit, err
	}
	commits, failed := []string{}, branchErrors{}
	for _, b := range r.TargetBranches { // one which fails doesn't stop the others
		commit, err := one(b)
		switch {
		case errors.Is(err, errSuperseded):
			return version, "", err
		case err != nil:
			failed = append(failed, branchError{b, err})
		case commit != "":
			commits = append(commits, commit)
		}
	}
	commit = strings.Join(commits, ", ")
	if len(failed) > 0 {
		return version, commit, failed
	}
	return version, commit, nil
}

// bumpBranch gives the commit made on a branch of the other repository: none when it's up to date.
func (s *API) bumpBranch(ctx context.Context, repo gitx.Repo, r *bumpRule, x bumpRun, other bumpTarget, version string, by gitx.Signature, message string) (string, error) {
	for try := 1; ; try++ {
		there, err := other.last(ctx)
		if err != nil {
			return "", err
		}
		if x.Tag && !x.Manual { // a fix of an old version, or its pipeline again, leaves the newer one there
			if newer, err := hasNewer(ctx, other, there, r, version); err != nil || newer {
				return "", err
			}
		}
		files, err := s.bumpFiles(ctx, repo, x.SHA, other, there, r, version)
		if err != nil {
			return "", err
		}
		if len(files) == 0 {
			return "", nil
		}
		if changes, err := other.commit(ctx, files, by, message); err != nil || !changes {
			return "", err
		}
		// Read after the last state of the branch: a newer pipeline which bumps from now on makes this one be refused.
		mine, err := core.One[bool](ctx, s.Pool, `SELECT EXISTS (SELECT 1 FROM gitness_bump_rules WHERE id = $1 AND last_turn = $2 AND last_sha = $3)`, r.ID, x.Turn, x.SHA)
		if err != nil {
			return "", err
		}
		if !mine && !x.Tag {
			return "", errSuperseded
		}
		commit, err := other.send(ctx)
		if err == nil {
			return commit, nil
		}
		if !errors.Is(err, gitx.ErrMoved) || try == 5 {
			return "", err
		}
	}
}

// hasNewer reports a later version in one of the tags of the other repository.
func hasNewer(ctx context.Context, other bumpTarget, there map[string]targetFile, r *bumpRule, version string) (bool, error) {
	if old, ok := there[r.File]; len(r.Tags) == 0 || !ok || !regular(old.mode) {
		return false, nil // bumpFiles tells what is wrong
	}
	raw, err := other.read(ctx, r.File)
	if err != nil {
		return false, err
	}
	values, err := bump.Values(raw, r.Tags)
	if err != nil {
		return false, core.InputError(r.File + ": " + err.Error())
	}
	return slices.ContainsFunc(values, func(v string) bool {
		now, _ := bump.TagVersion(strings.TrimPrefix(v, r.Prefix))
		return bump.Newer(now, strings.TrimPrefix(version, r.Prefix))
	}), nil
}

// bumpFiles are the files which a rule changes in the other repository.
func (s *API) bumpFiles(ctx context.Context, repo gitx.Repo, sha string, other bumpTarget, there map[string]targetFile, r *bumpRule, version string) ([]gitx.NewFile, error) {
	folders, migrations := map[string]bool{}, map[string]string{} // folder/V12 → its file
	for name := range there {
		for d := path.Dir(name); d != "." && !folders[d]; d = path.Dir(d) {
			folders[d] = true
		}
		if v := bump.Migration(path.Base(name)); v != "" && strings.HasSuffix(name, ".sql") {
			migrations[path.Dir(name)+"/"+v] = name
		}
	}
	files := []gitx.NewFile{}
	for _, f := range r.Folders {
		list, err := repo.Tree(ctx, sha, f.Source, true)
		if errors.Is(err, gitx.ErrNotFound) {
			return nil, core.InputError("There is no folder " + f.Source + " in the commit")
		}
		if err != nil {
			return nil, err
		}
		for _, e := range list {
			if e.Type != "blob" || !regular(e.Mode) { // neither the links nor the submodules
				continue
			}
			to := f.Target + strings.TrimPrefix(e.Path, f.Source)
			old, exists := there[to]
			v := bump.Migration(e.Name)
			if folders[to] {
				return nil, core.InputError(to + " is a folder in the other repository")
			}
			if exists && (f.Keep || v != "" || old.sha == e.ID && old.mode == e.Mode) {
				continue
			}
			if v != "" && strings.HasSuffix(e.Name, ".sql") {
				if twin := migrations[path.Dir(to)+"/"+v]; twin != "" && twin != to {
					return nil, core.InputError("Flyway would refuse two migrations with the version " + v + ": " + twin + " is already there, and " + e.Path + " is another one")
				}
			}
			if len(files) == maxBumpFiles {
				return nil, core.InputError(fmt.Sprintf("Too many files to copy: %d at most", maxBumpFiles))
			}
			if e.Size > maxBumpFile {
				return nil, core.InputError(fmt.Sprintf("%s is larger than %d MB", e.Path, maxBumpFile>>20))
			}
			content, err := repo.ReadFile(ctx, sha, e.Path, maxBumpFile)
			if err != nil {
				return nil, err
			}
			files = append(files, gitx.NewFile{Path: to, Content: content, Executable: e.Mode == "100755"})
		}
	}
	if len(r.Tags) == 0 {
		return files, nil
	}
	old, exists := there[r.File]
	if !exists || !regular(old.mode) {
		return nil, core.InputError("There is no file " + r.File + " in the other repository")
	}
	raw, err := other.read(ctx, r.File)
	if err != nil {
		return nil, err
	}
	content, err := bump.SetTags(raw, r.Tags, version)
	if err != nil {
		return nil, core.InputError(r.File + ": " + err.Error())
	}
	return append(files, gitx.NewFile{Path: r.File, Content: content, Executable: old.mode == "100755"}), nil
}

func regular(mode string) bool { return mode == "100644" || mode == "100755" }
