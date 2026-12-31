package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/ci"
	"gitness-api/internal/core"
	"gitness-api/internal/crypt"
	"gitness-api/internal/db"
	"gitness-api/internal/httpx"
)

// The runners' protocol: any GitLab Runner registers here, asks for a job, sends its log
// and its files, then its result.

const (
	runnerOnline = 2 * time.Hour
	runnerStale  = 7 * 24 * time.Hour
)

type runner struct {
	ID                           int64
	Name, Description, Note      *string
	RunnerType                   int
	Active, RunUntagged, Locked  bool
	AccessLevel                  int
	MaximumTimeout               *int
	RegistrationType             int
	CreatedAt, ContactedAt       *time.Time
	TokenExpiresAt               *time.Time
	TokenEncrypted               *string
	CreatorID                    *int64
	UUID                         string `db:"uuid"`
	TagList                      []string
	IPAddress                    *string `db:"ip_address"`
	Version, Revision            *string
	Platform, Architecture       *string
	Busy                         bool
	ProjectIDs, GroupIDs         []int64
	CreatorUsername, CreatorName *string
}

// m is the machine of the runner which called last.
const runnerFrom = `FROM ci_runners r LEFT JOIN LATERAL (SELECT * FROM ci_runner_machines m WHERE m.runner_id = r.id AND m.runner_type = r.runner_type ORDER BY m.contacted_at DESC NULLS LAST, m.id DESC LIMIT 1) m ON true `

const runnerSelect = `SELECT r.id, r.name, r.description, r.maintainer_note AS note, r.runner_type::int AS runner_type, r.active, r.run_untagged, r.locked, r.access_level, r.maximum_timeout, r.registration_type::int AS registration_type, r.created_at, r.contacted_at, r.token_expires_at, r.token_encrypted, r.creator_id, coalesce(to_jsonb(r)->>'uuid', '') AS uuid,
	ARRAY(SELECT coalesce(g.tag_name, '') FROM ci_runner_taggings g WHERE g.runner_id = r.id AND g.runner_type = r.runner_type ORDER BY 1) AS tag_list, m.ip_address, m.version, m.revision, m.platform, m.architecture,
	EXISTS (SELECT 1 FROM ci_running_builds x WHERE x.runner_id = r.id) AS busy, ARRAY(SELECT project_id FROM ci_runner_projects x WHERE x.runner_id = r.id AND project_id IS NOT NULL ORDER BY x.id) AS project_ids, ARRAY(SELECT namespace_id FROM ci_runner_namespaces x WHERE x.runner_id = r.id AND namespace_id IS NOT NULL ORDER BY x.id) AS group_ids
	` + runnerFrom

func (s *API) runners(ctx context.Context, add func(w *core.Where), tail string) ([]runner, error) {
	w := &core.Where{}
	add(w)
	return core.Rows[runner](ctx, s.Pool, runnerSelect+`WHERE `+w.SQL()+` `+tail, w.Args...)
}

func (s *API) runnerByID(ctx context.Context, id int64) (*runner, error) {
	list, err := s.runners(ctx, func(w *core.Where) { w.Add("r.id = ?", id) }, "")
	if err != nil || len(list) == 0 {
		return nil, err
	}
	return &list[0], nil
}

func contactStatus(created, contacted *time.Time) string {
	now := time.Now()
	switch {
	case contacted != nil && now.Sub(*contacted) < runnerOnline:
		return "online"
	case created != nil && now.Sub(*created) < runnerStale && contacted == nil:
		return "never_contacted"
	case contacted == nil || now.Sub(*contacted) > runnerStale:
		return "stale"
	}
	return "offline"
}

func execution(busy bool) string {
	if busy {
		return "active"
	}
	return "idle"
}

func (s *API) runnerView(r *runner) M {
	status := contactStatus(r.CreatedAt, r.ContactedAt)
	shown := status
	if !r.Active {
		shown = "paused"
	}
	var by any
	if r.CreatorID != nil {
		if u, err := s.UserByID(context.Background(), *r.CreatorID); err == nil && u != nil {
			by = s.UserView(u)
		}
	}
	return M{"id": r.ID, "description": r.Description, "ip_address": r.IPAddress, "active": r.Active, "paused": !r.Active, "is_shared": r.RunnerType == 1, "runner_type": runnerTypes[r.RunnerType], "name": r.Name, "online": status == "online",
		"created_by": by, "created_at": r.CreatedAt, "status": shown, "contact_status": status, "job_execution_status": execution(r.Busy)}
}

// manager is one machine of a runner.
type manager struct {
	ID                     int64
	SystemXID              string `db:"system_xid"`
	Version, Revision      *string
	Platform, Architecture *string
	IPAddress              *string `db:"ip_address"`
	CreatedAt              time.Time
	ContactedAt            *time.Time
	Busy                   bool
}

const managerCols = `m.id, m.system_xid, m.version, m.revision, m.platform, m.architecture, m.ip_address, m.created_at, m.contacted_at, EXISTS (SELECT 1 FROM p_ci_runner_machine_builds y JOIN ci_running_builds z ON z.build_id = y.build_id WHERE y.runner_machine_id = m.id) AS busy`

func (m *manager) view() M {
	return M{"id": m.ID, "system_id": m.SystemXID, "version": m.Version, "revision": m.Revision, "platform": m.Platform, "architecture": m.Architecture, "created_at": m.CreatedAt, "contacted_at": m.ContactedAt, "ip_address": m.IPAddress,
		"status": contactStatus(&m.CreatedAt, m.ContactedAt), "job_execution_status": execution(m.Busy)}
}

var executors = map[string]int{"unknown": 0, "custom": 1, "shell": 2, "docker": 3, "docker-windows": 4, "docker-ssh": 5, "ssh": 6, "parallels": 7, "virtualbox": 8, "docker+machine": 9, "docker-ssh+machine": 10, "kubernetes": 11, "docker-autoscaler": 12, "instance": 13}

