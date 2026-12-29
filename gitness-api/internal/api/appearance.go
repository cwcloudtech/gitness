package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"hash/crc32"
	"io"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/core"
	"gitness-api/internal/files"
	"gitness-api/internal/httpx"
)

// The numbers are GitLab's, and so are the columns: a user keeps the choices made there.
const appearance = "theme_id integer Theme: 3 default, 1 indigo, 4 blue, 5 green, 9 red, 2 gray\ncolor_mode_id integer Mode: 1 light, 2 dark, 3 the one of the system\ncolor_scheme_id integer Colors of the code in light mode: 1 light, 2 dark, 3 solarized light, 4 solarized dark, 5 monokai, 6 none, 7 dracula\ndark_color_scheme_id integer Colors of the code in dark mode. Each of the four can be sent empty, to go back to the one of the instance"

// facet is a part of the look: a user chooses it, else the instance does.
type facet struct {
	column string // of users, and of gitness_appearance
	name   string // in gitness's own routes
	valid  []int64
	names  map[int64]string
	// unset are the values of an account which chose nothing, the first one being gitness's.
	unset []int64
}

var (
	schemes     = []int64{1, 2, 3, 4, 5, 6, 7}
	schemeNames = map[int64]string{1: "white", 2: "dark", 3: "solarized-light", 4: "solarized-dark", 5: "monokai", 6: "none", 7: "dracula"}
	facets      = []facet{
		// 6, 7, 8 and 10 were light variants, 11 a dark mode: GitLab still accepts them.
		{"theme_id", "theme", []int64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11}, map[int64]string{3: "default", 1: "indigo", 4: "blue", 5: "green", 9: "red", 2: "gray"}, []int64{3}},
		// GitLab writes 1 in the new accounts, and gitness 3.
		{"color_mode_id", "color_mode", []int64{1, 2, 3}, map[int64]string{1: "light", 2: "dark", 3: "auto"}, []int64{3, 1}},
		{"color_scheme_id", "code_theme", schemes, schemeNames, []int64{1}},
		{"dark_color_scheme_id", "dark_code_theme", schemes, schemeNames, []int64{2}},
	}
)

func themeOf(u *core.User) int64 {
	if u.ThemeID == nil {
		return 3
	}
	return *u.ThemeID
}

func darkSchemeOf(u *core.User) int64 {
	if u.DarkColorSchemeID == nil {
		return 2
	}
	return *u.DarkColorSchemeID
}

