package executor

import (
	"slices"
	"testing"

	"gitness-runner/internal/client"
	"gitness-runner/internal/vars"
)

func TestAliases(t *testing.T) {
	for _, c := range []struct {
		alias, image string
		want         []string
	}{
		{"", "postgres:16", []string{"postgres"}},
		{"", "tutum/wordpress:latest", []string{"tutum__wordpress", "tutum-wordpress"}},
		{"", "reg.example.com:5000/a/db:1", []string{"reg.example.com__a__db", "reg.example.com-a-db"}},
		{"db, pg", "postgres:16", []string{"db", "pg"}},
	} {
		if got := aliases(client.Service{Alias: c.alias}, c.image); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q", c.image, got)
		}
	}
}

func TestPullPolicies(t *testing.T) {
	both := []string{"always", "if-not-present"}
	if got, err := pullPolicies(nil, both, both); err != nil || !slices.Equal(got, both) {
		t.Error(got, err)
	}
	if got, err := pullPolicies([]string{"never", "always"}, both, both); err != nil || !slices.Equal(got, []string{"always"}) {
		t.Error(got, err)
	}
	if _, err := pullPolicies([]string{"never"}, both, both); err == nil {
		t.Error("a policy that isn't allowed was accepted")
	}
}

func TestRegistryAuth(t *testing.T) {
	job := &client.Job{Credentials: []client.Credential{{Type: "registry", URL: "reg.example.com:5050", Username: "u", Password: "p"}}}
	set := vars.Set{List: []vars.Variable{{Key: "DOCKER_AUTH_CONFIG", Value: `{"auths":{"https://index.docker.io/v1/":{"auth":"aHViOnB3OjE="}}}`}}}
	if a := registryAuth(job, set, "reg.example.com:5050/a/b:1"); a == nil || a.Username != "u" {
		t.Errorf("%+v", a)
	}
	if a := registryAuth(job, set, "alpine"); a == nil || a.Username != "hub" || a.Password != "pw:1" {
		t.Errorf("%+v", a)
	}
	if a := registryAuth(job, set, "other.example.com/a"); a != nil {
		t.Errorf("%+v", a)
	}
}
