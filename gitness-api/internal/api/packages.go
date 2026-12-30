package api

import (
	"context"
	"crypto/md5"  // #nosec G501 -- the clients of Maven ask for it
	"crypto/sha1" // #nosec G505 -- the clients of Maven and npm ask for it
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/core"
	"gitness-api/internal/files"
	"gitness-api/internal/httpx"
)

// The packages are in the tables of GitLab, and answer at its addresses. Their files are in the bucket of their
// project, or of its group.

// The types, as GitLab writes them.
const (
	maven     = 1
	npm       = 2
	nuget     = 4
	pypi      = 5
	composer  = 6
	generic   = 7
	terraform = 12
)

var packageTypes = map[int]string{maven: "maven", npm: "npm", 3: "conan", nuget: "nuget", pypi: "pypi", composer: "composer", generic: "generic", 8: "golang",
	9: "debian", 10: "rubygems", 11: "helm", terraform: "terraform_module", 13: "rpm", 14: "ml_model"}

// statuses of a package which can be installed.
const installable = `k.status IN (0, 1)`

type pack struct {
	ID, ProjectID    int64
	Name             string
	Version          *string
	PackageType      int
	Status           int
	CreatorID        *int64
	PipelineID       *int64
	CreatedAt        time.Time
	LastDownloadedAt *time.Time
	Tags             []string
	Size             int64
}

const packColumns = `k.id, k.project_id, k.name, k.version, k.package_type, k.status, k.creator_id, k.created_at, k.last_downloaded_at,
	(SELECT b.pipeline_id FROM packages_build_infos b WHERE b.package_id = k.id ORDER BY b.id DESC LIMIT 1) AS pipeline_id,
	ARRAY(SELECT t.name::text FROM packages_tags t WHERE t.package_id = k.id ORDER BY 1) AS tags,
	(SELECT coalesce(sum(f.size), 0)::bigint FROM packages_package_files f WHERE f.package_id = k.id AND f.status = 0) AS size`

type packFile struct {
	ID, PackageID, ProjectID int64
	FileName                 string
	Size                     int64
	MD5                      string `db:"md5"`
	SHA1                     string `db:"sha1"`
	SHA256                   string `db:"sha256"`
	CreatedAt                time.Time
	StoreID                  *int64
	Key                      *string
}

// GitLab writes the hashes in hexadecimal, in columns of bytes.
const fileFrom = `SELECT f.id, f.package_id, k.project_id, f.file_name, coalesce(f.size, 0) AS size, coalesce(encode(f.file_md5, 'escape'), '') AS md5, coalesce(encode(f.file_sha1, 'escape'), '') AS sha1,
	coalesce(encode(f.file_sha256, 'escape'), '') AS sha256, f.created_at, a.store_id, a.key FROM packages_package_files f JOIN packages_packages k ON k.id = f.package_id LEFT JOIN gitness_artifact_files a ON a.file_id = f.id
	WHERE f.status = 0 AND ` + installable + ` AND `

// newestFile is the one of a name: a file which is sent again replaces the former one.
func (s *API) newestFile(ctx context.Context, cond string, args ...any) (*packFile, error) {
	return core.Row[packFile](ctx, s.Pool, fileFrom+cond+` ORDER BY f.id DESC LIMIT 1`, args...)
}

// packSource is where a client looks for packages: a project, a group or the whole instance.
type packSource struct {
	auth    *core.Auth
	project *core.Project
	group   *core.Namespace
	write   bool
}

const askBasic = `Basic realm="Gitness Packages Registry"`

// packageAuth reads the credentials as the package managers send them. A token may be a password, a bearer or in a
// header of its own.
func (s *API) packageAuth(c *C) error {
	ctx, h := c.R.Context(), c.R.Header
	use := func(x *core.Auth) error {
		c.Auth = x
		core.TrailOf(ctx).Caller(x)
		return nil
	}
	if user, password, ok := c.R.BasicAuth(); ok {
		x, err := s.GitLogin(ctx, user, password)
		if err != nil {
			return err
		}
		if x == nil {
			c.W.Header().Set("WWW-Authenticate", askBasic)
			return httpx.Unauthorized()
		}
		return use(x)
	}
	bearer, _ := strings.CutPrefix(h.Get("Authorization"), "Bearer ")
	key := h.Get("X-Nuget-Apikey")
	if token := first(h.Get("Deploy-Token"), bearer, key); token != "" {
		d, err := s.DeployTokenByValue(ctx, token)
		if err != nil {
			return err
		}
		if d != nil {
			return use(&core.Auth{Deploy: d})
		}
		if h.Get("Deploy-Token") != "" {
			return httpx.Unauthorized()
		}
		if key != "" && bearer == "" {
			h.Set("Authorization", "Bearer "+key)
		}
	}
	return s.authenticate(c)
}

