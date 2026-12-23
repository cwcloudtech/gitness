package kube

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"gitness-runner/internal/config"

	"go.yaml.in/yaml/v3"
)

// access is how to reach a cluster.
type access struct {
	address, namespace, serverName string
	insecure                       bool
	ca, cert, key                  []byte
	token                          func(ctx context.Context) (string, error)
}

func fixed(token string) func(context.Context) (string, error) {
	return func(context.Context) (string, error) { return token, nil }
}

// tokenFile is read each time: Kubernetes renews it.
func tokenFile(path string) func(context.Context) (string, error) {
	return func(context.Context) (string, error) {
		b, err := os.ReadFile(path)
		return strings.TrimSpace(string(b)), err
	}
}

type kubeconfig struct {
	CurrentContext string `yaml:"current-context"`
	Contexts       []struct {
		Name    string
		Context struct{ Cluster, User, Namespace string }
	}
	Clusters []struct {
		Name    string
		Cluster struct {
			Server     string
			CA         string `yaml:"certificate-authority"`
			CAData     string `yaml:"certificate-authority-data"`
			ServerName string `yaml:"tls-server-name"`
			Insecure   bool   `yaml:"insecure-skip-tls-verify"`
		}
	}
	Users []struct {
		Name string
		User struct {
			Token     string
			TokenFile string `yaml:"tokenFile"`
			Cert      string `yaml:"client-certificate"`
			CertData  string `yaml:"client-certificate-data"`
			Key       string `yaml:"client-key"`
			KeyData   string `yaml:"client-key-data"`
			Exec      *execPlugin
		}
	}
}

// execPlugin is a program that gives a token, such as the ones of the cloud providers.
type execPlugin struct {
	APIVersion string `yaml:"apiVersion"`
	Command    string
	Args       []string
	Env        []struct{ Name, Value string }
}

// kubeconfigPath is the file of the configuration, else the one of kubectl.
func kubeconfigPath(conf config.Kube) string {
	if conf.Kubeconfig != "" {
		return conf.Kubeconfig
	}
	for _, p := range filepath.SplitList(os.Getenv("KUBECONFIG")) {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".kube", "config")
}

func readKubeconfig(path, wanted string) (*access, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var file kubeconfig
	if err := yaml.Unmarshal(b, &file); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if wanted == "" {
		wanted = file.CurrentContext
	}
	out := &access{token: fixed("")}
	var failure error
	// data is the content of a setting, which is a path (relative to the file) or base64.
	data := func(path64, encoded string) []byte {
		if encoded != "" {
			b, err := base64.StdEncoding.DecodeString(encoded)
			failure = errors.Join(failure, err)
			return b
		}
		if path64 == "" {
			return nil
		}
		b, err := os.ReadFile(relative(path, path64))
		failure = errors.Join(failure, err)
		return b
	}
	cluster, user, found := "", "", false
	for _, c := range file.Contexts {
		if c.Name == wanted {
			cluster, user, out.namespace, found = c.Context.Cluster, c.Context.User, c.Context.Namespace, true
		}
	}
	if !found {
		return nil, fmt.Errorf("%s has no context %q", path, wanted)
	}
	for _, c := range file.Clusters {
		if c.Name == cluster {
			out.address, out.serverName, out.insecure = strings.TrimRight(c.Cluster.Server, "/"), c.Cluster.ServerName, c.Cluster.Insecure
			out.ca = data(c.Cluster.CA, c.Cluster.CAData)
		}
	}
	for _, u := range file.Users {
		if u.Name != user {
			continue
		}
		out.cert, out.key = data(u.User.Cert, u.User.CertData), data(u.User.Key, u.User.KeyData)
		switch {
		case u.User.Token != "":
			out.token = fixed(u.User.Token)
		case u.User.TokenFile != "":
			out.token = tokenFile(relative(path, u.User.TokenFile))
		case u.User.Exec != nil:
			out.token = u.User.Exec.tokens()
		}
	}
	if failure == nil && out.address == "" {
		failure = fmt.Errorf("%s has no cluster for the context %q", path, wanted)
	}
	return out, failure
}

func relative(file, path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(filepath.Dir(file), path)
}

// tokens runs the program again when its token ends.
func (p *execPlugin) tokens() func(context.Context) (string, error) {
	var mu sync.Mutex
	var token string
	var end time.Time
	return func(ctx context.Context) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		if token != "" && (end.IsZero() || time.Until(end) > time.Minute) {
			return token, nil
		}
		cmd := exec.CommandContext(ctx, p.Command, p.Args...)
		cmd.Env = append(os.Environ(), fmt.Sprintf(`KUBERNETES_EXEC_INFO={"apiVersion":%q,"kind":"ExecCredential","spec":{"interactive":false}}`, p.APIVersion))
		for _, e := range p.Env {
			cmd.Env = append(cmd.Env, e.Name+"="+e.Value)
		}
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		b, err := cmd.Output()
		if err != nil {
			return "", fmt.Errorf("%s: %w: %s", p.Command, err, strings.TrimSpace(stderr.String()))
		}
		var out struct {
			Status struct {
				Token               string
				ExpirationTimestamp time.Time
			}
		}
		if err := json.Unmarshal(b, &out); err != nil || out.Status.Token == "" {
			return "", errors.Join(err, fmt.Errorf("%s doesn't give a token", p.Command))
		}
		token, end = out.Status.Token, out.Status.ExpirationTimestamp
		return token, nil
	}
}

func (a *access) certificates() ([]tls.Certificate, error) {
	if len(a.cert) == 0 {
		return nil, nil
	}
	pair, err := tls.X509KeyPair(a.cert, a.key)
	return []tls.Certificate{pair}, err
}
