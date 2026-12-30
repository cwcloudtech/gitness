package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"gitness-api/internal/bump"
	"gitness-api/internal/core"
	"gitness-api/internal/db"
	"gitness-api/internal/gitx"
	"gitness-api/internal/httpx"
)

const (
	mirrorKind     = "mirror"
	mirrorAttempts = 3
	mirrorTimeout  = 30 * time.Minute
	mirrorWait     = 15 * time.Second
)

// mirrorRule pushes a protected branch of a project to another repository: once its pipeline is green, or at each push
// of a project without any CI/CD.
type mirrorRule struct {
	ID, ProjectID         int64
	Enabled               bool
	Branch                string // a name, or a pattern
	Protocol              string // git or scion
	Git, Variable         string
	TargetBranches        []string // the one which has the same name without any
	LastStatus, LastError *string
	LastRef               *string
	LastSHA               *string `db:"last_sha"`
	LastPipelineID        *int64
	Turns                 map[string]int64 // by branch
	LastAt                *time.Time
	CreatedAt, UpdatedAt  time.Time
}

const mirrorColumns = `id, project_id, enabled, branch, protocol, git, variable, target_branches, last_status, last_error, last_ref, last_sha, last_pipeline_id, turns, last_at, created_at, updated_at`

// config is what a file of rules has.
func (r *mirrorRule) config() M {
	return M{"enabled": r.Enabled, "branch": r.Branch, "protocol": r.Protocol, "git": r.Git, "variable": r.Variable, "target_branches": append([]string{}, r.TargetBranches...)}
}

func (r *mirrorRule) view() M {
	v := r.config()
	merge(v, M{"id": r.ID, "last_status": r.LastStatus, "last_error": r.LastError, "last_ref": r.LastRef, "last_sha": r.LastSHA, "last_pipeline_id": r.LastPipelineID,
		"last_at": httpx.Time(r.LastAt), "created_at": httpx.Time(&r.CreatedAt), "updated_at": httpx.Time(&r.UpdatedAt)})
	return v
}

// read takes the parameters over what the rule has.
func (r *mirrorRule) read(p httpx.Params) (err error) {
	for name, field := range map[string]*string{"branch": &r.Branch, "protocol": &r.Protocol, "git": &r.Git, "variable": &r.Variable} {
		if p.Has(name) {
			*field = strings.TrimSpace(p.Str(name))
		}
	}
	r.Enabled = p.Bool("enabled", r.Enabled)
	if p.Has("target_branches") {
		r.TargetBranches = p.List("target_branches")
	}
	if r.Protocol, err = protocolOf(r.Protocol); err != nil {
		return err
	}
	if r.Git, err = bump.Address(r.Git, false); err != nil {
		return httpx.Invalid("git: " + err.Error())
	}
	if r.Branch == "" || len(r.Branch) > 255 {
		return httpx.Invalid("branch: a protected branch, or a pattern with *")
	}
	if !keyRe.MatchString(r.Variable) {
		return httpx.Invalid("variable: the name of the CI/CD variable which has the credentials")
	}
	r.TargetBranches, err = branchNames(r.TargetBranches)
	return err
}

func (s *API) saveMirrorRule(ctx context.Context, r *mirrorRule) (*mirrorRule, error) {
	args := []any{r.ProjectID, r.Enabled, r.Protocol, r.Git, r.Variable, r.TargetBranches, r.Branch}
	sql := `INSERT INTO gitness_mirror_rules (project_id, enabled, protocol, git, variable, target_branches, branch) VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING ` + mirrorColumns
	if r.ID != 0 {
		sql = `UPDATE gitness_mirror_rules SET enabled = $2, protocol = $3, git = $4, variable = $5, target_branches = $6, branch = $7, updated_at = now() WHERE project_id = $1 AND id = $8 RETURNING ` + mirrorColumns
		args = append(args, r.ID)
	}
	saved, err := core.Row[mirrorRule](ctx, s.Pool, sql, args...)
	if db.UniqueViolation(err) {
		return nil, httpx.Conflict("A mirror rule pushes this branch to this repository already: add the target branches to it")
	}
	if err == nil && saved == nil {
		return nil, httpx.NotFound("Mirror rule")
	}
	return saved, err
}

