package api

import (
	"archive/zip"
	"bytes"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"gitness-api/internal/config"
	"gitness-api/internal/core"
)

// put publishes a site which has one page, as the job of this number.
func (b *bench) put(project, job int64, prefix, text string) bool {
	b.Helper()
	ctx := context.Background()
	p, err := b.api.ProjectByID(ctx, project)
	if err != nil {
		b.Fatal(err)
	}
	a, err := b.api.storeOf(ctx, pagesKind, p.ID, p.TraversalIDs)
	if err != nil || a == nil {
		b.Fatal("no bucket", err)
	}
	to, err := b.api.connection(a)
	if err != nil {
		b.Fatal(err)
	}
	var raw bytes.Buffer
	w := zip.NewWriter(&raw)
	f, err := w.Create("public/index.html")
	if err != nil {
		b.Fatal(err)
	}
	if _, err := f.Write([]byte(text)); err != nil {
		b.Fatal(err)
	}
	if err := w.Close(); err != nil {
		b.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(raw.Bytes()), int64(raw.Len()))
	if err != nil {
		b.Fatal(err)
	}
	d := siteRow{ProjectID: project, StoreID: a.ID, JobID: &job, Key: "pages/" + prefix + text, RootDirectory: "public", PathPrefix: prefix}
	sum, err := b.api.storeSite(ctx, to.files, z, &d, 0)
	if err != nil {
		b.Fatal(err)
	}
	done, err := b.api.addDeployment(ctx, &d, sum)
	if err != nil {
		b.Fatal(err)
	}
	return done
}

// visit opens a page as a browser, with the cookies it has.
func (b *bench) visit(address string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequestWithContext(context.Background(), "GET", address, nil)
	r.Header.Set("Accept", "text/html")
	for _, k := range cookies {
		r.AddCookie(k)
	}
	w := httptest.NewRecorder()
	b.h.ServeHTTP(w, r)
	return w
}

func newPagesBench(t *testing.T) *bench {
	b := newBench(t)
	b.api.Cfg.PagesURL = "https://pages.example.com"
	b.provider()
	b.want(201, b.as("ann", "POST", "/v1/groups/acme/artifacts/pages", M{"region": "here"}))
	return b
}

