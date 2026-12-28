package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/core"
	"gitness-api/internal/files"
	"gitness-api/internal/gitx"
	"gitness-api/internal/httpx"
)

const maxUpload = 100 << 20

var (
	secretRe  = regexp.MustCompile(`^[0-9a-f]{10,32}$`)
	unsafeRe  = regexp.MustCompile(`[^\pL\pN._\-+]`)
	inlineExt = []string{".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp", ".ico", ".mp4", ".m4v", ".mov", ".webm", ".ogv", ".mp3", ".oga", ".ogg", ".spx", ".wav"}
)

// hashedDir is the folder of a project in the hashed storage of GitLab.
func hashedDir(id int64) string {
	sum := sha256.Sum256([]byte(strconv.FormatInt(id, 10)))
	h := hex.EncodeToString(sum[:])
	return filepath.Join("@hashed", h[:2], h[2:4], h)
}

func fileName(s string) string {
	s = unsafeRe.ReplaceAllString(path.Base(strings.ReplaceAll(s, "\\", "/")), "_")
	if s == "" || s == "." || s == ".." {
		s = "file"
	}
	r := []rune(s)
	return string(r[max(0, len(r)-200):])
}

// uploadsDir is where the attachments of a project are on the disk: the projects from before the hashed
// storage have them under their path.
func (s *API) uploadsDir(p *core.Project) string {
	if core.Deref(p.StorageVersion) >= 2 {
		return filepath.ToSlash(hashedDir(p.ID))
	}
	return p.FullPath
}

// uploadKey is where an attachment (<secret>/<name>) goes, and its path in GitLab's table: in a
// bucket, a project always has the directory of the hashed storage.
func (s *API) uploadKey(p *core.Project, store int, name string) (key, row string) {
	if store == files.Bucket {
		key = path.Join(filepath.ToSlash(hashedDir(p.ID)), name)
		return key, key
	}
	return path.Join(s.uploadsDir(p), name), name
}

// uploadStore tells where a file is, from its paths in GitLab's table. Without a bucket, it can
// only be on the disk.
func (s *API) uploadStore(ctx context.Context, model string, id int64, uploader, disk, bucket string) (int, error) {
	if !s.Files.Uploads.HasBucket() {
		return files.Disk, nil
	}
	n, err := core.One[int](ctx, s.Pool, `SELECT store FROM uploads WHERE model_type = $1 AND model_id = $2 AND uploader = $3 AND (store = 1 AND path = $4 OR store = 2 AND path = $5) ORDER BY id DESC LIMIT 1`, model, id, uploader, disk, bucket)
	if n == 0 {
		n = files.Disk
	}
	return n, err
}

// saveUpload writes a file where the new ones go.
func (s *API) saveUpload(ctx context.Context, r io.Reader, key func(store int) string) (in *files.Incoming, store int, err error) {
	if in, err = s.Files.Uploads.Receive(r); err != nil {
		return nil, 0, err
	}
	defer in.Discard()
	store = s.Files.Uploads.Target()
	return in, store, s.Files.Uploads.In(store).Put(ctx, key(store), in.Path)
}

func (s *API) upload(c *C, p *Project) error {
	h := c.P.File("file")
	if h == nil {
		return httpx.Missing("file")
	}
	if h.Size > maxUpload {
		return httpx.Fail(413, "File is too large")
	}
	f, err := h.Open()
	if err != nil {
		return err
	}
	defer f.Close()
	raw := make([]byte, 16)
	_, _ = rand.Read(raw)
	secret, name := hex.EncodeToString(raw), fileName(h.Filename)
	var key, row string
	in, store, err := s.saveUpload(c.R.Context(), f, func(store int) string {
		key, row = s.uploadKey(p.Project, store, secret+"/"+name)
		return key
	})
	if err != nil {
		return err
	}
	var id int64
	if err := s.Pool.QueryRow(c.R.Context(), `INSERT INTO uploads (size, path, checksum, model_id, model_type, uploader, created_at, store, secret, version, uploaded_by_user_id, project_id) VALUES ($1, $2, $3, $4::bigint, 'Project', 'FileUploader', now(), $7, $5, 2, $6, $4::bigint) RETURNING id`, in.Size, row, hex.EncodeToString(in.SHA256), p.ID, secret, p.User.ID, store).Scan(&id); err != nil {
		return errors.Join(err, s.Files.Uploads.In(store).Remove(context.WithoutCancel(c.R.Context()), key))
	}
	link := "/uploads/" + secret + "/" + url.PathEscape(name)
	alt := strings.TrimSuffix(name, path.Ext(name))
	mark := ""
	if slices.Contains(inlineExt, strings.ToLower(path.Ext(name))) {
		mark = "!"
	} else {
		alt = name
	}
	return c.Created(M{"id": id, "alt": alt, "url": link, "full_path": fmt.Sprintf("/-/project/%d%s", p.ID, link), "markdown": mark + "[" + alt + "](" + link + ")"})
}

// sendUpload shows the pictures and downloads the rest: a page or an SVG would run in this site.
func (s *API) sendUpload(c *C, store int, key string) error {
	name := path.Base(key)
	ext := strings.ToLower(path.Ext(name))
	kind := mime.TypeByExtension(ext)
	policy := "default-src 'none'; sandbox"
	if ext == ".svg" && strings.Contains(key, pictureDir) { // a logo, whose scripts never run
		kind, policy = "image/svg+xml", "default-src 'none'; style-src 'unsafe-inline'; sandbox"
	} else if !slices.Contains(inlineExt, ext) || kind == "" {
		return s.sendFile(c, s.Files.Uploads.In(store), key, name, "application/octet-stream")
	}
	f, err := s.Files.Uploads.In(store).Open(c.R.Context(), key)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return httpx.NotFound("")
		}
		return err
	}
	defer f.Close()
	c.W.Header().Set("Content-Type", kind)
	c.W.Header().Set("Content-Security-Policy", policy)
	c.W.Header().Set("Cache-Control", "private, max-age=3600")
	http.ServeContent(c.W, c.R, name, f.ModTime(), f)
	return nil
}

