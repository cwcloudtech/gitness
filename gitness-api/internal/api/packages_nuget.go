package api

import (
	"archive/zip"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/bump"
	"gitness-api/internal/core"
	"gitness-api/internal/httpx"
)

var (
	nugetName    = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,99}$`)
	nugetVersion = regexp.MustCompile(`^(\d+)(?:\.(\d+))?(?:\.(\d+))?(?:\.(\d+))?(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$`)
)

// nuspec describes a package. It's at the root of its archive.
type nuspec struct {
	Metadata struct {
		ID          string `xml:"id"`
		Version     string `xml:"version"`
		Authors     string `xml:"authors"`
		Description string `xml:"description"`
		License     string `xml:"licenseUrl"`
		Project     string `xml:"projectUrl"`
		Icon        string `xml:"iconUrl"`
	} `xml:"metadata"`
}

const maxNuspec = 1 << 20

func readNuspec(archive *zip.Reader) ([]byte, error) {
	for _, f := range archive.File {
		if strings.Contains(f.Name, "/") || !strings.HasSuffix(strings.ToLower(f.Name), ".nuspec") {
			continue
		}
		in, err := f.Open()
		if err != nil {
			return nil, err
		}
		defer in.Close()
		return io.ReadAll(io.LimitReader(in, maxNuspec))
	}
	return nil, httpx.BadRequest("the package has no .nuspec")
}

// normalNuget is the version in the addresses: 1.0 is 1.0.0, 1.0.0.0 too, and the build isn't in it.
func normalNuget(version string) string {
	m := nugetVersion.FindStringSubmatch(version)
	if m == nil {
		return strings.ToLower(version)
	}
	number := func(x string) string { return first(strings.TrimLeft(x, "0"), "0") }
	out := number(m[1]) + "." + number(m[2]) + "." + number(m[3])
	if n := number(m[4]); n != "0" {
		out += "." + n
	}
	return strings.ToLower(out + m[5])
}

type nugetPack struct {
	ID, ProjectID        int64
	Name, Version        string
	Normal               string
	Authors, Description string
	Project, License     string
	Icon                 string
}

func (s *API) nugetPacks(c *C, at *packSource, cond string, args ...any) ([]nugetPack, error) {
	w, _, err := s.where(c, at, nuget, "k.version IS NOT NULL AND "+cond, args...)
	if err != nil {
		return nil, err
	}
	l, err := core.Rows[nugetPack](c.R.Context(), s.Pool, `SELECT k.id, k.project_id, k.name, k.version, coalesce(m.normalized_version, '') AS normal, coalesce(m.authors, '') AS authors, coalesce(m.description, '') AS description,
		coalesce(m.project_url, '') AS project, coalesce(m.license_url, '') AS license, coalesce(m.icon_url, '') AS icon FROM packages_packages k LEFT JOIN packages_nuget_metadata m ON m.package_id = k.id WHERE `+w.SQL()+` ORDER BY k.id LIMIT 5000`, w.Args...)
	for i := range l {
		l[i].Normal = strings.ToLower(first(l[i].Normal, normalNuget(l[i].Version)))
	}
	return l, err
}

func (s *API) publishNuget(c *C, at *packSource) error {
	_, f, err := s.openForm(c, "package", "file", "package.nupkg")
	if err != nil {
		return err
	}
	defer f.Close()
	r, ok := f.(io.ReaderAt)
	if !ok {
		return httpx.BadRequest("the file can't be read")
	}
	size, err := f.(io.Seeker).Seek(0, io.SeekEnd)
	if err != nil {
		return err
	}
	if _, err := f.(io.Seeker).Seek(0, io.SeekStart); err != nil {
		return err
	}
	archive, err := zip.NewReader(r, size)
	if err != nil {
		return httpx.BadRequest("the package isn't an archive of NuGet")
	}
	raw, err := readNuspec(archive)
	if err != nil {
		return err
	}
	var x nuspec
	if err := xml.Unmarshal(raw, &x); err != nil {
		return httpx.BadRequest("the .nuspec can't be read")
	}
	m := x.Metadata
	m.ID, m.Version = strings.TrimSpace(m.ID), strings.TrimSpace(m.Version)
	if !nugetName.MatchString(m.ID) || !nugetVersion.MatchString(m.Version) {
		return httpx.BadRequest("the name or the version of the .nuspec isn't valid")
	}
	normal := normalNuget(m.Version)
	link := func(u string) *string {
		if u = strings.TrimSpace(u); len(u) > 255 || !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://") {
			return nil
		}
		return &u
	}
	_, err = s.save(c, at, upload{Kind: nuget, Name: m.ID, Version: m.Version, File: strings.ToLower(m.ID) + "." + normal + ".nupkg",
		Write: func(ctx context.Context, tx pgx.Tx, id int64, _ *sums) error {
			_, err := tx.Exec(ctx, `INSERT INTO packages_nuget_metadata (package_id, project_id, license_url, project_url, icon_url, authors, description, normalized_version) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
				ON CONFLICT (package_id) DO UPDATE SET license_url = $3, project_url = $4, icon_url = $5, authors = $6, description = $7, normalized_version = $8`,
				id, at.project.ID, link(m.License), link(m.Project), link(m.Icon), cut(strings.TrimSpace(m.Authors), 255), cut(strings.TrimSpace(m.Description), 4000), normal)
			return err
		}}, f)
	if err != nil {
		return err
	}
	return c.Created(M{"message": "201 Created"})
}

func (s *API) nugetRoutes() {
	project, group := "/projects/:id/packages/nuget", "/groups/:id/-/packages/nuget"
	base := func(at *packSource) string {
		if at.group != nil {
			return s.WebURL("api/v4/groups/%d/-/packages/nuget", at.group.ID)
		}
		return s.WebURL("api/v4/projects/%d/packages/nuget", at.project.ID)
	}
	content := func(k nugetPack) string {
		id := strings.ToLower(k.Name)
		return s.WebURL("api/v4/projects/%d/packages/nuget/download/%s/%s/%s.%s.nupkg", k.ProjectID, id, k.Normal, id, k.Normal)
	}
	entry := func(at *packSource, k nugetPack) M {
		id := base(at) + "/metadata/" + strings.ToLower(k.Name) + "/" + k.Normal + ".json"
		return M{"@id": id, "packageContent": content(k), "catalogEntry": M{"@id": id, "id": k.Name, "version": k.Version, "authors": k.Authors, "description": k.Description, "summary": "", "tags": "",
			"projectUrl": k.Project, "licenseUrl": k.License, "iconUrl": k.Icon, "dependencyGroups": []M{}, "packageContent": content(k), "listed": true}}
	}
	for _, end := range []string{"", "/"} {
		s.wire("PUT", project+end, s.publishNuget)
	}
	s.wire("DELETE", project+"/:package_name/:package_version", func(c *C, at *packSource) error {
		x := at.auth
		if x.Deploy == nil {
			if level, err := s.ProjectAccess(c.R.Context(), x.User, at.project); err != nil {
				return err
			} else if level < core.Maintainer {
				return httpx.Forbidden("")
			}
		}
		l, err := s.nugetPacks(c, at, "lower(k.name) = lower(?)", c.Param("package_name"))
		if err != nil {
			return err
		}
		for _, k := range l {
			if k.Normal == normalNuget(c.Param("package_version")) {
				if err := s.deletePackage(c.R.Context(), k.ID); err != nil {
					return err
				}
				return c.NoContent()
			}
		}
		return httpx.NotFound("Package")
	})
	for _, root := range []string{project, group} {
		s.wire("GET", root+"/index.json", func(c *C, at *packSource) error {
			resource := func(path, comment string, kinds ...string) []M {
				return views(kinds, func(kind string) M { return M{"@id": base(at) + path, "@type": kind, "comment": comment} })
			}
			l := resource("/download", "Get package content (.nupkg).", "PackageBaseAddress/3.0.0")
			l = append(l, resource("/query", "Filter and search for packages by keyword.", "SearchQueryService", "SearchQueryService/3.0.0-beta", "SearchQueryService/3.0.0-rc")...)
			l = append(l, resource("/metadata", "Get package metadata.", "RegistrationsBaseUrl", "RegistrationsBaseUrl/3.0.0-beta", "RegistrationsBaseUrl/3.0.0-rc")...)
			if at.project != nil {
				l = append(l, resource("", "Push and delete packages.", "PackagePublish/2.0.0")...)
			}
			return c.OK(M{"version": "3.0.0", "resources": l})
		})
		s.wire("GET", root+"/download/:package_name/index.json", func(c *C, at *packSource) error {
			l, err := s.nugetPacks(c, at, "lower(k.name) = lower(?)", c.Param("package_name"))
			if err != nil {
				return err
			}
			if len(l) == 0 {
				return missing(c, "Package")
			}
			return c.OK(M{"versions": views(l, func(k nugetPack) string { return k.Normal })})
		})
		s.wire("GET", root+"/download/:package_name/:package_version/:file_name", func(c *C, at *packSource) error {
			l, err := s.nugetPacks(c, at, "lower(k.name) = lower(?)", c.Param("package_name"))
			if err != nil {
				return err
			}
			for _, k := range l {
				if k.Normal != normalNuget(c.Param("package_version")) {
					continue
				}
				f, err := s.newestFile(c.R.Context(), `f.package_id = $1 AND f.file_name ILIKE '%.nupkg'`, k.ID)
				if err != nil {
					return err
				}
				if strings.HasSuffix(strings.ToLower(c.Param("file_name")), ".nuspec") {
					return s.sendNuspec(c, f)
				}
				return s.send(c, f)
			}
			return missing(c, "Package")
		})
		s.wire("GET", root+"/metadata/:package_name/:file_name", func(c *C, at *packSource) error {
			l, err := s.nugetPacks(c, at, "lower(k.name) = lower(?)", c.Param("package_name"))
			if err != nil {
				return err
			}
			version := strings.TrimSuffix(c.Param("file_name"), ".json")
			if version != "index" {
				for _, k := range l {
					if k.Normal == normalNuget(version) {
						return c.OK(entry(at, k))
					}
				}
				l = nil
			}
			if len(l) == 0 {
				return missing(c, "Package")
			}
			low, high := l[0].Normal, l[0].Normal
			for _, k := range l {
				if bump.Newer(k.Normal, high) {
					high = k.Normal
				}
				if bump.Newer(low, k.Normal) {
					low = k.Normal
				}
			}
			id := base(at) + "/metadata/" + strings.ToLower(l[0].Name) + "/index.json"
			return c.OK(M{"@id": id, "count": 1, "items": []M{{"@id": id + "#page", "lower": low, "upper": high, "count": len(l), "items": views(l, func(k nugetPack) M { return entry(at, k) })}}})
		})
		s.wire("GET", root+"/query", func(c *C, at *packSource) error {
			l, err := s.nugetPacks(c, at, "k.name ILIKE ?", core.Like(c.P.Str("q")))
			if err != nil {
				return err
			}
			byName, names := map[string][]nugetPack{}, []string{}
			for _, k := range l {
				if strings.Contains(k.Normal, "-") && !c.P.Bool("prerelease", false) {
					continue
				}
				id := strings.ToLower(k.Name)
				if byName[id] == nil {
					names = append(names, id)
				}
				byName[id] = append(byName[id], k)
			}
			from := min(max(c.P.Int("skip", 0), 0), len(names))
			some := names[from:min(from+min(max(c.P.Int("take", 20), 1), 100), len(names))]
			return c.OK(M{"totalHits": len(names), "data": views(some, func(id string) M {
				all := byName[id]
				last := all[0]
				for _, k := range all {
					if bump.Newer(k.Normal, last.Normal) {
						last = k
					}
				}
				at := base(at) + "/metadata/" + id
				return M{"@type": "Package", "id": last.Name, "version": last.Version, "title": last.Name, "authors": last.Authors, "description": last.Description, "summary": "", "tags": "", "totalDownloads": 0, "verified": true,
					"projectUrl": last.Project, "licenseUrl": last.License, "iconUrl": last.Icon, "registration": at + "/index.json",
					"versions": views(all, func(k nugetPack) M {
						return M{"@id": at + "/" + k.Normal + ".json", "version": k.Version, "downloads": 0}
					})}
			})})
		})
	}
}

// sendNuspec gives the description inside a package.
func (s *API) sendNuspec(c *C, f *packFile) error {
	if f == nil || f.StoreID == nil {
		return missing(c, "File")
	}
	ctx := c.R.Context()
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
	archive, err := zip.NewReader(in, in.Size())
	if err != nil {
		return err
	}
	raw, err := readNuspec(archive)
	if err != nil {
		return err
	}
	c.W.Header().Set("Content-Type", "application/xml")
	_, err = c.W.Write(raw)
	return err
}