// allowMirror checks what a rule needs around it: a protected branch, and the credentials.
func (s *API) allowMirror(ctx context.Context, p *core.Project, r *mirrorRule) error {
	if ok, err := s.ProtectedRef(ctx, p, r.Branch, false); err != nil {
		return err
	} else if !ok {
		return httpx.Invalid("branch: " + r.Branch + " isn't protected. Only a protected branch can be mirrored: protect it first")
	}
	_, _, err := s.credentials(ctx, p, r.Variable)
	var why core.InputError
	if errors.As(err, &why) {
		return httpx.Invalid("variable: " + string(why))
	}
	return err
}

// MirrorRoutes adds the mirror rules.
func (s *API) MirrorRoutes() {
	const (
		tag    = "Mirror rules"
		base   = "/v1/projects/:id/mirror-rules"
		git    = "Address of the repository to push to, over HTTPS. $$CREDS stands for the credentials, and is added when it isn't there"
		fields = "branch string Protected branch to push, * is a wildcard. The default one of the project by default\nprotocol git|scion The protocol of that repository, git by default. scion is a scion project of a Gitness\ntarget_branches string[] The branches to push to, by force. Optional: the one which has the same name, without any\nenabled boolean Mirrors, true by default"
	)
	list := func(ctx context.Context, p *Project) ([]mirrorRule, error) {
		return core.Rows[mirrorRule](ctx, s.Pool, `SELECT `+mirrorColumns+` FROM gitness_mirror_rules WHERE project_id = $1 ORDER BY id`, p.ID)
	}
	find := func(c *C, p *Project) (*mirrorRule, error) {
		r, err := core.Row[mirrorRule](c.R.Context(), s.Pool, `SELECT `+mirrorColumns+` FROM gitness_mirror_rules WHERE project_id = $1 AND id::text = $2`, p.ID, c.Param("rule_id"))
		if err == nil && r == nil {
			err = httpx.NotFound("Mirror rule")
		}
		return r, err
	}
	s.Add("GET", base, tag, "The rules which push protected branches of the project to other repositories: once their pipeline is all green, or at each push without any CI/CD", "", "MirrorRule[]", s.project(Maintain, func(c *C, p *Project) error {
		rules, err := list(c.R.Context(), p)
		if err != nil {
			return err
		}
		return httpx.Slice(c, views(rules, func(r mirrorRule) M { return r.view() }))
	}))
	s.Add("GET", base+"/:rule_id", tag, "A mirror rule", "", "MirrorRule", s.project(Maintain, func(c *C, p *Project) error {
		r, err := find(c, p)
		if err != nil {
			return err
		}
		return c.OK(r.view())
	}))
	s.Add("POST", base, tag, "Add a mirror rule", "git* string "+git+"\nvariable* string The CI/CD variable which has the credentials, as USERNAME:PASSWORD\n"+fields, "MirrorRule", s.project(Maintain, func(c *C, p *Project) error {
		r := &mirrorRule{ProjectID: p.ID, Enabled: true, Branch: s.Repo(p.Project).DefaultBranch(c.R.Context())}
		if err := r.read(c.P); err != nil {
			return err
		}
		if err := s.allowMirror(c.R.Context(), p.Project, r); err != nil {
			return err
		}
		r, err := s.saveMirrorRule(c.R.Context(), r)
		if err != nil {
			return err
		}
		return c.Created(r.view())
	}))
	s.Add("PUT", base+"/:rule_id", tag, "Change a mirror rule", "git string "+git+"\nvariable string The CI/CD variable which has the credentials, as USERNAME:PASSWORD\n"+fields, "MirrorRule", s.project(Maintain, func(c *C, p *Project) error {
		r, err := find(c, p)
		if err != nil {
			return err
		}
		if err := r.read(c.P); err != nil {
			return err
		}
		if c.P.Has("branch") || c.P.Has("variable") || c.P.Bool("enabled", false) {
			if err := s.allowMirror(c.R.Context(), p.Project, r); err != nil {
				return err
			}
		}
		if r, err = s.saveMirrorRule(c.R.Context(), r); err != nil {
			return err
		}
		return c.OK(r.view())
	}))
	s.Add("POST", base+"/:rule_id/run", tag, "Mirror now the last commit of the branch, even when the rule is disabled. When the pipeline of this commit isn't all green, or is missing, the answer is 409 with ref, pipeline_id and pipeline_status, unless force is given", "force boolean Mirror even so\nref string Branch, when the one of the rule is a pattern. By default, the one of the last mirror", "MirrorRule", s.project(Maintain, func(c *C, p *Project) error {
		ctx := c.R.Context()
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
		if strings.Contains(ref, "*") || !core.WildcardMatch(r.Branch, ref) {
			return httpx.Invalid("ref: a branch which matches " + r.Branch)
		}
		run, err := s.manualMirror(ctx, p.Project, r, ref, c.P.Bool("force", false))
		if err != nil {
			return err
		}
		if r, err = core.Row[mirrorRule](ctx, s.Pool, `UPDATE gitness_mirror_rules SET last_status = 'running', last_at = now(), last_error = NULL WHERE id = $1 RETURNING `+mirrorColumns, r.ID); err != nil {
			return err
		}
		if r == nil {
			return httpx.NotFound("Mirror rule")
		}
		if err := s.queueMirror(ctx, p.ID, r.ID, run, 0); err != nil {
			return err
		}
		return c.OK(r.view())
	}))
	s.Add("DELETE", base+"/:rule_id", tag, "Delete a mirror rule. The other repository stays as it is", "", "", s.project(Maintain, func(c *C, p *Project) error {
		return s.deleted(c, "Mirror rule", `DELETE FROM gitness_mirror_rules WHERE project_id = $1 AND id::text = $2`, p.ID, c.Param("rule_id"))
	}))
	s.Add("GET", "/v1/projects/:id/mirror-rules-export", tag, "The rules as a JSON file, to import in this project or in another one. It has the names of the variables, never their values", "ids integer[] Only these rules", "MirrorRuleExport", s.project(Maintain, func(c *C, p *Project) error {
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
		c.W.Header().Set("Content-Disposition", `attachment; filename="gitness_mirror_rules.json"`)
		return c.OK(M{"kind": "gitness_mirror_rules", "mirror_rules": out})
	}))
	s.Add("POST", "/v1/projects/:id/mirror-rules-import", tag, "Add the rules of an export. One which has the branch and the repository of a rule of the project replaces it", "mirror_rules* object[] The rules of the file", "MirrorRuleImport", s.project(Maintain, func(c *C, p *Project) error {
		if _, ok := c.P["mirror_rules"].([]any); !ok {
			return httpx.Invalid("mirror_rules: this isn't an export of mirror rules")
		}
		ctx := c.R.Context()
		rules, err := list(ctx, p)
		if err != nil {
			return err
		}
		main := s.Repo(p.Project).DefaultBranch(ctx)
		created, replaced, refused := []string{}, []string{}, []M{}
		for i, x := range c.P.Maps("mirror_rules") {
			r := &mirrorRule{ProjectID: p.ID, Enabled: true, Branch: main}
			err := r.read(x)
			if err == nil {
				err = s.allowMirror(ctx, p.Project, r)
			}
			name := bump.Link(r.Git)
			if at := slices.IndexFunc(rules, func(old mirrorRule) bool { return old.Git == r.Git && old.Branch == r.Branch }); at >= 0 {
				r.ID = rules[at].ID
			}
			was := r.ID
			if err == nil {
				r, err = s.saveMirrorRule(ctx, r)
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
	s.HandleSlow(mirrorKind, func(ctx context.Context, t core.Task, p *core.Project, _ *core.User) error {
		ctx, cancel := context.WithTimeout(ctx, mirrorTimeout)
		defer cancel()
		var run bumpRun
		if err := json.Unmarshal(t.Data, &run); err != nil {
			return core.Final{Err: err}
		}
		// One at a time: the push is forced, an older one which ends last would take the branch back.
		err := s.WithLock(ctx, fmt.Sprintf("mirror:%d", t.ID), 0, func(ctx context.Context) error { return s.mirror(ctx, p, t.ID, run) })
		if errors.Is(err, core.ErrLocked) {
			return s.queueMirror(ctx, p.ID, t.ID, run, mirrorWait)
		}
		return err
	})
}

// queueMirrors starts the rules of a branch when its pipeline is all green, as queueBumps.
func (s *API) queueMirrors(ctx context.Context, p *core.Project, x *pipeline) error {
	if !x.Protected || x.Tag || x.MergeRequestID != nil || x.Source == parentSource {
		return nil
	}
	rules, err := s.mirrorsOf(ctx, p, x.Ref)
	if err != nil || len(rules) == 0 {
		return err
	}
	if green, err := s.allGreen(ctx, x); err != nil || !green {
		return err
	}
	for _, r := range rules {
		if err := s.queueMirror(ctx, p.ID, r.ID, bumpRun{Ref: x.Ref, SHA: x.SHA, Pipeline: x.ID, Turn: x.ID}, 0); err != nil {
			return err
		}
	}
	return nil
}

// mirrorPush starts the rules of a branch at a push, for a project without any CI/CD.
func (s *API) mirrorPush(ctx context.Context, p *core.Project, ref, sha string) error {
	rules, err := s.mirrorsOf(ctx, p, ref)
	if err != nil || len(rules) == 0 {
		return err
	}
	if ok, err := s.ProtectedRef(ctx, p, ref, false); err != nil || !ok {
		return err
	}
	latest, err := core.One[int64](ctx, s.Pool, `SELECT coalesce(max(id), 0) FROM p_ci_pipelines WHERE project_id = $1`, p.ID)
	if err != nil {
		return err
	}
	for _, r := range rules {
		if err := s.queueMirror(ctx, p.ID, r.ID, bumpRun{Ref: ref, SHA: sha, Turn: max(latest, r.Turns[ref])}, 0); err != nil {
			return err
		}
	}
	return nil
}

func (s *API) mirrorsOf(ctx context.Context, p *core.Project, ref string) ([]mirrorRule, error) {
	rules, err := core.Rows[mirrorRule](ctx, s.Pool, `SELECT `+mirrorColumns+` FROM gitness_mirror_rules WHERE project_id = $1 AND enabled ORDER BY id`, p.ID)
	return slices.DeleteFunc(rules, func(r mirrorRule) bool { return !core.WildcardMatch(r.Branch, ref) }), err
}

func (s *API) queueMirror(ctx context.Context, project, id int64, run bumpRun, delay time.Duration) error {
	return s.Enqueue(ctx, s.Pool, mirrorKind, core.Task{Project: project, ID: id}.With(run), core.Options{Key: fmt.Sprintf("mirror:%d:%d:%s:%t", id, run.Turn, run.SHA, run.Manual), Attempts: mirrorAttempts, Delay: delay})
}

// manualMirror is a run on the last commit of a branch. Without force, it refuses a commit whose
// pipeline isn't all green, or isn't there: the caller asks a confirmation.
func (s *API) manualMirror(ctx context.Context, p *core.Project, r *mirrorRule, ref string, force bool) (run bumpRun, err error) {
	if err := s.allowMirror(ctx, p, r); err != nil {
		return run, err
	}
	run = bumpRun{Ref: ref, Manual: true}
	if run.SHA, err = s.Repo(p).Resolve(ctx, "refs/heads/"+run.Ref); errors.Is(err, gitx.ErrNotFound) {
		return run, httpx.Invalid("There is no branch " + ref)
	} else if err != nil {
		return run, err
	}
	latest := int64(0)
	run.Pipeline, latest, err = s.greenCommit(ctx, p, run, force, "The last commit of "+run.Ref, "mirror")
	run.Turn = max(latest, r.Turns[ref])
	return run, err
}

// mirror does a rule for a commit, and writes down what became of it.
func (s *API) mirror(ctx context.Context, p *core.Project, id int64, x bumpRun) error {
	if x.Pipeline == 0 && !x.Manual { // a push: without pipelines, only the branch tells which one is the last
		if last, err := s.Repo(p).Resolve(ctx, "refs/heads/"+x.Ref); err != nil && !errors.Is(err, gitx.ErrNotFound) {
			return err
		} else if last != x.SHA {
			return nil
		}
	}
	r, err := core.Row[mirrorRule](ctx, s.Pool, `UPDATE gitness_mirror_rules SET last_status = 'running', last_pipeline_id = nullif($2, 0::bigint), turns = turns || jsonb_build_object($4::text, $3::bigint), last_ref = $4, last_sha = $5, last_at = now(), last_error = NULL
		WHERE id = $1 AND (enabled OR $6) AND coalesce((turns->>$4::text)::bigint, 0) <= $3 RETURNING `+mirrorColumns, id, x.Pipeline, x.Turn, x.Ref, x.SHA, x.Manual)
	if err != nil || r == nil {
		return err
	}
	if len(r.TargetBranches) == 0 {
		r.TargetBranches = []string{x.Ref}
	}
	about := fmt.Sprintf("project = %s, %s, to = %s, branches = %s", p.FullPath, x, bump.Link(r.Git), strings.Join(r.TargetBranches, ", "))
	s.ruleStarted(ctx, p, "MIRROR", about)
	changed, err := s.runMirror(ctx, p, r, x)
	status, why := "success", ""
	switch {
	case err != nil:
		status, why = "failed", targetProblem(err, r.Variable, "mirror")
	case !changed:
		status = "unchanged"
	}
	after, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	if _, e := s.Pool.Exec(after, `UPDATE gitness_mirror_rules SET last_status = $3, last_error = nullif($4, ''), last_at = now() WHERE id = $1 AND (turns->>$6::text)::bigint = $2 AND last_sha = $5 AND last_ref = $6`, r.ID, x.Turn, status, why, x.SHA, x.Ref); e != nil {
		return e
	}
	s.ruleEnded(ctx, p, "MIRROR", err, status, why, about)
	if final(err) {
		return core.Final{Err: err}
	}
	return err
}

// runMirror pushes a commit to each branch of the other repository. False when they all have it already.
func (s *API) runMirror(ctx context.Context, p *core.Project, r *mirrorRule, x bumpRun) (changed bool, err error) {
	if ok, err := s.ProtectedRef(ctx, p, x.Ref, false); err != nil {
		return false, err
	} else if !ok {
		return false, core.InputError("The branch " + x.Ref + " isn't protected")
	}
	user, password, err := s.credentials(ctx, p, r.Variable)
	if err != nil {
		return false, err
	}
	link := bump.Link(r.Git)
	if err := s.reach(ctx, link); err != nil {
		return false, err
	}
	if r.Protocol == core.ScionRepository {
		// Gitness makes the same changeset from the same commit, so git sends the whole history as it is.
		if err := s.scionProject(ctx, link, password); err != nil {
			return false, err
		}
	}
	repo, done, err := s.Repo(p).Beside(ctx, x.SHA)
	if err != nil {
		return false, err
	}
	defer done()
	remote := gitx.Remote{URL: link, User: user, Token: password, VerifyTLS: true}
	failed := branchErrors{}
	for _, b := range r.TargetBranches { // one which fails doesn't stop the others
		there, err := repo.RemoteBranch(ctx, remote, b)
		if err == nil && there != x.SHA {
			err = repo.Overwrite(ctx, remote, x.SHA, b)
			changed = changed || err == nil
		}
		var e *gitx.Error
		if errors.As(err, &e) && strings.Contains(e.Stderr, "[remote rejected]") && !strings.Contains(e.Stderr, "lock ref") {
			err = core.InputError(targetProblem(err, r.Variable, "mirror")) // a protected branch: another try says the same
		}
		if err != nil {
			failed = append(failed, branchError{b, err})
		}
	}
	switch {
	case len(failed) == 0:
		return changed, nil
	case len(r.TargetBranches) == 1:
		return false, failed[0].err
	}
	return changed, failed
}

// scionProject checks that an address is a scion project of a gitness.
func (s *API) scionProject(ctx context.Context, link, password string) error {
	u, err := url.Parse(link)
	if err != nil {
		return err
	}
	var p struct {
		Type string `json:"repository_type"`
	}
	if err := s.askGitness(ctx, http.MethodGet, u.Scheme+"://"+u.Host+"/api/v4/projects/"+url.PathEscape(strings.TrimSuffix(strings.Trim(u.Path, "/"), ".git")), password, &p); err != nil {
		return err
	}
	if p.Type != core.ScionRepository {
		return errNotScion
	}
	return nil
}