// setAppearance saves the choices which are in the request. An empty one is forgotten.
func (s *API) setAppearance(c *C, id int64) error {
	values, chosen, cleared := map[string]*int64{}, []string{}, []string{}
	for _, f := range facets {
		if !c.P.Has(f.column) {
			continue
		}
		v := f.unset[0]
		if c.P.Str(f.column) == "" {
			cleared = append(cleared, f.column)
		} else if v = c.P.Int64(f.column, 0); slices.Contains(f.valid, v) {
			chosen = append(chosen, f.column)
		} else {
			return httpx.BadRequest(f.column + " does not have a valid value")
		}
		values[f.column] = &v
	}
	if len(values) == 0 {
		return nil
	}
	ctx := c.R.Context()
	return s.Tx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE users SET theme_id = coalesce($2, theme_id), color_mode_id = coalesce($3, color_mode_id), color_scheme_id = coalesce($4, color_scheme_id), updated_at = now() WHERE id = $1`,
			id, values["theme_id"], values["color_mode_id"], values["color_scheme_id"]); err != nil {
			return err
		}
		if v := values["dark_color_scheme_id"]; v != nil {
			if _, err := tx.Exec(ctx, `INSERT INTO user_preferences (user_id, dark_color_scheme_id, created_at, updated_at) VALUES ($1, $2, now(), now())
				ON CONFLICT (user_id) DO UPDATE SET dark_color_scheme_id = excluded.dark_color_scheme_id, updated_at = now()`, id, v); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, `INSERT INTO gitness_user_appearance AS l (user_id, chosen) VALUES ($1, $2)
			ON CONFLICT (user_id) DO UPDATE SET chosen = ARRAY(SELECT DISTINCT x FROM unnest(l.chosen || excluded.chosen) x WHERE x <> ALL($3::text[]))`, id, chosen, cleared)
		return err
	})
}

// instanceLook is what an administrator chose for everyone. The title and the logos are GitLab's.
type instanceLook struct {
	Title, Description                                     string
	Logo, HeaderLogo, Favicon                              *string
	ID                                                     *int64
	ThemeID, ColorModeID, ColorSchemeID, DarkColorSchemeID *int64
	CustomCSS                                              string
	Noindex                                                *bool
	UpdatedAt                                              *time.Time
}

func (s *API) look(ctx context.Context) (*instanceLook, error) {
	return core.Row[instanceLook](ctx, s.Pool, `SELECT coalesce(a.title, '') title, coalesce(a.description, '') description, a.logo, a.header_logo, a.favicon, a.id,
			g.theme_id, g.color_mode_id, g.color_scheme_id, g.dark_color_scheme_id, coalesce(g.custom_css, '') custom_css, g.noindex, greatest(a.updated_at, g.updated_at) updated_at
		FROM (SELECT 1) one LEFT JOIN (SELECT * FROM appearances ORDER BY id LIMIT 1) a ON true LEFT JOIN gitness_appearance g ON true`)
}

func (l *instanceLook) choice(column string) *int64 {
	return map[string]*int64{"theme_id": l.ThemeID, "color_mode_id": l.ColorModeID, "color_scheme_id": l.ColorSchemeID, "dark_color_scheme_id": l.DarkColorSchemeID}[column]
}

// pictureDir is where GitLab has the logos in the uploads.
const pictureDir = "appearance/"

// pictures are the columns of the logos, with the class of GitLab which writes them.
var pictures = map[string]string{"logo": "AttachmentUploader", "header_logo": "AttachmentUploader", "favicon": "FaviconUploader"}

func (l *instanceLook) file(kind string) *string {
	return map[string]*string{"logo": l.Logo, "header_logo": l.HeaderLogo, "favicon": l.Favicon}[kind]
}

// picture is the address of a logo, on the interface. version changes it with its content.
func (l *instanceLook) picture(kind string, version bool) any {
	name := core.Deref(l.file(kind))
	if name == "" || l.ID == nil {
		return nil
	}
	at := "/uploads/" + files.Avatars + pictureDir + kind + "/" + strconv.FormatInt(*l.ID, 10) + "/" + url.PathEscape(name)
	if version && l.UpdatedAt != nil {
		at += "?v=" + strconv.FormatInt(l.UpdatedAt.UnixMilli(), 36)
	}
	return at
}

func (l *instanceLook) cssVersion() string {
	return strconv.FormatUint(uint64(crc32.ChecksumIEEE([]byte(l.CustomCSS))), 16)
}

// shown is what the administrators and the pages both get.
func (l *instanceLook) shown() M {
	m := M{"title": l.Title}
	for kind := range pictures {
		m[kind] = l.picture(kind, true)
	}
	for _, f := range facets {
		m[f.name] = ""
		if v := l.choice(f.column); v != nil {
			m[f.name] = f.names[*v]
		}
	}
	return m
}

func (l *instanceLook) public() M {
	css := ""
	if l.CustomCSS != "" {
		css = "/v1/appearance.css?v=" + l.cssVersion()
	}
	return merge(l.shown(), M{"css": css})
}

// ownView is the account of the caller: what they didn't choose is the choice of the instance.
func (s *API) ownView(ctx context.Context, u *core.User) (M, error) {
	l, err := s.look(ctx)
	if err != nil {
		return nil, err
	}
	m, chosen := s.fullUser(u, true), []string{}
	for _, f := range facets {
		v, _ := m[f.column].(int64)
		if slices.Contains(u.ChosenLook, f.column) || !slices.Contains(f.unset, v) {
			chosen = append(chosen, f.column)
		} else if own := l.choice(f.column); own != nil {
			m[f.column] = *own
		}
	}
	m["chosen_appearance"] = chosen
	return m, nil
}

func (s *API) account(c *C, u *core.User) error {
	m, err := s.ownView(c.R.Context(), u)
	if err != nil {
		return err
	}
	return c.OK(m)
}

const (
	maxPicture = 1 << 20
	maxCSS     = 100_000
)

var pictureTypes = map[string]string{"image/png": ".png", "image/jpeg": ".jpg", "image/gif": ".gif", "image/webp": ".webp", "image/svg+xml": ".svg", "image/x-icon": ".ico", "image/vnd.microsoft.icon": ".ico"}

// pictureOf reads a logo: a file, a data: address or the text of an SVG. An empty one is removed.
func pictureOf(c *C, kind string) (name string, content []byte, err error) {
	wrong := func(why string) (string, []byte, error) { return "", nil, httpx.Invalid(M{kind: []string{why}}) }
	const format = "must be a PNG, JPEG, GIF, WebP, ICO or SVG picture"
	if h := c.P.File(kind); h != nil {
		ext := strings.ToLower(path.Ext(h.Filename))
		if ext == ".jpeg" {
			ext = ".jpg"
		}
		if !slices.Contains([]string{".png", ".jpg", ".gif", ".webp", ".svg", ".ico"}, ext) {
			return wrong(format)
		}
		if h.Size > maxPicture {
			return wrong("is too big (should be at most 1 MiB)")
		}
		f, err := h.Open()
		if err != nil {
			return "", nil, err
		}
		defer f.Close()
		if content, err = io.ReadAll(f); err != nil {
			return "", nil, err
		}
		name, content = webpAsPNG(fileName(h.Filename), content)
		return name, content, nil
	}
	text := strings.TrimSpace(c.P.Str(kind))
	if text == "" {
		return "", nil, nil
	}
	ext := ".svg"
	if data, ok := strings.CutPrefix(text, "data:"); ok {
		head, body, _ := strings.Cut(data, ",")
		mime, _, _ := strings.Cut(strings.ToLower(head), ";")
		if ext = pictureTypes[mime]; ext == "" {
			return wrong(format)
		}
		if strings.HasSuffix(strings.ToLower(head), ";base64") {
			content, err = base64.StdEncoding.DecodeString(strings.Join(strings.Fields(body), ""))
		} else {
			var plain string
			plain, err = url.PathUnescape(body)
			content = []byte(plain)
		}
		if err != nil || len(content) == 0 {
			return wrong("isn't a valid data: address")
		}
	} else {
		content = []byte(text)
	}
	if ext == ".svg" && !bytes.Contains(content, []byte("<svg")) {
		return wrong(format + ": a file, a data: address or the text of an SVG")
	}
	if len(content) > maxPicture {
		return wrong("is too big (should be at most 1 MiB)")
	}
	name, content = webpAsPNG(kind+ext, content)
	return name, content, nil
}

// pictureKey is where a logo goes, and its path in GitLab's table.
func pictureKey(store int, kind string, id int64, name string) (key, row string) {
	key = pictureDir + path.Join(kind, strconv.FormatInt(id, 10), name)
	if store == files.Bucket {
		return key, key
	}
	return files.Avatars + key, "uploads/" + files.Avatars + key
}

type placed struct {
	Store int
	Path  string
}

// savePicture replaces a logo, and gives the old files, to remove once all is saved.
func (s *API) savePicture(ctx context.Context, tx pgx.Tx, id int64, kind, name string, content []byte) (old []placed, err error) {
	if old, err = core.Rows[placed](ctx, tx, `DELETE FROM uploads WHERE model_type = 'Appearance' AND model_id = $1 AND (mount_point = $2 OR path LIKE '%appearance/' || $2 || '/%') RETURNING store, path`, id, kind); err != nil {
		return nil, err
	}
	if name == "" {
		_, err = tx.Exec(ctx, `UPDATE appearances SET `+kind+` = NULL WHERE id = $1`, id)
		return old, err
	}
	var row string
	in, store, err := s.saveUpload(ctx, bytes.NewReader(content), func(store int) (key string) {
		key, row = pictureKey(store, kind, id, name)
		return key
	})
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO uploads (size, path, checksum, model_id, model_type, uploader, created_at, store, mount_point, version)
		VALUES ($1, $2, $3, $4, 'Appearance', $5, now(), $6, $7, 2)`, in.Size, row, hex.EncodeToString(in.SHA256), id, pictures[kind], store, kind); err != nil {
		return nil, err
	}
	_, err = tx.Exec(ctx, `UPDATE appearances SET `+kind+` = $2 WHERE id = $1`, id, name)
	return slices.DeleteFunc(old, func(o placed) bool { return o.Store == store && o.Path == row }), err
}

