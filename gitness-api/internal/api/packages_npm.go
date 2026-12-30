package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"path"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/bump"
	"gitness-api/internal/core"
	"gitness-api/internal/httpx"
)

var (
	npmName = regexp.MustCompile(`^(?:@[a-z0-9~-][a-z0-9._~-]*/)?[A-Za-z0-9~-][A-Za-z0-9._~-]*$`)
	npmTag  = regexp.MustCompile(`^[^\s/%]{1,255}$`)
	// npmKept is what npm needs to install a package.
	npmKept = []string{"name", "version", "description", "license", "dependencies", "optionalDependencies", "peerDependencies", "peerDependenciesMeta", "bundleDependencies", "bundledDependencies",
		"devDependencies", "bin", "directories", "engines", "os", "cpu", "libc", "hasInstallScript", "_hasShrinkwrap", "deprecated", "dist"}
	// npmDropped are left out, one after the other, when a description is too large for the table.
	npmDropped = []string{"devDependencies", "description", "directories", "engines"}
)

const maxNPM = 19000 // the table takes 20000 characters

func npmManifest(version map[string]any) ([]byte, error) {
	kept := M{}
	for _, k := range npmKept {
		if v, ok := version[k]; ok {
			kept[k] = v
		}
	}
	for i := 0; ; i++ {
		raw, err := json.Marshal(kept)
		if err != nil || len(raw) < maxNPM {
			return raw, err
		}
		if i == len(npmDropped) {
			return nil, httpx.Invalid("the package.json is too large")
		}
		delete(kept, npmDropped[i])
	}
}

// setNPMTags moves tags to a version: no other one of the package keeps them.
func setNPMTags(ctx context.Context, tx pgx.Tx, project, id int64, name string, tags []string) error {
	for _, t := range tags {
		if !npmTag.MatchString(t) {
			return httpx.BadRequest("the tag isn't valid")
		}
		if _, err := tx.Exec(ctx, `DELETE FROM packages_tags t USING packages_packages k WHERE k.id = t.package_id AND k.project_id = $1 AND k.package_type = $2 AND k.name = $3 AND t.name = $4`, project, npm, name, t); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO packages_tags (package_id, project_id, name, created_at, updated_at) VALUES ($1, $2, $3, now(), now())`, id, project, t); err != nil {
			return err
		}
	}
	return nil
}

func (s *API) publishNPM(c *C, at *packSource, name string) error {
	versions, files := c.P.Map("versions"), c.P.Map("_attachments")
	if len(files) == 0 {
		return s.deprecateNPM(c, at, name, versions)
	}
	if len(versions) != 1 || len(files) != 1 {
		return httpx.BadRequest("one version and one file are expected")
	}
	version, manifest := "", httpx.Params{}
	for v := range versions {
		version, manifest = v, versions.Map(v)
	}
	if _, ok := bump.TagVersion(version); !ok || strings.HasPrefix(version, "v") {
		return httpx.BadRequest("the version isn't a semantic version")
	}
	if manifest.Str("name") != name {
		return httpx.BadRequest("the name of the package isn't the one of the address")
	}
	file, data := "", ""
	for k := range files {
		file, data = path.Base(k), files.Map(k).Str("data")
	}
	content, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		return httpx.BadRequest("the file can't be read")
	}
	tags := []string{}
	for t, v := range c.P.Map("dist-tags") {
		if asText(v) == version {
			tags = append(tags, t)
		}
	}
	dist := manifest.Map("dist")
	_, err = s.save(c, at, upload{Kind: npm, Name: name, Version: version, File: file, Once: true,
		Check: func(got *sums) error {
			if want := dist.Str("shasum"); want != "" && want != got.SHA1 {
				return httpx.BadRequest("the file isn't the one of its shasum")
			}
			return nil
		},
		Write: func(ctx context.Context, tx pgx.Tx, id int64, got *sums) error {
			manifest["dist"] = M{"shasum": got.SHA1, "integrity": dist.Str("integrity")}
			raw, err := npmManifest(manifest)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO packages_npm_metadata (package_id, project_id, package_json) VALUES ($1, $2, $3)`, id, at.project.ID, raw); err != nil {
				return err
			}
			return setNPMTags(ctx, tx, at.project.ID, id, name, tags)
		}}, bytes.NewReader(content))
	if err != nil {
		return err
	}
	return c.OK(M{"message": "201 Created", "success": true})
}

// deprecateNPM is npm deprecate: it sends the descriptions again, without any file.
func (s *API) deprecateNPM(c *C, at *packSource, name string, versions httpx.Params) error {
	for v := range versions {
		if !versions.Map(v).Has("deprecated") {
			continue
		}
		if _, err := s.Pool.Exec(c.R.Context(), `UPDATE packages_npm_metadata m SET package_json = CASE WHEN $5 = '' THEN m.package_json - 'deprecated' ELSE jsonb_set(m.package_json, '{deprecated}', to_jsonb($5::text)) END
			FROM packages_packages k WHERE k.id = m.package_id AND k.project_id = $1 AND k.package_type = $2 AND k.name = $3 AND k.version = $4`, at.project.ID, npm, name, v, versions.Map(v).Str("deprecated")); err != nil {
			return err
		}
	}
	return c.OK(M{"message": "200 OK"})
}

type npmPack struct {
	ID, ProjectID int64
	Version       string
	JSON          json.RawMessage `db:"json"`
	File          string
	Tags          []string
}

