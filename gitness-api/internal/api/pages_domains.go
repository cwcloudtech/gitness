package api

import (
	"context"
	"errors"
	"net"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"gitness-api/internal/core"
	"gitness-api/internal/crypt"
	"gitness-api/internal/httpx"
)

// The domains which the users bring for their sites. Each proves that it's theirs with a TXT record, which is read
// again before the end of its 7 days. Their certificates are the business of the proxy.

const (
	domainProof = "gitlab-pages-verification-code"
	domainLife  = 7 * 24 * time.Hour
	domainCheck = 3 * 24 * time.Hour
)

var (
	domainRe = regexp.MustCompile(`^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]{0,61}[a-z0-9]$`)
	// lookupTXT is replaced by the tests.
	lookupTXT = net.DefaultResolver.LookupTXT
)

type pagesDomain struct {
	ID               int64
	ProjectID        int64
	Domain           string
	VerifiedAt       *time.Time
	VerificationCode string
	EnabledUntil     *time.Time
	RemoveAt         *time.Time
}

const domainColumns = `d.id, d.project_id, d.domain, d.verified_at, d.verification_code, d.enabled_until, d.remove_at`

func (s *API) domainView(d *pagesDomain) M {
	return M{"domain": d.Domain, "url": s.pagesScheme() + "://" + d.Domain, "project_id": d.ProjectID, "verified": d.VerifiedAt != nil, "verification_code": d.VerificationCode,
		"verification_record": "_" + domainProof + "." + d.Domain, "verification_value": domainProof + "=" + d.VerificationCode, "enabled_until": httpx.Time(d.EnabledUntil), "auto_ssl_enabled": false}
}

// proven reads the TXT records of a domain.
func (s *API) proven(ctx context.Context, d *pagesDomain) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var failed error
	for _, name := range []string{"_" + domainProof + "." + d.Domain, d.Domain} {
		l, err := lookupTXT(ctx, name+".")
		var none *net.DNSError
		if err != nil && (!errors.As(err, &none) || !none.IsNotFound) {
			failed = err
		}
		for _, v := range l {
			if slices.Contains(strings.Fields(v), domainProof+"="+d.VerificationCode) || strings.TrimSpace(v) == d.VerificationCode {
				return true, nil
			}
		}
	}
	return false, failed
}

// verifyDomain checks a domain, and keeps the answer. One which isn't proven anymore goes on until the end of its life.
func (s *API) verifyDomain(ctx context.Context, d *pagesDomain) error {
	ok, err := s.proven(ctx, d)
	switch {
	case err != nil:
		return err
	case ok:
		_, err = s.Pool.Exec(ctx, `UPDATE pages_domains SET verified_at = now(), enabled_until = now() + make_interval(secs => $2), remove_at = NULL, updated_at = now() WHERE id = $1`, d.ID, domainLife.Seconds())
	default:
		_, err = s.Pool.Exec(ctx, `UPDATE pages_domains SET verified_at = NULL, remove_at = coalesce(remove_at, now() + make_interval(secs => $2)), updated_at = now() WHERE id = $1`, d.ID, domainLife.Seconds())
	}
	s.forgetDomains()
	return err
}

func (s *API) forgetDomains() {
	s.pages.mu.Lock()
	defer s.pages.mu.Unlock()
	s.pages.read = time.Time{}
}

// checkDomains verifies the domains again before they end, and forgets the ones which nobody proved: they may be someone else's.
func (s *API) checkDomains(ctx context.Context) error {
	if _, err := s.Pool.Exec(ctx, `DELETE FROM pages_domains WHERE remove_at < now() AND (enabled_until IS NULL OR enabled_until < now())`); err != nil {
		return err
	}
	l, err := core.Rows[pagesDomain](ctx, s.Pool, `SELECT `+domainColumns+` FROM pages_domains d WHERE d.project_id IS NOT NULL AND d.domain IS NOT NULL AND (d.enabled_until IS NULL OR d.enabled_until < now() + make_interval(secs => $1)) ORDER BY d.id LIMIT 500`, domainCheck.Seconds())
	for i := range l {
		if e := s.verifyDomain(ctx, &l[i]); e != nil && ctx.Err() != nil {
			return e
		}
	}
	return err
}

// ours tells whether a domain is one of the instance.
func (s *API) ours(domain string) bool {
	for _, raw := range []string{s.Cfg.ExternalURL, s.Cfg.ScionURL, s.Cfg.PagesURL} {
		if u, err := url.Parse(raw); err == nil && u.Host != "" {
			if h := strings.ToLower(u.Hostname()); domain == h || raw == s.Cfg.PagesURL && strings.HasSuffix(domain, "."+h) {
				return true
			}
		}
	}
	return false
}