// theRunner checks the token of a runner, and notes that it called.
func (s *API) theRunner(c *C, token string, heartbeat bool) (*runner, int64, error) {
	ctx := c.R.Context()
	if token == "" {
		return nil, 0, httpx.Forbidden("")
	}
	list, err := s.runners(ctx, func(w *core.Where) {
		w.Add("r.token_encrypted IN (?, ?) AND (r.token_expires_at IS NULL OR r.token_expires_at > now())", s.Box.EncryptToken(token), s.Box.EncryptTokenLegacy(token))
	}, "")
	if err != nil {
		return nil, 0, err
	}
	if len(list) == 0 {
		return nil, 0, httpx.Forbidden("")
	}
	r := &list[0]
	if !heartbeat {
		return r, 0, nil
	}
	if r.ContactedAt == nil || time.Since(*r.ContactedAt) > 40*time.Second {
		if _, err := s.Pool.Exec(ctx, `UPDATE ci_runners SET contacted_at = now(), creation_state = 100 WHERE id = $1`, r.ID); err != nil {
			return nil, 0, err
		}
	}
	info := c.P.Map("info")
	xid := c.P.Str("system_id")
	if xid == "" {
		xid = "<legacy>"
	}
	type known struct {
		ID          int64
		ContactedAt *time.Time
		Version     *string
	}
	k, err := core.Row[known](ctx, s.Pool, `SELECT id, contacted_at, version FROM ci_runner_machines WHERE runner_id = $1 AND runner_type = $2 AND system_xid = $3`, r.ID, r.RunnerType, cut(xid, 64))
	if err != nil {
		return nil, 0, err
	}
	if k != nil && k.ContactedAt != nil && time.Since(*k.ContactedAt) < 40*time.Second && (info == nil || core.Deref(k.Version) == info.Str("version")) {
		return r, k.ID, nil
	}
	features, config := json.RawMessage("{}"), json.RawMessage("{}")
	if info != nil {
		if raw, err := json.Marshal(info["features"]); err == nil && info["features"] != nil {
			features = raw
		}
		if gpus := info.Map("config").Str("gpus"); gpus != "" {
			config, _ = json.Marshal(M{"gpus": cut(gpus, 255)})
		}
	}
	var machine int64
	err = s.Pool.QueryRow(ctx, `INSERT INTO ci_runner_machines (runner_id, runner_type, system_xid, created_at, updated_at, contacted_at, creation_state, executor_type, platform, architecture, revision, ip_address, version, runtime_features, config, organization_id)
		VALUES ($1::bigint, $2, $3, now(), now(), now(), 100, $4, $5, $6, $7, $8, $9, $10, $11, (SELECT organization_id FROM ci_runners WHERE id = $1 AND runner_type = $2)) ON CONFLICT (runner_id, runner_type, system_xid) DO UPDATE SET updated_at = now(), contacted_at = now(), creation_state = 100,
			executor_type = CASE WHEN $12::boolean THEN excluded.executor_type ELSE ci_runner_machines.executor_type END, platform = coalesce(excluded.platform, ci_runner_machines.platform), architecture = coalesce(excluded.architecture, ci_runner_machines.architecture),
			revision = coalesce(excluded.revision, ci_runner_machines.revision), ip_address = excluded.ip_address, version = coalesce(excluded.version, ci_runner_machines.version),
			runtime_features = CASE WHEN $12::boolean THEN excluded.runtime_features ELSE ci_runner_machines.runtime_features END, config = CASE WHEN $12::boolean THEN excluded.config ELSE ci_runner_machines.config END RETURNING id`,
		r.ID, r.RunnerType, cut(xid, 64), executors[info.Str("executor")], text(info, "platform"), text(info, "architecture"), text(info, "revision"), c.ClientIP(), text(info, "version"), features, config, info != nil).Scan(&machine)
	return r, machine, err
}

func cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

func text(p httpx.Params, k string) *string {
	if v := p.Str(k); v != "" {
		v = cut(v, 255)
		return &v
	}
	return nil
}

type newRunner struct {
	Type                        int
	Owner                       int64 // a group or a project
	Creator                     *int64
	Description, Name, Note     *string
	Active, RunUntagged, Locked bool
	AccessLevel                 int
	MaximumTimeout              *int64
	Tags                        []string
	Token                       string
	Registration                int
}

// readRunner reads the settings of a runner over the ones it has.
func readRunner(c *C, n *newRunner) error {
	for name, to := range map[string]**string{"description": &n.Description, "name": &n.Name, "maintainer_note": &n.Note, "maintenance_note": &n.Note} {
		if c.P.Has(name) {
			*to = c.P.StrPtr(name)
		}
	}
	if len([]rune(core.Deref(n.Note))) > 1024 {
		return httpx.Invalid(M{"maintenance_note": []string{"is too long (maximum is 1024 characters)"}})
	}
	n.Active = c.P.Bool("active", n.Active)
	if c.P.Has("paused") {
		n.Active = !c.P.Bool("paused", false)
	}
	n.Locked, n.RunUntagged = c.P.Bool("locked", n.Locked), c.P.Bool("run_untagged", n.RunUntagged)
	switch v := c.P.Str("access_level"); v {
	case "":
	case "not_protected", "ref_protected":
		n.AccessLevel = map[string]int{"ref_protected": 1}[v]
	default:
		return httpx.Invalid(M{"error": "access_level does not have a valid value"})
	}
	if c.P.Has("maximum_timeout") {
		n.MaximumTimeout = c.P.IntPtr("maximum_timeout")
		if n.MaximumTimeout != nil && *n.MaximumTimeout == 0 {
			n.MaximumTimeout = nil
		}
		if n.MaximumTimeout != nil && *n.MaximumTimeout < 600 {
			return httpx.Invalid(M{"maximum_timeout": []string{"needs to be at least 10 minutes"}})
		}
	}
	if c.P.Has("tag_list") {
		n.Tags = nil
		for _, t := range c.P.List("tag_list") {
			if t = strings.TrimSpace(t); t != "" && !slices.Contains(n.Tags, t) {
				n.Tags = append(n.Tags, t)
			}
		}
	}
	if len(n.Tags) > 50 {
		return httpx.Invalid(M{"tags_list": []string{"Too many tags specified. Please limit the number of tags to 50"}})
	}
	if !n.RunUntagged && len(n.Tags) == 0 {
		return httpx.Invalid(M{"tags_list": []string{"can not be empty when runner is not allowed to pick untagged jobs"}})
	}
	return nil
}

func (s *API) createRunner(ctx context.Context, n newRunner) (*runner, error) {
	var id int64
	err := s.Tx(ctx, func(tx pgx.Tx) error {
		// Since GitLab 19.2, required
		column, value := "", ""
		if ok, err := db.HasColumn(ctx, tx, "ci_runners", "uuid"); err != nil {
			return err
		} else if ok {
			column, value = ", uuid", ", gen_random_uuid()"
		}
		if err := tx.QueryRow(ctx, `INSERT INTO ci_runners (creator_id, created_at, updated_at, access_level, maximum_timeout, runner_type, registration_type, creation_state, active, run_untagged, locked, name, token_encrypted, description, maintainer_note, organization_id`+column+`)
			VALUES ($1, now(), now(), $2, $3, $4::int, $5, $6, $7, $8, $9, $10, $11, $12, $13, CASE WHEN $4::int = 1 THEN NULL ELSE 1 END`+value+`) RETURNING id`, n.Creator, n.AccessLevel, n.MaximumTimeout, n.Type, n.Registration, map[int]int{0: 100, 1: 0}[n.Registration], n.Active, n.RunUntagged, n.Locked, n.Name,
			s.Box.EncryptToken(n.Token), n.Description, n.Note).Scan(&id); err != nil {
			return err
		}
		switch n.Type {
		case 2:
			if _, err := tx.Exec(ctx, `INSERT INTO ci_runner_namespaces (runner_id, namespace_id) VALUES ($1, $2)`, id, n.Owner); err != nil {
				return err
			}
		case 3:
			if _, err := tx.Exec(ctx, `INSERT INTO ci_runner_projects (runner_id, project_id, created_at, updated_at) VALUES ($1, $2, now(), now())`, id, n.Owner); err != nil {
				return err
			}
		}
		return setRunnerTags(ctx, tx, id, n.Type, n.Tags)
	})
	if err != nil {
		return nil, err
	}
	return s.runnerByID(ctx, id)
}