// sendPicture serves a logo: everyone sees them, before the sign-in too.
func (s *API) sendPicture(c *C, kind, id, name string) error {
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil || pictures[kind] == "" || fileName(name) != name {
		return httpx.NotFound("")
	}
	_, onDisk := pictureKey(files.Disk, kind, n, name)
	_, inBucket := pictureKey(files.Bucket, kind, n, name)
	store, err := s.uploadStore(c.R.Context(), "Appearance", n, pictures[kind], onDisk, inBucket)
	if err != nil {
		return err
	}
	key, _ := pictureKey(store, kind, n, name)
	return s.sendUpload(c, store, key)
}

// saveLook changes what is in the request, and leaves the rest.
func (s *API) saveLook(c *C) (*instanceLook, error) {
	ctx := c.R.Context()
	columns, args := []string{}, []any{}
	for _, f := range facets {
		if !c.P.Has(f.name) {
			continue
		}
		var id *int64
		if v := c.P.Str(f.name); v != "" {
			for n, name := range f.names {
				if name == v {
					id = &n
				}
			}
			if id == nil {
				return nil, httpx.Invalid(f.name + " does not have a valid value")
			}
		}
		columns, args = append(columns, f.column), append(args, id)
	}
	if c.P.Has("custom_css") {
		css := strings.TrimSpace(strings.ReplaceAll(c.P.Str("custom_css"), "\r\n", "\n"))
		if len(css) > maxCSS {
			return nil, httpx.Invalid("custom_css is too long (100000 characters at most)")
		}
		if why := cssProblem(css); why != "" {
			return nil, httpx.Invalid("custom_css: " + why)
		}
		columns, args = append(columns, "custom_css"), append(args, css)
	}
	if c.P.Has("noindex") {
		columns, args = append(columns, "noindex"), append(args, c.P.Bool("noindex", true))
	}
	type picture struct {
		kind, name string
		content    []byte
	}
	var logos []picture
	for kind := range pictures {
		if c.P.Has(kind) {
			name, content, err := pictureOf(c, kind)
			if err != nil {
				return nil, err
			}
			logos = append(logos, picture{kind, name, content})
		}
	}
	title := c.P.StrPtr("title")
	if title != nil && len([]rune(*title)) > 255 {
		return nil, httpx.Invalid("title is too long (255 characters at most)")
	}
	var old []placed
	err := s.Tx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO gitness_appearance DEFAULT VALUES ON CONFLICT DO NOTHING`); err != nil {
			return err
		}
		if len(columns) > 0 {
			set := ""
			for i, col := range columns {
				set += col + " = $" + strconv.Itoa(i+1) + ", "
			}
			if _, err := tx.Exec(ctx, `UPDATE gitness_appearance SET `+set+`updated_at = now()`, args...); err != nil {
				return err
			}
		}
		if len(logos) == 0 && title == nil && !c.P.Has("description") {
			return nil
		}
		// GitLab only has one row.
		if _, err := tx.Exec(ctx, `LOCK TABLE appearances IN SHARE ROW EXCLUSIVE MODE`); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO appearances (title, description, created_at, updated_at) SELECT '', '', now(), now() WHERE NOT EXISTS (SELECT 1 FROM appearances)`); err != nil {
			return err
		}
		id, err := core.One[int64](ctx, tx, `UPDATE appearances SET title = coalesce($1, title), description = coalesce($2, description),
				description_html = CASE WHEN $2::text IS NULL THEN description_html END, updated_at = now()
			WHERE id = (SELECT min(id) FROM appearances) RETURNING id`, title, c.P.StrPtr("description"))
		if err != nil {
			return err
		}
		for _, p := range logos {
			gone, err := s.savePicture(ctx, tx, id, p.kind, p.name, p.content)
			if err != nil {
				return err
			}
			old = append(old, gone...)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, o := range old {
		s.Warn("old logo", s.Files.Uploads.In(o.Store).Remove(ctx, strings.TrimPrefix(o.Path, "uploads/")))
	}
	return s.look(ctx)
}

