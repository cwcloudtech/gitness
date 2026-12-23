package executor

import (
	"encoding/json"
	"testing"

	"gitness-runner/internal/config"
	"gitness-runner/internal/vars"
)

func TestMerge(t *testing.T) {
	base := map[string]any{"containers": []map[string]any{{"name": "build", "image": "a"}, {"name": "helper"}}, "nodeSelector": map[string]string{"a": "1"}, "Binds": []string{"x"}}
	var extra map[string]any
	_ = json.Unmarshal([]byte(`{"containers": [{"name": "build", "tty": true}, {"name": "more"}], "nodeSelector": {"b": "2"}, "Binds": ["y"], "hostPID": true}`), &extra)
	got, _ := json.Marshal(merge(base, extra))
	want := `{"Binds":["x","y"],"containers":[{"image":"a","name":"build","tty":true},{"name":"helper"},{"name":"more"}],"hostPID":true,"nodeSelector":{"a":"1","b":"2"}}`
	if string(got) != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestAllowed(t *testing.T) {
	for image, want := range map[string]bool{"alpine:3.22": true, "registry.example.com/team/app:1": true, "registry.example.com/other/app:1": false, "ruby:3": true, "evil/ruby:3": false} {
		if err := allowed("image", image, "alpine:3.22", []string{"registry.example.com/team/**", "ruby:*"}); (err == nil) != want {
			t.Errorf("%s: %v", image, err)
		}
	}
}

func TestOverwrites(t *testing.T) {
	k := &kubeExec{job: &Job{Vars: vars.Set{List: []vars.Variable{{Key: "KUBERNETES_CPU_LIMIT", Value: "1500m"}, {Key: "KUBERNETES_MEMORY_LIMIT", Value: "2Gi"}}}}}
	k.conf.Kube.Resources = map[string]config.Resource{"CPU_LIMIT": {Value: "1", Max: "2"}, "MEMORY_LIMIT": {Value: "1Gi", Max: "2048Mi"}, "SERVICE_CPU_REQUEST": {Value: "100m"}}
	got, err := k.resources("")
	if b, _ := json.Marshal(got); err != nil || string(b) != `{"limits":{"cpu":"1500m","memory":"2Gi"},"requests":{}}` {
		t.Errorf("%s %v", b, err)
	}
	if got, err = k.resources("SERVICE_"); err != nil || got["requests"].(map[string]string)["cpu"] != "100m" {
		t.Errorf("%v %v", got, err)
	}
	k.conf.Kube.Resources["CPU_LIMIT"] = config.Resource{Value: "1", Max: "1.2"}
	if _, err := k.resources(""); err == nil {
		t.Error("a job has more than the limit")
	}
	for _, c := range []struct {
		asked, pattern, want string
	}{{"", "", "standard"}, {"team-a", "team-.*", "team-a"}, {"x-team-a", "team-.*", ""}, {"team-a", "", ""}} {
		got, err := overwrite(vars.Set{List: []vars.Variable{{Key: "N", Value: c.asked}}}, "N", "standard", c.pattern)
		if got != c.want || (err == nil) != (c.want != "") {
			t.Errorf("%+v: %q %v", c, got, err)
		}
	}
}