// wire adds a route which a package manager calls. The path tells where it looks.
func (s *API) wire(method, path string, h func(c *C, at *packSource) error) {
	pattern := patternOf(path)
	run := httpx.Adapt(s.withArtifacts(func(c *C) error {
		at, err := s.packagePlace(c, method != http.MethodGet)
		if err != nil {
			return err
		}
		return h(c, at)
	}), s.serverError, s.packageAuth)
	s.r.Method(method, pattern, run)
	if method == http.MethodGet {
		s.r.Method(http.MethodHead, pattern, run)
	}
}

func (s *API) packagePlace(c *C, write bool) (*packSource, error) {
	ctx, x := c.R.Context(), core.AuthOf(c)
	at := &packSource{auth: x, write: write}
	// Without credentials, the package managers only send them once they are asked for.
	refuse := func(what string) error {
		if x.User == nil && x.Deploy == nil && x.Job == nil {
			c.W.Header().Set("WWW-Authenticate", askBasic)
			return httpx.Unauthorized()
		}
		return httpx.NotFound(what)
	}
	route := strings.TrimPrefix(c.R.URL.Path, "/api/v4/")
	switch {
	case strings.HasPrefix(route, "projects/"):
		p, err := s.ProjectByRef(ctx, c.Param("id"))
		if err != nil {
			return nil, err
		}
		read, may, err := s.artifactAccess(ctx, x, p, packagesKind)
		if err != nil {
			return nil, err
		}
		if !read && !may {
			return nil, refuse("Project")
		}
		if write && !may {
			if x.User == nil && x.Deploy == nil {
				return nil, refuse("Project")
			}
			return nil, httpx.Forbidden("")
		}
		at.project, core.TrailOf(ctx).Target = p, p.FullPath
	case strings.HasPrefix(route, "groups/"), strings.HasPrefix(route, "group/"):
		g, err := s.NamespaceByRef(ctx, c.Param("id"))
		if err != nil {
			return nil, err
		}
		if g == nil || g.Type != "Group" {
			return nil, refuse("Group")
		}
		at.group = g
	}
	return at, nil
}

// where narrows a search to a place: the packages k, of the projects which the caller can read.
func (s *API) where(c *C, at *packSource, kind int, cond string, args ...any) (*core.Where, map[int64]*core.Project, error) {
	w := &core.Where{}
	w.Add(installable+" AND k.package_type = ?", kind)
	w.Add(cond, args...)
	if at.project != nil {
		w.Add("k.project_id = ?", at.project.ID)
		return w, map[int64]*core.Project{at.project.ID: at.project}, nil
	}
	ids, err := core.Col[int64](c.R.Context(), s.Pool, `SELECT DISTINCT k.project_id FROM packages_packages k WHERE `+w.SQL(), w.Args...)
	if err != nil {
		return nil, nil, err
	}
	in := &core.Where{}
	in.Add("p.id = ANY(?) AND NOT coalesce(p.pending_delete, false)", ids)
	if at.group != nil {
		in.Add("? = ANY(n.traversal_ids)", at.group.ID)
	}
	projects, err := s.readable(c, packagesKind, in)
	w.Add("k.project_id = ANY(?)", keysOf(projects))
	return w, projects, err
}

// find gives the packages of a place which have a name, the last ones first.
func (s *API) find(c *C, at *packSource, kind int, cond string, args ...any) ([]pack, error) {
	w, _, err := s.where(c, at, kind, cond, args...)
	if err != nil {
		return nil, err
	}
	return core.Rows[pack](c.R.Context(), s.Pool, `SELECT `+packColumns+` FROM packages_packages k WHERE `+w.SQL()+` ORDER BY k.id DESC LIMIT 5000`, w.Args...)
}

