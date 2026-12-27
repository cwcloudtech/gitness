package api

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/assistant"
	"gitness-api/internal/core"
	"gitness-api/internal/crypt"
	"gitness-api/internal/httpx"
)

// "AI pipeline fix": the logs of a failed pipeline go to the code harness of the owner who switched it on. It opens
// a merge request, or repairs the machine with one of its MCP tools.

const (
	fixKind    = "ai_fix"
	fixWorkers = 10
	// A commit is only looked at once in this time, whatever the number of its pipelines. A pipeline which is
	// scheduled every night on the same commit is looked at every night.
	fixEvery     = "12 hours"
	fixJobs      = 10
	fixLog       = 30 << 10
	fixLogs      = 120 << 10
	fixRead      = 256 << 10
	fixerUnknown = "nobody"
	fixerRole    = "not_owner"
	fixerHarness = "no_harness"
)

// aiSwitch is a work which the owners hand to their code harness, for a project or for a group.
type aiSwitch struct{ tag, path, table, schema, what string }

var (
	pipelineFix = aiSwitch{"AI pipeline fix", "ai_pipeline_fix", "gitness_ai_fixers", "AIPipelineFix", "failed pipelines"}
	autoDev     = aiSwitch{"AI auto dev", "ai_auto_dev", "gitness_ai_devs", "AIAutoDev", "open todo issues"}
)

// fixer is the setting of a project or of a group.
type fixer struct {
	GroupID, ProjectID, UserID *int64
	Enabled                    bool
	FullPath                   string
}

// fixerOf is the setting which a project or a group follows: the nearest one, nil without any.
func (s *API) fixerOf(ctx context.Context, w aiSwitch, project int64, groups []int64) (*fixer, error) {
	return core.Row[fixer](ctx, s.Pool, `SELECT x.group_id, x.project_id, x.user_id, x.enabled, r.path AS full_path FROM `+w.table+` x
		JOIN routes r ON r.source_type = CASE WHEN x.group_id IS NULL THEN 'Project' ELSE 'Namespace' END AND r.source_id = coalesce(x.group_id, x.project_id)
		WHERE x.project_id = $1 OR x.group_id = ANY($2) ORDER BY x.project_id NULLS LAST, array_position($2, x.group_id) DESC LIMIT 1`, project, groups)
}

// fixerUser is who the work is done for, with their harness. problem says why it can't be.
func (s *assistantAPI) fixerUser(ctx context.Context, id *int64, level func(u *core.User) (int, error)) (u *core.User, harness int64, problem string, err error) {
	if id != nil {
		if u, err = s.UserByID(ctx, *id); err != nil {
			return nil, 0, "", err
		}
	}
	if u == nil || !u.Active() {
		return nil, 0, fixerUnknown, nil
	}
	role, err := level(u)
	if err != nil {
		return nil, 0, "", err
	}
	if role < core.Owner {
		return u, 0, fixerRole, nil
	}
	if harness, err = s.harness(ctx, u.ID); err == nil && harness == 0 {
		problem = fixerHarness
	}
	return u, harness, problem, err
}

func (s *assistantAPI) fixerView(ctx context.Context, w aiSwitch, project int64, groups []int64, level func(u *core.User) (int, error)) (M, error) {
	m := M{"enabled": false, "own": false, "inherited_from": nil, "user": nil, "problem": nil}
	x, err := s.fixerOf(ctx, w, project, groups)
	if err != nil || x == nil {
		return m, err
	}
	m["enabled"] = x.Enabled
	if own := x.ProjectID != nil || project == 0 && *x.GroupID == groups[len(groups)-1]; own {
		m["own"] = true
	} else {
		m["inherited_from"] = x.FullPath
	}
	if !x.Enabled {
		return m, nil
	}
	u, _, problem, err := s.fixerUser(ctx, x.UserID, level)
	if err != nil {
		return nil, err
	}
	if u != nil {
		m["user"] = s.UserView(u)
	}
	if problem != "" {
		m["problem"] = problem
	}
	return m, nil
}

