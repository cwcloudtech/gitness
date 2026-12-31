package api

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5"
	"golang.org/x/sync/errgroup"

	"gitness-api/internal/core"
	"gitness-api/internal/httpx"
	"gitness-api/internal/infra"
	"gitness-api/internal/oci"
)

// The container registry: docker, helm and the others speak to gitness, at the address of the instance. It checks who
// they are, then speaks for them to the registry which the infrastructure provider has created, or to the one which
// gitness makes of a bucket (ocibucket). The layers are only streamed, or read at the address which the registry gives.

const (
	registryService = "container_registry"
	registryFor     = 15 * time.Minute
)

// registryError answers as the specification wants it: docker shows the message.
func registryError(status int, code, message string) error {
	return &httpx.Error{Status: status, Body: M{"errors": []M{{"code": code, "message": message, "detail": nil}}}}
}

type registryGrant struct {
	Type    string   `json:"type"`
	Name    string   `json:"name"`
	Actions []string `json:"actions"`
}

type registryClaims struct {
	Access []registryGrant `json:"access"`
	jwt.RegisteredClaims
}

// artifactKey is made from the secret of the instance: the tokens work on all its servers.
func (s *API) artifactKey() []byte {
	h := hmac.New(sha256.New, []byte(s.Box.Base()))
	_, _ = h.Write([]byte("gitness artifact registry"))
	return h.Sum(nil)
}

func (s *API) sign(audience, subject string, ttl time.Duration, access []registryGrant) (string, error) {
	now := time.Now()
	return jwt.NewWithClaims(jwt.SigningMethodHS256, registryClaims{access, jwt.RegisteredClaims{Audience: jwt.ClaimStrings{audience}, Subject: subject,
		IssuedAt: jwt.NewNumericDate(now), ExpiresAt: jwt.NewNumericDate(now.Add(ttl))}}).SignedString(s.artifactKey())
}

func (s *API) signed(token, audience string) (*registryClaims, bool) {
	c := &registryClaims{}
	_, err := jwt.ParseWithClaims(token, c, func(*jwt.Token) (any, error) { return s.artifactKey(), nil },
		jwt.WithValidMethods([]string{"HS256"}), jwt.WithAudience(audience), jwt.WithExpirationRequired())
	return c, err == nil
}

// imageProject finds the project of an image, and the rest of its name: group/project/worker.
func (s *API) imageProject(ctx context.Context, name string) (*core.Project, string, error) {
	parts := strings.Split(strings.ToLower(name), "/")
	paths := []string{}
	for i := 2; i <= len(parts); i++ {
		paths = append(paths, strings.Join(parts[:i], "/"))
	}
	path, err := core.One[string](ctx, s.Pool, `SELECT lower(path) FROM routes WHERE source_type = 'Project' AND lower(path) = ANY($1) ORDER BY length(path) DESC LIMIT 1`, paths)
	if err != nil || path == "" {
		return nil, "", err
	}
	p, err := s.ProjectByRef(ctx, path)
	return p, strings.TrimPrefix(strings.TrimPrefix(strings.ToLower(name), path), "/"), err
}

var imageName = regexp.MustCompile(`^[a-z0-9]+(?:(?:\.|_|__|-+)[a-z0-9]+)*(?:/[a-z0-9]+(?:(?:\.|_|__|-+)[a-z0-9]+)*)*$`)

