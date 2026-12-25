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
	Enabled                 bool
	VersionFile, Prefix     string
	Protocol                string // git or scion
	Git, Variable           string
	TargetBranch, File      string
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

const bumpColumns = `id, project_id, name, branch, enabled, version_file, prefix, protocol, git, variable, target_branch, file, tags, folders, last_status, last_version, last_commit, last_error, last_ref, last_sha, last_pipeline_id, last_turn, last_at, created_at, updated_at`

// config is what a file of rules has.
func (r *bumpRule) config() M {
	return M{"name": r.Name, "enabled": r.Enabled, "branch": r.Branch, "version_file": r.VersionFile, "prefix": r.Prefix, "protocol": r.Protocol, "git": r.Git, "variable": r.Variable, "target_branch": r.TargetBranch,
		"file": r.File, "tags": append([]string{}, r.Tags...), "folders": append([]bump.Folder{}, r.Folders...)}
}

// bumpRun is a commit whose version is written elsewhere.
type bumpRun struct {
	Ref, SHA string
	Pipeline int64 // none on a commit which has no pipeline
	Turn     int64 // a run never undoes one which has a later turn
	Manual   bool
}

func (r *bumpRule) view() M {
	v := r.config()
	merge(v, M{"id": r.ID, "last_status": r.LastStatus, "last_version": r.LastVersion, "last_commit": r.LastCommit, "last_error": r.LastError, "last_ref": r.LastRef, "last_sha": r.LastSHA, "last_pipeline_id": r.LastPipelineID,
		"last_at": httpx.Time(r.LastAt), "created_at": httpx.Time(&r.CreatedAt), "updated_at": httpx.Time(&r.UpdatedAt)})
	return v
}