func setRunnerTags(ctx context.Context, tx pgx.Tx, id int64, kind int, tags []string) error {
	if _, err := tx.Exec(ctx, `DELETE FROM ci_runner_taggings WHERE runner_id = $1 AND runner_type = $2`, id, kind); err != nil || len(tags) == 0 {
		return err
	}
	if _, err := tagIDs(ctx, tx, tags); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO ci_runner_taggings (tag_id, runner_id, runner_type, organization_id, tag_name) SELECT id, $1, $2::int, CASE WHEN $2::int = 1 THEN NULL ELSE 1 END, name FROM tags WHERE name = ANY($3)`, id, kind, tags)
	return err
}

// registrationToken finds who a registration token belongs to: the way of the runners before
// GitLab 16.
func (s *API) registrationToken(ctx context.Context, token string) (kind int, owner int64, allowed bool, err error) {
	type row struct {
		Kind    int
		Owner   int64
		Allowed bool
	}
	r, err := core.Row[row](ctx, s.Pool, `SELECT * FROM (
		SELECT 1 AS kind, 0::bigint AS owner, coalesce(allow_runner_registration_token, true) AS allowed FROM (SELECT * FROM application_settings ORDER BY id DESC LIMIT 1) a WHERE runners_registration_token_encrypted IN ($1, $2)
		UNION ALL SELECT 2, n.id, coalesce((SELECT allow_runner_registration_token FROM application_settings ORDER BY id DESC LIMIT 1), true) AND coalesce(x.allow_runner_registration_token, true) FROM namespaces n LEFT JOIN namespace_settings x ON x.namespace_id = n.id WHERE n.type = 'Group' AND (n.runners_token_encrypted IN ($1, $2) OR n.runners_token = $3)
		UNION ALL SELECT 3, p.id, coalesce((SELECT allow_runner_registration_token FROM application_settings ORDER BY id DESC LIMIT 1), true) FROM projects p WHERE p.runners_token_encrypted IN ($1, $2) OR p.runners_token = $3) q LIMIT 1`, s.Box.EncryptToken(token), s.Box.EncryptTokenLegacy(token), token)
	if err != nil || r == nil {
		return 0, 0, false, err
	}
	return r.Kind, r.Owner, r.Allowed, nil
}

func (s *API) deleteRunner(ctx context.Context, id int64) error {
	return s.Tx(ctx, func(tx pgx.Tx) error {
		for _, q := range []string{`DELETE FROM ci_runner_taggings WHERE runner_id = $1`, `DELETE FROM ci_runner_projects WHERE runner_id = $1`, `DELETE FROM ci_runner_namespaces WHERE runner_id = $1`,
			`DELETE FROM p_ci_runner_machine_builds WHERE runner_machine_id IN (SELECT id FROM ci_runner_machines WHERE runner_id = $1)`, `DELETE FROM ci_runner_machines WHERE runner_id = $1`, `DELETE FROM ci_runners WHERE id = $1`} {
			if _, err := tx.Exec(ctx, q, id); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *API) resetRunnerToken(ctx context.Context, r *runner) (string, error) {
	token := newRunnerToken(r.RunnerType)
	_, err := s.Pool.Exec(ctx, `UPDATE ci_runners SET token_encrypted = $2, token_expires_at = NULL, updated_at = now() WHERE id = $1`, r.ID, s.Box.EncryptToken(token))
	return token, err
}

func newRunnerToken(kind int) string { return crypt.RandomToken(fmt.Sprintf("glrt-t%d_", kind), 20) }

// runningJob checks the token of a job, sent by the runner which has it.
func (s *API) runningJob(c *C) (*build, error) {
	id, err := intParam(c, "id")
	if err != nil {
		return nil, httpx.Forbidden("")
	}
	token := first(c.R.Header.Get("Job-Token"), c.P.Str("token"))
	if token == "" {
		return nil, httpx.Forbidden("")
	}
	b, err := buildByID(c.R.Context(), s.Pool, id)
	if err != nil {
		return nil, err
	}
	if b == nil || b.TokenEncrypted == nil || *b.TokenEncrypted != s.Box.EncryptToken(token) && *b.TokenEncrypted != s.Box.EncryptTokenLegacy(token) {
		return nil, httpx.Forbidden("")
	}
	if b.ErasedAt != nil {
		return nil, httpx.Forbidden("Job has been erased!")
	}
	c.W.Header().Set("Job-Status", b.Status)
	if b.Status != "running" && b.Status != "canceling" {
		return nil, httpx.Forbidden("Job is not processing on runner")
	}
	return b, nil
}

func (s *API) touch(ctx context.Context, b *build) {
	_, err := s.Pool.Exec(ctx, `UPDATE p_ci_builds SET updated_at = now() WHERE id = $1 AND partition_id = $2 AND updated_at < now() - interval '30 seconds'`, b.ID, b.PartitionID)
	s.Warn("job", err)
	if b.RunnerID != nil {
		_, err = s.Pool.Exec(ctx, `UPDATE ci_runners SET contacted_at = now() WHERE id = $1 AND (contacted_at IS NULL OR contacted_at < now() - interval '40 seconds')`, *b.RunnerID)
		s.Warn("runner", err)
	}
}

// candidates are the jobs a runner may take, the best one first.
func (s *API) candidates(ctx context.Context, r *runner) ([]int64, error) {
	w := &core.Where{}
	order := "q.build_id"
	from := `ci_pending_builds q`
	switch r.RunnerType {
	case 1:
		w.Add("q.instance_runners_enabled")
		// The projects which have the fewest running jobs come first.
		from += ` LEFT JOIN (SELECT project_id, count(*) AS n FROM ci_running_builds WHERE runner_type = 1 GROUP BY project_id) x ON x.project_id = q.project_id`
		order = "coalesce(x.n, 0), q.build_id"
	case 2:
		w.Add("q.namespace_traversal_ids && ?", r.GroupIDs)
	default:
		w.Add("q.project_id = ANY(?)", r.ProjectIDs)
	}
	if r.AccessLevel == 1 {
		w.Add("q.protected")
	}
	if !r.RunUntagged {
		w.Add("cardinality(q.tag_ids) > 0")
	}
	w.Add("q.tag_ids::bigint[] <@ ARRAY(SELECT tag_id FROM ci_runner_taggings g WHERE g.runner_id = ? AND g.runner_type = ?)", r.ID, r.RunnerType)
	return core.Col[int64](ctx, s.Pool, `SELECT q.build_id FROM `+from+` WHERE `+w.SQL()+` ORDER BY `+order+` LIMIT 20`, w.Args...)
}

// refusal is why a job can't start, whoever takes it.
func (s *API) refusal(ctx context.Context, p *core.Project, b *build, features httpx.Params) (string, []dependency, error) {
	switch {
	case p == nil || p.PendingDelete:
		return "project_deleted", nil, nil
	case p.Archived:
		return "archived_failure", nil, nil
	case p.BuildsAccess == 0:
		return "builds_disabled", nil, nil
	}
	u, err := s.UserByID(ctx, core.Deref(b.UserID))
	if err != nil {
		return "", nil, err
	}
	if u == nil || !u.Active() {
		return "user_blocked", nil, nil
	}
	deps, err := s.dependencies(ctx, b)
	if err != nil {
		return "", nil, err
	}
	for _, d := range deps {
		if d.ErasedAt != nil {
			return "missing_dependency_failure", nil, nil
		}
		a, err := s.artifactOf(ctx, d.ID, artifactArchive)
		if err != nil {
			return "", nil, err
		}
		if a != nil && a.expired() && a.Locked == 0 {
			return "missing_dependency_failure", nil, nil
		}
	}
	a := b.conf().Options.at("artifacts")
	if a != nil && features != nil {
		if len(a.at("reports")) > 0 && !features.Bool("upload_multiple_artifacts", false) || a["exclude"] != nil && !features.Bool("artifacts_exclude", false) {
			return "runner_unsupported", nil, nil
		}
	}
	if b.Environment != nil {
		// A deployment older than the last one of its environment would go back in time.
		old, err := core.One[bool](ctx, s.Pool, `SELECT coalesce((SELECT forward_deployment_enabled FROM project_ci_cd_settings WHERE project_id = $1), false) AND NOT $3 AND EXISTS (SELECT 1 FROM deployments d JOIN deployments n ON n.environment_id = d.environment_id AND n.id > d.id AND n.status = 2 AND n.sha <> d.sha
			WHERE d.deployable_type = 'CommitStatus' AND d.deployable_id = $2)`, p.ID, b.ID, b.Retried)
		if err != nil {
			return "", nil, err
		}
		if old {
			return "failed_outdated_deployment_job", nil, nil
		}
	}
	return "", deps, nil
}

// requestJob is POST /jobs/request.
func (s *API) requestJob(c *C) error {
	ctx := c.R.Context()
	r, machine, err := s.theRunner(c, c.P.Str("token"), true)
	if err != nil {
		return err
	}
	if !r.Active {
		return c.NoContent()
	}
	list, err := s.candidates(ctx, r)
	if err != nil {
		return err
	}
	features := c.P.Map("info").Map("features")
	conflict := false
	for depth, id := range list {
		b, err := buildByID(ctx, s.Pool, id)
		if err != nil {
			return err
		}
		if b == nil || b.Status != "pending" {
			_, err := s.Pool.Exec(ctx, `DELETE FROM ci_pending_builds q WHERE build_id = $1 AND NOT EXISTS (SELECT 1 FROM p_ci_builds b WHERE b.id = q.build_id AND b.status = 'pending')`, id)
			s.Warn("queue", err)
			continue
		}
		p, err := s.ProjectByID(ctx, b.ProjectID)
		if err != nil {
			return err
		}
		reason, deps, err := s.refusal(ctx, p, b, features)
		if err != nil {
			return err
		}
		if reason != "" {
			if err := s.dropJob(ctx, b, reason); err != nil {
				return err
			}
			continue
		}
		token := crypt.RandomToken(fmt.Sprintf("glcbt-%x_", b.PartitionID), 20)
		taken := false
		err = s.Tx(ctx, func(tx pgx.Tx) error {
			// Another instance may be giving this very job: no need to wait for it.
			free, err := core.One[bool](ctx, tx, `SELECT pg_try_advisory_xact_lock($1, ($2 % 2147483647)::int)`, 7204, b.ID)
			if err != nil || !free {
				return err
			}
			if _, err := tx.Exec(ctx, `SELECT 1 FROM p_ci_pipelines WHERE id = $1 FOR NO KEY UPDATE`, b.PipelineID); err != nil {
				return err
			}
			if b, err = buildByID(ctx, tx, id); err != nil || b == nil || b.Status != "pending" {
				return err
			}
			pipe, err := pipelineByID(ctx, tx, b.PipelineID)
			if err != nil || pipe == nil {
				return err
			}
			timeout, source := p.BuildTimeout, 2
			if n := b.conf().Options.int("job_timeout", 0); n > 0 {
				timeout, source = n, 4
			}
			if m := core.Deref(r.MaximumTimeout); m > 0 && m < timeout {
				timeout, source = m, 3
			}
			b.RunnerID, b.Timeout, b.TokenEncrypted = &r.ID, &timeout, core.Ptr(s.Box.EncryptToken(token))
			if err := s.setJob(ctx, tx, pipe, b, "running"); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE p_ci_builds SET timeout_source = $2 WHERE id = $1`, b.ID, source); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO ci_running_builds (build_id, project_id, runner_id, runner_type, partition_id) VALUES ($1, $2, $3, $4, $5) ON CONFLICT (build_id) DO UPDATE SET runner_id = excluded.runner_id`, b.ID, b.ProjectID, r.ID, r.RunnerType, b.PartitionID); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO p_ci_runner_machine_builds (partition_id, build_id, runner_machine_id, project_id) VALUES ($1, $2, $3, $4) ON CONFLICT (build_id, partition_id) DO UPDATE SET runner_machine_id = excluded.runner_machine_id`, b.PartitionID, b.ID, machine, b.ProjectID); err != nil {
				return err
			}
			taken = true
			return s.advance(ctx, tx, pipe)
		})
		if err != nil {
			return err
		}
		if !taken {
			conflict = true
			continue
		}
		v, err := s.jobPayload(ctx, p, b, r, deps, token, len(list), depth)
		if why := (secretError{}); errors.As(err, &why) {
			if err := s.noSecret(ctx, b, why); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			slog.Error("job payload", "job", b.ID, "error", err)
			if derr := s.dropJob(ctx, b, "data_integrity_failure"); derr != nil {
				return derr
			}
			continue
		}
		return c.Created(v)
	}
	if conflict {
		return httpx.Conflict("409 Conflict")
	}
	return c.NoContent()
}

