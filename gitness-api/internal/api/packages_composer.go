package api

import (
	"context"
	"encoding/json"
	"io"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/core"
	"gitness-api/internal/httpx"
)

var (
	composerName    = regexp.MustCompile(`^[a-z0-9](?:[_.-]?[a-z0-9]+)*/[a-z0-9](?:(?:[_.]|-{1,2})?[a-z0-9]+)*$`)
	composerVersion = regexp.MustCompile(`^v?\d+(\.\d+){0,3}([._-]?(stable|beta|b|RC|rc|alpha|a|patch|pl|p)([.-]?\d+)*)?([.-]?dev)?$`)
	composerBranch  = regexp.MustCompile(`^v?(\d+|x)(\.(\d+|x|X|\*))*$`)
)

// composerRoutes: a package is a tag or a branch of its project. Its archive is made once, and put in the bucket.
func (s *API) composerRoutes() {
	publish := func(c *C, at *packSource) error {
		ctx, p := c.R.Context(), at.project
		ref, version := "", ""
		switch tag, branch := c.P.Str("tag"), c.P.Str("branch"); {
		case tag != "":
			if !composerVersion.MatchString(tag) {
				return httpx.Unprocessable("the tag isn't a version of Composer")
			}
			ref, version = "refs/tags/"+tag, strings.TrimPrefix(tag, "v")
		case composerBranch.MatchString(branch):
			ref, version = "refs/heads/"+branch, strings.TrimPrefix(branch, "v")+"-dev"
		case branch != "":
			ref, version = "refs/heads/"+branch, "dev-"+branch
		default:
			return httpx.Missing("tag or branch")
		}
		repo := s.Repo(p)
		sha, err := repo.Resolve(ctx, ref)
		if err != nil {
			return httpx.NotFound("Tag or branch")
		}
		raw, err := repo.ReadFile(ctx, sha, "composer.json", 1<<20)
		var x map[string]any
		if err != nil || json.Unmarshal(raw, &x) != nil {
			return httpx.Unprocessable("the project has no composer.json which can be read at this place")
		}
		name := asText(x["name"])
		if !composerName.MatchString(name) {
			return httpx.Unprocessable("the name of the composer.json isn't valid: vendor/package is expected")
		}
		r, w := io.Pipe()
		go func() { _ = w.CloseWithError(repo.Archive(ctx, sha, "zip", core.ArchiveName(p, sha, sha), "", w)) }()
		defer r.Close()
		if _, err := s.save(c, at, upload{Kind: composer, Name: name, Version: version, File: strings.ReplaceAll(name, "/", "-") + "-" + sha[:min(12, len(sha))] + ".zip",
			Write: func(ctx context.Context, tx pgx.Tx, id int64, _ *sums) error {
				_, err := tx.Exec(ctx, `INSERT INTO packages_composer_metadata (package_id, project_id, target_sha, composer_json) VALUES ($1, $2, $3::text::bytea, $4)
					ON CONFLICT (package_id) DO UPDATE SET target_sha = $3::text::bytea, composer_json = $4`, id, p.ID, sha, x)
				return err
			}}, r); err != nil {
			return err
		}
		return c.Created(M{"message": "201 Created"})
	}
	s.wire("POST", "/projects/:id/packages/composer", publish)
	s.wire("GET", "/projects/:id/packages/composer/archives/*", func(c *C, at *packSource) error {
		name := strings.TrimSuffix(c.Param("*"), ".zip")
		f, err := s.newestFile(c.R.Context(), `k.project_id = $1 AND k.package_type = $2 AND k.name = $3 AND f.file_name LIKE '%-' || $4 || '.zip'`, at.project.ID, composer, name, cut(c.P.Str("sha"), 12))
		if err != nil {
			return err
		}
		return s.send(c, f)
	})
	for _, root := range []string{"/group/:id/-/packages/composer", "/groups/:id/-/packages/composer"} {
		s.wire("GET", root+"/packages.json", func(c *C, at *packSource) error {
			w, _, err := s.where(c, at, composer, "k.version IS NOT NULL")
			if err != nil {
				return err
			}
			names, err := core.Col[string](c.R.Context(), s.Pool, `SELECT DISTINCT k.name FROM packages_packages k WHERE `+w.SQL()+` ORDER BY 1`, w.Args...)
			if err != nil {
				return err
			}
			if x := at.auth; len(names) == 0 && x.User == nil && x.Deploy == nil && x.Job == nil {
				return missing(c, "Package")
			}
			return c.OK(M{"packages": []M{}, "metadata-url": s.WebURL("api/v4/group/%d/-/packages/composer/p2/", at.group.ID) + "%package%.json", "available-packages": append([]string{}, names...)})
		})
		s.wire("GET", root+"/p2/*", func(c *C, at *packSource) error {
			name, dev := strings.CutSuffix(strings.TrimSuffix(c.Param("*"), ".json"), "~dev")
			w, _, err := s.where(c, at, composer, "k.name = ? AND k.version IS NOT NULL", name)
			if err != nil {
				return err
			}
			type row struct {
				ID, ProjectID  int64
				Version, SHA   string
				JSON           json.RawMessage `db:"json"`
				SHA1, FileName string
			}
			l, err := core.Rows[row](c.R.Context(), s.Pool, `SELECT DISTINCT ON (k.version) k.id, k.project_id, k.version, encode(m.target_sha, 'escape') AS sha, m.composer_json AS json, coalesce(encode(f.file_sha1, 'escape'), '') AS sha1, f.file_name
				FROM packages_packages k JOIN packages_composer_metadata m ON m.package_id = k.id JOIN packages_package_files f ON f.package_id = k.id AND f.status = 0 WHERE `+w.SQL()+` ORDER BY k.version, f.id DESC`, w.Args...)
			if err != nil {
				return err
			}
			if len(l) == 0 {
				return missing(c, "Package")
			}
			out := []M{}
			for _, k := range l {
				if unstable := strings.HasPrefix(k.Version, "dev-") || strings.HasSuffix(k.Version, "-dev"); unstable != dev {
					continue
				}
				m := M{}
				if err := json.Unmarshal(k.JSON, &m); err != nil {
					return err
				}
				out = append(out, merge(m, M{"name": name, "version": k.Version, "uid": k.ID, "dist": M{"type": "zip", "reference": k.SHA, "shasum": k.SHA1,
					"url": s.WebURL("api/v4/projects/%d/packages/composer/archives/%s.zip?sha=%s", k.ProjectID, name, k.SHA)}}))
			}
			return c.OK(M{"packages": M{name: out}})
		})
	}
}
