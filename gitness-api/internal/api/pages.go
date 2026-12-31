package api

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/ci"
	"gitness-api/internal/core"
	"gitness-api/internal/files"
	"gitness-api/internal/httpx"
	"gitness-api/internal/pages"
)

// Pages: a job publishes a website, which is in a bucket as the packages. This file publishes, pages_host.go serves.

const (
	pagesKind = "pages"
	pagesJob  = "pages_publish"
	// oldPages is how long a site which was replaced can be put back.
	oldPages = 3 * 24 * time.Hour
	// prefixLife is the life of a site under a prefix, such as the preview of a merge request.
	prefixLife = 24 * time.Hour
	siteFiles  = 2 // the archive and its index
)

// siteRow is a row of GitLab's pages_deployments, with the place of the site.
type siteRow struct {
	ID, ProjectID, StoreID int64
	Key                    string
	StoreAt                time.Time // its key changed then
	JobID                  *int64
	FileCount              int
	Size                   int64
	RootDirectory          string
	PathPrefix, BuildRef   string
	CreatedAt              time.Time
	DeletedAt, ExpiresAt   *time.Time
}

const (
	deploymentColumns = `d.id, d.project_id, g.store_id, g.key, (SELECT a.updated_at FROM gitness_artifact_stores a WHERE a.id = g.store_id) AS store_at, d.ci_build_id AS job_id, d.file_count, coalesce(d.size, 0) AS size, coalesce(d.root_directory, '') AS root_directory, coalesce(d.path_prefix, '') AS path_prefix,
	coalesce(d.build_ref, '') AS build_ref, d.created_at, d.deleted_at, d.expires_at`
	deploymentFrom = ` FROM pages_deployments d JOIN gitness_pages g ON g.deployment_id = d.id `
	onlinePages    = `d.deleted_at IS NULL AND (d.expires_at IS NULL OR d.expires_at > now())`
)

func (s *API) deployments(ctx context.Context, cond string, args ...any) ([]siteRow, error) {
	return core.Rows[siteRow](ctx, s.Pool, `SELECT `+deploymentColumns+deploymentFrom+`WHERE `+cond+` ORDER BY d.deleted_at IS NOT NULL, d.id DESC LIMIT 200`, args...)
}

// pagesPath is where a project is in the domain of the sites: its host, then its path without a slash at the end.
func (s *API) pagesPath(full string) (host, at string) {
	u, err := url.Parse(s.Cfg.PagesURL)
	if err != nil || u.Host == "" {
		return "", ""
	}
	full = strings.ToLower(full)
	if s.Cfg.PagesInPath {
		return u.Host, "/" + full
	}
	top, rest, _ := strings.Cut(full, "/")
	host = top + "." + u.Host
	if rest == top+"."+u.Hostname() { // the project which has the name of the host is at its root
		return host, ""
	}
	return host, "/" + rest
}

// pagesURL is the address of a site, empty when the instance has no domain for them.
func (s *API) pagesURL(full, prefix string) string {
	host, at := s.pagesPath(full)
	if host == "" {
		return ""
	}
	scheme, _, _ := strings.Cut(s.Cfg.PagesURL, "://")
	if prefix != "" {
		at += "/" + prefix
	}
	return scheme + "://" + host + at
}

// pagesOf reads the options of a job which publishes a site.
func pagesOf(name string, o opts) (opts, bool) {
	v := o["pages"]
	if v == false || v == nil && name != "pages" {
		return nil, false
	}
	return o.at("pages"), true
}

var outOfPrefix = regexp.MustCompile(`[^a-z0-9.-]`)

// pagesPrefix is path_prefix, once its variables are known.
func pagesPrefix(o opts, vars map[string]string) string {
	v := outOfPrefix.ReplaceAllString(strings.ToLower(ci.Expand(o.str("path_prefix"), vars, false)), "-")
	return strings.Trim(v[:min(len(v), 63)], "-.")
}

// publishLater has the site of a job published, once the job succeeded.
func (s *API) publishLater(ctx context.Context, tx pgx.Tx, b *build) error {
	if _, ok := pagesOf(b.Name, b.conf().Options); !ok {
		return nil
	}
	return s.Enqueue(ctx, tx, pagesJob, core.Task{Project: b.ProjectID, ID: b.ID}, core.Options{})
}