func (s *assistantAPI) switchRoutes(w aiSwitch) {
	const body = "enabled* boolean Switch it on, with my subscription and my rights, or off"
	// The person who switches it on lends their rights: neither a job nor a bot does it.
	person := func(c *C) error {
		if x := core.AuthOf(c); x.Job != nil || x.User.IsBot() {
			return httpx.Forbidden("")
		}
		return nil
	}
	set := func(c *C, u *core.User, column string, id int64) error {
		if err := person(c); err != nil {
			return err
		}
		if !c.P.Has("enabled") {
			return httpx.Missing("enabled")
		}
		on := c.P.Bool("enabled", false)
		if on {
			harness, err := s.harness(c.R.Context(), u.ID)
			if err != nil {
				return err
			}
			if harness == 0 {
				return &httpx.Error{Status: http.StatusUnprocessableEntity, Body: M{"message": "Add an AI subscription with the code harness switched on first", "code": fixerHarness}}
			}
		}
		_, err := s.Pool.Exec(c.R.Context(), `INSERT INTO `+w.table+` (`+column+`, enabled, user_id) VALUES ($1, $2, $3)
			ON CONFLICT (`+column+`) DO UPDATE SET enabled = excluded.enabled, user_id = excluded.user_id, updated_at = now()`, id, on, u.ID)
		return err
	}
	drop := func(c *C, column string, id int64) error {
		if err := person(c); err != nil {
			return err
		}
		_, err := s.Pool.Exec(c.R.Context(), `DELETE FROM `+w.table+` WHERE `+column+` = $1`, id)
		return err
	}
	ofProject := func(c *C, p *Project) error {
		ctx := c.R.Context()
		m, err := s.fixerView(ctx, w, p.ID, p.TraversalIDs, func(u *core.User) (int, error) { return s.ProjectAccess(ctx, u, p.Project) })
		if err != nil {
			return err
		}
		return c.OK(m)
	}
	ofGroup := func(c *C, g *Group) error {
		ctx := c.R.Context()
		m, err := s.fixerView(ctx, w, 0, g.TraversalIDs, func(u *core.User) (int, error) { return s.GroupAccess(ctx, u, g.ID) })
		if err != nil {
			return err
		}
		return c.OK(m)
	}
	project, group := "/v1/projects/:id/"+w.path, "/v1/groups/:id/"+w.path
	s.Add("GET", project, w.tag, "Whether the "+w.what+" of the project go to a code harness (owner)", "", w.schema, s.project(Own, ofProject))
	s.Add("PUT", project, w.tag, "Send the "+w.what+" of the project to my code harness, or not. It needs an AI subscription with the code harness switched on (owner)", body, w.schema, s.project(Own, func(c *C, p *Project) error {
		if err := set(c, p.User, "project_id", p.ID); err != nil {
			return err
		}
		return ofProject(c, p)
	}))
	s.Add("DELETE", project, w.tag, "Follow the setting of the groups of the project again (owner)", "", w.schema, s.project(Own, func(c *C, p *Project) error {
		if err := drop(c, "project_id", p.ID); err != nil {
			return err
		}
		return ofProject(c, p)
	}))
	s.Add("GET", group, w.tag, "Whether the "+w.what+" of the projects of the group go to a code harness (owner)", "", w.schema, s.group(core.Owner, ofGroup))
	s.Add("PUT", group, w.tag, "Send the "+w.what+" of the projects of the group to my code harness, or not. The subgroups and the projects without a setting of their own follow it (owner)", body, w.schema, s.group(core.Owner, func(c *C, g *Group) error {
		if err := set(c, g.User, "group_id", g.ID); err != nil {
			return err
		}
		return ofGroup(c, g)
	}))
	s.Add("DELETE", group, w.tag, "Follow the setting of the parent group again (owner)", "", w.schema, s.group(core.Owner, func(c *C, g *Group) error {
		if err := drop(c, "group_id", g.ID); err != nil {
			return err
		}
		return ofGroup(c, g)
	}))
}

