package infra

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

const key = "s3cret-key"

// fake answers like CWCloud: a route has its answers, in turn, and the last one again.
func fake(t *testing.T, answers map[string][]string) (*cwcloud, *[]string) {
	t.Helper()
	asked := &[]string{}
	turn := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Auth-Token") != key {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		route := r.Method + " " + r.URL.Path
		body, _ := io.ReadAll(r.Body)
		*asked = append(*asked, strings.TrimSpace(route+" "+string(body)))
		l := answers[route]
		if len(l) == 0 {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		a := l[min(turn[route], len(l)-1)]
		turn[route]++
		status, text, _ := strings.Cut(a, " ")
		w.WriteHeader(map[string]int{"200": 200, "302": 302, "400": 400, "403": 403, "405": 405, "500": 500, "501": 501}[status])
		_, _ = io.WriteString(w, text)
	}))
	t.Cleanup(srv.Close)
	c := Find("cwcloud").Driver(Settings{URL: srv.URL + "/", Secret: key}).(*cwcloud)
	c.Every, c.Patience = time.Millisecond, 200*time.Millisecond
	return c, asked
}

const (
	admin     = `200 {"email":"ops@example.com","is_admin":true}`
	providers = `200 {"status":"ok","providers":[
		{"name":"scaleway","driver":"ScalewayDriver","bucket_types":["public-read","private"],"bucket_available_regions":["fr-par","nl-ams"],"instance_configs":[{"zones":[{"name":1}]}]},
		{"name":"machines","driver":"ProxmoxDriver"},
		{"name":"open","driver":"AwsDriver","bucket_types":["public-read"]}]}`
	starting = `200 {"id":7,"name":"shop","hash":"abc123","status":"starting","endpoint":null,"access_key":null,"secret_key":null}`
)

func TestLists(t *testing.T) {
	ctx := context.Background()
	c, _ := fake(t, map[string][]string{
		"GET /v1/provider":                 {providers},
		"GET /v1/provider/scaleway/region": {`200 {"status":"ok","regions":[{"name":"fr-par","zones":["1"]},{"name":"nl-ams","zones":[]},{"name":"pl-waw","zones":["1"]}]}`},
	})
	if got, err := c.Clouds(ctx, Buckets); err != nil || !slices.Equal(got, []string{"scaleway"}) {
		t.Errorf("providers: %v, %v", got, err)
	}
	if got, err := c.Regions(ctx, Buckets, "scaleway"); err != nil || !slices.Equal(got, []string{"fr-par", "nl-ams"}) {
		t.Errorf("regions: %v, %v", got, err)
	}
	if _, err := c.Regions(ctx, Buckets, "machines"); err == nil || !strings.Contains(err.Error(), "no bucket at this provider") {
		t.Errorf("a provider without a bucket: %v", err)
	}
}

