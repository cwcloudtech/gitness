package api

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"gitness-api/internal/bump"
	"gitness-api/internal/core"
	"gitness-api/internal/httpx"
)

var terraformPart = regexp.MustCompile(`^[a-z0-9]+(?:[-_][a-z0-9]+)*$`)

const (
	terraformRoot = "/packages/terraform/modules/v1/:module_namespace/:module_name/:module_system"
	terraformFile = "terraform module"
	terraformFor  = 5 * time.Minute
)

// terraformRoutes: a module is published in a project, and found in the top group of this project.
func (s *API) terraformRoutes() {
	s.r.Get("/.well-known/terraform.json", httpx.Adapt(s.withArtifacts(func(c *C) error {
		return c.OK(M{"modules.v1": s.WebURL("api/v4/packages/terraform/modules/v1/")})
	}), s.serverError))
	const route = "/projects/:id/packages/terraform/modules/:module_name/:module_system/:module_version/file"
	read := func(c *C) (name, version string, err error) {
		n, system, version := c.Param("module_name"), c.Param("module_system"), c.Param("module_version")
		if _, ok := bump.TagVersion(version); !terraformPart.MatchString(n) || !terraformPart.MatchString(system) || len(n) > 64 || len(system) > 64 || !ok || strings.HasPrefix(version, "v") {
			return "", "", httpx.BadRequest("the name of the module, its system or its version isn't valid")
		}
		return n + "/" + system, version, nil
	}
	s.wire("PUT", route, func(c *C, at *packSource) error {
		name, version, err := read(c)
		if err != nil {
			return err
		}
		if _, err := s.save(c, at, upload{Kind: terraform, Name: name, Version: version, File: strings.ReplaceAll(name, "/", "-") + "-" + version + ".tgz"}, c.R.Body); err != nil {
			return err
		}
		return c.Created(M{"message": "201 Created"})
	})
	s.wire("GET", route, func(c *C, at *packSource) error {
		name, version, err := read(c)
		if err != nil {
			return err
		}
		f, err := s.newestFile(c.R.Context(), `k.project_id = $1 AND k.package_type = $2 AND k.name = $3 AND k.version = $4`, at.project.ID, terraform, name, version)
		if err != nil {
			return err
		}
		return s.send(c, f)
	})
	// modules are the ones of a namespace, the last versions first.
	modules := func(c *C, at *packSource) (string, []pack, error) {
		name := c.Param("module_name") + "/" + c.Param("module_system")
		g, err := s.NamespaceByRef(c.R.Context(), c.Param("module_namespace"))
		if err != nil {
			return "", nil, err
		}
		if g == nil {
			return "", nil, missing(c, "Namespace")
		}
		w, _, err := s.where(c, at, terraform, "k.name = ? AND k.version IS NOT NULL AND EXISTS (SELECT 1 FROM projects q JOIN namespaces m ON m.id = q.namespace_id WHERE q.id = k.project_id AND ? = ANY(m.traversal_ids))", name, g.ID)
		if err != nil {
			return "", nil, err
		}
		l, err := core.Rows[pack](c.R.Context(), s.Pool, `SELECT `+packColumns+` FROM packages_packages k WHERE `+w.SQL()+` ORDER BY k.id DESC LIMIT 5000`, w.Args...)
		if err == nil && len(l) == 0 {
			err = missing(c, "Module")
		}
		return name, l, err
	}
	at := func(c *C, version string) string {
		return s.WebURL("api/v4/packages/terraform/modules/v1/%s/%s/%s/%s", c.Param("module_namespace"), c.Param("module_name"), c.Param("module_system"), version)
	}
	s.wire("GET", terraformRoot+"/versions", func(c *C, p *packSource) error {
		_, l, err := modules(c, p)
		if err != nil {
			return err
		}
		return c.OK(M{"modules": []M{{"versions": views(l, func(k pack) M {
			return M{"version": k.Version, "submodules": []M{}, "root": M{"dependencies": []M{}, "providers": []M{}}}
		})}}})
	})
	s.wire("GET", terraformRoot+"/download", func(c *C, p *packSource) error {
		_, l, err := modules(c, p)
		if err != nil {
			return err
		}
		last := core.Deref(l[0].Version)
		for _, k := range l {
			if bump.Newer(*k.Version, last) {
				last = *k.Version
			}
		}
		http.Redirect(c.W, c.R, at(c, last)+"/download", http.StatusFound) // #nosec G710 -- at the address of the instance
		return nil
	})
	s.wire("GET", terraformRoot+"/:module_version/download", func(c *C, p *packSource) error {
		_, l, err := modules(c, p)
		if err != nil {
			return err
		}
		for _, k := range l {
			if *k.Version != c.Param("module_version") {
				continue
			}
			// terraform reads the file without any credentials: the address has a token of its own.
			token, err := s.sign(terraformFile, fmt.Sprint(k.ID), terraformFor, nil)
			if err != nil {
				return err
			}
			c.W.Header().Set("X-Terraform-Get", at(c, *k.Version)+"/file?token="+token+"&archive=tgz")
			return c.NoContent()
		}
		return missing(c, "Module")
	})
	s.r.Get(patternOf(terraformRoot+"/:module_version/file"), httpx.Adapt(s.withArtifacts(func(c *C) error {
		claims, ok := s.signed(c.R.URL.Query().Get("token"), terraformFile)
		if !ok {
			return httpx.Unauthorized()
		}
		f, err := s.newestFile(c.R.Context(), `f.package_id = $1::bigint AND k.package_type = $2`, claims.Subject, terraform)
		if err != nil {
			return err
		}
		return s.send(c, f)
	}), s.serverError))
}