func (s *assistantAPI) fixRoutes() {
	s.Add("GET", "/v1/projects/:id/pipelines/:pipeline_id/ai_fixes", pipelineFix.tag, "What a code harness did after the failure of a pipeline, the last one first (members)", "", "AIFix[]", s.project(ReadMembership, func(c *C, p *Project) error {
		if !p.Can(ReadBuilds) {
			return httpx.Forbidden("")
		}
		id, err := c.ID("pipeline_id")
		if err != nil {
			return err
		}
		type row struct {
			ID, PipelineID int64
			UserID         *int64
			Status, Answer string
			CreatedAt      time.Time
			FinishedAt     *time.Time
		}
		list, err := core.Rows[row](c.R.Context(), s.Pool, `SELECT id, pipeline_id, user_id, status, answer, created_at, finished_at FROM gitness_ai_fixes WHERE project_id = $1 AND pipeline_id = $2 ORDER BY id DESC LIMIT 20`, p.ID, id)
		if err != nil {
			return err
		}
		out := []M{}
		for _, x := range list {
			u, err := s.maybeUser(c.R.Context(), x.UserID)
			if err != nil {
				return err
			}
			out = append(out, M{"id": x.ID, "pipeline_id": x.PipelineID, "status": x.Status, "answer": x.Answer, "user": u, "created_at": x.CreatedAt, "finished_at": x.FinishedAt})
		}
		return c.OK(out)
	}))
}

// fixerPushed remembers the branches whose last push comes from a correction.
func (s *API) fixerPushed(ctx context.Context, project int64, c core.RefChange) error {
	if !c.IsBranch() {
		return nil
	}
	sql := `DELETE FROM gitness_ai_fixer_branches WHERE project_id = $1 AND branch = $2`
	if c.Fixer && !c.Deleted() {
		sql = `INSERT INTO gitness_ai_fixer_branches (project_id, branch) VALUES ($1, $2) ON CONFLICT DO NOTHING`
	}
	_, err := s.Pool.Exec(ctx, sql, project, c.Name())
	return err
}

// queueFix hands a failed pipeline to the harness of the owner who asked for it.
func (s *API) queueFix(ctx context.Context, p *core.Project, x *pipeline) error {
	if p.Archived || x.Status != "failed" {
		return nil
	}
	on, err := s.fixerOf(ctx, pipelineFix, p.ID, p.TraversalIDs)
	if err != nil || on == nil || !on.Enabled || on.UserID == nil {
		return err
	}
	return s.Tx(ctx, func(tx pgx.Tx) error {
		// The pipelines of a commit may fail together.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('gitness_ai_fixes'), ($1 % 2147483647)::int)`, p.ID); err != nil {
			return err
		}
		id, err := core.Col[int64](ctx, tx, `INSERT INTO gitness_ai_fixes (project_id, pipeline_id, sha, user_id) SELECT $1::bigint, $2::bigint, $3::text, $4::bigint
			WHERE NOT EXISTS (SELECT 1 FROM gitness_ai_fixes WHERE project_id = $1 AND sha = $3 AND created_at > now() - $5::interval)
			AND NOT EXISTS (SELECT 1 FROM gitness_ai_fixer_branches b WHERE b.project_id = $1 AND b.branch = coalesce((SELECT source_branch FROM merge_requests WHERE id = $6), $7))
			AND ($8 OR EXISTS (SELECT 1 FROM p_ci_builds b WHERE b.commit_id = $2 AND b.partition_id = $9 AND b.type = 'Ci::Build' AND b.status = 'failed' AND NOT b.allow_failure AND NOT coalesce(b.retried, false)))
			RETURNING id`, p.ID, x.ID, x.SHA, *on.UserID, fixEvery, x.MergeRequestID, x.Ref, x.YAMLErrors != nil, x.PartitionID)
		if err != nil || len(id) == 0 {
			return err
		}
		return s.Enqueue(ctx, tx, fixKind, core.Task{User: *on.UserID, Project: p.ID, ID: id[0], Text: fmt.Sprint(x.ID)}, core.Options{Attempts: 2})
	})
}