// registryToken gives docker the token of what it's about to do, with what the caller may do only.
func (s *API) registryToken(c *C) error {
	ctx, x := c.R.Context(), &core.Auth{}
	if user, password, ok := c.R.BasicAuth(); ok {
		found, err := s.GitLogin(ctx, user, password)
		if err != nil {
			return err
		}
		if found == nil {
			c.W.Header().Set("WWW-Authenticate", `Basic realm="gitness"`)
			return registryError(401, "UNAUTHORIZED", "The user, the password or the token is wrong. With a second factor, use an access token which has the scope read_registry or write_registry")
		}
		x = found
	}
	core.TrailOf(ctx).Caller(x)
	access := []registryGrant{}
	for _, scope := range strings.Fields(strings.Join(c.R.URL.Query()["scope"], " ")) {
		kind, rest, _ := strings.Cut(scope, ":")
		i := strings.LastIndex(rest, ":")
		if kind != "repository" || i < 0 || !imageName.MatchString(rest[:i]) || len(access) >= 20 {
			continue
		}
		g := registryGrant{Type: kind, Name: rest[:i], Actions: []string{}}
		p, _, err := s.imageProject(ctx, g.Name)
		if err != nil {
			return err
		}
		read, write, err := s.artifactAccess(ctx, x, p, registryKind)
		if err != nil {
			return err
		}
		for _, a := range strings.Split(rest[i+1:], ",") {
			if a == "pull" && read || (a == "push" || a == "delete") && write {
				g.Actions = append(g.Actions, a)
			} else if a == "*" && write {
				g.Actions = append(g.Actions, "pull", "push", "delete")
			}
		}
		access = append(access, g)
	}
	subject := ""
	if x.User != nil {
		subject = x.User.Username
	}
	token, err := s.sign(registryService, subject, registryFor, access)
	if err != nil {
		return err
	}
	return c.OK(M{"token": token, "access_token": token, "expires_in": int(registryFor.Seconds()), "issued_at": time.Now().UTC().Format(time.RFC3339)})
}

// imageRepo is a repository of images of a project, and where it is.
type imageRepo struct {
	ID, ProjectID        int64
	Name                 string
	CreatedAt, UpdatedAt time.Time
	StoreID              *int64
	Path                 *string
}

const imageColumns = `r.id, r.project_id, r.name, r.created_at, r.updated_at, i.store_id, i.path FROM container_repositories r LEFT JOIN gitness_artifact_images i ON i.repository_id = r.id `

func (s *API) image(ctx context.Context, project int64, name string) (*imageRepo, error) {
	return core.Row[imageRepo](ctx, s.Pool, `SELECT `+imageColumns+`WHERE r.project_id = $1 AND r.name = $2`, project, name)
}

// upstream is the connection to the registry of an image.
func (s *API) upstream(ctx context.Context, i *imageRepo) (*oci.Registry, error) {
	o, err := s.registryOf(ctx, i)
	return o.registry, err
}

func (s *API) registryOf(ctx context.Context, i *imageRepo) (connected, error) {
	a, err := s.storeByID(ctx, *i.StoreID)
	if err != nil {
		return connected{}, err
	}
	return s.connection(a)
}

// changing writes or deletes a manifest of an image. In a bucket, it's done alone, and what isn't needed anymore is
// deleted afterwards.
func (s *API) changing(ctx context.Context, o connected, i *imageRepo, deletes bool, do func() error) error {
	if o.images == nil {
		return do()
	}
	err := s.WithLock(ctx, imageLock(*i.StoreID, *i.Path), time.Minute, func(context.Context) error { return do() })
	if errors.Is(err, core.ErrLocked) {
		return registryError(429, "TOOMANYREQUESTS", "This image is being changed: try again")
	}
	if err == nil && deletes {
		err = s.sweepSoon(ctx, *i.StoreID, *i.Path)
	}
	return err
}

var errNoRegistry = registryError(403, "DENIED", "This project has no container registry yet: an owner of the project or of its group can create it in Settings > Packages and registries")