func (s *API) projectUpload(c *C, p *Project, secret, name string) error {
	if !secretRe.MatchString(secret) || name == "" || strings.ContainsAny(name, "/\\\x00") || strings.HasPrefix(name, ".") {
		return httpx.NotFound("")
	}
	file := secret + "/" + name
	_, inBucket := s.uploadKey(p.Project, files.Bucket, file)
	store, err := s.uploadStore(c.R.Context(), "Project", p.ID, "FileUploader", file, inBucket)
	if err != nil {
		return err
	}
	key, _ := s.uploadKey(p.Project, store, file)
	return s.sendUpload(c, store, key)
}

// The pictures of the users, the projects and the groups.

var (
	avatarTables = map[string]string{"user": "users", "project": "projects", "group": "namespaces"}
	avatarModels = map[string]string{"user": "User", "project": "Project", "group": "Namespace"}
)

// avatarKey is where a picture goes, and its path in GitLab's table.
func avatarKey(store int, kind, id, name string) (key, row string) {
	key = path.Join(kind, "avatar", id, name)
	if store == files.Bucket {
		return key, key
	}
	return files.Avatars + key, "uploads/" + files.Avatars + key
}

// saveAvatar replaces a picture, or removes it.
func (s *API) saveAvatar(ctx context.Context, kind string, id int64, a avatar) error {
	if !a.sent {
		return nil
	}
	table, model, col := avatarTables[kind], avatarModels[kind], map[string]string{"user": "organization_id", "project": "project_id", "group": "namespace_id"}[kind]
	owner := id
	if kind == "user" {
		owner = 1
	}
	var old []placed
	var now placed
	if err := s.Tx(ctx, func(tx pgx.Tx) (err error) {
		if old, err = core.Rows[placed](ctx, tx, `DELETE FROM uploads WHERE model_id = $1 AND model_type = $2 AND uploader = 'AvatarUploader' RETURNING store, path`, id, model); err != nil {
			return err
		}
		if a.content == nil {
			_, err = tx.Exec(ctx, `UPDATE `+table+` SET avatar = NULL, updated_at = now() WHERE id = $1`, id)
			return err
		}
		// Then the file: the move of the old one, which may have the same name, is over.
		in, store, err := s.saveUpload(ctx, bytes.NewReader(a.content), func(store int) (key string) {
			key, now.Path = avatarKey(store, kind, strconv.FormatInt(id, 10), a.name)
			return key
		})
		if err != nil {
			return err
		}
		now.Store = store
		if _, err := tx.Exec(ctx, `INSERT INTO uploads (size, path, checksum, model_id, model_type, uploader, created_at, store, mount_point, version, `+col+`) VALUES ($1, $2, $3, $4, $5, 'AvatarUploader', now(), $7, 'avatar', 2, $6)`, in.Size, now.Path, hex.EncodeToString(in.SHA256), id, model, owner, store); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE `+table+` SET avatar = $2, updated_at = now() WHERE id = $1`, id, a.name)
		return err
	}); err != nil {
		return err
	}
	for _, o := range old {
		if o != now { // the new picture didn't take its place
			s.Warn("old picture", s.Files.Uploads.In(o.Store).Remove(ctx, strings.TrimPrefix(o.Path, "uploads/")))
		}
	}
	return nil
}

// seesPicture tells whether the picture is the current one of a user, a project or a group that the reader sees.
func (s *API) seesPicture(c *C, kind, id, name string) error {
	var current *string
	switch kind {
	case "project":
		p, err := s.load(c, id)
		if err != nil {
			return err
		}
		current = p.Avatar
	case "group":
		g, err := s.loadGroup(c, id)
		if err != nil {
			return err
		}
		current = g.Avatar
	default:
		return nil
	}
	if core.Deref(current) != name {
		return httpx.NotFound("")
	}
	return nil
}

// sendAvatar sends the picture of a project or of a group.
func (s *API) sendAvatar(c *C, kind string, id int64, name *string) error {
	if core.Deref(name) == "" {
		return httpx.NotFound("Avatar")
	}
	ref := strconv.FormatInt(id, 10)
	_, onDisk := avatarKey(files.Disk, kind, ref, *name)
	_, inBucket := avatarKey(files.Bucket, kind, ref, *name)
	store, err := s.uploadStore(c.R.Context(), avatarModels[kind], id, "AvatarUploader", onDisk, inBucket)
	if err != nil {
		return err
	}
	key, _ := avatarKey(store, kind, ref, *name)
	return s.sendUpload(c, store, key)
}

// web serves the addresses of the web pages which aren't pages: the files.
func (s *API) web(c *C) error {
	if c.R.Method != http.MethodGet && c.R.Method != http.MethodHead {
		return httpx.NotFound("")
	}
	at := "/" + strings.TrimLeft(c.R.URL.Path, "/") // GitLab's release links begin with two slashes when external_url ends with one
	if rest, ok := strings.CutPrefix(at, "/uploads/-/system/"); ok {
		part := strings.Split(rest, "/")
		if len(part) == 4 && part[0]+"/" == pictureDir {
			return s.sendPicture(c, part[1], part[2], part[3])
		}
		if len(part) != 4 || part[1] != "avatar" || avatarTables[part[0]] == "" || fileName(part[3]) != part[3] {
			return httpx.NotFound("")
		}
		id, err := strconv.ParseInt(part[2], 10, 64)
		if err != nil {
			return httpx.NotFound("")
		}
		if err := s.seesPicture(c, part[0], part[2], part[3]); err != nil {
			return err
		}
		return s.sendAvatar(c, part[0], id, &part[3])
	}
	if rest, ok := strings.CutPrefix(at, "/-/project/"); ok {
		part := strings.Split(rest, "/")
		if len(part) != 4 || part[1] != "uploads" {
			return httpx.NotFound("")
		}
		p, err := s.load(c, part[0])
		if err != nil {
			return err
		}
		return s.projectUpload(c, p, part[2], part[3])
	}
	if i := strings.LastIndex(at, "/uploads/"); i > 0 {
		if secret, name, ok := strings.Cut(at[i+len("/uploads/"):], "/"); ok && secretRe.MatchString(secret) {
			p, err := s.load(c, strings.TrimSuffix(at[1:i], "/-"))
			if err != nil {
				return err
			}
			return s.projectUpload(c, p, secret, name)
		}
	}
	project, rest, ok := strings.Cut(at[1:], "/-/")
	if !ok {
		return httpx.NotFound("")
	}
	p, err := s.load(c, project)
	if err != nil {
		return err
	}
	kind, rest, _ := strings.Cut(rest, "/")
	switch kind {
	case "raw":
		if !p.Can(ReadCode) {
			return httpx.NotFound("")
		}
		ref, file, err := s.splitRef(c.R.Context(), p, rest)
		if err != nil {
			return err
		}
		return s.rawFile(c, p, ref, file)
	case "archive":
		if !p.Can(ReadCode) {
			return httpx.NotFound("")
		}
		i := strings.LastIndex(rest, "/")
		if i < 0 {
			return httpx.NotFound("")
		}
		format := ""
		for _, f := range []string{"tar.gz", "tar.bz2", "tar", "zip"} {
			if strings.HasSuffix(rest, "."+f) {
				format = f
				break
			}
		}
		c.P["sha"], c.P["format"] = rest[:i], format
		return s.archive(c, p, format)
	case "jobs":
		if !p.Can(ReadBuilds) {
			return httpx.NotFound("")
		}
		return s.webJob(c, p, rest)
	case "releases":
		tag, file, ok := strings.Cut(rest, "/downloads/")
		if !ok || !p.Can(ReadReleases) {
			return httpx.NotFound("")
		}
		return s.releaseFile(c, p, tag, file)
	}
	return httpx.NotFound("")
}

// splitRef cuts a branch, which may have slashes, from the path after it.
func (s *API) splitRef(ctx context.Context, p *Project, rest string) (ref, file string, err error) {
	repo := s.Repo(p.Project)
	for i, r := range rest {
		if r == '/' {
			if _, err := repo.Resolve(ctx, rest[:i]); err == nil {
				return rest[:i], rest[i+1:], nil
			}
		}
	}
	return "", "", httpx.NotFound("")
}

func (s *API) webJob(c *C, p *Project, rest string) error {
	ctx := c.R.Context()
	if rest, ok := strings.CutPrefix(rest, "artifacts/"); ok { // of the last pipeline of a branch
		for _, k := range []string{"/download", "/raw/", "/file/"} {
			ref, file, ok := strings.Cut(rest, k)
			if !ok {
				continue
			}
			b, err := s.lastJob(ctx, p, ref, c.P.Str("job"))
			if err != nil {
				return err
			}
			if k == "/download" {
				return s.sendArtifacts(c, p, b)
			}
			return s.sendEntry(c, p, b, file)
		}
		return httpx.NotFound("")
	}
	number, what, _ := strings.Cut(rest, "/")
	id, err := strconv.ParseInt(number, 10, 64)
	if err != nil {
		return httpx.NotFound("")
	}
	b, err := buildByID(ctx, s.Pool, id)
	if err != nil {
		return err
	}
	if b == nil || b.ProjectID != p.ID {
		return httpx.NotFound("")
	}
	switch {
	case what == "raw":
		return s.sendTrace(c, p, b)
	case what == "artifacts/download":
		return s.sendArtifacts(c, p, b)
	}
	for _, k := range []string{"artifacts/raw/", "artifacts/file/"} {
		if file, ok := strings.CutPrefix(what, k); ok {
			return s.sendEntry(c, p, b, file)
		}
	}
	return httpx.NotFound("")
}

// lastJob is the last good job of a branch which left files.
func (s *API) lastJob(ctx context.Context, p *Project, ref, name string) (*build, error) {
	w := &core.Where{}
	w.Add("b.project_id = ? AND b.ref = ? AND b.name = ? AND b.status = 'success' AND NOT coalesce(b.retried, false) AND b.type = 'Ci::Build' AND EXISTS (SELECT 1 FROM p_ci_pipelines x WHERE x.id = b.commit_id AND x.status = 'success') AND EXISTS (SELECT 1 FROM p_ci_job_artifacts a WHERE a.job_id = b.id AND a.file_type = 1)", p.ID, ref, name)
	list, err := builds(ctx, s.Pool, w, "ORDER BY b.id DESC LIMIT 1")
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, httpx.NotFound("")
	}
	return &list[0], nil
}

// The suggestions in the comments of a diff.

var suggestionRe = regexp.MustCompile("(?ms)^```suggestion(?::-(\\d+)\\+(\\d+))?[ \\t]*\\n(.*?)^```[ \\t]*$")

func fileLines(b []byte) []string {
	return strings.SplitAfter(strings.TrimSuffix(string(b), "\n")+"\n", "\n")
}

func linesOf(all []string, from, to int) (string, bool) {
	if from < 1 || to >= len(all)+1 || from > to {
		return "", false
	}
	return strings.Join(all[from-1:to], ""), true
}

func (s *API) saveSuggestions(ctx context.Context, p *core.Project, source *core.Project, id int64, text string, pos *position) error {
	if _, err := s.Pool.Exec(ctx, `DELETE FROM suggestions WHERE note_id = $1 AND NOT applied`, id); err != nil {
		return err
	}
	found := suggestionRe.FindAllStringSubmatch(text, 20)
	if len(found) == 0 || pos == nil || pos.NewLine == nil {
		return nil
	}
	raw, err := s.Repo(source).ReadFile(ctx, pos.HeadSHA, pos.NewPath, 2<<20)
	if err != nil {
		return nil // the file is gone or too big: the text stays a simple comment
	}
	all := fileLines(raw)
	for i, m := range found {
		above, _ := strconv.Atoi(m[1])
		below, _ := strconv.Atoi(m[2])
		above, below = min(above, 100), min(below, 100)
		old, ok := linesOf(all, *pos.NewLine-above, *pos.NewLine+below)
		if !ok {
			continue
		}
		if _, err := s.Pool.Exec(ctx, `INSERT INTO suggestions (relative_order, from_content, to_content, lines_above, lines_below, note_id, namespace_id) VALUES ($1, $2, $3, $4, $5, $6, $7) ON CONFLICT (note_id, relative_order) DO NOTHING`, i, old, m[3], above, below, id, p.ProjectNamespaceID); err != nil {
			return err
		}
	}
	return nil
}

type suggestion struct {
	ID, NoteID             int64
	RelativeOrder          int
	Applied, Outdated      bool
	FromContent, ToContent string
	LinesAbove, LinesBelow int
}

const suggestionSelect = `SELECT id, note_id, relative_order::int AS relative_order, applied, outdated, from_content, to_content, lines_above, lines_below FROM suggestions `

func (g *suggestion) view(position *position) M {
	line := 0
	if position != nil && position.NewLine != nil {
		line = *position.NewLine
	}
	return M{"id": g.ID, "from_line": line - g.LinesAbove, "to_line": line + g.LinesBelow, "appliable": !g.Applied && !g.Outdated && g.FromContent != g.ToContent, "applied": g.Applied, "from_content": g.FromContent, "to_content": g.ToContent}
}

func (s *API) applySuggestions(c *C, u *core.User, ids []int64) error {
	ctx := c.R.Context()
	list, err := core.Rows[suggestion](ctx, s.Pool, suggestionSelect+`WHERE id = ANY($1) ORDER BY id`, ids)
	if err != nil {
		return err
	}
	if len(list) == 0 || len(list) != len(ids) {
		return httpx.Fail(404, "Suggestion is not applicable as the suggestion was not found.")
	}
	type change struct {
		from, to int
		text     string
		note     *note
		pos      *position
	}
	files := map[string][]change{}
	var m *mergeRequest
	var notes []*note
	for _, g := range list {
		n, err := core.Row[note](ctx, s.Pool, noteSelect+`WHERE t.id = $1`, g.NoteID)
		if err != nil {
			return err
		}
		if n == nil || n.NoteableType != mrKind || n.NoteableID == nil || n.Position == nil {
			return httpx.NotFound("Suggestion")
		}
		x, err := s.mergeByID(ctx, *n.NoteableID)
		if err != nil {
			return err
		}
		if x == nil || m != nil && x.ID != m.ID {
			return httpx.BadRequest("Suggestions must all be on the same merge request.")
		}
		m = x
		pos := readPosition(*n.Position)
		if g.Applied || pos == nil || pos.NewLine == nil {
			return httpx.BadRequest("Can't apply this suggestion.")
		}
		files[pos.NewPath] = append(files[pos.NewPath], change{*pos.NewLine - g.LinesAbove, *pos.NewLine + g.LinesBelow, g.ToContent, n, pos})
		notes = append(notes, n)
	}
	target, err := s.load(c, fmt.Sprint(m.ProjectID))
	if err != nil {
		return err
	}
	if m.StateID != 1 || m.SourceProjectID == nil {
		return httpx.BadRequest("A merge request must be open to apply suggestions.")
	}
	p, err := s.load(c, fmt.Sprint(*m.SourceProjectID))
	if err != nil {
		return err
	}
	repo := s.Repo(p.Project)
	old := repo.Ref(ctx, "refs/heads/"+m.SourceBranch)
	if old == "" {
		return httpx.BadRequest("Can't apply as the source branch was deleted.")
	}
	var actions []gitx.Action
	for file, changes := range files {
		raw, err := repo.ReadFile(ctx, old, file, 10<<20)
		if err != nil {
			return httpx.BadRequest("A file was not found.")
		}
		all := fileLines(raw)
		slices.SortFunc(changes, func(a, b change) int { return b.from - a.from }) // from the end, to keep the numbers
		before := len(all) + 1
		for _, x := range changes {
			was, err := repo.ReadFile(ctx, x.pos.HeadSHA, file, 10<<20)
			if err != nil {
				return httpx.BadRequest("Can't apply as these lines were changed in a more recent version.")
			}
			a, ok1 := linesOf(fileLines(was), x.from, x.to)
			b, ok2 := linesOf(all, x.from, x.to)
			if !ok1 || !ok2 || a != b {
				return httpx.BadRequest("Can't apply as these lines were changed in a more recent version.")
			}
			if x.to >= before {
				return httpx.BadRequest("Suggestions are not applicable as their lines cannot overlap.")
			}
			before = x.from
			all = slices.Concat(all[:x.from-1], []string{x.text}, all[x.to:])
		}
		actions = append(actions, gitx.Action{Action: "update", FilePath: file, Content: strings.Join(all, ""), HasContent: true})
	}
	count := func(n int, what string) string {
		if n == 1 {
			return "1 " + what
		}
		return fmt.Sprintf("%d %ss", n, what)
	}
	by := signature(u)
	sha, err := repo.CommitActions(ctx, old, first(c.P.Str("commit_message"), "Apply "+count(len(list), "suggestion")+" to "+count(len(files), "file")), by, by, actions)
	if err != nil {
		return gitErr(err, "Suggestion")
	}
	if err := s.updateRef(c, p, "refs/heads/"+m.SourceBranch, old, sha); err != nil {
		return err
	}
	if _, err := s.Pool.Exec(ctx, `UPDATE suggestions SET applied = true, commit_id = $2 WHERE id = ANY($1)`, ids, sha); err != nil {
		return err
	}
	i, err := s.issuable(ctx, s.Pool, mrKind, m.ProjectID, m.IID)
	if err != nil || i == nil {
		return err
	}
	for _, n := range notes {
		if err := s.resolve(ctx, target, i, core.Deref(n.DiscussionID), true); err != nil {
			return err
		}
	}
	if list, err = core.Rows[suggestion](ctx, s.Pool, suggestionSelect+`WHERE id = ANY($1) ORDER BY id`, ids); err != nil {
		return err
	}
	out := []M{}
	for k := range list {
		out = append(out, list[k].view(nil))
	}
	if len(out) == 1 {
		return c.OK(out[0])
	}
	return c.OK(out)
}

// sharedWith lists the groups a project or a group is shared with.
func (s *API) sharedWith(ctx context.Context, table, col, group string, id int64) ([]M, error) {
	type row struct {
		ID         int64
		Name, Path string
		Access     int
		ExpiresAt  *time.Time
	}
	list, err := core.Rows[row](ctx, s.Pool, `SELECT n.id, n.name, r.path, l.group_access::int AS access, l.expires_at::timestamp AS expires_at FROM `+table+` l JOIN namespaces n ON n.id = l.`+group+` JOIN routes r ON r.source_type = 'Namespace' AND r.source_id = n.id WHERE l.`+col+` = $1 ORDER BY l.id`, id)
	if err != nil {
		return nil, err
	}
	out := []M{}
	for _, r := range list {
		out = append(out, M{"group_id": r.ID, "group_name": r.Name, "group_full_path": r.Path, "group_access_level": r.Access, "expires_at": httpx.Date(r.ExpiresAt)})
	}
	return out, nil
}

// ExtraRoutes adds the attachments, the suggestions, the templates and the pages of the robots.
func (s *API) ExtraRoutes() {
	const up = "Uploads"
	s.Add("POST", "/projects/:id/uploads", up, "Attach a file, to use in a text in Markdown", "file* binary File", "Upload", s.project(ReadProject, func(c *C, p *Project) error {
		if p.User == nil {
			return httpx.Unauthorized()
		}
		return s.upload(c, p)
	}))
	s.Add("GET", "/projects/:id/uploads", up, "List the attached files", "", "Upload[]", s.project(Maintain, func(c *C, p *Project) error {
		type row struct {
			ID, Size  int64
			Path      string
			CreatedAt *time.Time
			UserID    *int64
		}
		list, err := core.Rows[row](c.R.Context(), s.Pool, `SELECT id, size, path, created_at, uploaded_by_user_id AS user_id FROM uploads WHERE model_type = 'Project' AND model_id = $1 AND uploader = 'FileUploader' ORDER BY id DESC`, p.ID)
		if err != nil {
			return err
		}
		users, err := s.UsersByID(c.R.Context(), views(list, func(r row) int64 { return core.Deref(r.UserID) }))
		if err != nil {
			return err
		}
		return httpx.Slice(c, views(list, func(r row) M {
			return M{"id": r.ID, "size": r.Size, "filename": path.Base(r.Path), "created_at": httpx.Time(r.CreatedAt), "uploaded_by": s.person(users, r.UserID)}
		}))
	}))
	s.Add("GET", "/projects/:id/uploads/:secret/:filename", up, "Download an attached file", "", "", s.project(ReadProject, func(c *C, p *Project) error {
		return s.projectUpload(c, p, c.Param("secret"), c.Param("filename"))
	}))
	s.Add("DELETE", "/projects/:id/uploads/:secret/:filename", up, "Delete an attached file", "", "", s.project(Maintain, func(c *C, p *Project) error {
		secret, name := c.Param("secret"), c.Param("filename")
		if !secretRe.MatchString(secret) || fileName(name) != name {
			return httpx.NotFound("Upload")
		}
		_, inBucket := s.uploadKey(p.Project, files.Bucket, secret+"/"+name)
		store, err := core.One[int](c.R.Context(), s.Pool, `DELETE FROM uploads WHERE model_type = 'Project' AND model_id = $1 AND uploader = 'FileUploader' AND (store = 1 AND path = $2 OR store = 2 AND path = $3) RETURNING store`, p.ID, secret+"/"+name, inBucket)
		if err != nil {
			return err
		}
		if store == 0 {
			return httpx.NotFound("Upload")
		}
		dir, _ := s.uploadKey(p.Project, store, secret)
		if err := s.Files.Uploads.In(store).RemoveAll(c.R.Context(), dir); err != nil {
			return err
		}
		return c.NoContent()
	}))
	s.Add("PUT", "/user/avatar", "Users", "Change one's picture", "avatar* binary Picture, 200 KiB at most", "object", s.signedIn(func(c *C, u *core.User) error {
		a, err := avatarOf(c)
		if err != nil {
			return err
		}
		if err := s.saveAvatar(c.R.Context(), "user", u.ID, a); err != nil {
			return err
		}
		u, err = s.UserByID(c.R.Context(), u.ID)
		if err != nil || u == nil {
			return err
		}
		return c.OK(M{"avatar_url": s.AvatarURL(u)})
	}))
	s.Add("PUT", "/suggestions/:suggestion_id/apply", "Suggestions", "Apply a suggestion to the source branch", "commit_message string Message", "", s.signedIn(func(c *C, u *core.User) error {
		id, err := intParam(c, "suggestion_id")
		if err != nil {
			return err
		}
		return s.applySuggestions(c, u, []int64{id})
	}))
	s.Add("PUT", "/suggestions/batch_apply", "Suggestions", "Apply several suggestions in one commit", "ids* integer[] Suggestions\ncommit_message string Message", "", s.signedIn(func(c *C, u *core.User) error {
		ids := c.P.Ints("ids")
		if len(ids) == 0 {
			return httpx.Missing("ids")
		}
		slices.Sort(ids)
		return s.applySuggestions(c, u, slices.Compact(ids))
	}))

	const tpl = "Templates"
	folders := map[string]string{"issues": "issue_templates", "merge_requests": "merge_request_templates"}
	// .gitness is read first: a project may keep its .gitlab folder.
	files := func(c *C, p *Project) (map[string]string, []string, error) {
		folder, ok := folders[c.Param("type")]
		if !ok {
			return nil, nil, httpx.NotFound("Template Type")
		}
		repo := s.Repo(p.Project)
		found, names := map[string]string{}, []string{}
		for _, root := range []string{".gitness", ".gitlab"} {
			tree, err := repo.Tree(c.R.Context(), repo.DefaultBranch(c.R.Context()), root+"/"+folder, false)
			if err != nil {
				continue // no such folder
			}
			for _, e := range tree {
				if name, ok := strings.CutSuffix(path.Base(e.Path), ".md"); ok && e.Type == "blob" && found[name] == "" {
					found[name] = e.Path
					names = append(names, name)
				}
			}
		}
		slices.Sort(names)
		return found, names, nil
	}
	s.Add("GET", "/projects/:id/templates/:type", tpl, "List the templates of the issues or of the merge requests", "", "object[]", s.project(ReadCode, func(c *C, p *Project) error {
		_, names, err := files(c, p)
		if err != nil {
			return err
		}
		return httpx.Slice(c, views(names, func(n string) M { return M{"key": n, "name": n} }))
	}))
	s.Add("GET", "/projects/:id/templates/:type/:name", tpl, "Get a template", "", "object", s.project(ReadCode, func(c *C, p *Project) error {
		found, _, err := files(c, p)
		if err != nil {
			return err
		}
		file := found[c.Param("name")]
		if file == "" {
			return httpx.NotFound("Template")
		}
		repo := s.Repo(p.Project)
		raw, err := repo.ReadFile(c.R.Context(), repo.DefaultBranch(c.R.Context()), file, 1<<20)
		if err != nil {
			return gitErr(err, "Template")
		}
		return c.OK(M{"name": c.Param("name"), "content": string(raw)})
	}))
	s.Add("GET", "/projects/:id/repository/commits/:sha/merge_requests", "Commits", "List the merge requests of a commit", "state string State", "MergeRequest[]", s.project(ReadMRs, func(c *C, p *Project) error {
		sha, err := s.Repo(p.Project).Resolve(c.R.Context(), c.Param("sha"))
		if err != nil {
			return httpx.NotFound("Commit")
		}
		w := &core.Where{}
		w.Add("m.target_project_id = ? AND (m.id IN (SELECT d.merge_request_id FROM merge_request_diffs d JOIN merge_request_diff_commits k ON k.merge_request_diff_id = d.id WHERE d.project_id = ? AND (k.sha = decode(?, 'hex') OR k.merge_request_commits_metadata_id = (SELECT id FROM merge_request_commits_metadata WHERE project_id = ? AND sha = decode(?, 'hex')))) OR m.merge_commit_sha = ? OR m.squash_commit_sha = ?)", p.ID, p.ID, sha, p.ID, sha, sha, sha)
		return s.listMerges(c, w)
	}))
	s.Add("GET", "/v1/seo", "System", "Page for the robots which don't run JavaScript, and for go get", "path string Address of the page", "", s.seo)
}

func (s *API) seo(c *C) error {
	at, err := url.PathUnescape(c.P.Str("path"))
	if err != nil {
		at = "/"
	}
	at = path.Clean("/" + at)
	if !strings.Contains(at, "/-/") { // the address to clone
		at = strings.TrimSuffix(at, ".git")
	}
	title, about, body, robots := "gitness", "Git repositories, issues, merge requests and CI/CD.", "", "index, follow"
	image := s.Cfg.ExternalURL + "/og-image.png"
	status := 200
	name, _, inside := strings.Cut(strings.TrimPrefix(at, "/"), "/-/")
	meta := ""
	if name != "" && !strings.HasPrefix(at, "/-/") {
		// go get asks for any path under a repository, without knowing where it ends.
		parts := strings.Split(name, "/")
		var p *core.Project
		for n := len(parts); n >= 2; n-- {
			if p, err = s.ProjectByRef(c.R.Context(), strings.Join(parts[:n], "/")); err != nil {
				return err
			}
			if p != nil {
				break
			}
		}
		if len(parts) >= 2 {
			repo := strings.Join(parts[:2], "/")
			if p != nil && p.VisibilityLevel == 20 {
				repo = p.FullPath
			}
			host := strings.TrimPrefix(strings.TrimPrefix(s.Cfg.ExternalURL, "https://"), "http://")
			meta = fmt.Sprintf(`<meta name="go-import" content="%s git %s">`, html.EscapeString(host+"/"+repo), html.EscapeString(s.WebURL("%s.git", repo)))
		}
		switch {
		case p != nil && p.VisibilityLevel == 20 && !p.PendingDelete && p.FullPath == name:
			title = p.FullName + " · gitness"
			if d := strings.TrimSpace(core.Deref(p.Description)); d != "" {
				about = d
			}
			if a, ok := s.ProjectAvatar(p).(string); ok {
				image = a
			}
			body = `<p><a href="` + html.EscapeString(s.WebURL("%s", p.FullPath)) + `">` + html.EscapeString(p.FullName) + `</a></p>`
			if inside { // the pages of the lists, of the files...: the project says enough
				robots = "noindex, follow"
			}
		default:
			w := &core.Where{}
			w.Add("n.type = 'Group' AND n.visibility_level = 20 AND EXISTS (SELECT 1 FROM routes r WHERE r.source_type = 'Namespace' AND r.source_id = n.id AND lower(r.path) = lower(?))", strings.TrimPrefix(name, "groups/"))
			list, err := s.Namespaces(c.R.Context(), w, "")
			if err != nil {
				return err
			}
			if len(list) > 0 {
				title = list[0].FullName + " · gitness"
				if d := strings.TrimSpace(core.Deref(list[0].Description)); d != "" {
					about = d
				}
			} else { // private or unknown: the same answer
				robots = "noindex, nofollow"
			}
		}
	}
	r := []rune(strings.Join(strings.Fields(about), " "))
	if len(r) > 200 {
		r = append(r[:199], '…')
	}
	e := html.EscapeString
	link, about := s.Cfg.ExternalURL+(&url.URL{Path: at}).EscapedPath(), string(r)
	c.W.Header().Set("Content-Type", "text/html; charset=utf-8")
	c.W.Header().Set("Content-Security-Policy", "default-src 'none'; img-src *; sandbox")
	c.W.WriteHeader(status)
	_, err = fmt.Fprintf(c.W, `<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>%[1]s</title><meta name="description" content="%[2]s"><meta name="robots" content="%[5]s"><link rel="canonical" href="%[3]s">
<meta property="og:type" content="website"><meta property="og:site_name" content="gitness"><meta property="og:title" content="%[1]s"><meta property="og:description" content="%[2]s"><meta property="og:url" content="%[3]s"><meta property="og:image" content="%[4]s">
<meta name="twitter:card" content="summary_large_image"><meta name="twitter:title" content="%[1]s"><meta name="twitter:description" content="%[2]s"><meta name="twitter:image" content="%[4]s">
%[6]s
</head><body><h1>%[1]s</h1><p>%[2]s</p>%[7]s</body></html>
`, e(title), e(about), e(link), e(image), robots, meta, body)
	return err
}

// The deletion of a user.

func (s *API) deleteUserRoutes() {
	s.Add("DELETE", "/users/:id", "Users", "Delete a user (administrators). What they wrote goes to the ghost user", "hard_delete boolean Also delete what they wrote, and the groups they're the only owner of", "", s.admin(func(c *C, me *core.User) error {
		u, err := s.userParam(c)
		if err != nil {
			return err
		}
		if u.ID == me.ID {
			return httpx.Forbidden("you can't delete your own account")
		}
		hard := c.P.Bool("hard_delete", false)
		if !hard {
			alone, err := core.One[bool](c.R.Context(), s.Pool, `SELECT EXISTS (SELECT 1 FROM members m JOIN namespaces n ON n.id = m.source_id AND n.type = 'Group' WHERE m.source_type = 'Namespace' AND m.user_id = $1 AND m.access_level = 50 AND m.requested_at IS NULL AND n.parent_id IS NULL
				AND NOT EXISTS (SELECT 1 FROM members o WHERE o.source_type = 'Namespace' AND o.source_id = n.id AND o.access_level = 50 AND o.user_id <> $1 AND o.requested_at IS NULL))`, u.ID)
			if err != nil {
				return err
			}
			if alone {
				return httpx.Conflict("User cannot be removed if is the sole owner of a group")
			}
		}
		// Nothing works any more with this account from now on; the rest takes its time.
		if _, err := s.Pool.Exec(c.R.Context(), `UPDATE users SET state = 'blocked', updated_at = now() WHERE id = $1`, u.ID); err != nil {
			return err
		}
		if _, err := s.Pool.Exec(c.R.Context(), `DELETE FROM gitness_sessions WHERE user_id = $1`, u.ID); err != nil {
			return err
		}
		action := "ghost"
		if hard {
			action = "hard"
		}
		s.Later(c.R.Context(), "user_delete", core.Task{ID: u.ID, Action: action})
		s.Notify(fmt.Sprintf(":wastebasket: account deleted, user = %s", u.Username))
		return c.NoContent()
	}))
	s.Handle("user_delete", func(ctx context.Context, t core.Task, _ *core.Project, _ *core.User) error {
		return s.destroyUser(ctx, t.ID, t.Action == "hard")
	})
}

func (s *API) ghost(ctx context.Context) (int64, error) {
	return s.systemUser(ctx, core.NewUser{Username: "ghost", Name: "Ghost User", Email: "ghost@users.noreply.gitness", Type: 5})
}

// systemUser finds an account of gitness itself, or creates it. There's one ghost, whoever made it:
// the others are known by their address.
func (s *API) systemUser(ctx context.Context, n core.NewUser) (int64, error) {
	name, host, _ := strings.Cut(n.Email, "@")
	emails := []string{n.Email, name + "1@" + host, name + "2@" + host}
	find := func(ctx context.Context) (int64, error) {
		return core.One[int64](ctx, s.Pool, `SELECT coalesce((SELECT id FROM users WHERE user_type = $1 AND ($1 = 5 OR email = ANY($2)) ORDER BY id LIMIT 1), 0)`, n.Type, emails)
	}
	id, err := find(ctx)
	if err != nil || id != 0 {
		return id, err
	}
	err = s.WithLock(ctx, "system_user:"+n.Username, time.Minute, func(ctx context.Context) error {
		if id, err = find(ctx); err != nil || id != 0 {
			return err
		}
		username := n.Username
		for k, email := range emails { // the name may be taken
			raw := make([]byte, 24)
			_, _ = rand.Read(raw)
			if n.Email = email; k > 0 {
				n.Username = username + strconv.Itoa(k)
			}
			n.Password, n.State, n.Confirmed = hex.EncodeToString(raw), "active", true
			u, err := s.CreateUser(ctx, n)
			if errors.Is(err, core.ErrTaken) {
				continue
			}
			if err != nil {
				return err
			}
			id = u.ID
			return nil
		}
		return core.ErrTaken
	})
	return id, err
}

func (s *API) destroyUser(ctx context.Context, id int64, hard bool) error {
	u, err := s.UserByID(ctx, id)
	if err != nil || u == nil {
		return err
	}
	ghost, err := s.ghost(ctx)
	if err != nil {
		return err
	}
	if id == ghost {
		return nil
	}
	own := `SELECT id FROM namespaces WHERE type = 'User' AND owner_id = $1`
	if hard {
		own += ` UNION SELECT n.id FROM members m JOIN namespaces n ON n.id = m.source_id AND n.type = 'Group' WHERE m.source_type = 'Namespace' AND m.user_id = $1 AND m.access_level = 50 AND n.parent_id IS NULL
			AND NOT EXISTS (SELECT 1 FROM members o WHERE o.source_type = 'Namespace' AND o.source_id = n.id AND o.access_level = 50 AND o.user_id <> $1)`
	}
	spaces, err := core.Col[int64](ctx, s.Pool, own, id)
	if err != nil {
		return err
	}
	for _, n := range spaces {
		if err := s.destroyGroup(ctx, n); err != nil {
			return err
		}
	}
	return s.Tx(ctx, func(tx pgx.Tx) error {
		if hard {
			for _, q := range []string{`DELETE FROM notes WHERE author_id = $1`, `DELETE FROM issues WHERE author_id = $1`, `DELETE FROM merge_requests WHERE author_id = $1`, `DELETE FROM snippets WHERE author_id = $1`, `DELETE FROM award_emoji WHERE user_id = $1`} {
				if _, err := tx.Exec(ctx, q, id); err != nil {
					return err
				}
			}
		}
		for _, t := range []string{"issues:author_id", "merge_requests:author_id", "notes:author_id", "snippets:author_id", "releases:author_id", "reviews:author_id", "todos:author_id", "projects:creator_id", "abuse_reports:reporter_id"} {
			table, col, _ := strings.Cut(t, ":")
			if _, err := tx.Exec(ctx, `UPDATE `+table+` SET `+col+` = $2 WHERE `+col+` = $1`, id, ghost); err != nil {
				return err
			}
		}
		// A reaction exists once by person: the ghost may already have it.
		for _, q := range []string{`UPDATE award_emoji a SET user_id = $2::bigint WHERE user_id = $1 AND $2::bigint IS NOT NULL`, `UPDATE ci_pipeline_schedules SET owner_id = NULL, active = false WHERE owner_id = $1 AND $2::bigint IS NOT NULL`} {
			if _, err := tx.Exec(ctx, q, id, ghost); err != nil {
				return err
			}
		}
		for _, q := range []string{`UPDATE p_ci_pipelines SET user_id = NULL WHERE user_id = $1`, `UPDATE p_ci_builds SET user_id = NULL WHERE user_id = $1`, `UPDATE deployments SET user_id = NULL WHERE user_id = $1`, `UPDATE ci_runners SET creator_id = NULL WHERE creator_id = $1`,
			`DELETE FROM ci_triggers WHERE owner_id = $1`, `DELETE FROM members WHERE user_id = $1`, `DELETE FROM keys WHERE user_id = $1`, `DELETE FROM project_authorizations WHERE user_id = $1`, `DELETE FROM notification_settings WHERE user_id = $1`,
			`DELETE FROM users_star_projects WHERE user_id = $1`, `DELETE FROM subscriptions WHERE user_id = $1`, `DELETE FROM events WHERE author_id = $1`, `DELETE FROM oauth_applications WHERE owner_type = 'User' AND owner_id = $1`, `DELETE FROM oauth_access_grants WHERE resource_owner_id = $1`, `DELETE FROM oauth_access_tokens WHERE resource_owner_id = $1`, `DELETE FROM users WHERE id = $1`} {
			if _, err := tx.Exec(ctx, q, id); err != nil {
				return fmt.Errorf("%s: %w", q, err)
			}
		}
		return nil
	})
}