// missing is the answer when a package isn't there: a 401 first, for who has said nothing.
func missing(c *C, what string) error {
	if x := core.AuthOf(c); x.User == nil && x.Deploy == nil && x.Job == nil {
		c.W.Header().Set("WWW-Authenticate", askBasic)
		return httpx.Unauthorized()
	}
	return httpx.NotFound(what)
}

// upload is a file to put in a package.
type upload struct {
	Kind     int
	Name     string
	Version  string // empty for the index of Maven
	File     string
	Once     bool // the package can't change anymore
	OnceFile bool // nor can a file of this name
	Check    func(got *sums) error
	Write    func(ctx context.Context, tx pgx.Tx, id int64, got *sums) error
}

// sums are the hashes of a file, in hexadecimal.
type sums struct {
	Size              int64
	MD5, SHA1, SHA256 string
	Path              string
}

var (
	packFileName = regexp.MustCompile(`^[^\x00-\x1f/\\]{1,255}$`)
	errNoBucket  = httpx.Forbidden("this project has no package registry yet: an owner of the project or of its group can create it in Settings > Packages and registries")
	errDuplicate = httpx.Forbidden("Package already exists.")
	// The settings of a group which GitLab has about the packages sent twice.
	duplicates = map[int]string{maven: "maven", generic: "generic", nuget: "nuget", terraform: "terraform_module"}
)

type limited struct {
	r    io.Reader
	left int64
	over bool
}

func (l *limited) Read(b []byte) (int, error) {
	n, err := l.r.Read(b)
	if l.left -= int64(n); l.left < 0 {
		l.over = true
		return n, errors.New("too large")
	}
	return n, err
}