// pushedImage is the one of a push: the first one creates it, in the registry which its project has then.
func (s *API) pushedImage(ctx context.Context, p *core.Project, name string) (*imageRepo, error) {
	if len(name) > 255 {
		return nil, registryError(400, "NAME_INVALID", "The name of the image is too long")
	}
	i, err := s.image(ctx, p.ID, name)
	if err != nil || i != nil && i.StoreID != nil {
		return i, err
	}
	a, err := s.storeOf(ctx, registryKind, p.ID, p.TraversalIDs)
	if err != nil {
		return nil, err
	}
	if a == nil {
		return nil, errNoRegistry
	}
	err = s.Tx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO container_repositories (project_id, name, created_at, updated_at) VALUES ($1, $2, now(), now()) ON CONFLICT (project_id, name) DO NOTHING`, p.ID, name); err != nil {
			return err
		}
		// One word: some providers have no folder in their registries. The number keeps it apart from the others.
		_, err := tx.Exec(ctx, `INSERT INTO gitness_artifact_images (repository_id, store_id, path) SELECT id, $3, $4 || '-' || id FROM container_repositories WHERE project_id = $1 AND name = $2
			ON CONFLICT (repository_id) DO NOTHING`, p.ID, name, a.ID, infra.NameFor(p.Path+"/"+name))
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.image(ctx, p.ID, name)
}

var registryPath = regexp.MustCompile(`^/v2/(.+)/(manifests/[^/]+|blobs/uploads/?|blobs/uploads/[^/]+|blobs/[^/]+|tags/list|referrers/[^/]+)$`)

// registry answers docker: it checks the token, then sends the request to the registry of the image.
func (s *API) registry(c *C) error {
	r, w := c.R, c.W
	ctx := r.Context()
	w.Header().Set("Docker-Distribution-Api-Version", "registry/2.0")
	bearer, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	claims, valid := s.signed(bearer, registryService)
	if valid && claims.Subject != "" && r.Method == http.MethodPut { // for the audit
		if u, err := s.UserByUsername(ctx, claims.Subject); err == nil {
			core.TrailOf(ctx).Caller(&core.Auth{User: u})
		}
	}
	challenge := func(scope string) error {
		header := fmt.Sprintf(`Bearer realm="%s",service="%s"`, s.WebURL("jwt/auth"), registryService)
		if scope != "" {
			header += `,scope="` + scope + `"`
			if valid {
				header += `,error="insufficient_scope"`
			}
		}
		w.Header().Set("WWW-Authenticate", header)
		return registryError(401, "UNAUTHORIZED", "authentication required")
	}
	if r.URL.Path == "/v2/" || r.URL.Path == "/v2" {
		if !valid {
			return challenge("")
		}
		return c.OK(M{})
	}
	m := registryPath.FindStringSubmatch(r.URL.Path)
	if m == nil || !imageName.MatchString(m[1]) {
		return registryError(404, "NAME_UNKNOWN", "This address isn't one of an image")
	}
	name, rest := m[1], m[2]
	action, actions := "push", "push,pull"
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		if !strings.HasPrefix(rest, "blobs/uploads") {
			action, actions = "pull", "pull"
		}
	case http.MethodDelete:
		if !strings.HasPrefix(rest, "blobs/uploads") {
			action, actions = "delete", "delete"
		}
	}
	granted := func(name, action string) bool {
		return valid && slices.ContainsFunc(claims.Access, func(g registryGrant) bool { return g.Name == name && slices.Contains(g.Actions, action) })
	}
	if !granted(name, action) {
		return challenge("repository:" + name + ":" + actions)
	}
	p, suffix, err := s.imageProject(ctx, name)
	if err != nil {
		return err
	}
	unknown := registryError(404, "NAME_UNKNOWN", "repository name not known to registry")
	if p == nil {
		return unknown
	}
	core.TrailOf(ctx).Target = p.FullPath
	var i *imageRepo
	if action == "push" {
		i, err = s.pushedImage(ctx, p, suffix)
	} else {
		i, err = s.image(ctx, p.ID, suffix)
	}
	if err != nil {
		return err
	}
	if i == nil || i.StoreID == nil {
		return unknown
	}
	o, err := s.registryOf(ctx, i)
	if err != nil {
		return err
	}
	up := o.registry
	q := r.URL.Query()
	at := up.URL(*i.Path, rest, q)
	switch {
	case strings.HasPrefix(rest, "blobs/uploads/") && rest != "blobs/uploads/":
		if at, err = s.openUpload(strings.TrimPrefix(rest, "blobs/uploads/"), i.ID); err != nil {
			return err
		}
		if d := q.Get("digest"); d != "" {
			v := at.Query()
			v.Set("digest", d)
			at.RawQuery = v.Encode()
		}
	case strings.HasPrefix(rest, "blobs/uploads"):
		// A layer of another image: only when it's in the same registry, and when the caller can read it.
		if from := q.Get("from"); from != "" {
			q.Del("from")
			if granted(from, "pull") {
				if other, name, err := s.imageProject(ctx, from); err == nil && other != nil {
					if o, err := s.image(ctx, other.ID, name); err == nil && o != nil && o.StoreID != nil && *o.StoreID == *i.StoreID {
						q.Set("from", up.Name(*o.Path))
					}
				}
			}
			if q.Get("from") == "" {
				q.Del("mount")
			}
		}
		at = up.URL(*i.Path, "blobs/uploads/", q)
	}
	relay := func() error { return s.relay(c, up, i, name, rest, at) }
	if strings.HasPrefix(rest, "manifests/") && action != "pull" {
		return s.changing(ctx, o, i, action == "delete", relay)
	}
	return relay()
}

// An upload goes on at an address which the registry chooses. The client gets it sealed: it can't change it.
func (s *API) sealUpload(at *url.URL, image int64) string {
	value, iv := s.Box.SealGCM(fmt.Sprintf("%d %s", image, at))
	return urlSafe.Replace(iv) + "." + urlSafe.Replace(value)
}

var (
	urlSafe   = strings.NewReplacer("+", "-", "/", "_", "=", "~", "\n", "")
	urlUnsafe = strings.NewReplacer("-", "+", "_", "/", "~", "=")
)

func (s *API) openUpload(sealed string, image int64) (*url.URL, error) {
	iv, value, _ := strings.Cut(sealed, ".")
	text, err := s.Box.OpenGCM(urlUnsafe.Replace(value), urlUnsafe.Replace(iv))
	at, ok := strings.CutPrefix(text, fmt.Sprintf("%d ", image))
	if err != nil || !ok {
		return nil, registryError(404, "BLOB_UPLOAD_UNKNOWN", "blob upload unknown to registry")
	}
	return url.Parse(at)
}

var (
	sentOn     = []string{"Accept", "Content-Type", "Content-Range", "Range", "If-None-Match"}
	givenBack  = []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges", "Docker-Content-Digest", "Docker-Upload-Uuid", "Oci-Subject", "Oci-Filters-Applied", "Etag", "Range"}
	maxRelayed = int64(4 << 20)
)

func (s *API) relay(c *C, up *oci.Registry, i *imageRepo, name, rest string, at *url.URL) error {
	r, h := c.R, c.W.Header()
	ctx := r.Context()
	header := http.Header{}
	for _, k := range sentOn {
		if v := r.Header.Values(k); len(v) > 0 {
			header[k] = v
		}
	}
	read := r.Method == http.MethodGet || r.Method == http.MethodHead
	var body io.Reader
	if !read && r.Method != http.MethodDelete {
		body = r.Body
		if r.ContentLength == 0 {
			body = http.NoBody
		}
	}
	res, err := up.Do(ctx, r.Method, at, *i.Path, body, r.ContentLength, header)
	for n := 0; err == nil && read && n < 3; n++ { // the registry itself, which only takes its own key
		to, none := res.Location()
		if res.StatusCode/100 != 3 || none != nil || !up.Own(to) {
			break
		}
		_ = res.Body.Close()
		res, err = up.Do(ctx, r.Method, to, *i.Path, nil, 0, header)
	}
	if errors.Is(err, oci.ErrRefused) || err == nil && (res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden) {
		if err == nil {
			_ = res.Body.Close()
		}
		slog.Warn("the registry of an image refuses its key", "store", *i.StoreID, "image", name)
		return registryError(403, "DENIED", "The registry of this project refuses the key which Gitness has: an owner can renew it in Settings > Packages and registries")
	}
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	for _, k := range givenBack {
		if v := res.Header.Get(k); v != "" {
			h.Set(k, v)
		}
	}
	root := "/v2/" + name + "/"
	if to, err := res.Location(); err == nil {
		switch {
		case res.StatusCode/100 == 3: // where the provider has the layer: the client reads it there
			h.Set("Location", to.String())
		case strings.HasPrefix(rest, "blobs/uploads") && res.StatusCode != http.StatusCreated:
			h.Set("Location", s.WebURL("%s", strings.TrimPrefix(root, "/")+"blobs/uploads/"+s.sealUpload(to, i.ID)))
		default:
			kind, _, _ := strings.Cut(rest, "/")
			h.Set("Location", s.WebURL("%s", strings.TrimPrefix(root, "/")+kind+"/"+res.Header.Get("Docker-Content-Digest")))
		}
	}
	if rest == "tags/list" && res.StatusCode == http.StatusOK {
		return s.relayTags(c, res, name)
	}
	if r.Method == http.MethodPut && strings.HasPrefix(rest, "manifests/") && res.StatusCode == http.StatusCreated {
		if _, err := s.Pool.Exec(ctx, `UPDATE container_repositories SET updated_at = now() WHERE id = $1`, i.ID); err != nil {
			return err
		}
	}
	if r.Method == http.MethodPut && strings.HasPrefix(rest, "manifests/") {
		core.TrailOf(ctx).Action = core.ActionDockerPush
	}
	c.W.WriteHeader(res.StatusCode)
	_, err = io.Copy(c.W, res.Body)
	return err
}

// relayTags gives the list the name and the address of the image at gitness.
func (s *API) relayTags(c *C, res *http.Response, name string) error {
	var x struct {
		Tags []string `json:"tags"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, maxRelayed)).Decode(&x); err != nil {
		return fmt.Errorf("the tags of %s can't be read: %w", name, err)
	}
	h := c.W.Header()
	h.Del("Content-Length")
	h.Del("Etag")
	if link := res.Header.Get("Link"); link != "" && len(x.Tags) > 0 {
		q := url.Values{"last": {x.Tags[len(x.Tags)-1]}, "n": {first(c.R.URL.Query().Get("n"), fmt.Sprint(len(x.Tags)))}}
		h.Set("Link", fmt.Sprintf(`</v2/%s/tags/list?%s>; rel="next"`, name, q.Encode()))
	}
	return c.OK(M{"name": name, "tags": x.Tags})
}