func (s *API) pagesDomainRoutes() {
	const tag = "Pages"
	s.Every("pages_domains", time.Hour, s.checkDomains)
	views := func(c *C, l []pagesDomain) error {
		out := []M{}
		for i := range l {
			out = append(out, s.domainView(&l[i]))
		}
		return c.OK(out)
	}
	s.Add("GET", "/pages/domains", tag, "List the domains of all the websites, for the administrators", "", "PagesDomain[]", s.admin(func(c *C, _ *core.User) error {
		l, err := core.Rows[pagesDomain](c.R.Context(), s.Pool, `SELECT `+domainColumns+` FROM pages_domains d WHERE d.project_id IS NOT NULL AND d.domain IS NOT NULL ORDER BY d.domain LIMIT 1000`)
		if err != nil {
			return err
		}
		return views(c, l)
	}))
	s.Add("GET", "/projects/:id/pages/domains", tag, "List the domains of a website", "", "PagesDomain[]", s.project(Maintain, func(c *C, p *Project) error {
		l, err := core.Rows[pagesDomain](c.R.Context(), s.Pool, `SELECT `+domainColumns+` FROM pages_domains d WHERE d.project_id = $1 AND d.domain IS NOT NULL ORDER BY d.domain`, p.ID)
		if err != nil {
			return err
		}
		return views(c, l)
	}))
	one := func(h func(c *C, p *Project, d *pagesDomain) error) httpx.Handler {
		return s.project(Maintain, func(c *C, p *Project) error {
			d, err := core.Row[pagesDomain](c.R.Context(), s.Pool, `SELECT `+domainColumns+` FROM pages_domains d WHERE d.project_id = $1 AND lower(d.domain) = lower($2)`, p.ID, c.Param("domain"))
			if err != nil {
				return err
			}
			if d == nil {
				return httpx.NotFound("PagesDomain")
			}
			core.TrailOf(c.R.Context()).Target += " → " + d.Domain
			return h(c, p, d)
		})
	}
	show := one(func(c *C, _ *Project, d *pagesDomain) error { return c.OK(s.domainView(d)) })
	s.Add("GET", "/projects/:id/pages/domains/:domain", tag, "Read a domain of a website", "", "PagesDomain", show)
	s.Add("POST", "/projects/:id/pages/domains", tag, "Add a domain to a website. It works once its TXT record is there, and the domain leads to Gitness. The certificates are the ones of the proxy in front: this route takes none", "domain* string Domain", "PagesDomain", s.project(Maintain, func(c *C, p *Project) error {
		ctx := c.R.Context()
		domain, err := need(c, "domain")
		if err != nil {
			return err
		}
		if s.Cfg.PagesURL == "" {
			return httpx.Invalid("This instance has no domain for the websites: an administrator sets GITNESS_PAGES_URL first")
		}
		if c.P.Str("certificate")+c.P.Str("key") != "" {
			return httpx.Invalid("The certificates are the ones of the proxy in front of Gitness: add the domain without any")
		}
		domain = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(domain)), ".")
		if len(domain) > 253 || !domainRe.MatchString(domain) {
			return httpx.Invalid("The domain isn't valid")
		}
		if s.ours(domain) {
			return httpx.Invalid("This domain is the one of the instance")
		}
		core.TrailOf(ctx).Target += " → " + domain
		id, err := core.One[int64](ctx, s.Pool, `INSERT INTO pages_domains (project_id, domain, verification_code, remove_at, updated_at) VALUES ($1, $2, $3, now() + make_interval(secs => $4), now()) ON CONFLICT DO NOTHING RETURNING id`, p.ID, domain, crypt.RandomToken("", 32), domainLife.Seconds())
		if err != nil {
			return err
		}
		if id == 0 {
			return httpx.Conflict("This domain is already used by a project")
		}
		d, err := core.Row[pagesDomain](ctx, s.Pool, `SELECT `+domainColumns+` FROM pages_domains d WHERE d.id = $1`, id)
		if err != nil {
			return err
		}
		return c.Created(s.domainView(d))
	}))
	s.Add("PUT", "/projects/:id/pages/domains/:domain/verify", tag, "Read the TXT record of a domain again", "", "PagesDomain", one(func(c *C, _ *Project, d *pagesDomain) error {
		if err := s.verifyDomain(c.R.Context(), d); err != nil {
			return httpx.Invalid("The DNS doesn't answer for this domain: try again later")
		}
		d, err := core.Row[pagesDomain](c.R.Context(), s.Pool, `SELECT `+domainColumns+` FROM pages_domains d WHERE d.id = $1`, d.ID)
		if err != nil {
			return err
		}
		return c.OK(s.domainView(d))
	}))
	s.Add("DELETE", "/projects/:id/pages/domains/:domain", tag, "Remove a domain from a website", "", "", one(func(c *C, _ *Project, d *pagesDomain) error {
		if _, err := s.Pool.Exec(c.R.Context(), `DELETE FROM pages_domains WHERE id = $1`, d.ID); err != nil {
			return err
		}
		s.forgetDomains()
		return c.NoContent()
	}))
}