func TestCreate(t *testing.T) {
	const post, get = "POST /v1/admin/bucket/scaleway/fr-par/provision", "GET /v1/bucket/scaleway/fr-par/7"
	order := Order{"scaleway", "fr-par", "shop"}
	c, asked := fake(t, map[string][]string{"GET /v1/user": {admin}, post: {starting}, get: {starting, "500 oops",
		`200 {"id":7,"name":"shop","hash":"abc123","status":"active","endpoint":"https://shop-abc123.s3.fr-par.scw.cloud","access_key":"AK","secret_key":"SK"}`}})
	got, err := c.CreateBucket(context.Background(), order)
	if want := (Bucket{"https://s3.fr-par.scw.cloud", "fr-par", "shop-abc123", Credentials{"AK", "SK"}}); err != nil || *got != want {
		t.Fatalf("%v, %v", got, err)
	}
	c, _ = fake(t, map[string][]string{"GET /v1/user": {admin}, post: {starting}, get: {`200 {"id":7,"name":"shop","hash":"abc123","status":"active","endpoint":"https://shop-abc123.s3.fr-par.scw.cloud","access_key":"AK","secret_key":null}`}})
	if got, err := c.CreateBucket(context.Background(), order); err != nil || *got != (Bucket{Endpoint: "https://s3.fr-par.scw.cloud", Region: "fr-par", Name: "shop-abc123"}) {
		t.Errorf("without a key: %v, %v", got, err)
	}
	var sent map[string]string
	if err := json.Unmarshal([]byte(strings.TrimPrefix((*asked)[1], post+" ")), &sent); err != nil || sent["type"] != "private" || sent["email"] != "ops@example.com" || sent["name"] != "shop" {
		t.Errorf("sent: %q", *asked)
	}
	for name, x := range map[string]struct {
		answers map[string][]string
		order   Order
		want    string
	}{
		"refused":        {map[string][]string{"GET /v1/user": {admin}, post: {`400 {"error":"HTTP Error 400: the quota of ` + key + ` is reached"}`}}, order, "CWCloud answered 400: HTTP Error 400: the quota of *** is reached"},
		"broken":         {map[string][]string{"GET /v1/user": {admin}, post: {`500 {"error":"pulumi: token abc"}`}}, order, "CWCloud answered 500"},
		"not an admin":   {map[string][]string{"GET /v1/user": {`200 {"email":"a@example.com","is_admin":false}`}}, order, "administrator of CWCloud"},
		"forbidden":      {map[string][]string{"GET /v1/user": {admin}, post: {"403 {}"}}, order, "refuses the API key (403)"},
		"redirection":    {map[string][]string{"GET /v1/user": {"302 "}}, order, "CWCloud answered 302"},
		"another server": {map[string][]string{"GET /v1/user": {"200 <html>"}}, order, "check the address"},
		"never ready":    {map[string][]string{"GET /v1/user": {admin}, post: {starting}, get: {starting}}, order, "hasn't finished to create the bucket shop-abc123"},
		"no address":     {map[string][]string{"GET /v1/user": {admin}, post: {starting}, get: {`200 {"id":7,"name":"shop","hash":"abc123","status":"active"}`}}, order, "address can't be read"},
	} {
		c, _ := fake(t, x.answers)
		if b, err := c.CreateBucket(context.Background(), x.order); b != nil || err == nil || !strings.Contains(err.Error(), x.want) || strings.Contains(err.Error(), key) {
			t.Errorf("%s: %v, %v", name, b, err)
		}
	}
	// What CWCloud doesn't implement.
	for _, status := range []string{"405", "501"} {
		c, _ = fake(t, map[string][]string{"GET /v1/user": {admin}, post: {status + ` {"error":"not here"}`}})
		if _, err := c.CreateBucket(context.Background(), order); !errors.As(err, new(Unsupported)) || !strings.Contains(err.Error(), "choose another one") {
			t.Errorf("%s: %v", status, err)
		}
	}
	c, _ = fake(t, nil)
	c.Key = "wrong"
	if err := c.Check(context.Background()); err == nil || !strings.Contains(err.Error(), "(401)") {
		t.Errorf("a wrong key: %v", err)
	}
}

func TestRefreshCredentials(t *testing.T) {
	const me, list, patch, get = "GET /v1/user", "GET /v1/user/resources", "PATCH /v1/admin/bucket/7", "GET /v1/admin/bucket/7"
	const mine = `200 {"buckets":[]}`
	const lists, first, second = "GET /v1/provider", "GET /v1/admin/bucket/scaleway/fr-par/all", "GET /v1/admin/bucket/scaleway/nl-ams/all"
	const bucket = `{"id":%ID,"provider":"scaleway","region":"fr-par","name":"shop","hash":"abc123","status":"active","endpoint":"https://shop-abc123.s3.fr-par.scw.cloud","access_key":"%AK","secret_key":"SK"}`
	is := func(id, access string) string { return strings.NewReplacer("%ID", id, "%AK", access).Replace(bucket) }
	all := `200 {"projects":[],"buckets":[{"id":3,"provider":"ovh","region":"GRA11","name":"other","hash":"x1","endpoint":null},` + is("7", "OLD") + `]}`
	for name, x := range map[string]struct {
		answers              map[string][]string
		endpoint, key, wrong string
	}{
		"renewed":                 {answers: map[string][]string{list: {all}, patch: {`200 {"status":"ok"}`}, get: {"500 oops", "200 " + is("7", "NEW")}}, key: "NEW"},
		"refused":                 {answers: map[string][]string{list: {all}, patch: {`400 {"error":"no keys of its own"}`}, get: {"200 " + is("7", "OLD")}}, wrong: "no keys of its own"},
		"changed, then a failure": {answers: map[string][]string{list: {all}, patch: {"500 oops"}, get: {"200 " + is("7", "NEW")}}, key: "NEW"},
		"never read":              {answers: map[string][]string{list: {all}, patch: {`200 {"status":"ok"}`}, get: {"500 oops"}}, wrong: "try again"},
		"at another provider":     {answers: map[string][]string{list: {all}, lists: {providers}, first: {"200 []"}, second: {"200 []"}}, endpoint: "https://s3.nl-ams.scw.cloud", wrong: "doesn't have the bucket"},
		"of another user":         {answers: map[string][]string{list: {mine}, lists: {providers}, first: {"200 [" + is("7", "OLD") + "]"}, patch: {`200 {"status":"ok"}`}, get: {"200 " + is("7", "NEW")}}, key: "NEW"},
		"a list is missing":       {answers: map[string][]string{list: {mine}, lists: {providers}, first: {"500 oops"}, second: {"200 []"}}, wrong: "answered 500"},
		"not an administrator":    {answers: map[string][]string{me: {`200 {"email":"a@example.com","is_admin":false}`}, list: {all}}, wrong: "administrator"},
		"forbidden":               {answers: map[string][]string{list: {all}, patch: {"403 {}"}, get: {"200 " + is("7", "OLD")}}, wrong: "administrator"},
	} {
		if x.answers[me] == nil {
			x.answers[me] = []string{admin}
		}
		c, asked := fake(t, x.answers)
		if x.endpoint == "" {
			x.endpoint = "https://s3.fr-par.scw.cloud"
		}
		got, err := c.RefreshCredentials(context.Background(), x.endpoint, "shop-abc123")
		if got.AccessKey != x.key || (err == nil) != (x.wrong == "") || err != nil && !strings.Contains(err.Error(), x.wrong) {
			t.Errorf("%s: %q, %v (%q)", name, got.AccessKey, err, *asked)
		}
		if x.key != "" && !slices.Contains(*asked, patch+` {"update_creds":true}`) {
			t.Errorf("%s: %q", name, *asked)
		}
	}
}