// registryHost is what docker login takes, "" when the project has no registry.
func (s *API) registryHost() string {
	u, err := url.Parse(s.Cfg.ExternalURL)
	if err != nil {
		return ""
	}
	return u.Host
}

// projectRegistry is CI_REGISTRY for a project: the setting of the instance, else gitness itself when the project has a registry.
func (s *API) projectRegistry(ctx context.Context, p *core.Project) (string, error) {
	if s.Cfg.Registry != "" {
		return s.Cfg.Registry, nil
	}
	a, err := s.storeOf(ctx, registryKind, p.ID, p.TraversalIDs)
	if err != nil || a == nil {
		return "", err
	}
	return s.registryHost(), nil
}

func (s *API) imageView(i *imageRepo, p *core.Project) M {
	path := strings.Trim(strings.ToLower(p.FullPath)+"/"+i.Name, "/")
	return M{"id": i.ID, "name": i.Name, "path": path, "project_id": i.ProjectID, "project_path": p.FullPath, "location": s.registryHost() + "/" + path,
		"created_at": httpx.Time(&i.CreatedAt), "updated_at": httpx.Time(&i.UpdatedAt), "cleanup_policy_started_at": nil, "status": nil}
}

func tagError(err error) error {
	switch {
	case errors.Is(err, oci.ErrNotFound):
		return httpx.NotFound("Tag")
	case errors.Is(err, oci.ErrRefused):
		return httpx.Conflict("The registry refuses the key which Gitness has: an owner can renew it in the settings")
	case errors.Is(err, oci.ErrKeep):
		return httpx.Conflict("The registry of the provider doesn't allow to delete")
	}
	return err
}

