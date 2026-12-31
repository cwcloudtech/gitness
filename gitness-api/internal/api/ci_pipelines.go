package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/ci"
	"gitness-api/internal/core"
	"gitness-api/internal/httpx"
)

func (s *API) lastPipeline(ctx context.Context, p *core.Project, sha string) (M, error) {
	w := &core.Where{}
	w.Add("p.project_id = ? AND p.sha = ? AND p.source <> 12", p.ID, sha)
	list, err := pipelines(ctx, s.Pool, w, "ORDER BY p.id DESC LIMIT 1")
	if err != nil || len(list) == 0 {
		return nil, err
	}
	return s.shortPipeline(p.FullPath, &list[0]), nil
}

// headPipeline is the last pipeline of a merge request, for its last commit.
func (s *API) headPipeline(ctx context.Context, m *mergeRequest) (M, error) {
	if m.HeadPipelineID == nil {
		return nil, nil
	}
	pipe, err := pipelineByID(ctx, s.Pool, *m.HeadPipelineID)
	if err != nil || pipe == nil || pipe.SHA != core.Deref(m.HeadSHA) {
		return nil, err
	}
	p, err := s.ProjectByID(ctx, pipe.ProjectID)
	if err != nil || p == nil {
		return nil, err
	}
	return s.fullPipeline(ctx, p.FullPath, pipe)
}

// mayRunOn tells whether someone may start jobs on a branch or a tag: the protected ones
// give the protected variables.
func (s *API) mayRunOn(ctx context.Context, p *core.Project, u *core.User, ref string, tag bool) (bool, error) {
	level, err := s.ProjectAccess(ctx, u, p)
	if err != nil || level < core.Developer {
		return false, err
	}
	protected, err := s.ProtectedRef(ctx, p, ref, tag)
	if err != nil || !protected {
		return err == nil, err
	}
	change := core.RefChange{Old: noSHA, New: "1", Ref: "refs/heads/" + ref}
	if tag {
		change.Ref = "refs/tags/" + ref
	}
	err = s.CanUpdateRef(ctx, p, u, level, change, true, func() bool { return false })
	var no core.InputError
	if errors.As(err, &no) {
		return false, nil
	}
	return err == nil, err
}

// refusal422 turns the refusal of a pipeline into an answer.
func refusal422(err error) error {
	var why *refused
	if errors.As(err, &why) {
		return httpx.Invalid(M{"base": why.list})
	}
	var in core.InputError
	if errors.As(err, &in) {
		return inputAnswer(string(in))
	}
	return err
}

func inputAnswer(s string) error {
	if code, _, ok := strings.Cut(s, " "); ok {
		if n, err := strconv.Atoi(code); err == nil && n >= 400 && n < 500 {
			return httpx.Fail(n, s)
		}
	}
	return httpx.Invalid(s)
}

func (s *API) aPipeline(ability Ability, h func(c *C, p *Project, x *pipeline) error) httpx.Handler {
	return s.project(ReadProject, func(c *C, p *Project) error {
		if !p.Can(ReadBuilds) || !p.Can(ability) {
			return httpx.Forbidden("")
		}
		id, err := intParam(c, "pipeline_id")
		if err != nil {
			return err
		}
		x, err := pipelineByID(c.R.Context(), s.Pool, id)
		if err != nil {
			return err
		}
		if x == nil || x.ProjectID != p.ID {
			return httpx.NotFound("")
		}
		if ability == Develop {
			ok, err := s.mayRunOn(c.R.Context(), p.Project, p.User, x.Ref, x.Tag)
			if err != nil {
				return err
			}
			if !ok {
				return httpx.Forbidden("")
			}
		}
		return h(c, p, x)
	})
}

func (s *API) aJob(ability Ability, h func(c *C, p *Project, b *build) error) httpx.Handler {
	return s.project(ReadProject, func(c *C, p *Project) error {
		if !p.Can(ReadBuilds) || !p.Can(ability) {
			return httpx.Forbidden("")
		}
		id, err := intParam(c, "job_id")
		if err != nil {
			return err
		}
		b, err := buildByID(c.R.Context(), s.Pool, id)
		if err != nil {
			return err
		}
		if b == nil || b.ProjectID != p.ID || b.Type == "GenericCommitStatus" {
			return httpx.NotFound("")
		}
		if ability == Develop {
			ok, err := s.mayRunOn(c.R.Context(), p.Project, p.User, b.Ref, b.Tag)
			if err != nil {
				return err
			}
			if !ok {
				return httpx.Forbidden("")
			}
		}
		return h(c, p, b)
	})
}

// oneJob answers a job as it is now, once something has changed it.
func (s *API) oneJob(c *C, p *Project, b *build, status int) error {
	b, err := buildByID(c.R.Context(), s.Pool, b.ID)
	if err != nil || b == nil {
		return err
	}
	return s.showJob(c, p, b, status)
}

// showJob answers a job which has just been read.
func (s *API) showJob(c *C, p *Project, b *build, status int) error {
	v, err := s.jobViews(c.R.Context(), p.Project, []build{*b})
	if err != nil {
		return err
	}
	if len(v) == 0 {
		return httpx.NotFound("")
	}
	if r, ok := v[0]["runner"].(M); ok && b.RunnerID != nil {
		owned, err := s.ownedRunners(c.R.Context(), p.User, *b.RunnerID)
		if err != nil {
			return err
		}
		r["user_is_owner"] = owned[*b.RunnerID]
	}
	return c.JSON(status, v[0])
}

func scopeOf(c *C, w *core.Where) error {
	scope := c.P.List("scope")
	if len(scope) == 0 {
		return nil
	}
	for _, x := range scope {
		if _, ok := stageStatuses[x]; !ok {
			return httpx.Invalid(M{"error": "scope contains invalid value: " + x})
		}
	}
	w.Add("b.status = ANY(?)", scope)
	return nil
}

func (s *API) listJobs(c *C, p *Project, w *core.Where, order string, extra func([]build, []M) error) error {
	ctx, page := c.R.Context(), c.Page()
	if err := scopeOf(c, w); err != nil {
		return err
	}
	total, err := core.One[int](ctx, s.Pool, `SELECT count(*)::int FROM p_ci_builds b WHERE `+w.SQL(), w.Args...)
	if err != nil {
		return err
	}
	list, err := builds(ctx, s.Pool, w, order+fmt.Sprintf(` LIMIT %d OFFSET %d`, page.PerPage, page.Offset()))
	if err != nil {
		return err
	}
	v, err := s.jobViews(ctx, p.Project, list)
	if err != nil {
		return err
	}
	if extra != nil {
		if err := extra(list, v); err != nil {
			return err
		}
	}
	return c.Paginated(page, total, v)
}

// withNeeds adds the jobs each one waits for: null follows the stages.
func (s *API) withNeeds(ctx context.Context) func([]build, []M) error {
	return func(list []build, v []M) error {
		type row struct {
			BuildID int64
			Name    string
		}
		var ids []int64
		dag := map[int64]bool{}
		for i := range list {
			ids = append(ids, list[i].ID)
			dag[list[i].ID] = list[i].dag()
		}
		rows, err := core.Rows[row](ctx, s.Pool, `SELECT build_id, name FROM p_ci_build_needs WHERE build_id = ANY($1) ORDER BY id`, ids)
		if err != nil {
			return err
		}
		needs := map[int64][]string{}
		for _, r := range rows {
			needs[r.BuildID] = append(needs[r.BuildID], r.Name)
		}
		for _, m := range v {
			id := m["id"].(int64)
			switch {
			case !dag[id]:
				m["needs"] = nil
			case needs[id] == nil:
				m["needs"] = []string{}
			default:
				m["needs"] = needs[id]
			}
		}
		return nil
	}
}