func (s *assistantAPI) fixJob(ctx context.Context, t core.Task, p *core.Project, _ *core.User) error {
	var id int64
	if _, err := fmt.Sscan(t.Text, &id); err != nil {
		return core.Final{Err: err}
	}
	x, err := pipelineByID(ctx, s.Pool, id)
	if err != nil {
		return err
	}
	end := func(status, answer string) error {
		_, err := s.Pool.Exec(ctx, `UPDATE gitness_ai_fixes SET status = $2, answer = $3, finished_at = now() WHERE id = $1`, t.ID, status, answer)
		return err
	}
	if try, _ := core.Try(ctx); try > 1 { // it may have pushed something, or run a tool: never twice
		return end("failed", "gitness stopped during this work, and lost its answer. Look at the merge requests of the project.")
	}
	if x == nil || x.Status != "failed" {
		return end("failed", "The pipeline was started again, or deleted, before the work began.")
	}
	u, harness, problem, err := s.fixerUser(ctx, &t.User, func(u *core.User) (int, error) { return s.ProjectAccess(ctx, u, p) })
	if err != nil {
		return err
	}
	switch problem {
	case fixerUnknown:
		return end("failed", "The owner who switched on *AI pipeline fix* doesn't have an active account any more: another owner has to switch it on again.")
	case fixerRole:
		return end("failed", "@"+u.Username+", who switched on *AI pipeline fix*, isn't an owner of this project any more: an owner has to switch it on again.")
	case fixerHarness:
		return end("failed", "@"+u.Username+", who switched on *AI pipeline fix*, doesn't have an AI subscription with *Code harness* any more.")
	}
	if _, err := s.Pool.Exec(ctx, `UPDATE gitness_ai_fixes SET status = 'running' WHERE id = $1`, t.ID); err != nil {
		return err
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, "/ai-fix", nil)
	if err != nil {
		return core.Final{Err: err}
	}
	c := &C{R: r, P: httpx.Params{}, CID: strings.ToLower(crypt.RandomToken("", 16)), Auth: &core.Auth{User: u}}
	i, err := s.pipelineMerge(ctx, p, x)
	if err != nil {
		return end("failed", s.ticketFailure(c, err))
	}
	about, err := s.fixText(ctx, p, x, i, languageName(core.Deref(u.PreferredLanguage)))
	if err != nil {
		return end("failed", s.ticketFailure(c, err))
	}
	in := chatInput{Message: fmt.Sprintf("The pipeline #%d of %s failed: find why, and fix it.", x.ID, x.Ref), Lng: core.Deref(u.PreferredLanguage), Code: true, ConnectionID: harness,
		Page: fmt.Sprintf("/%s/-/pipelines/%d", p.FullPath, x.ID), ticket: &ticket{text: about, about: fmt.Sprintf("%s (pipeline %d)", p.FullPath, x.ID), fixer: true}}
	m, err := s.reply(c, u, in, p.FullPath, "")
	if err != nil {
		return end("failed", s.ticketFailure(c, err))
	}
	text, _ := m["message"].(string)
	name, _ := m["connection"].(string)
	if err := end("success", text); err != nil {
		return err
	}
	if i == nil {
		return nil
	}
	bot, err := s.aiBot(ctx)
	if err == nil {
		_, err = s.createNote(ctx, p, bot, i, newNote{Text: fmt.Sprintf("**[Pipeline #%d](%s) failed**\n\n%s", x.ID, s.WebURL("%s/-/pipelines/%d", p.FullPath, x.ID), signed(text, name))})
	}
	s.Warn("comment of AI pipeline fix", err)
	return nil // the work is done: it must not begin again
}

// pipelineMerge is the open merge request of a pipeline in its project, nil without any.
func (s *API) pipelineMerge(ctx context.Context, p *core.Project, x *pipeline) (*Issuable, error) {
	iid, err := core.Col[int64](ctx, s.Pool, `SELECT iid::bigint FROM merge_requests WHERE target_project_id = $1 AND state_id = 1 AND (id = $2 OR $2::bigint IS NULL AND NOT $3 AND source_project_id = $1 AND source_branch = $4) ORDER BY id DESC LIMIT 1`, p.ID, x.MergeRequestID, x.Tag, x.Ref)
	if err != nil || len(iid) == 0 {
		return nil, err
	}
	return s.issuable(ctx, s.Pool, mrKind, p.ID, iid[0])
}