func TestPagesPublic(t *testing.T) {
	b := newPagesBench(t)
	site := "https://acme.pages.example.com/open/"
	b.put(22, 5, "", "first")
	b.put(22, 6, "", "second")
	if b.put(22, 4, "", "an older job which ends later") {
		t.Error("the site went back in time")
	}
	b.put(22, 7, "mr-1", "a preview")
	for address, want := range map[string]string{site: "second", site + "mr-1/": "a preview", strings.ToUpper(site[:len("https://acme")]) + site[len("https://acme"):]: "second", "https://acme.pages.example.com:8443/OPEN/": "second"} {
		if w := b.want(200, b.visit(address)); w.Body.String() != want {
			t.Errorf("%s: %s", address, w.Body)
		}
	}
	b.want(200, b.visit(outside+"/api/v4/projects/22")) // gitness itself is still there
	for _, address := range []string{"https://pages.example.com/acme/open/", "https://pages.example.com/", "https://other.example.com/open/"} {
		b.want(404, b.visit(address))
	}
	if w := b.send("POST", site, nil, nil); w.Code != 405 {
		t.Errorf("%d", w.Code)
	}

	// A former one is put back, then the whole site is taken offline.
	m := b.object(b.as("ann", "GET", "/v1/projects/22/pages", nil))
	var first float64
	for _, d := range m["deployments"].([]any) {
		if d := d.(map[string]any); d["job_id"] == 5.0 && d["online"] == false {
			first = d["id"].(float64)
		}
	}
	at := "/v1/projects/22/pages/deployments/" + jsonText(first)
	b.want(403, b.as("carl", "POST", at+"/restore", nil))
	b.want(404, b.as("ann", "POST", strings.Replace(at, "/22/", "/21/", 1)+"/restore", nil))
	b.want(200, b.as("ann", "POST", at+"/restore", nil))
	if w := b.want(200, b.visit(site)); w.Body.String() != "first" {
		t.Error(w.Body)
	}
	b.want(409, b.as("ann", "DELETE", "/v1/groups/acme/artifacts/pages", nil))
	b.want(204, b.as("ann", "DELETE", "/api/v4/projects/22/pages", nil))
	b.want(302, b.visit(site)) // as any address which doesn't exist

	// Their files go after 3 days.
	ctx := context.Background()
	if err := b.api.cleanPages(ctx); err != nil {
		t.Fatal(err)
	}
	count := func() int {
		n, err := core.One[int](ctx, b.api.Pool, `SELECT count(*) FROM pages_deployments`)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(); n != 3 {
		t.Errorf("%d", n)
	}
	if _, err := b.api.Pool.Exec(ctx, `UPDATE pages_deployments SET deleted_at = now() - interval '4 days'`); err != nil {
		t.Fatal(err)
	}
	if err := b.api.cleanPages(ctx); err != nil {
		t.Fatal(err)
	}
	b.runJobs()
	for _, k := range b.s3.Keys() {
		if strings.Contains(k, "pages/") && !strings.Contains(k, "older") {
			t.Error(k)
		}
	}
	if n := count(); n != 0 {
		t.Errorf("%d", n)
	}
	b.want(200, b.as("ann", "DELETE", "/v1/groups/acme/artifacts/pages", nil))
}

// runJobs does what waits in the queue.
func (b *bench) runJobs() {
	b.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	go b.api.Work(ctx, 2)
	for ctx.Err() == nil {
		if n, err := core.One[int](ctx, b.api.Pool, `SELECT count(*) FROM gitness_jobs WHERE failed_at IS NULL`); err == nil && n == 0 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	b.Fatal("the jobs aren't over")
}

func TestPagesPrivate(t *testing.T) {
	b := newPagesBench(t)
	b.put(21, 5, "", "for the members")
	page := "https://acme.pages.example.com/shop/?a=1"
	w := b.want(302, b.visit(page))
	ask := w.Header().Get("Location")
	if ask != outside+"/v1/pages/session?to="+url.QueryEscape(page) {
		t.Fatal(ask)
	}
	if other := b.want(302, b.visit("https://acme.pages.example.com/nothing/")); !strings.HasPrefix(other.Header().Get("Location"), outside) {
		t.Error("a private site isn't told apart from a missing one")
	}
	if w := b.want(302, b.visit(ask)); w.Header().Get("Location") != outside+"/users/sign_in?back="+url.QueryEscape(strings.TrimPrefix(ask, outside)) {
		t.Error(w.Header().Get("Location"))
	}
	path := strings.TrimPrefix(ask, outside)
	b.want(404, b.as("carl", "GET", path, nil))
	b.want(400, b.as("bob", "GET", "/v1/pages/session?to="+url.QueryEscape("https://evil.example.org/shop/"), nil))
	back := b.want(302, b.as("bob", "GET", path, nil)).Header().Get("Location")
	if !strings.HasPrefix(back, "https://acme.pages.example.com/-/pages/session?") {
		t.Fatal(back)
	}
	// The ticket of a host is worth nothing on another one, nor as the cookie.
	b.want(404, b.visit(strings.Replace(back, "acme.", "other.", 1)))
	u, err := url.Parse(back)
	if err != nil {
		t.Fatal(err)
	}
	b.want(302, b.visit(page, &http.Cookie{Name: "__Host-gitness_pages", Value: u.Query().Get("ticket")}))
	b.want(404, b.visit(strings.Replace(back, "to=%2F", "to=%2F%2F", 1)))
	w = b.want(302, b.visit(back))
	cookie := w.Result().Cookies()[0]
	if w.Header().Get("Location") != "/shop/?a=1" || !cookie.HttpOnly || !cookie.Secure || cookie.Domain != "" {
		t.Errorf("%v", w.Header())
	}
	w = b.want(200, b.visit(page, cookie))
	if w.Body.String() != "for the members" || !strings.HasPrefix(w.Header().Get("Cache-Control"), "private") || w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("%s %v", w.Body, w.Header())
	}
	b.want(302, b.visit(strings.Replace(page, "acme.", "other.", 1), cookie))
	// Out of the project, the cookie gives nothing anymore.
	if _, err := b.api.Pool.Exec(context.Background(), `DELETE FROM members WHERE user_id = 2`); err != nil {
		t.Fatal(err)
	}
	b.want(404, b.visit(page, cookie))

	b.want(200, b.as("ann", "PUT", "/api/v4/projects/21", M{"pages_access_level": "public"}))
	b.want(200, b.visit(page))
	b.want(200, b.as("ann", "PUT", "/api/v4/projects/21", M{"pages_access_level": "disabled"}))
	b.want(404, b.visit(page, cookie))
	b.want(200, b.as("ann", "PUT", "/api/v4/projects/21", M{"pages_access_level": "enabled"}))

	// On one host for everyone, the scripts of a site could read the others: only the public ones are there.
	b.api.Cfg.PagesInPath = true
	b.put(22, 6, "", "for everyone")
	b.want(200, b.visit("https://pages.example.com/acme/open/"))
	b.want(404, b.visit("https://pages.example.com/acme/shop/", cookie))
	b.want(404, b.visit("https://acme.pages.example.com/open/"))
}

func TestPagesDomains(t *testing.T) {
	b := newPagesBench(t)
	b.put(22, 5, "", "at home")
	records := map[string][]string{}
	before := lookupTXT
	t.Cleanup(func() { lookupTXT = before })
	lookupTXT = func(_ context.Context, name string) ([]string, error) {
		if l, ok := records[name]; ok {
			return l, nil
		}
		return nil, &net.DNSError{Name: name, IsNotFound: true}
	}
	at := "/api/v4/projects/22/pages/domains"
	for _, wrong := range []string{"gitness.example.com", "pages.example.com", "acme.pages.example.com", "localhost", "a b.example.com", "10.0.0.1", "https://www.example.org"} {
		b.want(400, b.as("ann", "POST", at, M{"domain": wrong}))
	}
	b.want(403, b.as("carl", "POST", at, M{"domain": "www.example.org"}))
	b.want(201, b.as("ann", "POST", at, M{"domain": "WWW.example.org"}))
	b.want(409, b.as("ann", "POST", strings.Replace(at, "/22/", "/21/", 1), M{"domain": "www.example.org"}))
	at += "/www.example.org"
	m := b.object(b.as("ann", "PUT", at+"/verify", nil))
	if m["verified"] != false {
		t.Errorf("%v", m)
	}
	b.want(404, b.visit("https://www.example.org/"))
	records[m["verification_record"].(string)+"."] = []string{m["verification_value"].(string)}
	if m := b.object(b.as("ann", "PUT", at+"/verify", nil)); m["verified"] != true || m["enabled_until"] == nil {
		t.Errorf("%v", m)
	}
	if w := b.want(200, b.visit("https://www.example.org/")); w.Body.String() != "at home" {
		t.Error(w.Body)
	}
	for host, status := range map[string]int{"www.example.org": 200, "acme.pages.example.com": 200, "nobody.pages.example.com": 404, "example.org": 404, "gitness.example.com": 404} {
		b.want(status, b.send("GET", "/v1/pages/ask?domain="+host, nil, nil))
	}
	// Once the record is gone, it goes on until its end.
	clear(records)
	ctx := context.Background()
	exec := func(sql string) {
		t.Helper()
		if _, err := b.api.Pool.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
		if err := b.api.checkDomains(ctx); err != nil {
			t.Fatal(err)
		}
		b.api.forgetDomains()
	}
	exec(`UPDATE pages_domains SET enabled_until = now() + interval '1 day'`)
	b.want(200, b.visit("https://www.example.org/"))
	exec(`UPDATE pages_domains SET enabled_until = now() - interval '1 minute', remove_at = now() - interval '1 minute'`)
	b.want(404, b.visit("https://www.example.org/"))
	b.want(404, b.as("ann", "GET", at, nil))
}

func TestPagesAddresses(t *testing.T) {
	for _, c := range []struct {
		inPath             bool
		full, prefix, want string
	}{
		{false, "Acme/Shop", "", "https://acme.pages.example.com:8443/shop"},
		{false, "acme/team/shop", "mr-1", "https://acme.pages.example.com:8443/team/shop/mr-1"},
		{false, "acme/acme.pages.example.com", "", "https://acme.pages.example.com:8443"},
		{true, "acme/team/shop", "", "https://pages.example.com:8443/acme/team/shop"},
	} {
		s := &API{App: &core.App{Cfg: config.Config{Features: config.Features{PagesURL: "https://pages.example.com:8443", PagesInPath: c.inPath}}}}
		if got := s.pagesURL(c.full, c.prefix); got != c.want {
			t.Errorf("%s: %s", c.full, got)
		}
	}
	if got := pagesPrefix(opts{"path_prefix": "MR/$ID_Preview--"}, map[string]string{"ID_Preview": "4 é"}); got != "mr-4" {
		t.Error(got)
	}
}
