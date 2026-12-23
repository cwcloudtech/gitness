package docker

import (
	"bytes"
	"testing"
)

func TestImageNames(t *testing.T) {
	for _, c := range []struct{ name, repo, tag, registry string }{
		{"alpine", "alpine", "latest", "docker.io"},
		{"library/alpine:3", "library/alpine", "3", "docker.io"},
		{"localhost:5000/a/b", "localhost:5000/a/b", "latest", "localhost:5000"},
		{"reg.example.com/a:1.2", "reg.example.com/a", "1.2", "reg.example.com"},
		{"a/b@sha256:00", "a/b", "sha256:00", "docker.io"},
	} {
		if repo, tag := SplitImage(c.name); repo != c.repo || tag != c.tag || Registry(c.name) != c.registry {
			t.Errorf("%s: %s %s %s", c.name, repo, tag, Registry(c.name))
		}
	}
}

func TestDemux(t *testing.T) {
	var out bytes.Buffer
	in := "\x01\x00\x00\x00\x00\x00\x00\x02ab\x02\x00\x00\x00\x00\x00\x00\x01c"
	if err := demux(bytes.NewBufferString(in), &out); err != nil || out.String() != "abc" {
		t.Errorf("%q %v", out.String(), err)
	}
	if err := demux(bytes.NewBufferString(in[:9]), &out); err == nil {
		t.Error("a cut stream isn't an error")
	}
}