// npmVersions are the ones of a package, without the same version of another project.
func (s *API) npmVersions(c *C, at *packSource, name string) ([]npmPack, error) {
	w, _, err := s.where(c, at, npm, `k.name = ? AND k.version IS NOT NULL`, name)
	if err != nil {
		return nil, err
	}
	l, err := core.Rows[npmPack](c.R.Context(), s.Pool, `SELECT k.id, k.project_id, k.version, coalesce(m.package_json, '{}'::jsonb) AS json, ARRAY(SELECT t.name::text FROM packages_tags t WHERE t.package_id = k.id) AS tags,
		coalesce((SELECT f.file_name FROM packages_package_files f WHERE f.package_id = k.id AND f.status = 0 ORDER BY f.id DESC LIMIT 1), '') AS file
		FROM packages_packages k LEFT JOIN packages_npm_metadata m ON m.package_id = k.id WHERE `+w.SQL()+` ORDER BY k.id DESC LIMIT 5000`, w.Args...)
	if err != nil {
		return nil, err
	}
	seen, out := map[string]bool{}, l[:0]
	for _, k := range l {
		if !seen[k.Version] {
			out = append(out, k)
		}
		seen[k.Version] = true
	}
	return out, nil
}

// npmTags are the tags of a package: npm needs latest, which is else the newest version.
func npmTags(l []npmPack) M {
	tags, newest := M{}, ""
	for _, k := range l {
		if newest == "" || bump.Newer(k.Version, newest) {
			newest = k.Version
		}
		for _, t := range k.Tags {
			if tags[t] == nil {
				tags[t] = k.Version
			}
		}
	}
	if tags["latest"] == nil && newest != "" {
		tags["latest"] = newest
	}
	return tags
}

func (s *API) npmRead(c *C, at *packSource) error {
	rest := c.Param("*")
	if name, ok := strings.CutPrefix(rest, "-/package/"); ok {
		if name, ok = strings.CutSuffix(name, "/dist-tags"); !ok || !npmName.MatchString(name) {
			return httpx.NotFound("")
		}
		l, err := s.npmVersions(c, at, name)
		if err != nil {
			return err
		}
		if len(l) == 0 {
			return missing(c, "Package")
		}
		return c.OK(npmTags(l))
	}
	if name, file, ok := strings.Cut(rest, "/-/"); ok && at.project != nil {
		if i := strings.LastIndex(file, "/"); i >= 0 { // the ones of a scope may have it again
			file = file[i+1:]
		}
		f, err := s.newestFile(c.R.Context(), `k.project_id = $1 AND k.package_type = $2 AND k.name = $3 AND f.file_name = $4`, at.project.ID, npm, name, file)
		if err != nil {
			return err
		}
		return s.send(c, f)
	}
	if !npmName.MatchString(rest) {
		return httpx.NotFound("")
	}
	l, err := s.npmVersions(c, at, rest)
	if err != nil {
		return err
	}
	if len(l) == 0 {
		return missing(c, "Package")
	}
	versions := M{}
	for _, k := range l {
		m := M{}
		if err := json.Unmarshal(k.JSON, &m); err != nil {
			return err
		}
		dist, _ := m["dist"].(map[string]any)
		if dist == nil {
			dist = M{}
		}
		if dist["integrity"] == "" {
			delete(dist, "integrity")
		}
		dist["tarball"] = s.WebURL("api/v4/projects/%d/packages/npm/%s/-/%s", k.ProjectID, rest, k.File)
		merge(m, M{"name": rest, "version": k.Version, "dist": dist})
		versions[k.Version] = m
	}
	return c.OK(M{"_id": rest, "name": rest, "dist-tags": npmTags(l), "versions": versions})
}

func (s *API) npmRoutes() {
	for _, root := range []string{"/projects/:id/packages/npm/*", "/groups/:id/-/packages/npm/*", "/packages/npm/*"} {
		s.wire("GET", root, s.npmRead)
	}
	const route = "/projects/:id/packages/npm/*"
	tag := func(c *C, at *packSource) (name, tag string, ok bool) {
		rest, ok := strings.CutPrefix(c.Param("*"), "-/package/")
		if !ok {
			return "", "", false
		}
		name, tag, ok = strings.Cut(rest, "/dist-tags/")
		return name, tag, ok && npmName.MatchString(name)
	}
	s.wire("PUT", route, func(c *C, at *packSource) error {
		if name, t, ok := tag(c, at); ok {
			ctx := c.R.Context()
			return s.Tx(ctx, func(tx pgx.Tx) error {
				id, err := core.One[int64](ctx, tx, `SELECT coalesce((SELECT k.id FROM packages_packages k WHERE k.project_id = $1 AND k.package_type = $2 AND k.name = $3 AND k.version = $4 AND `+installable+` LIMIT 1), 0)`, at.project.ID, npm, name, c.P.Str("_body"))
				if err != nil {
					return err
				}
				if id == 0 {
					return httpx.NotFound("Package")
				}
				if err := setNPMTags(ctx, tx, at.project.ID, id, name, []string{t}); err != nil {
					return err
				}
				return c.NoContent()
			})
		}
		name := c.Param("*")
		if !npmName.MatchString(name) {
			return httpx.BadRequest("the name of the package isn't valid")
		}
		return s.publishNPM(c, at, name)
	})
	s.wire("DELETE", route, func(c *C, at *packSource) error {
		name, t, ok := tag(c, at)
		if !ok {
			return httpx.NotFound("")
		}
		if _, err := s.Pool.Exec(c.R.Context(), `DELETE FROM packages_tags t USING packages_packages k WHERE k.id = t.package_id AND k.project_id = $1 AND k.package_type = $2 AND k.name = $3 AND t.name = $4`, at.project.ID, npm, name, t); err != nil {
			return err
		}
		return c.NoContent()
	})
}