// cssProblem finds what would make the browsers skip a part of a style sheet: an unclosed comment,
// text or block, or a brace too many.
func cssProblem(css string) string {
	at := func(what string, line int) string { return what + " (line " + strconv.Itoa(line) + ")" }
	var open []int // the lines of the open blocks
	line := 1
	for i := 0; i < len(css); i++ {
		switch ch := css[i]; {
		case ch == '\n':
			line++
		case ch == '\\':
			if i++; i < len(css) && css[i] == '\n' {
				line++
			}
		case strings.HasPrefix(css[i:], "/*"):
			end := strings.Index(css[i+2:], "*/")
			if end < 0 {
				return at("a comment isn't closed", line)
			}
			line += strings.Count(css[i:i+2+end], "\n")
			i += end + 3
		case ch == '"' || ch == '\'':
			start := line
			for i++; i < len(css) && css[i] != ch; i++ {
				if css[i] == '\\' {
					if i++; i < len(css) && css[i] == '\n' {
						line++
					}
				} else if css[i] == '\n' {
					return at("a text between quotes isn't closed", start)
				}
			}
			if i >= len(css) {
				return at("a text between quotes isn't closed", start)
			}
		case ch == '{':
			open = append(open, line)
		case ch == '}':
			if len(open) == 0 {
				return at("a } closes nothing", line)
			}
			open = open[:len(open)-1]
		}
	}
	if len(open) > 0 {
		return at("a { isn't closed", open[len(open)-1])
	}
	return ""
}