// save sends a file to the bucket, then writes it. The answer is the package.
func (s *API) save(c *C, at *packSource, u upload, body io.Reader) (*pack, error) {
	ctx, p := c.R.Context(), at.project
	if !packFileName.MatchString(u.File) || u.File == "." || u.File == ".." {
		return nil, httpx.BadRequest("the name of the file isn't valid")
	}
	if len(u.Name) > 255 || len(u.Version) > 255 {
		return nil, httpx.BadRequest("the name or the version of the package is too long")
	}
	a, err := s.storeOf(ctx, packagesKind, p.ID, p.TraversalIDs)
	if err != nil {
		return nil, err
	}
	if a == nil {
		return nil, errNoBucket
	}
	o, err := s.connection(a)
	if err != nil {
		return nil, err
	}
	m, h := md5.New(), sha1.New() // #nosec G401 -- only what the clients compare with
	most := &limited{r: body, left: s.Cfg.PackageSize}
	in, err := s.Files.Uploads.Receive(io.TeeReader(most, io.MultiWriter(m, h)))
	if most.over {
		return nil, httpx.Fail(413, "413 Request Entity Too Large")
	}
	if errors.Is(err, files.ErrCut) {
		return nil, httpx.BadRequest("the upload was cut")
	}
	if err != nil {
		return nil, err
	}
	defer in.Discard()
	got := &sums{Size: in.Size, MD5: hex.EncodeToString(m.Sum(nil)), SHA1: hex.EncodeToString(h.Sum(nil)), SHA256: hex.EncodeToString(in.SHA256), Path: in.Path}
	if u.Check != nil {
		if err := u.Check(got); err != nil {
			return nil, err
		}
	}
	key := fmt.Sprintf("packages/%d/%s/%s", p.ID, httpx.NewID()+httpx.NewID(), u.File)
	if err := o.files.Put(ctx, key, in.Path); err != nil {
		return nil, fmt.Errorf("the bucket of the packages: %w", err)
	}
	var id int64
	err = s.Tx(ctx, func(tx pgx.Tx) error {
		var err error
		if id, err = s.writePackage(ctx, tx, c, p, u, got); err != nil {
			return err
		}
		var file int64
		if err := tx.QueryRow(ctx, `INSERT INTO packages_package_files (package_id, project_id, file_name, file, size, file_store, file_md5, file_sha1, file_sha256, created_at, updated_at)
			VALUES ($1, $2, $3::text, $3::text, $4, 2, $5::text::bytea, $6::text::bytea, $7::text::bytea, now(), now()) RETURNING id`, id, p.ID, u.File, got.Size, got.MD5, got.SHA1, got.SHA256).Scan(&file); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO gitness_artifact_files (file_id, store_id, key) VALUES ($1, $2, $3)`, file, a.ID, key)
		return err
	})
	if err != nil {
		if e := o.files.Remove(context.WithoutCancel(ctx), key); e != nil {
			slog.Warn("a file stays in the bucket of the packages", "store", a.ID, "key", key, "error", e)
		}
		return nil, err
	}
	return s.packByID(ctx, id)
}

func (s *API) packByID(ctx context.Context, id int64) (*pack, error) {
	return core.Row[pack](ctx, s.Pool, `SELECT `+packColumns+` FROM packages_packages k WHERE k.id = $1`, id)
}

// writePackage finds the package of a version, or creates it.
func (s *API) writePackage(ctx context.Context, tx pgx.Tx, c *C, p *core.Project, u upload, got *sums) (int64, error) {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, fmt.Sprintf("package:%d:%d:%s:%s", p.ID, u.Kind, u.Name, u.Version)); err != nil {
		return 0, err
	}
	var version *string
	if u.Version != "" {
		version = &u.Version
	}
	id, err := core.One[int64](ctx, tx, `SELECT coalesce((SELECT id FROM packages_packages WHERE project_id = $1 AND package_type = $2 AND name = $3 AND version IS NOT DISTINCT FROM $4 AND status IN (0, 1) ORDER BY id DESC LIMIT 1), 0)`, p.ID, u.Kind, u.Name, version)
	if err != nil {
		return 0, err
	}
	x := core.AuthOf(c)
	if id != 0 {
		if u.Once {
			return 0, errDuplicate
		}
		sent, err := core.One[bool](ctx, tx, `SELECT EXISTS (SELECT 1 FROM packages_package_files WHERE package_id = $1 AND file_name = $2 AND status = 0)`, id, u.File)
		if err != nil {
			return 0, err
		}
		if sent && u.OnceFile {
			return 0, httpx.Invalid("Validation failed: File name has already been taken")
		}
		if sent && version != nil {
			if err := s.mayRepeat(ctx, tx, p, u); err != nil {
				return 0, err
			}
		}
	} else {
		var creator *int64
		if x.User != nil {
			creator = &x.User.ID
		}
		if err := tx.QueryRow(ctx, `INSERT INTO packages_packages (project_id, name, version, package_type, creator_id, status, created_at, updated_at) VALUES ($1, $2, $3, $4, $5, 0, now(), now()) RETURNING id`,
			p.ID, u.Name, version, u.Kind, creator).Scan(&id); err != nil {
			return 0, err
		}
	}
	if x.Job != nil {
		if _, err := tx.Exec(ctx, `INSERT INTO packages_build_infos (package_id, project_id, pipeline_id) SELECT $1, $2, $3 WHERE NOT EXISTS (SELECT 1 FROM packages_build_infos WHERE package_id = $1 AND pipeline_id = $3)`, id, p.ID, x.Job.PipelineID); err != nil {
			return 0, err
		}
	}
	if u.Write != nil {
		err = u.Write(ctx, tx, id, got)
	}
	return id, err
}

// mayRepeat applies the settings of GitLab about the duplicates, of the nearest group which has some.
func (s *API) mayRepeat(ctx context.Context, tx pgx.Tx, p *core.Project, u upload) error {
	name := duplicates[u.Kind]
	if name == "" {
		return nil
	}
	type setting struct {
		Allowed   bool
		Exception string
	}
	x, err := core.Row[setting](ctx, tx, `SELECT `+name+`_duplicates_allowed AS allowed, `+name+`_duplicate_exception_regex AS exception FROM namespace_package_settings WHERE namespace_id = ANY($1) ORDER BY array_position($1, namespace_id) DESC LIMIT 1`, p.TraversalIDs)
	if err != nil {
		return err
	}
	if x == nil {
		x = &setting{Allowed: u.Kind != terraform}
	}
	if x.Exception != "" {
		if re, err := regexp.Compile(`^(?:` + x.Exception + `)$`); err == nil && (re.MatchString(u.Name) || re.MatchString(u.Version)) {
			x.Allowed = !x.Allowed
		}
	}
	if !x.Allowed {
		return httpx.Forbidden("Duplicate package is not allowed")
	}
	return nil
}

// send gives a file of a package.
func (s *API) send(c *C, f *packFile) error {
	ctx := c.R.Context()
	if f == nil {
		return missing(c, "File")
	}
	if f.StoreID == nil { // a package of GitLab, which gitness has never moved
		return httpx.NotFound("File")
	}
	a, err := s.storeByID(ctx, *f.StoreID)
	if err != nil {
		return err
	}
	o, err := s.connection(a)
	if err != nil {
		return err
	}
	in, err := o.files.Open(ctx, *f.Key)
	if err != nil {
		return fmt.Errorf("the bucket of the packages: %w", err)
	}
	defer in.Close()
	if _, err := s.Pool.Exec(ctx, `UPDATE packages_packages SET last_downloaded_at = now() WHERE id = $1 AND (last_downloaded_at IS NULL OR last_downloaded_at < now() - interval '1 hour')`, f.PackageID); err != nil {
		return err
	}
	h := c.W.Header()
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": f.FileName}))
	if f.SHA256 != "" {
		h.Set("Etag", `"`+f.SHA256+`"`)
	}
	http.ServeContent(c.W, c.R, "", f.CreatedAt, in)
	return nil
}

func (s *API) packView(k *pack, p *core.Project) M {
	m := M{"id": k.ID, "name": k.Name, "version": k.Version, "package_type": packageTypes[k.PackageType], "status": map[int]string{0: "default", 1: "hidden", 2: "processing", 3: "error", 4: "pending_destruction", 5: "deprecated"}[k.Status],
		"created_at": httpx.Time(&k.CreatedAt), "last_downloaded_at": httpx.Time(k.LastDownloadedAt), "project_id": k.ProjectID, "project_path": p.FullPath, "tags": append([]string{}, k.Tags...), "size": k.Size,
		"creator_id": k.CreatorID, "pipeline": nil, "_links": M{"web_path": "/" + p.FullPath + "/-/packages/" + fmt.Sprint(k.ID)}}
	if k.PipelineID != nil {
		m["pipeline"] = M{"id": *k.PipelineID, "project_id": k.ProjectID, "web_url": s.WebURL("%s/-/pipelines/%d", p.FullPath, *k.PipelineID)}
	}
	return m
}

// deletePackage forgets a package. Its files are deleted from the bucket afterwards.
func (s *API) deletePackage(ctx context.Context, id int64) error {
	return s.Tx(ctx, func(tx pgx.Tx) error {
		if err := s.eraseFiles(ctx, tx, `f.package_id = $1`, id); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM packages_packages WHERE id = $1`, id)
		return err
	})
}