// readVariables reads variables as a list of {key, value, variable_type} or as a hash.
func readVariables(c *C, name string) (varList, error) {
	out := varList{}
	add := func(k string, p httpx.Params) error {
		if !keyRe.MatchString(k) {
			return httpx.Invalid(M{"base": []string{"The variable " + k + " is invalid"}})
		}
		out = append(out, ciVar{Key: k, Value: p.Str("value"), File: p.Str("variable_type") == "file", Raw: p.Bool("raw", false)})
		return nil
	}
	if list := c.P.Maps(name); len(list) > 0 {
		for _, v := range list {
			if err := add(v.Str("key"), v); err != nil {
				return nil, err
			}
		}
		return out, nil
	}
	m := c.P.Map(name)
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		if err := add(k, httpx.Params{"value": m.Str(k)}); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func readInputs(c *C) *ci.Map {
	if m := c.P.Map("inputs"); len(m) > 0 {
		x, _ := ci.FromJSON(map[string]any(m)).(*ci.Map)
		return x
	}
	return nil
}

// mayGiveVariables applies the role a project asks to override the variables.
func (s *API) mayGiveVariables(ctx context.Context, p *Project, given varList) error {
	if len(given) == 0 {
		return nil
	}
	role, err := core.One[int](ctx, s.Pool, `SELECT coalesce((SELECT pipeline_variables_minimum_override_role FROM project_ci_cd_settings WHERE project_id = $1), 3)::int`, p.ID)
	if err != nil {
		return err
	}
	// 1 no one, 2 developer, 3 maintainer, 4 owner: the default of the column is for the new projects of GitLab.
	least := map[int]int{1: 1 << 20, 2: core.Developer, 3: core.Maintainer, 4: core.Owner}[role]
	if p.Level < least {
		return httpx.Invalid(M{"base": []string{"Insufficient permissions to set pipeline variables"}})
	}
	return nil
}

func (s *API) startPipeline(ctx context.Context, p *core.Project, u *core.User, ref, source string, given varList, inputs *ci.Map, more func(n *newPipeline)) (*pipeline, error) {
	name, sha, tag, err := s.refFor(ctx, p, ref)
	if errors.Is(err, errNoRef) {
		return nil, refuse("", "Reference not found")
	}
	if err != nil {
		return nil, err
	}
	ok, err := s.mayRunOn(ctx, p, u, name, tag)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, refuse("", "You do not have sufficient permission to run a pipeline on '%s'. Please select a different branch or contact your administrator for assistance.", name)
	}
	n := newPipeline{Project: p, User: u, Ref: name, SHA: sha, Tag: tag, Source: source, Given: given, Inputs: inputs}
	if more != nil {
		more(&n)
	}
	return s.CreatePipeline(ctx, n)
}

