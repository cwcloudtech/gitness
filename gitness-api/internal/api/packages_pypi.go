package api

import (
	"context"
	"fmt"
	"html"
	"io"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/core"
	"gitness-api/internal/httpx"
)

var (
	pypiName    = regexp.MustCompile(`^(?i)[A-Z0-9](?:[A-Z0-9._-]*[A-Z0-9])?$`)
	pypiVersion = regexp.MustCompile(`^[A-Za-z0-9.!+_-]{1,255}$`)
	pypiFile    = regexp.MustCompile(`(?i)^[A-Z0-9][A-Z0-9._+!-]*\.(whl|tar\.gz|zip|egg|tar\.bz2)$`)
	pypiJoin    = regexp.MustCompile(`[-_.]+`)
)

// pypiSQL is the name of a package as pip writes it: My.Package is my-package.
const pypiSQL = `lower(regexp_replace(k.name, '[-_.]+', '-', 'g'))`

func normalPyPI(name string) string { return strings.ToLower(pypiJoin.ReplaceAllString(name, "-")) }

// openForm gives the file of a form, read once the caller is known.
func (s *API) openForm(c *C, names ...string) (name string, f io.ReadCloser, err error) {
	if err := c.ReadForm(s.Cfg.PackageSize + 1<<20); err != nil {
		return "", nil, err
	}
	for _, n := range names {
		if h := c.P.File(n); h != nil {
			f, err := h.Open()
			return h.Filename, f, err
		}
	}
	return "", nil, httpx.Missing(names[0])
}

func (s *API) pypiRoutes() {
	const root = "/projects/:id/packages/pypi"
	publish := func(c *C, at *packSource) error {
		file, f, err := s.openForm(c, "content")
		if err != nil {
			return err
		}
		defer f.Close()
		name, version := c.P.Str("name"), c.P.Str("version")
		if !pypiName.MatchString(name) || !pypiVersion.MatchString(version) || !pypiFile.MatchString(file) {
			return httpx.BadRequest("the name of the package, its version or its file isn't valid")
		}
		python := c.P.Str("requires_python")
		if len(python) > 255 {
			return httpx.BadRequest("requires_python is too long")
		}
		_, err = s.save(c, at, upload{Kind: pypi, Name: name, Version: version, File: file, OnceFile: true,
			Check: func(got *sums) error {
				if want := c.P.Str("sha256_digest"); want != "" && !strings.EqualFold(want, got.SHA256) {
					return httpx.BadRequest("the file isn't the one of its sha256_digest")
				}
				return nil
			},
			Write: func(ctx context.Context, tx pgx.Tx, id int64, _ *sums) error {
				_, err := tx.Exec(ctx, `INSERT INTO packages_pypi_metadata (package_id, project_id, required_python, metadata_version, summary, keywords, author_email, description, description_content_type)
					VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9) ON CONFLICT (package_id) DO UPDATE SET required_python = $3`, id, at.project.ID, python, cut(c.P.Str("metadata_version"), 16), cut(c.P.Str("summary"), 255),
					cut(c.P.Str("keywords"), 1024), cut(c.P.Str("author_email"), 2048), cut(c.P.Str("description"), 4000), cut(c.P.Str("description_content_type"), 128))
				return err
			}}, f)
		if err != nil {
			return err
		}
		return c.Created(M{"message": "201 Created"})
	}
	page := func(c *C, title string, lines []string) error {
		h := c.W.Header()
		h.Set("Content-Type", "text/html; charset=utf-8")
		h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
		_, err := fmt.Fprintf(c.W, "<!DOCTYPE html>\n<html>\n<head><title>Links for %[1]s</title></head>\n<body>\n<h1>Links for %[1]s</h1>\n%[2]s\n</body>\n</html>\n", html.EscapeString(title), strings.Join(lines, "\n"))
		return err
	}
	all := func(c *C, at *packSource) error {
		w, _, err := s.where(c, at, pypi, "k.version IS NOT NULL")
		if err != nil {
			return err
		}
		names, err := core.Col[string](c.R.Context(), s.Pool, `SELECT DISTINCT `+pypiSQL+` FROM packages_packages k WHERE `+w.SQL()+` ORDER BY 1 LIMIT 5000`, w.Args...)
		if err != nil {
			return err
		}
		return page(c, "all the packages", views(names, func(n string) string { return `<a href="` + n + `/">` + n + `</a><br>` }))
	}
	one := func(c *C, at *packSource) error {
		name := normalPyPI(c.Param("package_name"))
		w, _, err := s.where(c, at, pypi, pypiSQL+" = ?", name)
		if err != nil {
			return err
		}
		type link struct {
			ProjectID              int64
			FileName, SHA, Version string
			Python                 string
		}
		l, err := core.Rows[link](c.R.Context(), s.Pool, `SELECT k.project_id, f.file_name, coalesce(encode(f.file_sha256, 'escape'), '') AS sha, k.version, coalesce(m.required_python, '') AS python
			FROM packages_packages k JOIN packages_package_files f ON f.package_id = k.id AND f.status = 0 LEFT JOIN packages_pypi_metadata m ON m.package_id = k.id WHERE `+w.SQL()+` ORDER BY f.id LIMIT 10000`, w.Args...)
		if err != nil {
			return err
		}
		if len(l) == 0 {
			return missing(c, "Package")
		}
		return page(c, name, views(l, func(x link) string {
			href := s.WebURL("api/v4/projects/%d/packages/pypi/files/%s/%s#sha256=%s", x.ProjectID, x.SHA, x.FileName, x.SHA)
			return `<a href="` + html.EscapeString(href) + `" data-requires-python="` + html.EscapeString(x.Python) + `">` + html.EscapeString(x.FileName) + `</a><br>`
		}))
	}
	for _, end := range []string{"", "/"} {
		s.wire("POST", root+end, publish)
		for _, base := range []string{root, "/groups/:id/-/packages/pypi"} {
			s.wire("GET", base+"/simple"+end, all)
			s.wire("GET", base+"/simple/:package_name"+end, one)
		}
	}
	for _, base := range []string{root, "/groups/:id/-/packages/pypi"} {
		s.wire("GET", base+"/files/:sha256/:file_name", func(c *C, at *packSource) error {
			w, _, err := s.where(c, at, pypi, "k.version IS NOT NULL")
			if err != nil {
				return err
			}
			w.Add("f.file_sha256 = ?::text::bytea AND f.file_name = ?", strings.ToLower(c.Param("sha256")), c.Param("file_name"))
			f, err := s.newestFile(c.R.Context(), w.SQL(), w.Args...)
			if err != nil {
				return err
			}
			return s.send(c, f)
		})
	}
}