// packageRoutes adds the routes of the package managers, then GitLab's API of the packages.
func (s *API) packageRoutes() {
	s.genericRoutes()
	s.npmRoutes()
	s.mavenRoutes()
	s.pypiRoutes()
	s.nugetRoutes()
	s.composerRoutes()
	s.terraformRoutes()

	const tag = "Packages"
	order := map[string]string{"created_at": "k.created_at", "name": "k.name", "version": "k.version", "type": "k.package_type", "project_path": "k.project_id"}
	list := func(c *C, projects map[int64]*core.Project) error {
		ctx, page := c.R.Context(), c.Page()
		w := &core.Where{}
		w.Add("k.project_id = ANY(?) AND k.status = 0", keysOf(projects))
		if v := c.P.Str("package_type"); v != "" {
			w.Add("k.package_type = ?", typeOf(v))
		}
		if v := c.P.Str("package_name"); v != "" {
			w.Add("k.name ILIKE ?", core.Like(v))
		}
		if v := c.P.Str("package_version"); v != "" {
			w.Add("k.version = ?", v)
		}
		if !c.P.Bool("include_versionless", false) {
			w.Add("k.version IS NOT NULL")
		}
		by, dir := first(order[c.P.Str("order_by")], "k.created_at"), "DESC"
		if c.P.Str("sort") == "asc" || c.P.Str("sort") == "" && c.P.Has("order_by") {
			dir = "ASC"
		}
		total, err := core.One[int](ctx, s.Pool, `SELECT count(*)::int FROM packages_packages k WHERE `+w.SQL(), w.Args...)
		if err != nil {
			return err
		}
		l, err := core.Rows[pack](ctx, s.Pool, `SELECT `+packColumns+` FROM packages_packages k WHERE `+w.SQL()+fmt.Sprintf(` ORDER BY %s %s, k.id %s LIMIT %d OFFSET %d`, by, dir, dir, page.PerPage, page.Offset()), w.Args...)
		if err != nil {
			return err
		}
		return c.Paginated(page, total, views(l, func(k pack) M { return s.packView(&k, projects[k.ProjectID]) }))
	}
	const listed = "package_type maven|npm|nuget|pypi|composer|generic|terraform_module Type\npackage_name string Part of the name\npackage_version string Version\ninclude_versionless boolean Give the packages without a version too\n" +
		"order_by created_at|name|version|type|project_path Order\nsort asc|desc Direction"
	s.Add("GET", "/projects/:id/packages", tag, "List the packages of a project", listed, "Package[]", s.withArtifacts(s.project(ReadProject, func(c *C, p *Project) error {
		if err := s.readArtifacts(c, p, packagesKind, false); err != nil {
			return err
		}
		return list(c, map[int64]*core.Project{p.ID: p.Project})
	})))
	s.Add("GET", "/groups/:id/packages", tag, "List the packages of a group and of its subgroups", listed, "Package[]", s.withArtifacts(s.group(0, func(c *C, g *Group) error {
		projects, err := s.groupProjects(c, g.Namespace, packagesKind, `SELECT q.project_id FROM packages_packages q`)
		if err != nil {
			return err
		}
		return list(c, projects)
	})))
	one := func(write bool, h func(c *C, p *Project, k *pack) error) httpx.Handler {
		return s.withArtifacts(s.project(ReadProject, func(c *C, p *Project) error {
			if err := s.readArtifacts(c, p, packagesKind, write); err != nil {
				return err
			}
			if write && !p.Can(Maintain) { // as in GitLab
				return httpx.Forbidden("")
			}
			id, err := c.ID("package_id")
			if err != nil {
				return err
			}
			k, err := s.packByID(c.R.Context(), id)
			if err != nil {
				return err
			}
			if k == nil || k.ProjectID != p.ID {
				return httpx.NotFound("Package")
			}
			return h(c, p, k)
		}))
	}
	const base = "/projects/:id/packages/:package_id"
	s.Add("GET", base, tag, "Read a package", "", "PackageDetails", one(false, func(c *C, p *Project, k *pack) error {
		ctx, m := c.R.Context(), s.packView(k, p.Project)
		others, err := core.Rows[pack](ctx, s.Pool, `SELECT `+packColumns+` FROM packages_packages k WHERE k.project_id = $1 AND k.package_type = $2 AND k.name = $3 AND k.id <> $4 AND k.status = 0 AND k.version IS NOT NULL ORDER BY k.id DESC LIMIT 100`, k.ProjectID, k.PackageType, k.Name, k.ID)
		if err != nil {
			return err
		}
		m["versions"] = views(others, func(v pack) M {
			return M{"id": v.ID, "version": v.Version, "created_at": httpx.Time(&v.CreatedAt), "tags": append([]string{}, v.Tags...)}
		})
		return c.OK(m)
	}))
	s.Add("DELETE", base, tag, "Delete a package and its files", "", "", one(true, func(c *C, p *Project, k *pack) error {
		core.TrailOf(c.R.Context()).Target += " → " + strings.Trim(k.Name+" "+core.Deref(k.Version), " ")
		if err := s.deletePackage(c.R.Context(), k.ID); err != nil {
			return err
		}
		return c.NoContent()
	}))
	s.Add("GET", base+"/package_files", tag, "List the files of a package", "", "PackageFile[]", one(false, func(c *C, _ *Project, k *pack) error {
		l, err := core.Rows[packFile](c.R.Context(), s.Pool, fileFrom+`f.package_id = $1 ORDER BY f.id DESC`, k.ID)
		if err != nil {
			return err
		}
		return httpx.Slice(c, views(l, func(f packFile) M {
			return M{"id": f.ID, "package_id": f.PackageID, "created_at": httpx.Time(&f.CreatedAt), "file_name": f.FileName, "size": f.Size, "file_md5": f.MD5, "file_sha1": f.SHA1, "file_sha256": f.SHA256}
		}))
	}))
	file := func(c *C, k *pack) (*packFile, error) {
		id, err := c.ID("package_file_id")
		if err != nil {
			return nil, err
		}
		f, err := s.newestFile(c.R.Context(), `f.package_id = $1 AND f.id = $2`, k.ID, id)
		if err == nil && f == nil {
			err = httpx.NotFound("File")
		}
		return f, err
	}
	s.Add("GET", base+"/package_files/:package_file_id/download", tag, "Download a file of a package", "", "", one(false, func(c *C, _ *Project, k *pack) error {
		f, err := file(c, k)
		if err != nil {
			return err
		}
		return s.send(c, f)
	}))
	s.Add("DELETE", base+"/package_files/:package_file_id", tag, "Delete a file of a package. The package goes with its last file", "", "", one(true, func(c *C, _ *Project, k *pack) error {
		f, err := file(c, k)
		if err != nil {
			return err
		}
		ctx := c.R.Context()
		core.TrailOf(ctx).Target += " → " + f.FileName
		if err := s.Tx(ctx, func(tx pgx.Tx) error {
			if err := s.eraseFiles(ctx, tx, `f.id = $1`, f.ID); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `DELETE FROM packages_package_files WHERE id = $1`, f.ID); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `DELETE FROM packages_packages WHERE id = $1 AND NOT EXISTS (SELECT 1 FROM packages_package_files WHERE package_id = $1)`, k.ID)
			return err
		}); err != nil {
			return err
		}
		return c.NoContent()
	}))
}

