package api

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"gitness-api/internal/core"
	"gitness-api/internal/httpx"
)

func sha256Hex(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

var oidRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

// lfsPath is GitLab's storage of the LFS objects: aa/bb/<the rest>.
func (s *API) lfsPath(oid string) string {
	return filepath.Join(s.Cfg.LFSPath, oid[:2], oid[2:4], oid[4:])
}

// lfsProject authenticates like git over HTTP.
func (s *API) lfsProject(c *C, repo string, write bool) (*Project, error) {
	challenge := func() error {
		c.W.Header().Set("LFS-Authenticate", `Basic realm="gitness"`)
		return httpx.Fail(401, "Credentials needed")
	}
	x := &core.Auth{}
	if user, pass, ok := c.R.BasicAuth(); ok {
		var err error
		if x, err = s.GitLogin(c.R.Context(), user, pass); err != nil {
			return nil, err
		}
		if x == nil {
			return nil, challenge()
		}
	}
	c.Auth = x
	p, err := s.load(c, strings.Trim(repo, "/"))
	if err != nil {
		if x.User == nil {
			return nil, challenge()
		}
		return nil, err
	}
	if p.LfsEnabled != nil && !*p.LfsEnabled {
		return nil, httpx.Fail(501, "Git LFS is not enabled on this project")
	}
	if !p.Can(ReadCode) || write && !p.Can(Develop) || !x.Can("api", "read_repository", "write_repository") || write && !x.Can("api", "write_repository") {
		return nil, httpx.Forbidden("")
	}
	return p, nil
}

func (s *API) lfsBatch(c *C, repo string) error {
	c.W.Header().Set("Content-Type", "application/vnd.git-lfs+json")
	var body struct {
		Operation string
		Objects   []struct {
			OID  string
			Size int64
		}
	}
	if err := decodeBody(c, &body); err != nil {
		return err
	}
	p, err := s.lfsProject(c, repo, body.Operation == "upload")
	if err != nil {
		return err
	}
	out := []M{}
	for _, o := range body.Objects {
		if !oidRe.MatchString(o.OID) {
			return httpx.Unprocessable("invalid object id")
		}
		m := M{"oid": o.OID, "size": o.Size}
		linked, err := core.One[bool](c.R.Context(), s.Pool, `SELECT EXISTS (SELECT 1 FROM lfs_objects l JOIN lfs_objects_projects lp ON lp.lfs_object_id = l.id WHERE l.oid = $1 AND lp.project_id = $2)`, o.OID, p.ID)
		if err != nil {
			return err
		}
		href := s.WebURL("%s.git/gitlab-lfs/objects/%s", p.FullPath, o.OID)
		action := M{"href": href, "header": M{"Authorization": c.R.Header.Get("Authorization")}}
		switch {
		case body.Operation == "upload" && !linked:
			action["href"] = href + "/" + strconv.FormatInt(o.Size, 10)
			m["actions"], m["authenticated"] = M{"upload": action}, true
		case body.Operation == "download" && linked:
			m["actions"], m["authenticated"] = M{"download": action}, true
		case body.Operation == "download":
			m["error"] = M{"code": 404, "message": "Object does not exist on the server or you don't have permissions to access it"}
		}
		out = append(out, m)
	}
	return c.OK(M{"transfer": "basic", "objects": out, "hash_algo": "sha256"})
}

func (s *API) lfsObject(c *C, repo, rest string) error {
	oid, size, _ := strings.Cut(rest, "/")
	if !oidRe.MatchString(oid) {
		return httpx.NotFound("")
	}
	upload := c.R.Method == "PUT"
	p, err := s.lfsProject(c, repo, upload)
	if err != nil {
		return err
	}
	ctx, file := c.R.Context(), s.lfsPath(oid)
	if !upload {
		linked, err := core.One[bool](ctx, s.Pool, `SELECT EXISTS (SELECT 1 FROM lfs_objects l JOIN lfs_objects_projects lp ON lp.lfs_object_id = l.id WHERE l.oid = $1 AND lp.project_id = $2)`, oid, p.ID)
		if err != nil {
			return err
		}
		f, ferr := os.Open(file)
		if !linked || ferr != nil {
			return httpx.NotFound("")
		}
		defer f.Close()
		c.W.Header().Set("Content-Type", "application/octet-stream")
		_, _ = io.Copy(c.W, f)
		return nil
	}
	want, _ := strconv.ParseInt(size, 10, 64)
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(file), ".upload-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), c.R.Body)
	if err != nil {
		return httpx.BadRequest("the upload was cut")
	}
	if n != want || hex.EncodeToString(h.Sum(nil)) != oid {
		return httpx.Unprocessable("the object doesn't match its id")
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), file); err != nil {
		return err
	}
	if _, err := s.Pool.Exec(ctx, `WITH o AS (INSERT INTO lfs_objects (oid, size, file, file_store, created_at, updated_at) VALUES ($1, $2, $3, 1, now(), now())
		ON CONFLICT (oid) DO UPDATE SET updated_at = now() RETURNING id)
		INSERT INTO lfs_objects_projects (lfs_object_id, project_id, oid, created_at, updated_at) SELECT id, $4::bigint, $1, now(), now() FROM o
		WHERE NOT EXISTS (SELECT 1 FROM lfs_objects_projects lp, o WHERE lp.lfs_object_id = o.id AND lp.project_id = $4)`, oid, want, oid[4:], p.ID); err != nil {
		return err
	}
	c.W.WriteHeader(200)
	return nil
}
