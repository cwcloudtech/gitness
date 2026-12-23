package kube

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"

	"gitness-runner/internal/config"
)

func TestKubeconfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	write("token", "from-file\n")
	write("plugin", "#!/bin/sh\necho \"{\\\"status\\\": {\\\"token\\\": \\\"$1-$WHO\\\"}}\"\n")
	write("config", `current-context: one
contexts:
- {name: one, context: {cluster: c, user: file, namespace: ci}}
- {name: two, context: {cluster: c, user: plugin}}
clusters:
- name: c
  cluster: {server: "https://k8s.example.com:6443/", certificate-authority-data: `+base64.StdEncoding.EncodeToString([]byte("ca"))+`}
users:
- {name: file, user: {tokenFile: token}}
- name: plugin
  user:
    exec: {apiVersion: client.authentication.k8s.io/v1, command: `+dir+`/plugin, args: [hello], env: [{name: WHO, value: you}]}
`)
	for name, want := range map[string][2]string{"": {"from-file", "ci"}, "two": {"hello-you", ""}} {
		a, err := find(config.Kube{Kubeconfig: path, Context: name})
		if err != nil {
			t.Fatal(err)
		}
		token, err := a.token(context.Background())
		if err != nil || token != want[0] || a.namespace != want[1] || a.address != "https://k8s.example.com:6443" || string(a.ca) != "ca" {
			t.Errorf("%q: %q %v %+v", name, token, err, a)
		}
	}
	if _, err := find(config.Kube{Kubeconfig: path, Context: "three"}); err == nil {
		t.Error("an unknown context is accepted")
	}
}