// registryRoutes adds what docker calls, then GitLab's API of the container registry.
func (s *API) registryRoutes() {
	const tag = "Container registry"
	s.r.Get("/jwt/auth", httpx.Adapt(s.registryToken, s.serverError))
	for _, path := range []string{"/v2", "/v2/", "/v2/*"} {
		s.r.HandleFunc(path, httpx.Adapt(s.registry, s.serverError))
	}
	list := func(c *C, w *core.Where, projects map[int64]*core.Project) error {
		ctx, page := c.R.Context(), c.Page()
		w.Add("i.store_id IS NOT NULL")
		if v := c.P.Str("search"); v != "" {
			w.Add("r.name ILIKE ? OR EXISTS (SELECT 1 FROM routes q WHERE q.source_type = 'Project' AND q.source_id = r.project_id AND q.path ILIKE ?)", core.Like(v), core.Like(v))
		}
		total, err := core.One[int](ctx, s.Pool, `SELECT count(*)::int FROM container_repositories r LEFT JOIN gitness_artifact_images i ON i.repository_id = r.id WHERE `+w.SQL(), w.Args...)
		if err != nil {
			return err
		}
		l, err := core.Rows[imageRepo](ctx, s.Pool, `SELECT `+imageColumns+`WHERE `+w.SQL()+fmt.Sprintf(` ORDER BY r.updated_at DESC, r.id LIMIT %d OFFSET %d`, page.PerPage, page.Offset()), w.Args...)
		if err != nil {
			return err
		}
		out := make([]M, len(l))
		var g errgroup.Group
		g.SetLimit(8)
		for n := range l {
			out[n] = s.imageView(&l[n], projects[l[n].ProjectID])
			if !c.P.Bool("tags", false) && !c.P.Bool("tags_count", false) {
				continue
			}
			g.Go(func() error { // without the tags rather than nothing, when its registry doesn't answer
				tags, err := s.tagsOf(ctx, &l[n])
				if err != nil {
					slog.Warn("the tags of an image can't be read", "image", l[n].ID, "error", err)
					out[n]["tags_count"] = nil
					return nil
				}
				out[n]["tags_count"] = len(tags)
				if c.P.Bool("tags", false) {
					out[n]["tags"] = views(tags, func(t string) M { return s.imageTagView(out[n], t) })
				}
				return nil
			})
		}
		_ = g.Wait()
		return c.Paginated(page, total, out)
	}
	const listed = "search string Part of the name\ntags boolean Give the tags too\ntags_count boolean Give the number of tags"
	s.Add("GET", "/projects/:id/registry/repositories", tag, "List the images and the charts of a project", listed, "ContainerRepository[]", s.project(ReadProject, func(c *C, p *Project) error {
		if err := s.readArtifacts(c, p, registryKind, false); err != nil {
			return err
		}
		w := &core.Where{}
		w.Add("r.project_id = ?", p.ID)
		return list(c, w, map[int64]*core.Project{p.ID: p.Project})
	}))
	s.Add("GET", "/groups/:id/registry/repositories", tag, "List the images and the charts of a group", listed, "ContainerRepository[]", s.group(0, func(c *C, g *Group) error {
		projects, err := s.groupProjects(c, g.Namespace, registryKind, `SELECT r.project_id FROM container_repositories r`)
		if err != nil {
			return err
		}
		w := &core.Where{}
		w.Add("r.project_id = ANY(?)", keysOf(projects))
		return list(c, w, projects)
	}))
	one := func(write bool, h func(c *C, p *Project, i *imageRepo) error) httpx.Handler {
		return s.project(ReadProject, func(c *C, p *Project) error {
			if err := s.readArtifacts(c, p, registryKind, write); err != nil {
				return err
			}
			id, err := c.ID("repository_id")
			if err != nil {
				return err
			}
			i, err := core.Row[imageRepo](c.R.Context(), s.Pool, `SELECT `+imageColumns+`WHERE r.id = $1 AND r.project_id = $2 AND i.store_id IS NOT NULL`, id, p.ID)
			if err != nil {
				return err
			}
			if i == nil {
				return httpx.NotFound("Repository")
			}
			return h(c, p, i)
		})
	}
	const base = "/projects/:id/registry/repositories/:repository_id"
	s.Add("GET", base, tag, "Read an image or a chart", "", "ContainerRepository", one(false, func(c *C, p *Project, i *imageRepo) error {
		m := s.imageView(i, p.Project)
		tags, err := s.tagsOf(c.R.Context(), i)
		if err != nil {
			return tagError(err)
		}
		m["tags_count"] = len(tags)
		return c.OK(m)
	}))
	s.Add("GET", "/registry/repositories/:repository_id", tag, "Read an image or a chart, by its number only", "", "ContainerRepository", func(c *C) error {
		id, err := c.ID("repository_id")
		if err != nil {
			return err
		}
		ctx := c.R.Context()
		i, err := core.Row[imageRepo](ctx, s.Pool, `SELECT `+imageColumns+`WHERE r.id = $1 AND i.store_id IS NOT NULL`, id)
		if err != nil {
			return err
		}
		if i == nil {
			return httpx.NotFound("Repository")
		}
		p, err := s.ProjectByID(ctx, i.ProjectID)
		if err != nil {
			return err
		}
		read, _, err := s.artifactAccess(ctx, core.AuthOf(c), p, registryKind)
		if err != nil {
			return err
		}
		if !read {
			return httpx.NotFound("Repository")
		}
		return c.OK(s.imageView(i, p))
	})
	s.Add("DELETE", base, tag, "Delete an image or a chart, with all its tags. The registry deletes them in the background", "", "", one(true, func(c *C, p *Project, i *imageRepo) error {
		core.TrailOf(c.R.Context()).Target += " → " + first(i.Name, p.Path)
		if err := s.Tx(c.R.Context(), func(tx pgx.Tx) error { return s.eraseImages(c.R.Context(), tx, `r.id = $1`, i.ID) }); err != nil {
			return err
		}
		return c.JSON(202, M{"message": "202 Accepted"})
	}))
	s.Add("GET", base+"/tags", tag, "List the tags of an image or a chart", "", "ContainerTag[]", one(false, func(c *C, p *Project, i *imageRepo) error {
		tags, err := s.tagsOf(c.R.Context(), i)
		if err != nil {
			return tagError(err)
		}
		m := s.imageView(i, p.Project)
		return httpx.Slice(c, views(tags, func(t string) M { return s.imageTagView(m, t) }))
	}))
	s.Add("GET", base+"/tags/:tag_name", tag, "Read a tag: its size, its digest and its date", "", "ContainerTagDetails", one(false, func(c *C, p *Project, i *imageRepo) error {
		up, err := s.upstream(c.R.Context(), i)
		if err != nil {
			return err
		}
		name := c.Param("tag_name")
		if !tagName.MatchString(name) {
			return httpx.NotFound("Tag")
		}
		t, err := up.Tag(c.R.Context(), *i.Path, name)
		if err != nil {
			return tagError(err)
		}
		kind := "image"
		if t.Chart() {
			kind = "helm"
		}
		return c.OK(merge(s.imageTagView(s.imageView(i, p.Project), name), M{"revision": t.Revision, "short_revision": t.Revision[:min(9, len(t.Revision))], "digest": t.Digest,
			"total_size": t.Size, "created_at": httpx.Time(t.CreatedAt), "platforms": append([]string{}, t.Platforms...), "kind": kind}))
	}))
	s.Add("DELETE", base+"/tags/:tag_name", tag, "Delete a tag. The others which have the same image stay", "", "", one(true, func(c *C, p *Project, i *imageRepo) error {
		o, err := s.registryOf(c.R.Context(), i)
		if err != nil {
			return err
		}
		name := c.Param("tag_name")
		if !tagName.MatchString(name) {
			return httpx.NotFound("Tag")
		}
		core.TrailOf(c.R.Context()).Target += " → " + strings.Trim(i.Name+":"+name, ":")
		if err := s.changing(c.R.Context(), o, i, true, func() error { return o.registry.DeleteTag(c.R.Context(), *i.Path, name) }); err != nil {
			return tagError(err)
		}
		return c.OK(M{})
	}))
}