// AppearanceRoutes adds the look of the instance.
func (s *API) AppearanceRoutes() {
	const tag = "Appearance"
	const picturesDoc = "title string Name shown beside the logo\nlogo file Logo of the sign-in page, 1 MiB at most: a file, a data: address or the text of an SVG. Empty to remove it\nheader_logo file Logo of the top bar\nfavicon file Icon of the tab"
	view := func(l *instanceLook) M {
		return merge(l.shown(), M{"custom_css": l.CustomCSS, "noindex": s.noindex(l), "updated_at": httpx.Time(l.UpdatedAt)})
	}
	gitlab := func(l *instanceLook) M {
		m := M{"title": l.Title, "description": l.Description}
		for kind := range pictures {
			m[kind] = l.picture(kind, false)
		}
		return m
	}
	for _, r := range []struct {
		path, returns, params string
		view                  func(l *instanceLook) M
	}{
		{"/v1/appearance", "Appearance", "theme default|indigo|blue|green|red|gray Theme of who didn't choose one, empty for none\ncolor_mode light|dark|auto Mode of who didn't choose one\n" +
			"code_theme white|dark|solarized-light|solarized-dark|monokai|dracula|none Colors of the code in light mode\ndark_code_theme white|dark|solarized-light|solarized-dark|monokai|dracula|none Colors of the code in dark mode\n" +
			picturesDoc + "\ncustom_css string CSS which comes last and wins over every theme, 100000 characters at most. It replaces the previous one\nnoindex boolean Ask the search engines not to index the instance", view},
		{"/application/appearance", "GitLabAppearance", picturesDoc + "\ndescription string Text of the sign-in page, which gitness keeps and doesn't show", gitlab},
	} {
		s.Add("GET", r.path, tag, "The look of the instance (administrators)", "", r.returns, s.admin(func(c *C, _ *core.User) error {
			l, err := s.look(c.R.Context())
			if err != nil {
				return err
			}
			return c.OK(r.view(l))
		}))
		s.Add("PUT", r.path, tag, "Change the look of the instance: only what is sent (administrators)", r.params, r.returns, s.admin(func(c *C, _ *core.User) error {
			l, err := s.saveLook(c)
			if err != nil {
				return err
			}
			return c.OK(r.view(l))
		}))
	}
	s.Add("GET", "/v1/appearance.css", tag, "The custom CSS of the instance", "v string Its version, which lets the browsers keep it", "Text", func(c *C) error {
		l, err := s.look(c.R.Context())
		if err != nil {
			return err
		}
		h := c.W.Header()
		h.Set("Content-Type", "text/css; charset=utf-8")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cache-Control", "no-cache")
		if c.P.Str("v") == l.cssVersion() {
			h.Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		c.W.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(c.W, l.CustomCSS)
		return nil
	})
}