func (s *API) sendTrace(c *C, p *Project, b *build) error {
	ctx := c.R.Context()
	if !p.Can(Develop) {
		hidden, err := core.One[bool](ctx, s.Pool, `SELECT coalesce((SELECT debug_trace_enabled FROM p_ci_builds WHERE id = $1), false)`, b.ID)
		if err != nil {
			return err
		}
		if hidden {
			return httpx.Forbidden("You must have developer access to the project when CI_DEBUG_TRACE is enabled")
		}
	}
	f, size, err := s.openTrace(ctx, b, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	h := c.W.Header()
	h.Set("Content-Type", "text/plain; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	if size == 0 {
		h.Set("Content-Length", "0")
		c.W.WriteHeader(200)
		return nil
	}
	http.ServeContent(c.W, c.R, "", time.Time{}, f)
	return nil
}

func (s *API) jobRoutes() {
	const tag = "Jobs"
	s.Add("GET", "/projects/:id/jobs", tag, "List the jobs of a project", "scope string[] Statuses\nref string Branch or tag\nwith_artifacts boolean Only the ones which have files or reports, besides their log", "Job[]", s.project(ReadBuilds, func(c *C, p *Project) error {
		w := &core.Where{}
		w.Add("b.project_id = ? AND b.type = 'Ci::Build' AND NOT coalesce(b.retried, false)", p.ID)
		if c.P.Bool("with_artifacts", false) { // neither the metadata of the archive nor the log
			w.Add("EXISTS (SELECT 1 FROM p_ci_job_artifacts a WHERE a.job_id = b.id AND a.partition_id = b.partition_id AND a.file_type NOT IN (2, 3))")
		}
		if r := c.P.Str("ref"); r != "" {
			w.Add("b.ref = ?", r)
		}
		return s.listJobs(c, p, w, "ORDER BY b.id DESC", nil)
	}))
	s.Add("GET", "/projects/:id/jobs/:job_id", tag, "Get a job", "", "Job", s.aJob(ReadBuilds, func(c *C, p *Project, b *build) error { return s.showJob(c, p, b, 200) }))
	s.Add("GET", "/projects/:id/jobs/:job_id/trace", tag, "Get the log of a job", "", "", s.aJob(ReadBuilds, s.sendTrace))
	s.Add("GET", "/job", tag, "Get the job of a job token", "", "Job", func(c *C) error {
		x := core.AuthOf(c)
		if x.Job == nil {
			return httpx.Unauthorized()
		}
		p, err := s.ProjectByID(c.R.Context(), x.Job.ProjectID)
		if err != nil || p == nil {
			return err
		}
		return s.oneJob(c, &Project{Project: p, User: x.User}, &build{ID: x.Job.ID}, 200)
	})
	s.Add("POST", "/projects/:id/jobs/:job_id/cancel", tag, "Cancel a job", "force boolean Without waiting for the runner", "Job", s.aJob(Develop, func(c *C, p *Project, b *build) error {
		force := c.P.Bool("force", false)
		if finished(b.Status) || b.Status == "canceling" && !force {
			return httpx.Fail(422, "Job cannot be canceled")
		}
		if err := s.ciTx(c.R.Context(), b.PipelineID, func(tx pgx.Tx, x *pipeline) error {
			b, err := buildByID(c.R.Context(), tx, b.ID)
			if err != nil || b == nil || finished(b.Status) {
				return err
			}
			return s.cancelJob(c.R.Context(), tx, x, b, force)
		}); err != nil {
			return err
		}
		return s.oneJob(c, p, b, 201)
	}))
	s.Add("POST", "/projects/:id/jobs/:job_id/retry", tag, "Run a job again", "", "Job", s.aJob(Develop, func(c *C, p *Project, b *build) error {
		n, err := s.retryJob(c.R.Context(), b, p.User, nil)
		if err != nil {
			return refusal422(err)
		}
		return s.oneJob(c, p, n, 201)
	}))
	s.Add("POST", "/projects/:id/jobs/:job_id/play", tag, "Start a manual job", "job_variables_attributes object[] Variables: key, value", "Job", s.aJob(Develop, func(c *C, p *Project, b *build) error {
		given, err := readVariables(c, "job_variables_attributes")
		if err != nil {
			return err
		}
		if err := s.mayGiveVariables(c.R.Context(), p, given); err != nil {
			return err
		}
		n, err := s.playJob(c.R.Context(), b, p.User, given)
		if err != nil {
			return refusal422(err)
		}
		return s.oneJob(c, p, n, 200)
	}))
	s.Add("POST", "/projects/:id/jobs/:job_id/erase", tag, "Erase the log and the files of a job", "", "Job", s.aJob(Develop, func(c *C, p *Project, b *build) error {
		if !p.Can(Maintain) && core.Deref(b.UserID) != p.User.ID {
			return httpx.Forbidden("")
		}
		if !finished(b.Status) || b.ErasedAt != nil {
			return httpx.Forbidden("Job is not erasable!")
		}
		if err := s.eraseJob(c.R.Context(), b, p.User); err != nil {
			return err
		}
		return s.oneJob(c, p, b, 201)
	}))

	const files = "Job artifacts"
	s.Add("GET", "/projects/:id/jobs/:job_id/artifacts", files, "Download the files of a job", "file_type string Report (default: archive)", "", s.aJob(ReadProject, s.sendArtifacts))
	s.Add("GET", "/projects/:id/jobs/:job_id/artifacts/tree", files, "List the files of a job", "path string Directory\nrecursive boolean With the subdirectories", "", s.aJob(ReadProject, s.artifactTree))
	s.Add("GET", "/projects/:id/jobs/:job_id/artifacts/*", files, "Download one file of a job", "", "", s.aJob(ReadProject, func(c *C, p *Project, b *build) error { return s.sendEntry(c, p, b, c.Param("*")) }))
	byRef := func(h func(c *C, p *Project, b *build) error) httpx.Handler {
		return s.project(ReadBuilds, func(c *C, p *Project) error {
			name, err := need(c, "job")
			if err != nil {
				return err
			}
			b, err := s.lastJob(c.R.Context(), p, c.Param("ref_name"), name)
			if err != nil {
				return err
			}
			return h(c, p, b)
		})
	}
	s.Add("GET", "/projects/:id/jobs/artifacts/:ref_name/download", files, "Download the last files of a branch", "job* string Name of the job", "", byRef(s.sendArtifacts))
	s.Add("GET", "/projects/:id/jobs/artifacts/:ref_name/raw/*", files, "Download one of the last files of a branch", "job* string Name of the job", "", byRef(func(c *C, p *Project, b *build) error { return s.sendEntry(c, p, b, c.Param("*")) }))
	s.Add("POST", "/projects/:id/jobs/:job_id/artifacts/keep", files, "Keep the files of a job for ever", "", "Job", s.aJob(Develop, func(c *C, p *Project, b *build) error {
		t, err := s.Pool.Exec(c.R.Context(), `UPDATE p_ci_job_artifacts SET expire_at = NULL WHERE job_id = $1 AND file_type <> 3`, b.ID)
		if err == nil && t.RowsAffected() == 0 {
			return httpx.NotFound("")
		}
		if err == nil {
			_, err = s.Pool.Exec(c.R.Context(), `UPDATE p_ci_builds SET artifacts_expire_at = NULL WHERE id = $1`, b.ID)
		}
		if err != nil {
			return err
		}
		return s.oneJob(c, p, b, 200)
	}))
	s.Add("DELETE", "/projects/:id/jobs/:job_id/artifacts", files, "Delete the files of a job", "", "", s.aJob(Maintain, func(c *C, _ *Project, b *build) error {
		if _, err := s.deleteArtifacts(c.R.Context(), `a.job_id = $1 AND a.file_type <> 3`, b.ID); err != nil {
			return err
		}
		return c.NoContent()
	}))
	s.Add("DELETE", "/projects/:id/artifacts", files, "Delete the files of the jobs of a project", "", "", s.project(Maintain, func(c *C, p *Project) error {
		if _, err := s.Pool.Exec(c.R.Context(), `UPDATE p_ci_job_artifacts a SET expire_at = now() WHERE project_id = $1 AND file_type <> 3 AND locked <> 1`, p.ID); err != nil {
			return err
		}
		return c.JSON(202, M{"message": "202 Accepted"})
	}))
}

func (s *API) pipelineRoutes() {
	const tag = "Pipelines"
	list := func(c *C, p *Project, w *core.Where) error {
		ctx, page := c.R.Context(), c.Page()
		if v := c.P.Str("status"); v != "" {
			w.Add("p.status = ?", v)
		}
		switch c.P.Str("scope") {
		case "running", "pending":
			w.Add("p.status = ?", c.P.Str("scope"))
		case "finished":
			w.Add("p.status IN ('success', 'failed', 'canceled')")
		case "branches":
			w.Add("NOT p.tag AND p.id IN (SELECT max(id) FROM p_ci_pipelines WHERE project_id = ? AND NOT tag GROUP BY ref)", p.ID)
		case "tags":
			w.Add("p.tag AND p.id IN (SELECT max(id) FROM p_ci_pipelines WHERE project_id = ? AND tag GROUP BY ref)", p.ID)
		}
		for name, col := range map[string]string{"ref": "p.ref", "sha": "p.sha", "name": "md.name"} {
			if v := c.P.Str(name); v != "" {
				w.Add(col+" = ?", v)
			}
		}
		if v := c.P.Str("source"); v != "" {
			w.Add("p.source = ?", pipelineSources[v])
		}
		if v := c.P.Str("username"); v != "" {
			w.Add("p.user_id = (SELECT id FROM users WHERE lower(username) = lower(?))", v)
		}
		if c.P.Has("yaml_errors") {
			w.Add("(p.yaml_errors IS NOT NULL) = ?", c.P.Bool("yaml_errors", true))
		}
		for name, cond := range map[string]string{"updated_before": "p.updated_at < ?", "updated_after": "p.updated_at > ?", "created_before": "p.created_at < ?", "created_after": "p.created_at > ?"} {
			if t := httpx.ParseTime(c.P.Str(name)); t != nil {
				w.Add(cond, *t)
			}
		}
		for name, col := range map[string]string{"iids": "p.iid", "ids": "p.id"} {
			if v := c.P.Ints(name); len(v) > 0 {
				w.Add(col+" = ANY(?)", v)
			}
		}
		by := map[string]string{"status": "p.status", "ref": "p.ref", "updated_at": "p.updated_at", "user_id": "p.user_id"}[c.P.Str("order_by")]
		dir := "DESC"
		if strings.EqualFold(c.P.Str("sort"), "asc") {
			dir = "ASC"
		}
		order := "ORDER BY p.id " + dir
		if by != "" {
			order = "ORDER BY " + by + " " + dir + ", p.id " + dir
		}
		total, err := core.One[int](ctx, s.Pool, `SELECT count(*)::int FROM p_ci_pipelines p LEFT JOIN ci_pipeline_metadata md ON md.pipeline_id = p.id WHERE `+w.SQL(), w.Args...)
		if err != nil {
			return err
		}
		found, err := pipelines(ctx, s.Pool, w, order+fmt.Sprintf(" LIMIT %d OFFSET %d", page.PerPage, page.Offset()))
		if err != nil {
			return err
		}
		out := make([]M, len(found))
		for i := range found {
			path := p.FullPath
			if found[i].ProjectID != p.ID { // a merge request from a fork
				x, err := s.ProjectByID(ctx, found[i].ProjectID)
				if err != nil {
					return err
				}
				if x != nil {
					path = x.FullPath
				}
			}
			out[i] = s.shortPipeline(path, &found[i])
		}
		return c.Paginated(page, total, out)
	}
	s.listPipelines = list
	one := func(c *C, p *Project, x *pipeline, status int) error {
		x, err := pipelineByID(c.R.Context(), s.Pool, x.ID)
		if err != nil || x == nil {
			return err
		}
		v, err := s.fullPipeline(c.R.Context(), p.FullPath, x)
		if err != nil {
			return err
		}
		return c.JSON(status, v)
	}
	s.Add("GET", "/projects/:id/pipelines", tag, "List the pipelines", "scope running|pending|finished|branches|tags Scope\nstatus string Status\nref string Branch or tag\nsha string Commit\nsource string What started it\nusername string Who started it\nname string Name\nyaml_errors boolean With a wrong configuration\nupdated_before datetime Before\nupdated_after datetime After\ncreated_before datetime Before\ncreated_after datetime After\norder_by id|status|ref|updated_at|user_id Order\nsort asc|desc Direction", "Pipeline[]", s.project(ReadBuilds, func(c *C, p *Project) error {
		w := &core.Where{}
		w.Add("p.project_id = ?", p.ID)
		if c.P.Str("source") == "" {
			w.Add("p.source <> 12")
		}
		return list(c, p, w)
	}))
	s.Add("POST", "/projects/:id/pipeline", tag, "Start a pipeline", "ref* string Branch or tag\nvariables object[] Variables: key, value, variable_type\ninputs object Inputs of the configuration", "Pipeline", s.project(Develop, func(c *C, p *Project) error {
		ref, err := need(c, "ref")
		if err != nil {
			return err
		}
		given, err := readVariables(c, "variables")
		if err != nil {
			return err
		}
		if err := s.mayGiveVariables(c.R.Context(), p, given); err != nil {
			return err
		}
		source := "api"
		if core.AuthOf(c).Session != nil {
			source = "web"
		}
		x, err := s.startPipeline(c.R.Context(), p.Project, p.User, ref, source, given, readInputs(c), nil)
		if err != nil {
			return refusal422(err)
		}
		if x.YAMLErrors != nil {
			return httpx.Invalid(M{"base": strings.Split(*x.YAMLErrors, "\n")})
		}
		return one(c, p, x, 201)
	}))
	s.Add("GET", "/projects/:id/pipelines/latest", tag, "Get the last pipeline of a branch", "ref string Branch or tag (default: the default branch)", "Pipeline", s.project(ReadBuilds, func(c *C, p *Project) error {
		ref := c.P.Str("ref")
		if ref == "" {
			ref = s.Repo(p.Project).DefaultBranch(c.R.Context())
		}
		_, sha, _, err := s.refFor(c.R.Context(), p.Project, ref)
		if err != nil {
			return httpx.Forbidden("")
		}
		w := &core.Where{}
		w.Add("p.project_id = ? AND p.ref = ? AND p.sha = ? AND p.source <> 12", p.ID, ref, sha)
		found, err := pipelines(c.R.Context(), s.Pool, w, "ORDER BY p.id DESC LIMIT 1")
		if err != nil {
			return err
		}
		if len(found) == 0 {
			return httpx.Forbidden("")
		}
		return one(c, p, &found[0], 200)
	}))
	s.Add("GET", "/projects/:id/pipelines/:pipeline_id", tag, "Get a pipeline", "", "Pipeline", s.aPipeline(ReadBuilds, func(c *C, p *Project, x *pipeline) error { return one(c, p, x, 200) }))
	jobs := func(kind string) httpx.Handler {
		return s.aPipeline(ReadBuilds, func(c *C, p *Project, x *pipeline) error {
			w := &core.Where{}
			w.Add("b.commit_id = ? AND b.partition_id = ? AND b.type = ?", x.ID, x.PartitionID, kind)
			if !c.P.Bool("include_retried", false) {
				w.Add("NOT coalesce(b.retried, false)")
			}
			return s.listJobs(c, p, w, "ORDER BY b.stage_idx, b.id", s.withNeeds(c.R.Context()))
		})
	}
	s.Add("GET", "/projects/:id/pipelines/:pipeline_id/jobs", tag, "List the jobs of a pipeline", "scope string[] Statuses\ninclude_retried boolean With the former tries", "Job[]", jobs("Ci::Build"))
	s.Add("GET", "/projects/:id/pipelines/:pipeline_id/bridges", tag, "List the trigger jobs of a pipeline", "scope string[] Statuses", "Job[]", jobs("Ci::Bridge"))
	s.Add("GET", "/projects/:id/pipelines/:pipeline_id/trigger_jobs", tag, "List the trigger jobs of a pipeline", "scope string[] Statuses", "Job[]", jobs("Ci::Bridge"))
	s.Add("GET", "/projects/:id/pipelines/:pipeline_id/variables", tag, "List the variables given to a pipeline", "", "Variable[]", s.aPipeline(ReadBuilds, func(c *C, p *Project, x *pipeline) error {
		if !p.Can(Maintain) && core.Deref(x.UserID) != core.Deref(userID(p.User)) {
			return httpx.Forbidden("")
		}
		list, err := s.pipelineVariables(c.R.Context(), x.ID)
		if err != nil {
			return err
		}
		out := []M{}
		for _, v := range list {
			out = append(out, varView(v))
		}
		return c.OK(out)
	}))
	report := func(cases bool) httpx.Handler {
		return s.aPipeline(ReadBuilds, func(c *C, p *Project, x *pipeline) error {
			v, err := s.testReport(c.R.Context(), p.Project, x, cases)
			if err != nil {
				return err
			}
			return c.OK(v)
		})
	}
	s.Add("GET", "/projects/:id/pipelines/:pipeline_id/test_report", tag, "Get the tests of a pipeline", "", "", report(true))
	s.Add("GET", "/projects/:id/pipelines/:pipeline_id/test_report_summary", tag, "Get the sums of the tests of a pipeline", "", "", report(false))
	s.Add("DELETE", "/projects/:id/pipelines/:pipeline_id", tag, "Delete a pipeline, its jobs and its files", "", "", s.aPipeline(Own, func(c *C, _ *Project, x *pipeline) error {
		if err := s.destroyPipeline(c.R.Context(), x.ID); err != nil {
			return err
		}
		return c.NoContent()
	}))
	s.Add("PUT", "/projects/:id/pipelines/:pipeline_id/metadata", tag, "Rename a pipeline", "name* string Name", "Pipeline", s.aPipeline(Develop, func(c *C, p *Project, x *pipeline) error {
		name, err := need(c, "name")
		if err != nil {
			return err
		}
		if len([]rune(name)) > 255 {
			return httpx.Invalid(M{"name": []string{"is too long (maximum is 255 characters)"}})
		}
		if _, err := s.Pool.Exec(c.R.Context(), `INSERT INTO ci_pipeline_metadata (project_id, pipeline_id, name, partition_id) VALUES ($1, $2, $3, $4) ON CONFLICT (pipeline_id) DO UPDATE SET name = excluded.name`, p.ID, x.ID, name, x.PartitionID); err != nil {
			return err
		}
		return one(c, p, x, 200)
	}))
	s.Add("POST", "/projects/:id/pipelines/:pipeline_id/retry", tag, "Run the failed jobs again", "", "Pipeline", s.aPipeline(Develop, func(c *C, p *Project, x *pipeline) error {
		if err := s.retryPipeline(c.R.Context(), x.ID, p.User); err != nil {
			return refusal422(err)
		}
		return one(c, p, x, 201)
	}))
	s.Add("POST", "/projects/:id/pipelines/:pipeline_id/cancel", tag, "Cancel a pipeline", "", "Pipeline", s.aPipeline(Develop, func(c *C, p *Project, x *pipeline) error {
		if err := s.cancelPipeline(c.R.Context(), x.ID); err != nil {
			return err
		}
		return one(c, p, x, 200)
	}))
	s.Add("GET", "/projects/:id/merge_requests/:merge_request_iid/pipelines", tag, "List the pipelines of a merge request", "", "Pipeline[]", s.aMerge(func(c *C, p *Project, m *mergeRequest) error {
		if !p.Can(ReadBuilds) {
			return httpx.Forbidden("")
		}
		w := &core.Where{}
		w.Add("(p.merge_request_id = ? OR p.project_id = ? AND p.ref = ? AND NOT p.tag AND p.source <> 12 AND p.sha IN (SELECT encode(coalesce(k.sha, x.sha), 'hex') FROM merge_request_diff_commits k JOIN merge_request_diffs d ON d.id = k.merge_request_diff_id LEFT JOIN merge_request_commits_metadata x ON x.id = k.merge_request_commits_metadata_id AND x.project_id = k.project_id WHERE d.merge_request_id = ? UNION SELECT head_commit_sha FROM merge_request_diffs WHERE merge_request_id = ?))", m.ID, core.Deref(m.SourceProjectID), m.SourceBranch, m.ID, m.ID)
		return list(c, p, w)
	}))
	s.Add("POST", "/projects/:id/merge_requests/:merge_request_iid/pipelines", tag, "Start a pipeline for a merge request", "", "Pipeline", s.aMerge(func(c *C, p *Project, m *mergeRequest) error {
		if !p.Can(Develop) {
			return httpx.Forbidden("")
		}
		src, err := s.ProjectByID(c.R.Context(), core.Deref(m.SourceProjectID))
		if err != nil {
			return err
		}
		if src != nil {
			// The jobs run in the project of the source branch.
			ok, err := s.mayRunOn(c.R.Context(), src, p.User, m.SourceBranch, false)
			if err != nil {
				return err
			}
			if !ok {
				return httpx.Forbidden("")
			}
		}
		x, err := s.mergePipeline(c.R.Context(), p.User, m.ID)
		if err != nil {
			return refusal422(err)
		}
		if x == nil {
			return httpx.Invalid(M{"base": []string{"The merge request has no commit or no source project"}})
		}
		return one(c, &Project{Project: src, User: p.User}, x, 200)
	}))

	const lint = "content* string Configuration\nref string Branch or tag for the simulation\ndry_run boolean Simulate the creation of a pipeline\ninclude_jobs boolean With the jobs"
	s.Add("POST", "/projects/:id/ci/lint", "CI lint", "Check a CI/CD configuration", lint, "LintResult", s.project(Develop, func(c *C, p *Project) error {
		content, err := need(c, "content")
		if err != nil {
			return err
		}
		return s.lint(c, p, content, c.P.Str("ref"))
	}))
	s.Add("GET", "/projects/:id/ci/lint", "CI lint", "Check the CI/CD configuration of a project", "content_ref string Branch, tag or commit of the file\ndry_run_ref string Branch or tag for the simulation\ndry_run boolean Simulate the creation of a pipeline\ninclude_jobs boolean With the jobs", "LintResult", s.project(ReadCode, func(c *C, p *Project) error {
		if p.User == nil {
			return httpx.Unauthorized()
		}
		ref := first(c.P.Str("content_ref"), c.P.Str("sha"), "HEAD")
		sha, err := s.Repo(p.Project).Resolve(c.R.Context(), ref)
		if err != nil {
			return httpx.NotFound("Commit")
		}
		content, _, _, err := s.configContent(c.R.Context(), s.source(p.User, p.Project), p.Project, sha)
		if err != nil {
			return err
		}
		if content == "" {
			return c.OK(M{"valid": false, "errors": []string{"Please provide content of .gitlab-ci.yml"}, "warnings": []string{}, "merged_yaml": nil, "includes": []M{}})
		}
		return s.lint(c, p, content, first(c.P.Str("dry_run_ref"), c.P.Str("ref")))
	}))
}

func userID(u *core.User) *int64 {
	if u == nil {
		return core.Ptr(int64(-1))
	}
	return &u.ID
}

func varView(v ciVar) M {
	kind := "env_var"
	if v.File {
		kind = "file"
	}
	return M{"variable_type": kind, "key": v.Key, "value": v.Value, "raw": v.Raw}
}

// lint checks a configuration like a push on a branch would read it.
func (s *API) lint(c *C, p *Project, content, ref string) error {
	ctx := c.R.Context()
	if ref == "" {
		ref = s.Repo(p.Project).DefaultBranch(ctx)
	}
	n := newPipeline{Project: p.Project, User: p.User, Ref: ref, Source: "push", Content: content, Dry: true}
	name, sha, tag, err := s.refFor(ctx, p.Project, ref)
	if err != nil {
		return httpx.Invalid(M{"base": []string{"Reference not found"}})
	}
	n.Ref, n.SHA, n.Tag = name, sha, tag
	d, err := s.draw(ctx, &n)
	out := M{"valid": true, "errors": []string{}, "warnings": []string{}, "merged_yaml": nil, "includes": []M{}}
	var why *refused
	if errors.As(err, &why) {
		if why.reason == "config_error" || c.P.Bool("dry_run", false) || d == nil && why.reason == "" {
			out["valid"], out["errors"] = false, why.list
		}
	} else if err != nil {
		return err
	}
	if d != nil && d.config != nil {
		cfg := d.config
		if cfg.Warnings != nil {
			out["warnings"] = cfg.Warnings
		}
		out["merged_yaml"] = ci.ToYAML(cfg.Merged)
		includes := []M{}
		for _, i := range cfg.Included {
			includes = append(includes, M{"type": i.Type, "location": i.Location, "context_project": i.Project, "context_sha": i.SHA, "blob": nil, "raw": nil, "extra": M{}})
		}
		out["includes"] = includes
		if c.P.Bool("include_jobs", false) {
			jobs := []M{}
			for _, j := range cfg.Jobs {
				o := toOpts(j.Options)
				var env any
				if j.Environment != "" {
					env = j.Environment
				}
				list := func(k string) []string {
					if v := o.strs(k); v != nil {
						return v
					}
					return []string{}
				}
				tags := j.Tags
				if tags == nil {
					tags = []string{}
				}
				jobs = append(jobs, M{"name": j.Name, "stage": j.Stage, "before_script": list("before_script"), "script": list("script"), "after_script": list("after_script"), "tag_list": tags, "only": j.Only, "except": j.Except, "environment": env, "when": j.When, "allow_failure": j.AllowFailure, "needs": j.Needs})
			}
			out["jobs"] = jobs
		}
	}
	return c.OK(out)
}

// destroyPipeline deletes a pipeline with its jobs, their logs and their files.
func (s *API) destroyPipeline(ctx context.Context, id int64) error {
	p, err := pipelineByID(ctx, s.Pool, id)
	if err != nil || p == nil {
		return err
	}
	if !finished(p.Status) {
		if err := s.cancelJobs(ctx, id, nil, nil); err != nil {
			return err
		}
	}
	jobs, err := core.Col[int64](ctx, s.Pool, `SELECT id FROM p_ci_builds WHERE commit_id = $1 AND partition_id = $2`, id, p.PartitionID)
	if err != nil {
		return err
	}
	if _, err := s.deleteArtifacts(ctx, `a.job_id = ANY($1)`, jobs); err != nil {
		return err
	}
	return s.Tx(ctx, func(tx pgx.Tx) error {
		for _, t := range []string{"ci_build_trace_chunks:build_id", "p_ci_build_trace_metadata:build_id", "ci_pending_builds:build_id", "ci_running_builds:build_id", "ci_job_variables:job_id", "p_ci_build_needs:build_id", "p_ci_build_names:build_id", "p_ci_build_sources:build_id",
			"p_ci_runner_machine_builds:build_id", "p_ci_job_definition_instances:job_id", "p_ci_job_annotations:job_id", "p_ci_job_messages:job_id", "job_environments:ci_job_id"} {
			table, col, _ := strings.Cut(t, ":")
			if _, err := tx.Exec(ctx, `DELETE FROM `+table+` WHERE `+col+` = ANY($1)`, jobs); err != nil {
				return err
			}
		}
		for _, q := range []string{`UPDATE merge_requests SET head_pipeline_id = NULL WHERE head_pipeline_id = $1`, `DELETE FROM ci_sources_pipelines WHERE pipeline_id = $1 OR source_pipeline_id = $1`, `DELETE FROM p_ci_pipeline_variables WHERE pipeline_id = $1`, `DELETE FROM ci_pipeline_metadata WHERE pipeline_id = $1`, `DELETE FROM gitness_ai_fixes WHERE pipeline_id = $1`,
			`DELETE FROM ci_pipeline_messages WHERE pipeline_id = $1`, `DELETE FROM p_ci_builds WHERE commit_id = $1`, `DELETE FROM p_ci_stages WHERE pipeline_id = $1`, `DELETE FROM p_ci_pipelines WHERE id = $1`} {
			if _, err := tx.Exec(ctx, q, id); err != nil {
				return err
			}
		}
		return nil
	})
}

// The webhooks.

func (s *API) jobHookView(ctx context.Context, b *build, runners map[int64]*runner, files map[int64][]artifact) M {
	var runner any
	if r := runners[core.Deref(b.RunnerID)]; r != nil {
		runner = M{"id": r.ID, "description": r.Description, "runner_type": runnerTypes[r.RunnerType], "active": r.Active, "is_shared": r.RunnerType == 1, "tags": r.TagList}
	}
	file := M{"filename": nil, "size": nil}
	for _, a := range files[b.ID] {
		if a.FileType == artifactArchive {
			file = M{"filename": a.File, "size": a.Size}
		}
	}
	var env any
	if b.Environment != nil {
		o := b.conf().Options
		action := o.at("environment").str("action")
		if action == "" {
			action = "start"
		}
		env = M{"name": *b.Environment, "action": action, "deployment_tier": tierOf(o, *b.Environment)}
	}
	return M{"id": b.ID, "stage": b.Stage, "name": b.Name, "status": b.Status, "created_at": hookTime(&b.CreatedAt), "started_at": hookTime(b.StartedAt), "finished_at": hookTime(b.FinishedAt), "duration": b.duration(), "queued_duration": b.queued(), "failure_reason": b.failure(), "exit_code": b.ExitCode, "when": b.When,
		"manual": b.action(), "allow_failure": b.AllowFailure, "user": s.hookUserOf(ctx, b.UserID), "runner": runner, "artifacts_file": file, "environment": env}
}

func (s *API) hookUserOf(ctx context.Context, id *int64) any {
	if id == nil {
		return nil
	}
	if u, err := s.UserByID(ctx, *id); err == nil && u != nil {
		return s.HookUser(u)
	}
	return nil
}

func (s *API) runnersOf(ctx context.Context, list []build) (map[int64]*runner, error) {
	var ids []int64
	for i := range list {
		if list[i].RunnerID != nil {
			ids = append(ids, *list[i].RunnerID)
		}
	}
	out := map[int64]*runner{}
	if len(ids) == 0 {
		return out, nil
	}
	found, err := s.runners(ctx, func(w *core.Where) { w.Add("r.id = ANY(?)", ids) }, "")
	for i := range found {
		out[found[i].ID] = &found[i]
	}
	return out, err
}

func (s *API) pipelineHook(ctx context.Context, id int64) {
	if err := s.sendPipelineHook(ctx, id); err != nil {
		s.Warn("pipeline webhook", err)
	}
}

func (s *API) sendPipelineHook(ctx context.Context, id int64) error {
	x, err := pipelineByID(ctx, s.Pool, id)
	if err != nil || x == nil {
		return err
	}
	p, err := s.ProjectByID(ctx, x.ProjectID)
	if err != nil || p == nil {
		return err
	}
	w := &core.Where{}
	w.Add("b.commit_id = ? AND b.partition_id = ? AND NOT coalesce(b.retried, false)", x.ID, x.PartitionID)
	list, err := builds(ctx, s.Pool, w, "ORDER BY b.stage_idx, b.id")
	if err != nil {
		return err
	}
	runners, err := s.runnersOf(ctx, list)
	if err != nil {
		return err
	}
	var ids []int64
	for i := range list {
		ids = append(ids, list[i].ID)
	}
	files, err := s.artifactsOf(ctx, ids)
	if err != nil {
		return err
	}
	jobs, bridges, stages := []M{}, []M{}, []string{}
	for i := range list {
		b := &list[i]
		if !slices.Contains(stages, b.Stage) {
			stages = append(stages, b.Stage)
		}
		v := s.jobHookView(ctx, b, runners, files)
		if b.bridge() {
			delete(v, "artifacts_file")
			v["bridge"] = true
			bridges = append(bridges, v)
		} else {
			jobs = append(jobs, v)
		}
	}
	given, err := s.pipelineVariables(ctx, x.ID)
	if err != nil {
		return err
	}
	vars := []M{}
	for _, v := range given {
		vars = append(vars, M{"key": v.Key, "value": v.Value})
	}
	_, _, label, _ := statusLabel(x.Status)
	run := &ciRun{pipe: x}
	var mr any
	if x.MergeRequestID != nil {
		m, err := s.mergeByID(ctx, *x.MergeRequestID)
		if err != nil {
			return err
		}
		if m != nil {
			run.mr = m
			target, err := s.ProjectByID(ctx, m.ProjectID)
			if err != nil {
				return err
			}
			if target != nil {
				mr = M{"id": m.ID, "iid": m.IID, "title": m.Title, "source_branch": m.SourceBranch, "source_project_id": m.SourceProjectID, "target_branch": m.TargetBranch, "target_project_id": m.ProjectID, "state": map[int]string{1: "opened", 2: "closed", 3: "merged", 4: "locked"}[int(m.StateID)],
					"merge_status": m.MergeStatus, "detailed_merge_status": m.MergeStatus, "url": s.WebURL("%s/-/merge_requests/%d", target.FullPath, m.IID)}
			}
		}
	}
	root, err := core.One[int64](ctx, s.Pool, `WITH RECURSIVE up(id, n) AS (SELECT $1::bigint, 0 UNION ALL SELECT l.source_pipeline_id, n + 1 FROM ci_sources_pipelines l JOIN up ON l.pipeline_id = up.id WHERE l.source_project_id = l.project_id AND n < 20) SELECT id FROM up ORDER BY n DESC LIMIT 1`, x.ID)
	if err != nil {
		return err
	}
	refStatus := map[string]string{"success": "success", "failed": "failed"}[x.Status]
	var commit any
	if c, err := s.Repo(p).CommitByRev(ctx, x.SHA); err == nil {
		commit = s.HookCommit(p, c)
	}
	payload := M{"object_kind": "pipeline", "object_attributes": M{"id": x.ID, "iid": x.IID, "name": x.Name, "ref": run.sourceRef(), "ref_status_name": refStatus, "tag": x.Tag, "sha": x.SHA, "before_sha": x.BeforeSHA, "source": x.source(), "status": x.Status, "detailed_status": label, "stages": stages,
		"created_at": hookTime(&x.CreatedAt), "finished_at": hookTime(x.FinishedAt), "duration": x.Duration, "queued_duration": x.queued(), "protected_ref": x.Protected, "default_branch": !x.Tag && x.Ref == s.Repo(p).DefaultBranch(ctx), "variables": vars, "url": s.WebURL("%s/-/pipelines/%d", p.FullPath, x.ID), "root_pipeline_id": root},
		"merge_request": mr, "user": s.hookUserOf(ctx, x.UserID), "project": s.HookProject(ctx, p), "commit": commit, "builds": jobs, "bridges": bridges}
	type up struct{ SourcePipelineID, SourceProjectID, SourceJobID int64 }
	u, err := core.Row[up](ctx, s.Pool, `SELECT source_pipeline_id, source_project_id, source_job_id FROM ci_sources_pipelines WHERE pipeline_id = $1 AND source_job_id IS NOT NULL LIMIT 1`, x.ID)
	if err != nil {
		return err
	}
	if u != nil {
		if sp, err := s.ProjectByID(ctx, u.SourceProjectID); err == nil && sp != nil {
			payload["source_pipeline"] = M{"project": M{"id": sp.ID, "web_url": s.WebURL("%s", sp.FullPath), "path_with_namespace": sp.FullPath}, "job_id": u.SourceJobID, "pipeline_id": u.SourcePipelineID, "bridge_id": u.SourceJobID}
		}
	}
	s.Hook(ctx, p, "pipeline_events", payload)
	return nil
}

func (s *API) jobHook(ctx context.Context, p *core.Project, id int64, status string) error {
	b, err := buildByID(ctx, s.Pool, id)
	if err != nil || b == nil || b.Status == "created" || b.Type == "GenericCommitStatus" {
		return err
	}
	x, err := pipelineByID(ctx, s.Pool, b.PipelineID)
	if err != nil || x == nil {
		return err
	}
	if status != "" {
		b.Status = status // what happened, even if it changed since
	}
	runners, err := s.runnersOf(ctx, []build{*b})
	if err != nil {
		return err
	}
	v := s.jobHookView(ctx, b, runners, nil)
	tries, err := core.One[int](ctx, s.Pool, `SELECT count(*)::int FROM p_ci_builds WHERE commit_id = $1 AND partition_id = $2 AND name = $3 AND retried`, b.PipelineID, b.PartitionID, b.Name)
	if err != nil {
		return err
	}
	iso := func(t *time.Time) any {
		if t == nil {
			return nil
		}
		return t.UTC().Format(time.RFC3339)
	}
	commit := M{"id": x.ID, "name": x.Name, "sha": x.SHA, "status": x.Status, "duration": x.Duration, "started_at": hookTime(x.StartedAt), "finished_at": hookTime(x.FinishedAt), "started_at_iso": iso(x.StartedAt), "finished_at_iso": iso(x.FinishedAt)}
	if c, err := s.Repo(p).CommitByRev(ctx, x.SHA); err == nil {
		commit["message"], commit["author_name"], commit["author_email"], commit["author_url"] = c.Message, c.AuthorName, c.AuthorEmail, "mailto:"+c.AuthorEmail
	}
	payload := M{"object_kind": "build", "ref": b.Ref, "tag": b.Tag, "before_sha": x.BeforeSHA, "sha": x.SHA, "retries_count": tries, "build_id": b.ID, "build_name": b.Name, "build_stage": b.Stage, "build_status": b.Status, "build_created_at": hookTime(&b.CreatedAt), "build_started_at": hookTime(b.StartedAt), "build_finished_at": hookTime(b.FinishedAt),
		"build_created_at_iso": iso(&b.CreatedAt), "build_started_at_iso": iso(b.StartedAt), "build_finished_at_iso": iso(b.FinishedAt), "build_duration": b.duration(), "build_queued_duration": b.queued(), "build_allow_failure": b.AllowFailure, "build_failure_reason": first(jsonText(b.failure()), "unknown_failure"),
		"pipeline_id": x.ID, "runner": v["runner"], "project_id": p.ID, "project_name": strings.ReplaceAll(p.FullName, " / ", " / "), "user": v["user"], "commit": commit, "repository": s.HookRepository(p), "project": s.HookProject(ctx, p), "environment": v["environment"]}
	if u, err := core.One[int64](ctx, s.Pool, `SELECT coalesce((SELECT source_pipeline_id FROM ci_sources_pipelines WHERE pipeline_id = $1 LIMIT 1), 0)`, x.ID); err == nil && u != 0 {
		payload["source_pipeline"] = M{"pipeline_id": u}
	}
	s.Hook(ctx, p, "job_events", payload)
	return nil
}

func (s *API) deploymentHook(ctx context.Context, p *core.Project, d *deployment, status string) error {
	var user, userURL, commitURL, title, external any
	if d.UserID != nil {
		if u, err := s.UserByID(ctx, *d.UserID); err == nil && u != nil {
			user, userURL = s.HookUser(u), s.WebURL("%s", u.Username)
		}
	}
	if c, err := s.Repo(p).CommitByRev(ctx, d.SHA); err == nil {
		title, _, _ = strings.Cut(c.Message, "\n")
		commitURL = s.WebURL("%s/-/commit/%s", p.FullPath, d.SHA)
	}
	if d.ExternalURL != nil {
		external = *d.ExternalURL
	}
	var job any
	if d.DeployableID != nil {
		job = s.WebURL("%s/-/jobs/%d", p.FullPath, *d.DeployableID)
	}
	now := time.Now()
	s.Hook(ctx, p, "deployment_events", M{"object_kind": "deployment", "status": status, "status_changed_at": hookTime(&now), "deployment_id": d.ID, "deployable_id": d.DeployableID, "deployable_url": job, "environment": d.Environment, "environment_tier": nameOf(environmentTiers, core.Deref(d.Tier)), "environment_slug": d.Slug,
		"environment_external_url": external, "project": s.HookProject(ctx, p), "short_sha": d.SHA[:min(8, len(d.SHA))], "user": user, "user_url": userURL, "commit_url": commitURL, "commit_title": title, "ref": d.Ref})
	return nil
}

// pipelineChanged does what follows a new status of a pipeline.
func (s *API) pipelineChanged(ctx context.Context, p *core.Project, id int64, status string) error {
	x, err := pipelineByID(ctx, s.Pool, id)
	if err != nil || x == nil {
		return err
	}
	if finished(status) && status == x.Status {
		if n := map[string]int{"success": 1, "failed": 2}[status]; n != 0 && x.CiRefID != nil {
			if _, err := s.Pool.Exec(ctx, `UPDATE ci_refs SET status = CASE WHEN $2::int = 2 THEN CASE WHEN status IN (2, 4, 5) THEN 5 WHEN status IN (1, 3) THEN 4 ELSE 2 END WHEN status IN (2, 4, 5) THEN 3 ELSE 1 END WHERE id = $1`, *x.CiRefID, n); err != nil {
				return err
			}
		}
		s.Warn("reference of the pipeline", s.Repo(p).DeleteRef(ctx, fmt.Sprintf("refs/pipelines/%d", x.ID)))
	}
	if status == "success" && x.Status == status {
		// The files of this pipeline are now the last ones of the branch: the older ones may go.
		if _, err := s.Pool.Exec(ctx, `WITH old AS (UPDATE p_ci_pipelines SET locked = 0 WHERE ci_ref_id = $1 AND id < $2 AND locked = 1 AND source <> 12 RETURNING id, partition_id)
			UPDATE p_ci_job_artifacts a SET locked = 0 FROM old JOIN p_ci_builds b ON b.commit_id = old.id AND b.partition_id = old.partition_id WHERE a.job_id = b.id AND a.partition_id = b.partition_id`, x.CiRefID, x.ID); err != nil {
			return err
		}
		keep, err := s.keepsLatest(ctx, p.ID)
		if err != nil {
			return err
		}
		if !keep {
			if _, err := s.Pool.Exec(ctx, `WITH now AS (UPDATE p_ci_pipelines SET locked = 0 WHERE id = $1 RETURNING id, partition_id) UPDATE p_ci_job_artifacts a SET locked = 0 FROM now JOIN p_ci_builds b ON b.commit_id = now.id AND b.partition_id = now.partition_id WHERE a.job_id = b.id AND a.partition_id = b.partition_id`, x.ID); err != nil {
				return err
			}
		}
		s.mergeWaiting(ctx, p, x)
		if err := errors.Join(s.queueBumps(ctx, p, x), s.queueMirrors(ctx, p, x)); err != nil {
			return err
		}
	}
	if status == "failed" && x.Status == status {
		s.Warn("AI pipeline fix", s.queueFix(ctx, p, x))
	}
	if status == "failed" && core.Deref(x.ConfigSource) == configAutoDevOps && p.AutoDevops == nil {
		// Like GitLab: Auto DevOps goes when nobody asked for it and it doesn't suit the project.
		n, err := core.One[int](ctx, s.Pool, `SELECT count(*)::int FROM p_ci_pipelines WHERE project_id = $1 AND config_source = $2`, p.ID, configAutoDevOps)
		if err != nil {
			return err
		}
		if n == 1 {
			if _, err := s.Pool.Exec(ctx, `INSERT INTO project_auto_devops (project_id, enabled, deploy_strategy, created_at, updated_at) VALUES ($1, false, 0, now(), now()) ON CONFLICT (project_id) DO NOTHING`, p.ID); err != nil {
				return err
			}
		}
	}
	if err := s.followDownstream(ctx, x); err != nil {
		return err
	}
	s.pipelineHook(ctx, x.ID)
	return s.tellPipeline(ctx, p, x, status)
}

// mergeWaiting merges what waits for this pipeline: the merge requests of the branch may be
// in other projects, when it's the one of a fork.
func (s *API) mergeWaiting(ctx context.Context, p *core.Project, x *pipeline) {
	targets, err := core.Col[int64](ctx, s.Pool, `SELECT DISTINCT target_project_id FROM merge_requests WHERE head_pipeline_id = $1 AND state_id = 1 AND merge_when_pipeline_succeeds UNION SELECT $2::bigint`, x.ID, p.ID)
	if err != nil {
		s.Warn("automatic merge", err)
		return
	}
	for _, id := range targets {
		if t, err := s.ProjectByID(ctx, id); err == nil && t != nil {
			s.AutoMerge(ctx, t, x.SHA)
		}
	}
}

func (s *API) deployed(ctx context.Context, p *core.Project, id int64, status string) error {
	d, err := s.deploymentByID(ctx, id)
	if err != nil || d == nil {
		return err
	}
	if status == "success" && d.DeployableID != nil {
		b, err := buildByID(ctx, s.Pool, *d.DeployableID)
		if err != nil {
			return err
		}
		if b != nil {
			o := b.conf().Options.at("environment")
			vars, err := s.varsOf(ctx, &ciRun{s: s}, b, true)
			if err != nil {
				return err
			}
			// The job itself may have given the address, in its dotenv report.
			own, err := s.jobVariables(ctx, []int64{b.ID}, 1)
			if err != nil {
				return err
			}
			vars.add("CI_ENVIRONMENT_SLUG", d.Slug, "CI_JOB_ID", fmt.Sprint(b.ID), "CI_PIPELINE_ID", fmt.Sprint(b.PipelineID))
			all := append(vars, own...).expanded().hash()
			url := strings.TrimSpace(ci.Expand(o.str("url"), all, false))
			var stop *time.Time
			if v, ok := ci.ParseDuration(ci.Expand(o.str("auto_stop_in"), all, false)); ok {
				stop = core.Ptr(core.Now().Add(v))
			}
			if _, err := s.Pool.Exec(ctx, `UPDATE environments SET external_url = CASE WHEN $2::text <> '' THEN $2::text ELSE external_url END, state = 'available', auto_stop_at = $3, tier = $4, updated_at = now() WHERE id = $1`, d.EnvironmentID, url, stop, environmentTiers[tierOf(b.conf().Options, d.Environment)]); err != nil {
				return err
			}
			if d, err = s.deploymentByID(ctx, id); err != nil || d == nil {
				return err
			}
		}
	}
	return s.deploymentHook(ctx, p, d, status)
}

// stuckJobs ends the jobs nobody looks after any more.
func (s *API) stuckJobs(ctx context.Context) error {
	for _, x := range []struct{ cond, reason string }{
		{"b.status IN ('running', 'canceling') AND b.updated_at < now() - interval '1 hour'", "stuck_or_timeout_failure"},
		{"b.status IN ('running', 'canceling') AND b.timeout > 0 AND b.started_at < now() - make_interval(secs => b.timeout + 900)", "job_execution_server_timeout"},
		{"b.status = 'pending' AND b.updated_at < now() - interval '1 day'", "stuck_or_timeout_failure"},
		{"b.status = 'scheduled' AND b.scheduled_at < now() - interval '1 hour'", "stale_schedule"},
	} {
		w := &core.Where{}
		w.Add(x.cond + " AND b.type = 'Ci::Build' AND b.partition_id = ANY (SELECT id FROM ci_partitions)")
		list, err := builds(ctx, s.Pool, w, "ORDER BY b.id LIMIT 200")
		if err != nil {
			return err
		}
		for i := range list {
			if err := s.dropJob(ctx, &list[i], x.reason); err != nil {
				return err
			}
		}
	}
	return nil
}

// ciJobs says how the background jobs of the pipelines are done.
func (s *API) ciJobs() {
	s.Handle("pipeline_status", func(ctx context.Context, t core.Task, p *core.Project, _ *core.User) error {
		return s.pipelineChanged(ctx, p, t.ID, t.Action)
	})
	s.Handle("job_hook", func(ctx context.Context, t core.Task, p *core.Project, _ *core.User) error {
		return s.jobHook(ctx, p, t.ID, t.Action)
	})
	s.Handle("ci_finished", func(ctx context.Context, t core.Task, _ *core.Project, _ *core.User) error {
		return s.jobFinished(ctx, t.ID)
	})
	s.Handle("ci_deployment", func(ctx context.Context, t core.Task, p *core.Project, _ *core.User) error {
		return s.deployed(ctx, p, t.ID, t.Action)
	})
	s.Handle("ci_bridge", func(ctx context.Context, t core.Task, _ *core.Project, _ *core.User) error {
		return s.runBridge(ctx, t.ID)
	})
	s.Handle("ci_resource", func(ctx context.Context, t core.Task, _ *core.Project, _ *core.User) error {
		return s.resource(ctx, t.ID)
	})
	s.Handle("ci_cancel", func(ctx context.Context, t core.Task, _ *core.Project, _ *core.User) error {
		return s.cancelPipeline(ctx, t.ID)
	})
	s.Handle("ci_delayed", func(ctx context.Context, t core.Task, _ *core.Project, _ *core.User) error {
		b, err := buildByID(ctx, s.Pool, t.ID)
		if err != nil || b == nil {
			return err
		}
		return s.ciTx(ctx, b.PipelineID, func(tx pgx.Tx, p *pipeline) error {
			b, err := buildByID(ctx, tx, t.ID)
			if err != nil || b == nil || b.Status != "scheduled" || b.ScheduledAt != nil && b.ScheduledAt.After(time.Now().Add(5*time.Second)) {
				return err
			}
			return s.start(ctx, tx, p, b)
		})
	})
	s.Handle("ci_push", func(ctx context.Context, t core.Task, p *core.Project, u *core.User) error {
		var c core.RefChange
		if err := json.Unmarshal(t.Data, &c); err != nil {
			return err
		}
		s.PipelinesAfterPush(ctx, p, u, c)
		return nil
	})
	s.Handle("ci_merge", func(ctx context.Context, t core.Task, p *core.Project, u *core.User) error {
		_, err := s.mergePipeline(ctx, u, t.ID)
		s.warnPipeline(p, err)
		return nil
	})
	s.Handle("ci_schedule", func(ctx context.Context, t core.Task, _ *core.Project, _ *core.User) error {
		return s.runSchedule(ctx, t.ID)
	})
	s.Every("ci_schedules", 30*time.Second, s.dueSchedules)
	s.Every("ci_stuck_jobs", 5*time.Minute, s.stuckJobs)
	s.Every("ci_expired_artifacts", 7*time.Minute, s.purgeArtifacts)
	s.Every("ci_environments", time.Minute, s.stopEnvironments)
	s.Every("ci_old_pipelines", time.Hour, s.oldPipelines)
	s.OnPush = append(s.OnPush, func(ctx context.Context, p *core.Project, u *core.User, c core.RefChange) {
		s.Warn("branch of AI pipeline fix", s.fixerPushed(ctx, p.ID, c))
		if u != nil && !c.Deleted() {
			s.Later(ctx, "ci_push", core.Task{Project: p.ID, User: u.ID}.With(c))
		}
	})
	s.OnMergeRequest = func(ctx context.Context, p *core.Project, u *core.User, id int64) {
		if u != nil {
			s.Later(ctx, "ci_merge", core.Task{Project: p.ID, User: u.ID, ID: id})
		}
	}
}

// oldPipelines applies the life of the pipelines set in a project.
func (s *API) oldPipelines(ctx context.Context) error {
	ids, err := core.Col[int64](ctx, s.Pool, `SELECT p.id FROM project_ci_cd_settings x JOIN p_ci_pipelines p ON p.project_id = x.project_id WHERE x.delete_pipelines_in_seconds > 0 AND p.created_at < now() - make_interval(secs => x.delete_pipelines_in_seconds) AND p.status IN ('success', 'failed', 'canceled', 'skipped') ORDER BY p.id LIMIT 500`)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := s.destroyPipeline(ctx, id); err != nil {
			return err
		}
	}
	return nil
}