// givenTo reads the variables given to a pipeline when it was created.
func (s *API) givenTo(ctx context.Context, r *ciRun) error {
	given, err := s.pipelineVariables(ctx, r.pipe.ID)
	if err != nil {
		return err
	}
	r.given = given
	if err := s.scheduleOf(ctx, r); err != nil {
		return err
	}
	type up struct{ SourcePipelineID, SourceProjectID, SourceJobID *int64 }
	u, err := core.Row[up](ctx, s.Pool, `SELECT source_pipeline_id, source_project_id, source_job_id FROM ci_sources_pipelines WHERE pipeline_id = $1 LIMIT 1`, r.pipe.ID)
	if err != nil || u == nil {
		return err
	}
	r.upstream = varList{}
	r.upstream.add("CI_UPSTREAM_PIPELINE_ID", fmt.Sprint(core.Deref(u.SourcePipelineID)), "CI_UPSTREAM_PROJECT_ID", fmt.Sprint(core.Deref(u.SourceProjectID)), "CI_UPSTREAM_JOB_ID", fmt.Sprint(core.Deref(u.SourceJobID)))
	return nil
}

func (s *API) pipelineVariables(ctx context.Context, id int64) (varList, error) {
	type row struct {
		Key                 string
		Encrypted, IV, Salt *string
		VariableType        int
		Raw                 bool
	}
	list, err := core.Rows[row](ctx, s.Pool, `SELECT key, encrypted_value AS encrypted, encrypted_value_iv AS iv, encrypted_value_salt AS salt, variable_type, raw FROM p_ci_pipeline_variables WHERE pipeline_id = $1 ORDER BY id`, id)
	if err != nil {
		return nil, err
	}
	out := varList{}
	for _, v := range list {
		value := ""
		if v.Encrypted != nil {
			if value, err = s.Box.OpenSalted(*v.Encrypted, core.Deref(v.IV), core.Deref(v.Salt)); err != nil {
				return nil, fmt.Errorf("variable %s: %w", v.Key, err)
			}
		}
		out = append(out, ciVar{Key: v.Key, Value: value, File: v.VariableType == 2, Raw: v.Raw})
	}
	return out, nil
}