var tagName = regexp.MustCompile(`^\w[\w.-]{0,127}$`)

func (s *API) tagsOf(ctx context.Context, i *imageRepo) ([]string, error) {
	up, err := s.upstream(ctx, i)
	if err != nil {
		return nil, err
	}
	return up.Tags(ctx, *i.Path)
}

func (s *API) imageTagView(image M, name string) M {
	return M{"name": name, "path": asText(image["path"]) + ":" + name, "location": asText(image["location"]) + ":" + name}
}

func keysOf[V any](m map[int64]V) []int64 {
	out := make([]int64, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// groupProjects are the projects of a group which have artifacts, and whose artifacts the caller can read.
func (s *API) groupProjects(c *C, g *core.Namespace, kind, having string) (map[int64]*core.Project, error) {
	w := &core.Where{}
	w.Add("? = ANY(n.traversal_ids) AND NOT coalesce(p.pending_delete, false) AND p.id IN ("+having+")", g.ID)
	return s.readable(c, kind, w)
}

func (s *API) readable(c *C, kind string, w *core.Where) (map[int64]*core.Project, error) {
	ctx := c.R.Context()
	l, err := s.Projects(ctx, w, "ORDER BY p.id LIMIT 2000")
	if err != nil {
		return nil, err
	}
	out := map[int64]*core.Project{}
	for i := range l {
		read, _, err := s.artifactAccess(ctx, core.AuthOf(c), &l[i], kind)
		if err != nil {
			return nil, err
		}
		if read {
			out[l[i].ID] = &l[i]
		}
	}
	return out, nil
}