// What is on the account of the key, but what isn't ready, what anyone can read and what has no address.
func TestExisting(t *testing.T) {
	const more = `,"provider":"scaleway","region":"fr-par","hash":"h1","type":"private"`
	c, asked := fake(t, map[string][]string{"GET /v1/user": {admin}, "GET /v1/user/resources": {`200 {"buckets":[
		{"id":1,"name":"a","status":"active","endpoint":"https://a-h1.s3.fr-par.scw.cloud","access_key":"AK","secret_key":"SK"` + more + `},
		{"id":2,"name":"b","status":"active","endpoint":"https://b-h1.s3.fr-par.scw.cloud","access_key":"AK","secret_key":null` + more + `},
		{"id":3,"name":"c","status":"starting","endpoint":"https://c-h1.s3.fr-par.scw.cloud"` + more + `},
		{"id":4,"name":"d","status":"active","endpoint":null` + more + `},
		{"id":5,"name":"e","hash":"h1","status":"active","type":"public-read","endpoint":"https://e-h1.s3.fr-par.scw.cloud"}],
		"registries":[{"id":1,"name":"r","status":"active","endpoint":"rg.fr-par.scw.cloud/r-h1","access_key":"U","secret_key":"P"` + more + `}]}`}})
	for k, want := range map[Kind][]Existing{
		Buckets: {{"1", "scaleway", "fr-par", "https://s3.fr-par.scw.cloud", "a-h1", Credentials{"AK", "SK"}},
			{"2", "scaleway", "fr-par", "https://s3.fr-par.scw.cloud", "b-h1", Credentials{}}},
		Registries: {{"1", "scaleway", "fr-par", "rg.fr-par.scw.cloud/r-h1", "r-h1", Credentials{"U", "P"}}},
	} {
		if got, err := c.Existing(context.Background(), k); err != nil || !slices.Equal(got, want) {
			t.Errorf("%s: %v, %v", k, got, err)
		}
	}
	if slices.ContainsFunc(*asked, func(a string) bool { return strings.Contains(a, "/admin/") }) {
		t.Errorf("the ones of the other users are read: %q", *asked)
	}
	c, _ = fake(t, map[string][]string{"GET /v1/user": {`200 {"email":"a@example.com","is_admin":false}`}})
	if _, err := c.Existing(context.Background(), Buckets); !errors.As(err, new(Forbidden)) {
		t.Errorf("without the rights: %v", err)
	}
}

// The addresses which the drivers of CWCloud give.
func TestPlace(t *testing.T) {
	for in, want := range map[[2]string][2]string{
		{"https://b.s3.gra.io.cloud.ovh.net/", "GRA11"}:         {"https://s3.gra.io.cloud.ovh.net", "gra"},
		{"b.s3.eu-west-3.amazonaws.com/", "eu-west-3"}:          {"https://s3.eu-west-3.amazonaws.com", "eu-west-3"},
		{"https://b.sos-ch-gva-2.exo.io", "ch-gva-2"}:           {"https://sos-ch-gva-2.exo.io", "ch-gva-2"},
		{"b.oss-eu-central-1.aliyuncs.com", "eu-central-1"}:     {"https://oss-eu-central-1.aliyuncs.com", "eu-central-1"},
		{"https://www.googleapis.com/storage/v1/b/b", "europe"}: {"https://storage.googleapis.com", "europe"},
	} {
		if endpoint, region, err := place(in[0], "b", in[1]); err != nil || endpoint != want[0] || region != want[1] {
			t.Errorf("%v: %s, %s, %v", in, endpoint, region, err)
		}
	}
}

