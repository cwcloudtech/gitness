package api

import (
	"context"
	"io"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/httpx"
)

var (
	mavenPart = regexp.MustCompile(`^[A-Za-z0-9_.+~-]+$`)
	mavenSums = []string{".sha1", ".md5", ".sha256", ".sha512"}
)

const mavenIndex = "maven-metadata.xml"

// mavenPath reads com/example/app/1.0/app-1.0.jar. The index of all the versions has none.
func mavenPath(p string) (name, version, file, sum string, ok bool) {
	parts := strings.Split(strings.Trim(p, "/"), "/")
	for _, x := range parts {
		if !mavenPart.MatchString(x) || strings.Trim(x, ".") == "" {
			return "", "", "", "", false
		}
	}
	file = parts[len(parts)-1]
	if i := slices.IndexFunc(mavenSums, func(x string) bool { return strings.HasSuffix(file, x) }); i >= 0 {
		file, sum = strings.TrimSuffix(file, mavenSums[i]), mavenSums[i]
	}
	dirs := parts[:len(parts)-1]
	if len(dirs) > 0 && (file != mavenIndex || strings.HasSuffix(dirs[len(dirs)-1], "-SNAPSHOT")) {
		dirs, version = dirs[:len(dirs)-1], dirs[len(dirs)-1]
	}
	return strings.Join(dirs, "/"), version, file, sum, len(dirs) > 0 && file != ""
}

func (s *API) mavenRoutes() {
	const route = "/projects/:id/packages/maven/*"
	s.wire("PUT", route, func(c *C, at *packSource) error {
		name, version, file, sum, ok := mavenPath(c.Param("*"))
		if !ok {
			return httpx.BadRequest("the path isn't the one of a Maven package")
		}
		ctx := c.R.Context()
		if sum != "" { // gitness has its own: it only checks that they are the same
			sent, err := io.ReadAll(io.LimitReader(c.R.Body, 1024))
			if err != nil {
				return httpx.BadRequest("the upload was cut")
			}
			f, err := s.newestFile(ctx, `k.project_id = $1 AND k.package_type = $2 AND k.name = $3 AND k.version IS NOT DISTINCT FROM nullif($4, '') AND f.file_name = $5`, at.project.ID, maven, name, version, file)
			if err != nil {
				return err
			}
			if f == nil {
				return httpx.NotFound("File")
			}
			if want := map[string]string{".sha1": f.SHA1, ".md5": f.MD5, ".sha256": f.SHA256}[sum]; want != "" && !strings.EqualFold(want, strings.TrimSpace(string(sent))) {
				return httpx.Conflict("409 Conflict")
			}
			return c.OK(M{})
		}
		group, artifact := path.Split(name)
		_, err := s.save(c, at, upload{Kind: maven, Name: name, Version: version, File: file, Write: func(ctx context.Context, tx pgx.Tx, id int64, _ *sums) error {
			_, err := tx.Exec(ctx, `INSERT INTO packages_maven_metadata (package_id, project_id, app_group, app_name, app_version, path, created_at, updated_at)
				SELECT $1, $2, $3, $4, nullif($5, ''), $6, now(), now() WHERE NOT EXISTS (SELECT 1 FROM packages_maven_metadata WHERE package_id = $1)`,
				id, at.project.ID, strings.ReplaceAll(strings.Trim(group, "/"), "/", "."), artifact, version, strings.Trim(name+"/"+version, "/"))
			return err
		}}, c.R.Body)
		if err != nil {
			return err
		}
		return c.OK(M{})
	})
	read := func(c *C, at *packSource) error {
		name, version, file, sum, ok := mavenPath(c.Param("*"))
		if !ok {
			return missing(c, "File")
		}
		w, _, err := s.where(c, at, maven, `k.name = ? AND k.version IS NOT DISTINCT FROM nullif(?, '')`, name, version)
		if err != nil {
			return err
		}
		w.Add("f.file_name = ?", file)
		f, err := s.newestFile(c.R.Context(), w.SQL(), w.Args...)
		if err != nil {
			return err
		}
		if sum == "" || f == nil {
			return s.send(c, f)
		}
		text := map[string]string{".sha1": f.SHA1, ".md5": f.MD5, ".sha256": f.SHA256}[sum]
		if text == "" {
			return httpx.NotFound("File")
		}
		c.W.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, err = io.WriteString(c.W, text)
		return err
	}
	for _, root := range []string{route, "/groups/:id/-/packages/maven/*", "/packages/maven/*"} {
		s.wire("GET", root, read)
	}
}