// read takes the parameters over what the rule has.
func (r *bumpRule) read(p httpx.Params) error {
	for name, field := range map[string]*string{"name": &r.Name, "branch": &r.Branch, "version_file": &r.VersionFile, "prefix": &r.Prefix, "protocol": &r.Protocol, "git": &r.Git, "variable": &r.Variable, "target_branch": &r.TargetBranch, "file": &r.File} {
		if p.Has(name) {
			*field = strings.TrimSpace(p.Str(name))
		}
	}
	r.Enabled = p.Bool("enabled", r.Enabled)
	if p.Has("tags") {
		r.Tags = p.List("tags")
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
	case r.Branch == "" || len(r.Branch) > 255:
		return httpx.Invalid("branch: a branch, or a pattern with *")
	case !keyRe.MatchString(r.Variable):
		return httpx.Invalid("variable: the name of the CI/CD variable which has the credentials")
	case !bump.ValidPrefix(r.Prefix):
		return httpx.Invalid("prefix: letters, digits, '.', '_', '+' and '-' only")
	case strings.HasPrefix(r.TargetBranch, "-") || strings.ContainsAny(r.TargetBranch, " :*?[\\^~\x00\n"):
		return httpx.Invalid("target_branch: this isn't the name of a branch")
	}
	if r.Protocol == "" {
		r.Protocol = core.GitRepository
	}
	if r.Protocol != core.GitRepository && r.Protocol != core.ScionRepository {
		return httpx.Invalid("protocol: git or scion")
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

func (s *API) saveBumpRule(ctx context.Context, r *bumpRule) (*bumpRule, error) {
	folders, err := json.Marshal(r.Folders)
	if err != nil {
		return nil, err
	}
	args := []any{r.ProjectID, r.Name, r.Branch, r.Enabled, r.VersionFile, r.Prefix, r.Git, r.Variable, r.TargetBranch, r.File, r.Tags, folders, r.Protocol}
	sql := `INSERT INTO gitness_bump_rules (project_id, name, branch, enabled, version_file, prefix, git, variable, target_branch, file, tags, folders, protocol) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13) RETURNING ` + bumpColumns
	if r.ID != 0 {
		sql = `UPDATE gitness_bump_rules SET name = $2, branch = $3, enabled = $4, version_file = $5, prefix = $6, git = $7, variable = $8, target_branch = $9, file = $10, tags = $11, folders = $12, protocol = $13, updated_at = now() WHERE project_id = $1 AND id = $14 RETURNING ` + bumpColumns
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
		fields = "protocol git|scion The protocol of the repository to change, git by default\nenabled boolean Bumps, true by default\nversion_file string The file which has the version, VERSION by default\nprefix string Written before the version: ee- makes ee-1.2.3\n" +
			"target_branch string The branch to change there, the default one without it\nfile string The YAML file which has the tags\ntags string[] The keys which get the version. image.tag is the key tag of image\n" +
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
	s.Add("GET", base, tag, "The rules which write the version of the project in other repositories, once a pipeline of the branch is all green", "", "BumpRule[]", s.project(Maintain, func(c *C, p *Project) error {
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
	s.Add("POST", base, tag, "Add a bump rule", "name* string Name, unique in the project\nbranch* string Protected branch, * is a wildcard\ngit* string "+git+"\nvariable* string The CI/CD variable which has the credentials, as USERNAME:PASSWORD\n"+fields, "BumpRule", s.project(Maintain, func(c *C, p *Project) error {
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
		if c.P.Has("branch") || c.P.Has("variable") || c.P.Bool("enabled", false) {
			if err := s.allowBump(c.R.Context(), p.Project, r); err != nil {
				return err
			}
		}
		if r, err = s.saveBumpRule(c.R.Context(), r); err != nil {
			return err
		}
		return c.OK(r.view())
	}))
	s.Add("POST", base+"/:rule_id/run", tag, "Bump now, from the last commit of the branch, even when the rule is disabled. When the pipeline of this commit isn't all green, or is missing, the answer is 409 with pipeline_id and pipeline_status, unless force is given", "force boolean Bump even so\nref string Branch, when the one of the rule is a pattern: the one of the last bump by default", "BumpRule", s.project(Maintain, func(c *C, p *Project) error {
		r, err := find(c, p)
		if err != nil {
			return err
		}
		ref := r.Branch
		if given := strings.TrimSpace(c.P.Str("ref")); given != "" {
			ref = given
		} else if strings.Contains(ref, "*") && r.LastRef != nil {
			ref = *r.LastRef
		}
		if !core.WildcardMatch(r.Branch, ref) || strings.Contains(ref, "*") {
			return httpx.Invalid("ref: a branch which matches " + r.Branch)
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
			return httpx.Invalid(bumpProblem(err, r))
		}
		names, head, known, err := s.targetBranches(ctx, bump.Link(link), user, password, scion)
		if err != nil {
			return httpx.Invalid(bumpProblem(err, r))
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

// queueBumps starts the rules of a branch when its pipeline is all green: a job which failed counts, even
// when it was allowed to.
func (s *API) queueBumps(ctx context.Context, p *core.Project, x *pipeline) error {
	if x.Tag || !x.Protected || x.MergeRequestID != nil || x.Source == parentSource {
		return nil
	}
	rules, err := core.Rows[bumpRule](ctx, s.Pool, `SELECT `+bumpColumns+` FROM gitness_bump_rules WHERE project_id = $1 AND enabled ORDER BY id`, p.ID)
	if err != nil {
		return err
	}
	rules = slices.DeleteFunc(rules, func(r bumpRule) bool { return !core.WildcardMatch(r.Branch, x.Ref) })
	if len(rules) == 0 {
		return nil
	}
	if green, err := s.allGreen(ctx, x); err != nil || !green {
		return err
	}
	for _, r := range rules {
		if err := s.queueBump(ctx, p, r.ID, bumpRun{Ref: x.Ref, SHA: x.SHA, Pipeline: x.ID, Turn: x.ID}); err != nil {
			return err
		}
	}
	return nil
}

func (s *API) queueBump(ctx context.Context, p *core.Project, id int64, run bumpRun) error {
	return s.Enqueue(ctx, s.Pool, bumpKind, core.Task{Project: p.ID, ID: id}.With(run), core.Options{Key: fmt.Sprintf("bump:%d:%d:%s:%t", id, run.Turn, run.SHA, run.Manual), Attempts: bumpAttempts})
}

func (s *API) allGreen(ctx context.Context, x *pipeline) (bool, error) {
	if x.Status != "success" {
		return false, nil
	}
	red, err := core.One[int](ctx, s.Pool, `SELECT count(*)::int FROM p_ci_builds WHERE commit_id = $1 AND partition_id = $2 AND NOT coalesce(retried, false) AND status IN ('failed', 'canceled')`, x.ID, x.PartitionID)
	return red == 0, err
}

// manualBump is a run on the last commit of a branch. Without force, it refuses a commit whose pipeline isn't all
// green, or isn't there: the caller asks a confirmation.
func (s *API) manualBump(ctx context.Context, p *core.Project, r *bumpRule, ref string, force bool) (run bumpRun, err error) {
	if err := s.allowBump(ctx, p, r); err != nil {
		return run, err
	}
	run = bumpRun{Ref: ref, Manual: true}
	if run.SHA, err = s.Repo(p).Resolve(ctx, "refs/heads/"+ref); errors.Is(err, gitx.ErrNotFound) {
		return run, httpx.Invalid("There is no branch " + ref)
	} else if err != nil {
		return run, err
	}
	latest, err := core.One[int64](ctx, s.Pool, `SELECT coalesce(max(id), 0) FROM p_ci_pipelines WHERE project_id = $1`, p.ID)
	if err != nil {
		return run, err
	}
	run.Turn = max(latest, r.LastTurn)
	x, err := core.Row[pipeline](ctx, s.Pool, pipelineSelect+`WHERE p.project_id = $1 AND p.ref = $2 AND p.sha = $3 AND NOT coalesce(p.tag, false) AND p.merge_request_id IS NULL AND p.source IS DISTINCT FROM $4 ORDER BY p.id DESC LIMIT 1`, p.ID, ref, run.SHA, parentSource)
	if err != nil {
		return run, err
	}
	if x == nil {
		if latest > 0 && !force {
			return run, &httpx.Error{Status: http.StatusConflict, Body: M{"message": "The last commit of " + ref + " has no pipeline: bump with force to do it even so", "pipeline_id": nil, "pipeline_status": nil}}
		}
		return run, nil
	}
	run.Pipeline = x.ID
	green, err := s.allGreen(ctx, x)
	if err != nil || green || force {
		return run, err
	}
	status := x.Status
	if status == "success" {
		status = "warning" // a job failed, and was allowed to
	}
	return run, &httpx.Error{Status: http.StatusConflict, Body: M{"message": fmt.Sprintf("The pipeline #%d of the last commit of %s isn't all green: bump with force to do it even so", x.ID, ref), "pipeline_id": x.ID, "pipeline_status": status}}
}

// bump does a rule for a commit, and writes down what became of it.
func (s *API) bump(ctx context.Context, p *core.Project, id int64, x bumpRun) error {
	// The pipelines may end in another order than their commits: an older one doesn't take the version back.
	r, err := core.Row[bumpRule](ctx, s.Pool, `UPDATE gitness_bump_rules SET last_status = 'running', last_pipeline_id = nullif($2, 0::bigint), last_turn = $3, last_ref = $4, last_sha = $5, last_at = now(), last_error = NULL, last_commit = NULL, last_version = NULL
		WHERE id = $1 AND (enabled OR $6) AND last_turn <= $3 RETURNING `+bumpColumns, id, x.Pipeline, x.Turn, x.Ref, x.SHA, x.Manual)
	if err != nil || r == nil {
		return err
	}
	version, commit, err := s.runBump(ctx, p, r, x)
	status, why := "success", ""
	switch {
	case errors.Is(err, errSuperseded):
		return nil
	case err != nil:
		status, why = "failed", bumpProblem(err, r)
	case commit == "":
		status = "unchanged"
	}
	after, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	if _, e := s.Pool.Exec(after, `UPDATE gitness_bump_rules SET last_status = $3, last_version = nullif($4, ''), last_commit = nullif($5, ''), last_error = nullif($6, ''), last_at = now() WHERE id = $1 AND last_turn = $2 AND last_sha = $7`,
		r.ID, x.Turn, status, version, commit, why, x.SHA); e != nil {
		return e
	}
	if errors.As(err, new(core.InputError)) {
		return core.Final{Err: err} // another try would say the same thing
	}
	return err
}

var errSuperseded = errors.New("a newer pipeline does this bump")

// bumpProblem is what the settings show. git never has the credentials in its messages.
func bumpProblem(err error, r *bumpRule) string {
	var said core.InputError
	var e *gitx.Error
	var x *scionclient.Error
	switch {
	case errors.As(err, &said):
		return string(said)
	case scionclient.Is(err, scion.Unauthenticated):
		return "The repository refuses the credentials of the variable " + r.Variable
	case errors.As(err, &x):
		return "scion: " + clean(x.Error())
	case errors.As(err, &e) && (strings.Contains(e.Stderr, "could not read Username") || strings.Contains(e.Stderr, "Authentication failed") || strings.Contains(e.Stderr, "error: 401")):
		return "The repository refuses the credentials of the variable " + r.Variable
	case errors.As(err, &e) && strings.Contains(e.Stderr, "error: 403"):
		why := "The repository refuses the change with the credentials of the variable " + r.Variable
		for line := range strings.Lines(e.Stderr) { // what the server says about it
			if said, ok := strings.CutPrefix(line, "remote: "); ok {
				return why + ": " + clean(strings.TrimSpace(said))
			}
		}
		return why
	case errors.As(err, &e):
		if errors.As(gitProblem(err), &said) {
			return string(said)
		}
	}
	return "The bump failed: the logs of the server tell more"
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
	value, known := run.secrets("").expanded().hash()[name]
	if !known {
		return "", "", core.InputError("The CI/CD variable " + name + " doesn't exist for all the environments, in the project, its groups or the instance")
	}
	user, password, ok := bump.Credentials(value)
	if !ok {
		return "", "", core.InputError("The value of the CI/CD variable " + name + " must be USERNAME:PASSWORD")
	}
	return user, password, nil
}

// allowBump checks what a rule needs around it: a protected branch, and the credentials.
func (s *API) allowBump(ctx context.Context, p *core.Project, r *bumpRule) error {
	if ok, err := s.ProtectedRef(ctx, p, r.Branch, false); err != nil {
		return err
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

// runBump gives the version, and the commit it made: none when the other repository is up to date.
func (s *API) runBump(ctx context.Context, p *core.Project, r *bumpRule, x bumpRun) (version, commit string, err error) {
	if ok, err := s.ProtectedRef(ctx, p, x.Ref, false); err != nil {
		return "", "", err
	} else if !ok {
		return "", "", core.InputError("The branch " + x.Ref + " isn't protected")
	}
	repo := s.Repo(p)
	raw, err := repo.ReadFile(ctx, x.SHA, r.VersionFile, 1<<16)
	if errors.Is(err, gitx.ErrNotFound) {
		return "", "", core.InputError("There is no file " + r.VersionFile + " in the commit")
	}
	if err != nil {
		return "", "", err
	}
	if version, err = bump.Version(raw); err != nil {
		return "", "", core.InputError(r.VersionFile + ": " + err.Error())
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
	var other bumpTarget
	if r.Protocol == core.ScionRepository {
		other, err = s.scionTarget(ctx, bump.Link(r.Git), user, password, r.TargetBranch)
	} else {
		other, err = s.gitTarget(ctx, bump.Link(r.Git), user, password, r.TargetBranch)
	}
	if err != nil {
		return version, "", err
	}
	defer other.close()
	for try := 1; ; try++ {
		there, err := other.last(ctx)
		if err != nil {
			return version, "", err
		}
		files, err := s.bumpFiles(ctx, repo, x.SHA, other, there, r, version)
		if err != nil {
			return version, "", err
		}
		if len(files) == 0 {
			return version, "", nil
		}
		if changes, err := other.commit(ctx, files, by, message); err != nil || !changes {
			return version, "", err
		}
		// Read after the last state of the branch: a newer pipeline which bumps from now on makes this one be refused.
		mine, err := core.One[bool](ctx, s.Pool, `SELECT EXISTS (SELECT 1 FROM gitness_bump_rules WHERE id = $1 AND last_turn = $2 AND last_sha = $3)`, r.ID, x.Turn, x.SHA)
		if err != nil {
			return version, "", err
		}
		if !mine {
			return version, "", errSuperseded
		}
		if commit, err = other.send(ctx); err == nil {
			return version, commit, nil
		}
		if !errors.Is(err, gitx.ErrMoved) || try == 5 {
			return version, "", err
		}
	}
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