// The registries follow the flow of the buckets, and keep the name which CWCloud completed.
func TestRegistry(t *testing.T) {
	ctx := context.Background()
	const (
		post = "POST /v1/admin/registry/scaleway/fr-par/provision"
		wait = "GET /v1/registry/scaleway/fr-par/9"
		row  = `{"id":9,"name":"shop","hash":"x1y2z3","status":"active","endpoint":"rg.fr-par.scw.cloud/shop-x1y2z3","access_key":"%AK","secret_key":"%SK"}`
	)
	is := func(access, secret string) string {
		return strings.NewReplacer("%AK", access, "%SK", secret).Replace(row)
	}
	answers := map[string][]string{
		"GET /v1/user": {admin},
		"GET /v1/provider": {`200 {"providers":[
			{"name":"scaleway","driver":"ScalewayDriver","registry_types":["public","private"],"registry_available_regions":["fr-par"],"bucket_types":["private"],"bucket_available_regions":["fr-par","nl-ams"]},
			{"name":"aws","driver":"AwsDriver","registry_types":["private"],"registry_available_regions":["us-east-1"]},
			{"name":"ovh","driver":"OvhDriver","registry_types":[],"registry_available_regions":["GRA11"]}]}`},
		"GET /v1/provider/scaleway/region": {`200 {"regions":[{"name":"fr-par"},{"name":"nl-ams"}]}`},
		post:                               {`200 {"id":9,"name":"shop","hash":"x1y2z3","status":"starting"}`},
		wait:                               {`200 {"id":9,"name":"shop","hash":"x1y2z3","status":"starting"}`, "200 " + is("AK", "SK")},
		"GET /v1/user/resources":           {`200 {"buckets":[` + is("no", "no") + `],"registries":[` + is("AK", "SK") + `]}`},
		"PATCH /v1/admin/registry/9":       {`200 {"status":"ok"}`},
		"GET /v1/admin/registry/9":         {"200 " + is("AK", "NEW")},
	}
	c, asked := fake(t, answers)
	if got, err := c.Clouds(ctx, Registries); err != nil || !slices.Equal(got, []string{"scaleway", "aws"}) {
		t.Errorf("clouds: %v, %v", got, err)
	}
	if got, err := c.Regions(ctx, Registries, "scaleway"); err != nil || !slices.Equal(got, []string{"fr-par"}) {
		t.Errorf("regions: %v, %v", got, err)
	}
	got, err := c.CreateRegistry(ctx, Order{"scaleway", "fr-par", "shop"})
	if want := (Registry{"rg.fr-par.scw.cloud/shop-x1y2z3", "fr-par", "shop-x1y2z3", Credentials{"AK", "SK"}}); err != nil || *got != want {
		t.Fatalf("%v, %v", got, err)
	}
	if !slices.ContainsFunc(*asked, func(a string) bool {
		return strings.HasPrefix(a, post) && strings.Contains(a, `"type":"private"`) && strings.Contains(a, `"email":"ops@example.com"`)
	}) {
		t.Errorf("asked: %q", *asked)
	}
	// The user of some registries never changes: only the password does.
	if k, err := c.RefreshRegistryCredentials(ctx, got.Endpoint, got.Name); err != nil || k != (Credentials{"AK", "NEW"}) {
		t.Errorf("renewed: %v, %v", k, err)
	}
	answers["PATCH /v1/admin/registry/9"], answers["GET /v1/admin/registry/9"] = []string{"500 oops"}, []string{"200 " + is("AK", "SK")}
	if _, err := c.RefreshRegistryCredentials(ctx, got.Endpoint, got.Name); err == nil || !strings.Contains(err.Error(), "answered 500") {
		t.Errorf("a failure which changed nothing: %v", err)
	}
	answers["PATCH /v1/admin/registry/9"] = []string{`501 {"i18n_code":"storage_not_supported"}`}
	if _, err := c.RefreshRegistryCredentials(ctx, got.Endpoint, got.Name); !errors.As(err, new(Unsupported)) || !strings.Contains(err.Error(), "by hand") {
		t.Errorf("a key which can't be renewed: %v", err)
	}
	answers[wait] = []string{`200 {"id":9,"name":"shop","hash":"x1y2z3","status":"active"}`}
	if _, err := c.CreateRegistry(ctx, Order{"scaleway", "fr-par", "shop"}); err == nil || !strings.Contains(err.Error(), "address can't be read") {
		t.Errorf("without an address: %v", err)
	}
}