// fixText tells the harness what failed, with the end of the logs.
func (s *assistantAPI) fixText(ctx context.Context, p *core.Project, x *pipeline, i *Issuable, language string) (string, error) {
	w := &core.Where{}
	w.Add("b.commit_id = ? AND b.partition_id = ? AND b.type = 'Ci::Build' AND b.status = 'failed' AND NOT b.allow_failure AND NOT coalesce(b.retried, false)", x.ID, x.PartitionID)
	jobs, err := builds(ctx, s.Pool, w, fmt.Sprintf("ORDER BY b.stage_idx, b.finished_at, b.id LIMIT %d", fixJobs))
	if err != nil {
		return "", err
	}
	var ids []int64
	for _, b := range jobs {
		if b.RunnerID != nil {
			ids = append(ids, *b.RunnerID)
		}
	}
	runners, err := s.runnerViews(ctx, ids)
	if err != nil {
		return "", err
	}
	about := M{"id": x.ID, "web_url": s.WebURL("%s/-/pipelines/%d", p.FullPath, x.ID), "ref": x.Ref, "tag": x.Tag, "sha": x.SHA, "source": x.source()}
	if x.MergeRequestID != nil {
		m, err := s.mergeByID(ctx, *x.MergeRequestID)
		if err != nil {
			return "", err
		}
		if m != nil {
			about["branch"] = m.SourceBranch
		}
	}
	if i != nil {
		about["merge_request"] = fmt.Sprintf("!%d", i.IID)
	}
	if x.YAMLErrors != nil {
		about["yaml_errors"] = *x.YAMLErrors
	}
	list, logs, left := []M{}, &strings.Builder{}, fixLogs
	for k := range jobs {
		b := &jobs[k]
		m := M{"id": b.ID, "name": b.Name, "stage": b.Stage, "failure_reason": b.failure(), "exit_code": b.ExitCode}
		if r := runners[core.Deref(b.RunnerID)]; r != nil {
			m["runner"] = M{"id": r["id"], "description": r["description"], "ip_address": r["ip_address"]}
		}
		list = append(list, m)
		log, err := s.logEnd(ctx, b, min(fixLog, left))
		if err != nil { // the harness can still read it with the API
			slog.Warn("a log isn't given to the code harness", "job", b.ID, "error", err)
			continue
		}
		left -= len(log)
		fmt.Fprintf(logs, "\n\n<job_log job=\"%d\">\n%s\n</job_log>", b.ID, strings.ReplaceAll(log, "</job_log", "< /job_log"))
	}
	about["failed_jobs"] = list
	raw, err := json.Marshal(about)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(assistant.PipelineSkill) + "\n\n## The language of the owner\n\nTheir language is **" + language + "**: write the issue and your answer in it.\n\n## The pipeline\n\nAs JSON:\n\n" + string(raw) + "\n\nThe end of the log of each failed job:" + cmp.Or(logs.String(), " there is none."), nil
}

var logSection = regexp.MustCompile(`section_(?:start|end):\d+:[^\r\n]*\r?`)

// cleanLog is a log as a terminal shows it, without its colors.
func cleanLog(raw string) string {
	lines := strings.Split(strings.ToValidUTF8(ansi.ReplaceAllString(logSection.ReplaceAllString(raw, ""), ""), ""), "\n")
	for i, line := range lines {
		line = strings.TrimRight(line, "\r")
		lines[i] = line[strings.LastIndex(line, "\r")+1:] // a progress bar writes over itself
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

// logEnd is the end of the log of a job, where the error most often is.
func (s *API) logEnd(ctx context.Context, b *build, most int) (string, error) {
	f, size, err := s.openTrace(ctx, b, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if size > fixRead {
		if _, err := f.Seek(size-fixRead, io.SeekStart); err != nil {
			return "", err
		}
	}
	raw, err := io.ReadAll(f)
	if err != nil {
		return "", err
	}
	text := cleanLog(string(raw))
	if len(text) > most {
		text = "…" + strings.ToValidUTF8(text[len(text)-most:], "")
	}
	return text, nil
}