func (s *API) publishPages(ctx context.Context, t core.Task, p *core.Project, _ *core.User) error {
	b, err := buildByID(ctx, s.Pool, t.ID)
	if err != nil || b == nil || p == nil {
		return err
	}
	err = s.publish(ctx, p, b)
	if err == nil {
		_, err = s.Pool.Exec(ctx, `DELETE FROM gitness_pages_problems WHERE project_id = $1`, p.ID)
		return err
	}
	var known pages.Problem
	why := "Gitness couldn't write the site in its bucket, and tries again"
	if ok := errors.As(err, &known); ok {
		why = string(known)
	}
	slog.Warn("a site wasn't published", "project", p.FullPath, "job", b.ID, "error", err)
	if _, e := s.Pool.Exec(ctx, `INSERT INTO gitness_pages_problems (project_id, job_id, message) VALUES ($1, $2, $3) ON CONFLICT (project_id) DO UPDATE SET job_id = excluded.job_id, message = excluded.message, created_at = now()`, p.ID, b.ID, why); e != nil {
		return e
	}
	if known != "" {
		return nil
	}
	return err
}

func (s *API) publish(ctx context.Context, p *core.Project, b *build) error {
	o := b.conf().Options
	conf, ok := pagesOf(b.Name, o)
	if !ok {
		return nil
	}
	access, max, err := s.pagesLimits(ctx, p.ID)
	if err != nil {
		return err
	}
	if access == 0 {
		return pages.Problem("Pages is disabled in the settings of the project")
	}
	a, err := s.storeOf(ctx, pagesKind, p.ID, p.TraversalIDs)
	if err != nil {
		return err
	}
	if a == nil {
		return pages.Problem("There's no bucket for the sites yet: an owner adds it in Settings > Packages and registries")
	}
	if a.AccessKey == nil {
		return pages.Problem("The bucket " + a.Name + " has no key yet: an owner gives it in Settings > Packages and registries")
	}
	to, err := s.connection(a)
	if err != nil {
		return err
	}
	list, err := s.varsOf(ctx, &ciRun{s: s, project: p}, b, true)
	if err != nil {
		return err
	}
	vars := list.expanded().hash()
	root := first(conf.str("publish"), o.str("publish"), "public")
	prefix := pagesPrefix(conf, vars)
	var expires *time.Time
	if prefix != "" {
		expires = core.Ptr(core.Now().Add(prefixLife))
	}
	if v := conf.str("expire_in"); v == "never" {
		expires = nil
	} else if d, ok := ci.ParseDuration(v); ok && d > 0 {
		expires = core.Ptr(core.Now().Add(d))
	}
	z, _, err := s.openArchive(ctx, b.ID)
	if err != nil {
		return err
	}
	if z == nil {
		return pages.Problem("The job kept no artifacts")
	}
	defer z.Close()
	d := siteRow{ProjectID: p.ID, StoreID: a.ID, JobID: &b.ID, Key: fmt.Sprintf("pages/%d/%d", p.ID, b.ID), RootDirectory: strings.Trim(path.Clean("/"+ci.Expand(root, vars, false)), "/"), PathPrefix: prefix, BuildRef: b.Ref, ExpiresAt: expires}
	sum, err := s.storeSite(ctx, to.files, z.Reader, &d, max)
	if err != nil {
		return err
	}
	done, err := s.addDeployment(ctx, &d, sum)
	if err == nil && !done { // a later job has already published
		err = s.Enqueue(ctx, s.Pool, eraseJob, core.Task{}.With(eraseArtifacts{Store: a.ID, Keys: d.files()}), core.Options{})
	}
	if err == nil && done {
		slog.Info("a site was published", "project", p.FullPath, "job", b.ID, "files", d.FileCount, "size", d.Size, "prefix", prefix)
	}
	return err
}