func typeOf(name string) int {
	for n, v := range packageTypes {
		if v == name {
			return n
		}
	}
	return -1
}

var (
	genericName    = regexp.MustCompile(`^[A-Za-z0-9._-]{1,255}$`)
	genericVersion = regexp.MustCompile(`^[A-Za-z0-9._+-]{1,255}$`)
)

func (s *API) genericRoutes() {
	const route = "/projects/:id/packages/generic/:package_name/:package_version/*"
	read := func(c *C) (name, version, file string, err error) {
		name, version, file = c.Param("package_name"), c.Param("package_version"), c.Param("*")
		if !genericName.MatchString(name) || !genericVersion.MatchString(version) || !packFileName.MatchString(path.Base(file)) || strings.Contains(file, "/") {
			err = httpx.BadRequest("the name of the package, its version or its file isn't valid")
		}
		return name, version, file, err
	}
	s.wire("PUT", route, func(c *C, at *packSource) error {
		name, version, file, err := read(c)
		if err != nil {
			return err
		}
		k, err := s.save(c, at, upload{Kind: generic, Name: name, Version: version, File: file}, c.R.Body)
		if err != nil {
			return err
		}
		if c.P.Str("select") != "package_file" {
			return c.Created(M{"message": "201 Created"})
		}
		f, err := s.newestFile(c.R.Context(), `f.package_id = $1 AND f.file_name = $2`, k.ID, file)
		if err != nil {
			return err
		}
		return c.Created(M{"id": f.ID, "package_id": f.PackageID, "created_at": httpx.Time(&f.CreatedAt), "file_name": f.FileName, "size": f.Size, "file_md5": f.MD5, "file_sha1": f.SHA1, "file_sha256": f.SHA256})
	})
	s.wire("GET", route, func(c *C, at *packSource) error {
		name, version, file, err := read(c)
		if err != nil {
			return err
		}
		f, err := s.newestFile(c.R.Context(), `k.project_id = $1 AND k.package_type = $2 AND k.name = $3 AND k.version = $4 AND f.file_name = $5`, at.project.ID, generic, name, version, file)
		if err != nil {
			return err
		}
		return s.send(c, f)
	})
}