func infoOf(b *build, u *core.User) jobInfo {
	c := b.conf()
	env := core.Deref(b.Environment)
	return jobInfo{Name: b.Name, Stage: b.Stage, Manual: b.action(), Tags: c.TagList, Options: c.Options, YAML: c.YAMLVariables, User: u, Environment: env, Tier: tierOf(c.Options, env), URL: c.Options.at("environment").str("url")}
}

// varsOf are the variables of a job of the database.
func (s *API) varsOf(ctx context.Context, run *ciRun, b *build, dotenv bool) (varList, error) {
	var err error
	if run.project == nil {
		if run.project, err = s.ProjectByID(ctx, b.ProjectID); err != nil {
			return nil, err
		}
	}
	if run.pipe == nil {
		if run.pipe, err = pipelineByID(ctx, s.Pool, b.PipelineID); err != nil {
			return nil, err
		}
	}
	if run.project == nil || run.pipe == nil {
		return nil, fmt.Errorf("the pipeline %d is gone", b.PipelineID)
	}
	if err := s.givenTo(ctx, run); err != nil {
		return nil, err
	}
	u, err := s.UserByID(ctx, core.Deref(b.UserID))
	if err != nil {
		return nil, err
	}
	run.user = u
	info := infoOf(b, u)
	if dotenv {
		if info.Dotenv, err = s.dotenvOf(ctx, b); err != nil {
			return nil, err
		}
	}
	if info.Own, err = s.jobVariables(ctx, []int64{b.ID}, 0); err != nil {
		return nil, err
	}
	if b.RunnerID != nil {
		r, err := s.runnerByID(ctx, *b.RunnerID)
		if err != nil {
			return nil, err
		}
		if r != nil {
			tags := make([]string, len(r.TagList))
			for i, t := range r.TagList {
				raw, _ := json.Marshal(t)
				tags[i] = string(raw)
			}
			info.Runner.add("CI_RUNNER_ID", fmt.Sprint(r.ID), "CI_RUNNER_DESCRIPTION", core.Deref(r.Description), "CI_RUNNER_TAGS", "["+strings.Join(tags, ", ")+"]")
		}
	}
	return run.vars(ctx, info)
}

func (s *API) jobPayload(ctx context.Context, p *core.Project, b *build, r *runner, deps []dependency, token string, size, depth int) (M, error) {
	run := &ciRun{s: s, project: p}
	list, err := s.varsOf(ctx, run, b, true)
	if err != nil {
		return nil, err
	}
	if err := s.fromVault(ctx, list); err != nil {
		return nil, secretError{err}
	}
	// A pipeline which was over has lost its reference.
	if name := fmt.Sprintf("refs/pipelines/%d", run.pipe.ID); s.Repo(p).Ref(ctx, name) == "" {
		s.Warn("reference of the pipeline", s.Repo(p).UpdateRef(ctx, name, run.pipe.SHA, ""))
	}
	pipe, conf := run.pipe, b.conf()
	o := conf.Options
	tries, err := core.One[int](ctx, s.Pool, `SELECT count(*)::int FROM p_ci_builds WHERE commit_id = $1 AND partition_id = $2 AND name = $3 AND retried`, b.PipelineID, b.PartitionID, b.Name)
	if err != nil {
		return nil, err
	}
	clone := s.cloneURL(p, token)
	l := varList{}
	l.add("CI_PIPELINE_ID", fmt.Sprint(pipe.ID), "CI_PIPELINE_URL", s.WebURL("%s/-/pipelines/%d", p.FullPath, pipe.ID), "CI_JOB_ID", fmt.Sprint(b.ID), "CI_JOB_URL", s.WebURL("%s/-/jobs/%d", p.FullPath, b.ID))
	l.secret("CI_JOB_TOKEN", token)
	l.add("CI_JOB_STARTED_AT", b.StartedAt.UTC().Format(time.RFC3339), "CI_JOB_STARTED_AT_SLUG", ci.Slug(b.StartedAt.UTC().Format(time.RFC3339)), "CI_JOB_RETRY_COUNT", fmt.Sprint(tries))
	// Even without a registry, like GitLab: a project which sets CI_REGISTRY and
	// CI_REGISTRY_PASSWORD in its variables counts on this user.
	l.add("CI_REGISTRY_USER", "gitlab-ci-token")
	l.secret("CI_REGISTRY_PASSWORD", token)
	l.secret("CI_REPOSITORY_URL", clone)
	if user, password, err := s.deployToken(ctx, p.ID); err != nil {
		return nil, err
	} else if user != "" {
		l.add("CI_DEPLOY_USER", user)
		l.secret("CI_DEPLOY_PASSWORD", password)
	}
	l = append(l, list...)
	if b.Environment != nil {
		type env struct {
			ID   int64
			Slug string
		}
		e, err := core.Row[env](ctx, s.Pool, `SELECT id, slug FROM environments WHERE project_id = $1 AND name = $2`, p.ID, *b.Environment)
		if err != nil {
			return nil, err
		}
		if e != nil {
			l.add("CI_ENVIRONMENT_ID", fmt.Sprint(e.ID), "CI_ENVIRONMENT_SLUG", e.Slug)
		}
		if u := o.at("environment").str("url"); u != "" {
			l.add("CI_ENVIRONMENT_URL", u)
		}
	}
	tokens, err := s.idTokens(ctx, run, b, l)
	if err != nil {
		return nil, err
	}
	l = append(l, tokens...)
	if conf, ok := pagesOf(b.Name, o); ok && s.Cfg.PagesURL != "" {
		if prefix := pagesPrefix(conf, l.expanded().hash()); prefix != "" {
			l.add("CI_PAGES_URL", s.pagesURL(p.FullPath, prefix))
		}
	}
	// The last variable of a name is the one the runners keep: the others are of no use.
	l = unique(l.expanded())
	vars := l.hash()

	depthOf := core.Deref(p.DefaultGitDepth)
	if v, ok := vars["GIT_DEPTH"]; ok {
		depthOf, _ = strconv.Atoi(v)
	}
	specs := []string{fmt.Sprintf("+%s:refs/pipelines/%d", pipe.SHA, pipe.ID)}
	refType := "branch"
	if b.Tag {
		refType = "tag"
	}
	switch {
	case depthOf <= 0:
		specs = append(specs, "+refs/heads/*:refs/remotes/origin/*", "+refs/tags/*:refs/tags/*")
	case b.Tag:
		specs = append(specs, fmt.Sprintf("+refs/tags/%[1]s:refs/tags/%[1]s", b.Ref))
	case pipe.MergeRequestID == nil:
		specs = append(specs, fmt.Sprintf("+refs/heads/%[1]s:refs/remotes/origin/%[1]s", b.Ref))
	}

	running := "+Inf"
	if r.RunnerType == 1 {
		n, err := core.One[int](ctx, s.Pool, `SELECT count(*)::int FROM ci_running_builds WHERE project_id = $1 AND runner_type = 1 AND build_id <> $2`, p.ID, b.ID)
		if err != nil {
			return nil, err
		}
		running = strconv.Itoa(n)
		if n >= 5 {
			running = "5+"
		}
	}
	waited := 0.0
	if b.QueuedAt != nil {
		waited = b.StartedAt.Sub(*b.QueuedAt).Seconds()
	}
	step := func(name string, script []string, when string, allow bool) M {
		return M{"name": name, "script": script, "timeout": core.Deref(b.Timeout), "when": when, "allow_failure": allow}
	}
	steps := []M{step("script", append(o.strs("before_script"), o.strs("script")...), "on_success", false)}
	if x := o.at("release"); x != nil {
		steps = append(steps, step("release", []string{releaseScript(x)}, "on_success", false))
	}
	if x := o.strs("after_script"); len(x) > 0 {
		steps = append(steps, step("after_script", x, "always", true))
	}
	hooks := []M{}
	for name, script := range o.at("hooks") {
		hooks = append(hooks, M{"name": name, "script": opts{"x": script}.strs("x")})
	}
	services := []M{}
	for _, x := range o.list("services") {
		if v := imageOf(x, true); v != nil {
			services = append(services, v)
		}
	}
	credentials := []M{}
	reg, err := s.projectRegistry(ctx, p)
	if err != nil {
		return nil, err
	}
	if reg != "" {
		credentials = append(credentials, M{"type": "registry", "url": reg, "username": "gitlab-ci-token", "password": token})
	}
	depList := []M{}
	files, err := s.artifactsOf(ctx, idsOf(deps))
	if err != nil {
		return nil, err
	}
	for _, d := range deps {
		x := M{"id": d.ID, "name": d.Name, "token": token}
		for _, a := range files[d.ID] {
			if a.FileType == artifactArchive {
				x["artifacts_file"] = M{"filename": a.File, "size": a.Size}
			}
		}
		if x["artifacts_file"] == nil {
			continue
		}
		depList = append(depList, x)
	}
	tags := conf.TagList
	if tags == nil {
		tags = []string{}
	}
	var root int64 = p.NamespaceID
	if len(p.TraversalIDs) > 0 {
		root = p.TraversalIDs[0]
	}
	// The caches of the protected branches are apart, unless the project says otherwise.
	suffix := ""
	apart, err := core.One[bool](ctx, s.Pool, `SELECT coalesce((SELECT separated_caches FROM project_ci_cd_settings WHERE project_id = $1), true)`, p.ID)
	if err != nil {
		return nil, err
	}
	if apart {
		suffix = "-non_protected"
		level, err := s.ProjectAccess(ctx, run.user, p)
		if err != nil {
			return nil, err
		}
		if b.Protected || level >= core.Maintainer {
			suffix = "-protected"
		}
	}
	features := M{"trace_sections": true, "failure_reasons": failureNames()}
	return M{"id": b.ID, "token": token, "allow_git_fetch": p.BuildAllowGitFetch,
		"job_info": M{"id": b.ID, "name": b.Name, "stage": b.Stage, "tag_list": tags, "retry": tries, "interruptible": core.Deref(b.Interruptible), "allow_failure": b.AllowFailure, "pipeline_id": pipe.ID, "project_id": p.ID, "project_name": p.Name, "project_full_path": p.FullPath,
			"namespace_id": p.NamespaceID, "root_namespace_id": root, "organization_id": 1, "user_id": b.UserID, "time_in_queue_seconds": waited, "project_jobs_running_on_instance_runners_count": running, "queue_size": size, "queue_depth": depth},
		"git_info":    M{"repo_url": clone, "ref": b.Ref, "sha": pipe.SHA, "before_sha": pipe.BeforeSHA, "ref_type": refType, "refspecs": specs, "depth": max(0, depthOf), "repo_object_format": "sha1", "protected": b.Protected},
		"runner_info": M{"uuid": r.UUID, "timeout": core.Deref(b.Timeout), "runner_session_url": nil}, "inputs": []any{}, "variables": l, "steps": steps, "hooks": hooks, "image": imageOf(o["image"], false), "services": services,
		"artifacts": artifactsFor(o.at("artifacts")), "cache": cachesOf(o, suffix, vars), "credentials": credentials, "features": features, "dependencies": depList}, nil
}