// pagesLimits are the access level of the site of a project, and its largest size: 0 without any limit.
func (s *API) pagesLimits(ctx context.Context, project int64) (access int, max int64, err error) {
	type row struct {
		Access int
		Max    int64
	}
	r, err := core.Row[row](ctx, s.Pool, `SELECT coalesce((SELECT f.pages_access_level FROM project_features f WHERE f.project_id = p.id LIMIT 1), 10)::int AS access,
		coalesce(p.max_pages_size, (SELECT n.max_pages_size FROM namespaces n WHERE n.id = p.namespace_id), (SELECT x.max_pages_size FROM application_settings x ORDER BY x.id DESC LIMIT 1), 100)::bigint << 20 AS max
		FROM projects p WHERE p.id = $1`, project)
	if err != nil || r == nil {
		return 0, 0, err
	}
	return r.Access, r.Max, nil
}

func (d *siteRow) files() []string {
	return []string{path.Join(d.Key, pages.Archive), path.Join(d.Key, pages.Contents)}
}

// storeSite writes the archive of a site, then its index, and gives the digest of the first one.
func (s *API) storeSite(ctx context.Context, to files.Store, in *zip.Reader, d *siteRow, max int64) ([]byte, error) {
	dir, err := os.MkdirTemp("", "gitness-pages-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	names := [siteFiles]string{filepath.Join(dir, pages.Archive), filepath.Join(dir, pages.Contents)}
	f, err := os.Create(names[0])
	if err != nil {
		return nil, err
	}
	sum := newDigest(f)
	x, err := pages.Pack(in, d.RootDirectory, max, sum)
	if err = errors.Join(err, f.Close()); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(x)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(names[1], raw, 0o600); err != nil {
		return nil, err
	}
	d.FileCount, d.Size = len(x.Files), x.Size()
	for i, key := range d.files() {
		if err := to.Put(ctx, key, names[i]); err != nil {
			return nil, err
		}
	}
	return sum.h.Sum(nil), nil
}

// lockPages has the sites of a project change one after the other.
func lockPages(ctx context.Context, tx pgx.Tx, project int64) error {
	_, err := tx.Exec(ctx, `SELECT 1 FROM projects WHERE id = $1 FOR NO KEY UPDATE`, project)
	return err
}

// addDeployment puts a site online, in the place of the one which has the same prefix. It doesn't when a later job has.
func (s *API) addDeployment(ctx context.Context, d *siteRow, sum []byte) (done bool, err error) {
	err = s.Tx(ctx, func(tx pgx.Tx) error {
		if err := lockPages(ctx, tx, d.ProjectID); err != nil {
			return err
		}
		type last struct {
			ID    int64
			JobID int64
		}
		l, err := core.Row[last](ctx, tx, `SELECT d.id, coalesce(d.ci_build_id, 0) AS job_id`+deploymentFrom+`WHERE d.project_id = $1 AND coalesce(d.path_prefix, '') = $2 ORDER BY d.ci_build_id DESC NULLS LAST LIMIT 1`, d.ProjectID, d.PathPrefix)
		if err != nil {
			return err
		}
		if l != nil && l.JobID >= *d.JobID {
			done = l.JobID == *d.JobID // the same task, a second time
			return nil
		}
		if err := tx.QueryRow(ctx, `INSERT INTO pages_deployments (created_at, updated_at, project_id, ci_build_id, file_store, file, file_count, file_sha256, size, root_directory, path_prefix, build_ref, upload_ready, expires_at)
			VALUES (now(), now(), $1, $2, 2, $3, $4, $5, $6, $7, nullif($8, ''), $9, true, $10) RETURNING id`, d.ProjectID, d.JobID, pages.Archive, d.FileCount, sum, d.Size, d.RootDirectory, d.PathPrefix, d.BuildRef, d.ExpiresAt).Scan(&d.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO gitness_pages (deployment_id, store_id, key) VALUES ($1, $2, $3)`, d.ID, d.StoreID, d.Key); err != nil {
			return err
		}
		done = true
		return replaced(ctx, tx, d)
	})
	return done, err
}

// replaced takes offline the other sites which have the same address.
func replaced(ctx context.Context, tx pgx.Tx, d *siteRow) error {
	_, err := tx.Exec(ctx, `UPDATE pages_deployments SET deleted_at = now(), updated_at = now() WHERE project_id = $1 AND coalesce(path_prefix, '') = $2 AND id <> $3 AND deleted_at IS NULL`, d.ProjectID, d.PathPrefix, d.ID)
	return err
}

// erasePages forgets the sites of a condition, and has them deleted from their buckets afterwards.
func (s *API) erasePages(ctx context.Context, tx pgx.Tx, cond string, args ...any) error {
	l, err := core.Rows[siteRow](ctx, tx, `SELECT `+deploymentColumns+deploymentFrom+`WHERE `+cond+` FOR UPDATE OF d SKIP LOCKED`, args...)
	if err != nil {
		return err
	}
	keys, ids := map[int64][]string{}, []int64{}
	for _, d := range l {
		keys[d.StoreID] = append(keys[d.StoreID], d.files()...)
		ids = append(ids, d.ID)
	}
	for id, k := range keys {
		if err := s.Enqueue(ctx, tx, eraseJob, core.Task{}.With(eraseArtifacts{Store: id, Keys: k}), core.Options{}); err != nil {
			return err
		}
	}
	_, err = tx.Exec(ctx, `DELETE FROM pages_deployments WHERE id = ANY($1)`, ids)
	return err
}

// cleanPages deletes the sites which are offline for long enough, and the ones which expired.
func (s *API) cleanPages(ctx context.Context) error {
	return s.Tx(ctx, func(tx pgx.Tx) error {
		return s.erasePages(ctx, tx, `d.deleted_at < $1 OR d.expires_at < now()`, core.Now().Add(-oldPages))
	})
}

func (s *API) siteView(p *core.Project, d *siteRow) M {
	online := d.DeletedAt == nil && (d.ExpiresAt == nil || d.ExpiresAt.After(time.Now()))
	return M{"id": d.ID, "created_at": httpx.Time(&d.CreatedAt), "url": s.pagesURL(p.FullPath, d.PathPrefix), "path_prefix": d.PathPrefix, "root_directory": d.RootDirectory, "online": online, "file_count": d.FileCount, "size": d.Size,
		"ref": d.BuildRef, "job_id": d.JobID, "expires_at": httpx.Time(d.ExpiresAt), "deleted_at": httpx.Time(d.DeletedAt)}
}

func (s *API) siteViews(p *core.Project, l []siteRow) []M {
	out := []M{}
	for i := range l {
		out = append(out, s.siteView(p, &l[i]))
	}
	return out
}

func (s *API) pagesView(ctx context.Context, p *Project) (M, error) {
	access, max, err := s.pagesLimits(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	ok, err := s.maySee(ctx, p.Project, access, p.User)
	if err != nil {
		return nil, err
	}
	if !ok && p.Level < core.Developer {
		return nil, httpx.NotFound("")
	}
	a, err := s.storeOf(ctx, pagesKind, p.ID, p.TraversalIDs)
	if err != nil {
		return nil, err
	}
	anyone, err := s.maySee(ctx, p.Project, access, nil)
	if err != nil {
		return nil, err
	}
	m := M{"configured": s.Cfg.PagesURL != "", "ready": a != nil && a.AccessKey != nil, "url": nil, "access_level": levelName(access), "public": anyone, "served": s.Cfg.PagesURL != "" && access > 0 && (anyone || !s.Cfg.PagesInPath), "max_size": max, "deployments": []M{}, "problem": nil}
	cond := `d.project_id = $1 AND ` + onlinePages
	if p.Level >= core.Developer {
		cond = `d.project_id = $1`
	}
	l, err := s.deployments(ctx, cond, p.ID)
	if err != nil {
		return nil, err
	}
	m["deployments"] = s.siteViews(p.Project, l)
	if u := s.pagesURL(p.FullPath, ""); u != "" {
		m["url"] = u + "/"
	}
	if p.Level < core.Developer {
		return m, nil
	}
	type problem struct {
		JobID     int64
		Message   string
		CreatedAt time.Time
	}
	x, err := core.Row[problem](ctx, s.Pool, `SELECT job_id, message, created_at FROM gitness_pages_problems WHERE project_id = $1`, p.ID)
	if x != nil {
		m["problem"] = M{"job_id": x.JobID, "message": x.Message, "created_at": httpx.Time(&x.CreatedAt)}
	}
	return m, err
}

// PagesRoutes adds the websites of the projects. After ArtifactRoutes.
func (s *API) PagesRoutes() {
	const tag = "Pages"
	s.HandleSlow(pagesJob, s.publishPages)
	s.Every("pages_clean", time.Hour, s.cleanPages)
	unpublish := func(ctx context.Context, p *core.Project) error {
		core.TrailOf(ctx).Target = p.FullPath
		_, err := s.Pool.Exec(ctx, `UPDATE pages_deployments SET deleted_at = now(), updated_at = now() WHERE project_id = $1 AND deleted_at IS NULL`, p.ID)
		return err
	}
	s.Add("GET", "/projects/:id/pages", tag, "The website of a project", "", "Pages", s.project(Maintain, func(c *C, p *Project) error {
		l, err := s.deployments(c.R.Context(), `d.project_id = $1 AND `+onlinePages, p.ID)
		if err != nil {
			return err
		}
		return c.OK(M{"url": s.pagesURL(p.FullPath, ""), "is_unique_domain_enabled": false, "force_https": strings.HasPrefix(s.Cfg.PagesURL, "https://"), "deployments": s.siteViews(p.Project, l), "primary_domain": nil})
	}))
	s.Add("DELETE", "/projects/:id/pages", tag, "Take the website of a project offline, with its previews", "", "", s.project(Maintain, func(c *C, p *Project) error {
		if err := unpublish(c.R.Context(), p.Project); err != nil {
			return err
		}
		return c.NoContent()
	}))
	s.Add("GET", "/v1/projects/:id/pages", tag, "The website of a project, for who can see it: its address, its deployments, and for the developers the ones which can be put back and why the last one failed", "", "PagesSite", s.project(ReadProject, func(c *C, p *Project) error {
		m, err := s.pagesView(c.R.Context(), p)
		if err != nil {
			return err
		}
		return c.OK(m)
	}))
	one := func(change func(ctx context.Context, tx pgx.Tx, d *siteRow) error) httpx.Handler {
		return s.project(Maintain, func(c *C, p *Project) error {
			ctx := c.R.Context()
			id, err := strconv.ParseInt(c.Param("deployment_id"), 10, 64)
			if err != nil {
				return httpx.NotFound("Deployment")
			}
			err = s.Tx(ctx, func(tx pgx.Tx) error {
				if err := lockPages(ctx, tx, p.ID); err != nil {
					return err
				}
				d, err := core.Row[siteRow](ctx, tx, `SELECT `+deploymentColumns+deploymentFrom+`WHERE d.id = $1 AND d.project_id = $2`, id, p.ID)
				if err != nil {
					return err
				}
				if d == nil {
					return httpx.NotFound("Deployment")
				}
				return change(ctx, tx, d)
			})
			if err != nil {
				return err
			}
			m, err := s.pagesView(ctx, p)
			if err != nil {
				return err
			}
			return c.OK(m)
		})
	}
	s.Add("GET", "/v1/projects/:id/pages/deployments", tag, "List the deployments of a website: the ones online, then the ones which can be put back", "", "PagesDeployment[]", s.project(Develop, func(c *C, p *Project) error {
		l, err := s.deployments(c.R.Context(), `d.project_id = $1`, p.ID)
		if err != nil {
			return err
		}
		return c.OK(s.siteViews(p.Project, l))
	}))
	s.Add("DELETE", "/v1/projects/:id/pages/deployments/:deployment_id", tag, "Take a deployment offline. It can be put back for 3 days", "", "PagesSite", one(func(ctx context.Context, tx pgx.Tx, d *siteRow) error {
		_, err := tx.Exec(ctx, `UPDATE pages_deployments SET deleted_at = now(), updated_at = now() WHERE id = $1 AND deleted_at IS NULL`, d.ID)
		return err
	}))
	s.Add("POST", "/v1/projects/:id/pages/deployments/:deployment_id/restore", tag, "Put a former deployment back online, in the place of the one which has the same address", "", "PagesSite", one(func(ctx context.Context, tx pgx.Tx, d *siteRow) error {
		if d.ExpiresAt != nil && d.ExpiresAt.Before(time.Now()) {
			return httpx.Conflict("It has expired")
		}
		if _, err := tx.Exec(ctx, `UPDATE pages_deployments SET deleted_at = NULL, updated_at = now() WHERE id = $1`, d.ID); err != nil {
			return err
		}
		return replaced(ctx, tx, d)
	}))
	s.pagesDomainRoutes()
	s.pagesSessionRoutes()
}
