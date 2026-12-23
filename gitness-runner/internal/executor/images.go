package executor

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"gitness-runner/internal/client"
	"gitness-runner/internal/docker"
	"gitness-runner/internal/vars"
)

// aliases is the host names of a service: its alias, or the ones made from its image.
func aliases(s client.Service, image string) []string {
	if names := strings.FieldsFunc(s.Alias, func(r rune) bool { return r == ',' || r == ' ' }); len(names) > 0 {
		return names
	}
	repo, _ := docker.SplitImage(image)
	if host, rest, ok := strings.Cut(repo, ":"); ok { // registry:5000/image
		_, rest, _ = strings.Cut(rest, "/")
		repo = host + "/" + rest
	}
	names := []string{strings.ReplaceAll(repo, "/", "__"), strings.ReplaceAll(repo, "/", "-")}
	return slices.Compact(names)
}

// pullPolicies is the policies to try in turn, those of the job when the runner allows them.
func pullPolicies(asked, configured, allowed []string) ([]string, error) {
	if len(asked) == 0 {
		return configured, nil
	}
	var out []string
	for _, p := range asked {
		if slices.Contains(allowed, p) {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("the pull policies of the job (%s) aren't among those of the runner (%s)", strings.Join(asked, ", "), strings.Join(allowed, ", "))
	}
	return out, nil
}

// registryAuth finds the access to the registry of an image: DOCKER_AUTH_CONFIG, then the job's.
func registryAuth(job *client.Job, set vars.Set, image string) *docker.Auth {
	host := docker.Registry(image)
	for server, a := range registryAuths(job, set) {
		if server == host {
			return &a
		}
	}
	return nil
}

// registryAuths is the accesses by host. The addresses of the Docker Hub are all docker.io.
func registryAuths(job *client.Job, set vars.Set) map[string]docker.Auth {
	out := map[string]docker.Auth{}
	for _, c := range job.Credentials {
		if c.Type == "registry" {
			host := registryHost(c.URL)
			out[host] = docker.Auth{Username: c.Username, Password: c.Password, ServerAddress: host}
		}
	}
	text := ""
	for _, v := range set.List { // the content, even for a file variable
		if v.Key == "DOCKER_AUTH_CONFIG" {
			text = v.Value
		}
	}
	var conf struct {
		Auths map[string]struct{ Auth, Username, Password string }
	}
	if text == "" || json.Unmarshal([]byte(text), &conf) != nil {
		return out
	}
	for server, a := range conf.Auths {
		if b, err := base64.StdEncoding.DecodeString(a.Auth); err == nil && a.Auth != "" {
			a.Username, a.Password, _ = strings.Cut(string(b), ":")
		}
		host := registryHost(server)
		out[host] = docker.Auth{Username: a.Username, Password: a.Password, ServerAddress: host}
	}
	return out
}

func registryHost(address string) string {
	_, rest, ok := strings.Cut(address, "://")
	if !ok {
		rest = address
	}
	host, _, _ := strings.Cut(rest, "/")
	if host == "index.docker.io" || host == "registry-1.docker.io" {
		return "docker.io"
	}
	return host
}

// userOf reads image:docker:user, a name or a number.
func userOf(v any) string {
	switch u := v.(type) {
	case string:
		return u
	case float64:
		return fmt.Sprintf("%.0f", u)
	}
	return ""
}