func failureNames() []string {
	names := make([]string, 0, len(jobFailures))
	for n := range jobFailures {
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}

func idsOf(deps []dependency) []int64 {
	var out []int64
	for _, d := range deps {
		out = append(out, d.ID)
	}
	return out
}

func unique(l varList) varList {
	last := map[string]int{}
	for i, v := range l {
		last[v.Key] = i
	}
	out := varList{}
	for i, v := range l {
		if last[v.Key] == i {
			out = append(out, v)
		}
	}
	return out
}

// cloneURL is the address the runner clones, with the token of the job.
func (s *API) cloneURL(p *core.Project, token string) string {
	scheme, rest, _ := strings.Cut(s.Cfg.ExternalURL, "://")
	return scheme + "://gitlab-ci-token:" + token + "@" + rest + "/" + p.FullPath + ".git"
}

// deployToken is the token named gitlab-deploy-token, which GitLab gives to the jobs.
func (s *API) deployToken(ctx context.Context, projectID int64) (user, password string, err error) {
	type row struct {
		ID             int64
		Username       *string
		TokenEncrypted *string
	}
	r, err := core.Row[row](ctx, s.Pool, `SELECT t.id, t.username, t.token_encrypted FROM deploy_tokens t JOIN project_deploy_tokens x ON x.deploy_token_id = t.id WHERE x.project_id = $1 AND t.name = 'gitlab-deploy-token' AND NOT t.revoked AND (t.expires_at IS NULL OR t.expires_at > now()) LIMIT 1`, projectID)
	if err != nil || r == nil || r.TokenEncrypted == nil {
		return "", "", err
	}
	user = core.Deref(r.Username)
	if user == "" {
		user = fmt.Sprintf("gitlab+deploy-token-%d", r.ID)
	}
	password, err = s.Box.DecryptToken(*r.TokenEncrypted)
	return user, password, err
}

func imageOf(v any, service bool) M {
	x, ok := v.(map[string]any)
	if name, isText := v.(string); isText {
		x, ok = map[string]any{"name": name}, true
	}
	i := opts(x)
	if !ok || i.str("name") == "" {
		return nil
	}
	ports := []M{}
	for _, p := range i.list("ports") {
		o, _ := p.(map[string]any)
		if o == nil {
			o = map[string]any{"number": p}
		}
		q := M{"number": o["number"], "protocol": "http", "name": "default_port"}
		for _, k := range []string{"protocol", "name"} {
			if o[k] != nil {
				q[k] = o[k]
			}
		}
		ports = append(ports, q)
	}
	executor := any(M{})
	if i["executor_opts"] != nil {
		executor = i["executor_opts"]
	}
	out := M{"name": i.str("name"), "entrypoint": i["entrypoint"], "ports": ports, "executor_opts": executor, "pull_policy": i["pull_policy"]}
	if policy := i.str("pull_policy"); policy != "" && i.list("pull_policy") == nil {
		out["pull_policy"] = []string{policy}
	}
	if service {
		out["alias"], out["command"], out["variables"] = i["alias"], i["command"], variablesOf(i.at("variables"))
	}
	return out
}

func variablesOf(m opts) []M {
	out := []M{}
	for k := range m {
		out = append(out, M{"key": k, "value": m.str(k)})
	}
	slices.SortFunc(out, func(a, b M) int { return strings.Compare(a["key"].(string), b["key"].(string)) })
	return out
}

func artifactsFor(a opts) any {
	if a == nil {
		return nil
	}
	out := []M{}
	if a["paths"] != nil || a["untracked"] != nil {
		x := M{"name": a["name"], "untracked": a["untracked"], "paths": a["paths"], "when": a["when"], "expire_in": a["expire_in"], "artifact_type": "archive", "artifact_format": "zip"}
		if len(a.list("exclude")) > 0 {
			x["exclude"] = a["exclude"]
		}
		out = append(out, x)
	}
	reports := a.at("reports")
	names := make([]string, 0, len(reports))
	for k := range reports {
		names = append(names, k)
	}
	slices.Sort(names)
	for _, name := range names {
		kind, paths := name, reports.strs(name)
		if c := reports.at(name); c != nil {
			kind, paths = c.str("coverage_format"), []string{c.str("path")}
		} else if paths == nil {
			paths = []string{reports.str(name)}
		}
		k, ok := artifactKinds[kind]
		if !ok {
			continue
		}
		x := M{"name": k.File, "paths": paths, "when": "always", "artifact_type": kind, "artifact_format": map[int]string{formatRaw: "raw", formatZip: "zip", formatGzip: "gzip"}[k.Format]}
		if a["expire_in"] != nil {
			x["expire_in"] = a["expire_in"]
		}
		out = append(out, x)
	}
	return out
}

// cachesOf are the caches, whose keys change when the branch isn't protected.
func cachesOf(o opts, suffix string, vars map[string]string) []M {
	list := o.list("cache")
	if one := o.at("cache"); one != nil {
		list = []any{map[string]any(one)}
	}
	out := []M{}
	for _, x := range list {
		m, _ := x.(map[string]any)
		c := opts(m)
		if c == nil {
			continue
		}
		mark := suffix
		if suffix != "" && c["unprotect"] == true {
			mark = "-non_protected"
		}
		key := c.str("key")
		if key == "" {
			key = "default"
		}
		fallback := []string{}
		for _, k := range c.strs("fallback_keys") {
			fallback = append(fallback, k+mark)
		}
		if g := vars["CACHE_FALLBACK_KEY"]; g != "" {
			fallback = append(fallback, g+mark)
		}
		policy, when := c.str("policy"), c.str("when")
		if policy == "" {
			policy = "pull-push"
		}
		policy = ci.Expand(policy, vars, false)
		if when == "" {
			when = "on_success"
		}
		paths := c.strs("paths")
		out = append(out, M{"key": key + mark, "untracked": c["untracked"] == true, "paths": paths, "policy": policy, "when": when, "fallback_keys": fallback})
	}
	return out
}

// releaseScript is the step of the release: keyword: the tools of GitLab do it with the API.
func releaseScript(r opts) string {
	quote := func(s string) string { return `"` + s + `"` }
	old := []string{"release-cli create"}
	for _, k := range []string{"name", "description", "tag_name", "tag_message", "ref", "released_at"} {
		if v := r.str(k); v != "" {
			old = append(old, "--"+strings.ReplaceAll(k, "_", "-"), quote(v))
		}
	}
	for _, m := range r.strs("milestones") {
		old = append(old, "--milestone", quote(m))
	}
	links := r.at("assets").list("links")
	text := func(v any) string {
		raw, _ := json.Marshal(v)
		raw, _ = json.Marshal(string(raw))
		return string(raw)
	}
	for _, l := range links {
		old = append(old, "--assets-link", text(l))
	}
	tag, ref := r.str("tag_name"), r.str("ref")
	if tag == "" {
		tag = "$CI_COMMIT_TAG"
	}
	if ref == "" {
		ref = "$CI_COMMIT_SHA"
	}
	glab := []string{"glab release create -R $CI_PROJECT_PATH", quote(tag)}
	if len(links) > 0 {
		glab = append(glab, "--assets-links", text(links))
	}
	if m := r.strs("milestones"); len(m) > 0 {
		glab = append(glab, "--milestone", quote(strings.Join(m, ",")))
	}
	for _, x := range [][2]string{{"--name", r.str("name")}, {"--experimental-notes-text-or-file", r.str("description")}, {"--ref", ref}, {"--tag-message", r.str("tag_message")}, {"--released-at", r.str("released_at")}} {
		if x[1] != "" {
			glab = append(glab, x[0], quote(x[1]))
		}
	}
	glab = append(glab, "--no-update --no-close-milestone")
	return "if command -v glab > /dev/null 2>&1; then\n  export GITLAB_HOST=$CI_SERVER_URL\n  glab auth login --job-token $CI_JOB_TOKEN --hostname \"$CI_SERVER_FQDN\" --api-protocol $CI_SERVER_PROTOCOL\n  " + strings.Join(glab, " ") + "\nelse\n  " + strings.Join(old, " ") + "\nfi\n"
}

// updateJob is PUT /jobs/:id: the runner says it's alive, or how the job ended.
func (s *API) updateJob(c *C) error {
	ctx := c.R.Context()
	b, err := s.runningJob(c)
	if err != nil {
		return err
	}
	s.touch(ctx, b)
	state := c.P.Str("state")
	if state == "success" || state == "failed" {
		var exit *int
		if c.P.Has("exit_code") {
			exit = core.Ptr(c.P.Int("exit_code", 0))
		}
		reason := c.P.Str("failure_reason")
		if state == "failed" && reason == "" {
			reason = "unknown_failure"
		}
		if err := s.ciTx(ctx, b.PipelineID, func(tx pgx.Tx, p *pipeline) error {
			if b, err = buildByID(ctx, tx, b.ID); err != nil || b == nil || finished(b.Status) {
				return err
			}
			return s.finishJob(ctx, tx, p, b, state, reason, exit)
		}); err != nil {
			return err
		}
	}
	if b != nil {
		c.W.Header().Set("Job-Status", b.Status)
	}
	c.W.Header().Set("X-Gitlab-Trace-Update-Interval", "3")
	return c.OK(200)
}

// patchTrace is PATCH /jobs/:id/trace.
func (s *API) patchTrace(c *C) error {
	ctx := c.R.Context()
	b, err := s.runningJob(c)
	if err != nil {
		return err
	}
	v := c.R.Header.Get("Content-Range")
	if v == "" {
		return httpx.Fail(400, "400 Missing header Content-Range")
	}
	from, _, _ := strings.Cut(v, "-")
	start, err := strconv.ParseInt(strings.TrimSpace(from), 10, 64)
	if err != nil || start < 0 {
		return httpx.Fail(400, "400 Invalid header Content-Range")
	}
	data, err := io.ReadAll(io.LimitReader(c.R.Body, maxTrace+1))
	if err != nil {
		return httpx.BadRequest("the body can't be read")
	}
	if start+int64(len(data)) > maxTrace {
		if err := s.dropJob(ctx, b, "trace_size_exceeded"); err != nil {
			return err
		}
		return httpx.Forbidden("")
	}
	s.touch(ctx, b)
	if start == 0 && c.P.Bool("debug_trace", false) {
		if _, err := s.Pool.Exec(ctx, `UPDATE p_ci_builds SET debug_trace_enabled = true WHERE id = $1`, b.ID); err != nil {
			return err
		}
	}
	size, err := s.appendTrace(ctx, b, start, data)
	if err != nil {
		return err
	}
	c.W.Header().Set("Range", fmt.Sprintf("0-%d", size))
	if size != start+int64(len(data)) {
		return httpx.Fail(416, "416 Range Not Satisfiable")
	}
	c.W.Header().Set("X-Gitlab-Trace-Update-Interval", "3")
	c.W.WriteHeader(http.StatusAccepted)
	_, _ = io.Copy(c.W, bytes.NewReader([]byte("202")))
	return nil
}

// runnerRoutes adds what the runners call.
func (s *API) runnerRoutes() {
	const tag = "Runner protocol"
	s.Add("POST", "/runners", tag, "Register a runner with a registration token", "token* string Registration token\ndescription string Description\nmaintenance_note string Note\npaused boolean Doesn't take jobs\nlocked boolean Only for this project\naccess_level not_protected|ref_protected Protected branches only\nrun_untagged boolean Takes the jobs without tags\ntag_list string[] Tags\nmaximum_timeout integer Longest job in seconds", "RunnerToken", func(c *C) error {
		ctx := c.R.Context()
		token, err := need(c, "token")
		if err != nil {
			return err
		}
		kind, owner, allowed, err := s.registrationToken(ctx, token)
		if err != nil {
			return err
		}
		if kind == 0 {
			return httpx.Forbidden("invalid token supplied")
		}
		if !allowed {
			return httpx.Fail(410, "410 Gone - runner registration disallowed")
		}
		n := newRunner{Type: kind, Owner: owner, Active: true, RunUntagged: true, Token: newRunnerToken(kind)}
		n.Token = crypt.RandomToken("", 20)
		if err := readRunner(c, &n); err != nil {
			return err
		}
		r, err := s.createRunner(ctx, n)
		if err != nil {
			return err
		}
		return c.Created(M{"id": r.ID, "token": n.Token, "token_expires_at": nil})
	})
	s.Add("DELETE", "/runners", tag, "Unregister a runner", "token* string Token of the runner", "", func(c *C) error {
		r, _, err := s.theRunner(c, c.P.Str("token"), false)
		if err != nil {
			return err
		}
		if err := s.deleteRunner(c.R.Context(), r.ID); err != nil {
			return err
		}
		return c.NoContent()
	})
	s.Add("DELETE", "/runners/managers", tag, "Unregister a machine of a runner", "token* string Token of the runner\nsystem_id* string Machine", "", func(c *C) error {
		r, _, err := s.theRunner(c, c.P.Str("token"), false)
		if err != nil {
			return err
		}
		t, err := s.Pool.Exec(c.R.Context(), `DELETE FROM ci_runner_machines WHERE runner_id = $1 AND system_xid = $2`, r.ID, c.P.Str("system_id"))
		if err != nil {
			return err
		}
		if t.RowsAffected() == 0 {
			return httpx.NotFound("Runner manager")
		}
		return c.NoContent()
	})
	s.Add("POST", "/runners/verify", tag, "Check the token of a runner", "token* string Token of the runner\nsystem_id string Machine", "RunnerToken", func(c *C) error {
		r, _, err := s.theRunner(c, c.P.Str("token"), true)
		if err != nil {
			return err
		}
		return c.OK(M{"id": r.ID, "token": c.P.Str("token"), "token_expires_at": r.TokenExpiresAt})
	})
	s.Add("POST", "/runners/reset_authentication_token", tag, "Change the token of a runner", "token* string Current token", "RunnerToken", func(c *C) error {
		r, _, err := s.theRunner(c, c.P.Str("token"), false)
		if err != nil {
			return err
		}
		token, err := s.resetRunnerToken(c.R.Context(), r)
		if err != nil {
			return err
		}
		return c.Created(M{"token": token, "token_expires_at": nil})
	})
	s.Add("GET", "/runners/router/discovery", tag, "Job router: there is none, so the runners which look for it (FF_USE_JOB_ROUTER) ask for their jobs with POST /jobs/request", "", "", func(c *C) error {
		return httpx.Fail(501, "Job Router is not available. Please contact your administrator.")
	})
	s.Add("POST", "/jobs/request", tag, "Ask for a job", "token* string Token of the runner\nsystem_id string Machine\ninfo object Version, platform and features of the runner", "JobRequest", s.requestJob)
	s.Add("PUT", "/jobs/:id", tag, "Update the state of a job", "token* string Token of the job\nstate running|success|failed State\nfailure_reason string Why it failed\nexit_code integer Exit code of the script", "", s.updateJob)
	s.Add("PATCH", "/jobs/:id/trace", tag, "Add a part to the log (Content-Range header, raw body)", "", "", s.patchTrace)
	s.Add("POST", "/jobs/:id/artifacts/authorize", tag, "Ask whether an upload is allowed", "artifact_type string Type\nfilesize integer Size", "", func(c *C) error {
		b, err := s.runningJob(c)
		if err != nil {
			return err
		}
		p, err := s.ProjectByID(c.R.Context(), b.ProjectID)
		if err != nil {
			return err
		}
		limit, err := s.maxArtifact(c.R.Context(), p)
		if err != nil {
			return err
		}
		if c.P.Int64("filesize", 0) > limit {
			return tooLarge()
		}
		return c.OK(M{"MaximumSize": limit})
	})
	s.Add("POST", "/jobs/:id/artifacts", tag, "Send files of a job", "file* binary File\nexpire_in string Life of the file\nartifact_type string Type (default: archive)\nartifact_format raw|zip|gzip Format", "", s.uploadArtifact)
	s.Add("GET", "/jobs/:id/artifacts", tag, "Download the files of a job this one depends on", "token string Token of the job", "", func(c *C) error {
		ctx := c.R.Context()
		id, err := intParam(c, "id")
		if err != nil {
			return err
		}
		token := first(c.R.Header.Get("Job-Token"), c.P.Str("token"))
		if token == "" {
			return httpx.Forbidden("")
		}
		j, err := s.JobByToken(ctx, token)
		if err != nil {
			return err
		}
		b, err := buildByID(ctx, s.Pool, id)
		if err != nil {
			return err
		}
		if j == nil || b == nil {
			return httpx.Forbidden("")
		}
		p, err := s.ProjectByID(ctx, b.ProjectID)
		if err != nil {
			return err
		}
		ok, err := s.JobMayRead(ctx, j, p)
		if err != nil {
			return err
		}
		if !ok || j.UserID == nil {
			return httpx.Forbidden("")
		}
		u, err := s.UserByID(ctx, *j.UserID)
		if err != nil {
			return err
		}
		level, err := s.ProjectAccess(ctx, u, p)
		if err != nil {
			return err
		}
		x := &Project{Project: p, Level: level, User: u}
		a, err := s.artifactOf(ctx, b.ID, artifactArchive)
		if err != nil {
			return err
		}
		if a == nil {
			return httpx.NotFound("")
		}
		// artifacts:access is for the people: the jobs of the same project always read them.
		if j.ProjectID != b.ProjectID && !x.mayReadArtifacts(a) {
			return httpx.Forbidden("")
		}
		return s.sendFile(c, s.Files.Artifacts.In(a.FileStore), a.key(), a.File, "application/zip")
	})
}
