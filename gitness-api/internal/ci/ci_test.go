package ci

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

type fake map[string]string

func (f fake) File(_ context.Context, at Place, name string) (string, bool, error) {
	v, ok := f[at.Project+":"+name]
	return v, ok, nil
}
func (f fake) List(_ context.Context, at Place) ([]string, error) {
	var out []string
	for k := range f {
		if p, ok := strings.CutPrefix(k, at.Project+":"); ok {
			out = append(out, p)
		}
	}
	return out, nil
}
func (f fake) Resolve(_ context.Context, project, ref string) (Place, error) {
	if project == "group/lib" {
		return Place{project, "sha-" + ref}, nil
	}
	return Place{}, nil
}
func (f fake) Remote(context.Context, string) (string, error) { return "", nil }
func (f fake) Component(_ context.Context, a string) (Place, string, error) {
	return Place{"group/lib", "abc"}, "lint", nil
}

func load(t *testing.T, content string, f fake, vars map[string]string) (*Config, error) {
	t.Helper()
	return Load(context.Background(), Request{Content: content, Source: f, Rules: &Rules{Place: Place{"me/app", "s"}, Branch: true, Ref: "main", Source: "push", Project: "me/app", Vars: vars, Src: f}})
}

// Every complete template of GitLab must be read without an error.
func TestTemplates(t *testing.T) {
	for _, name := range TemplateNames() {
		content, _ := Template(name)
		if strings.Contains(content, "spec:") {
			continue // its inputs have to be given
		}
		if _, err := load(t, content, fake{}, nil); err != nil && !OnlyNoVisibleJobs(err) && !strings.Contains(err.Error(), "chosen stage") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestExpressions(t *testing.T) {
	vars := map[string]string{"A": "main", "E": "", "RE": "/^ma/", "N": "null", "T": "true"}
	for e, want := range map[string]bool{
		`$A == "main"`: true, `$A != 'main'`: false, `$E`: false, `$MISSING`: false, `$MISSING == null`: true, `$E == null`: false, `$E == ""`: true,
		`$A =~ /^MA/i`: true, `$A =~ $RE`: true, `$A !~ /x/`: true, `$A && $E`: false, `$E || $A`: false, `$MISSING || $A`: true, `$E && $A`: true, `!$A`: false, `!$E`: true, `!($A == "x") && $A`: true,
		`$A == "x" || $A == "main" && $T == true`: true, `($A == "x" || $A == "main") && $E == "z"`: false, `$A =~ /^(a|main)$/`: true, `$A == `: false, `"a" == "a"`: true, `$MISSING =~ /a/`: false, `$MISSING !~ /a/`: true,
	} {
		if got := Truthful(e, vars); got != want {
			t.Errorf("%s = %v", e, got)
		}
	}
}

func TestGlob(t *testing.T) {
	for _, c := range []struct {
		glob, path string
		want       bool
	}{{"*.go", "a.go", true}, {"*.go", "a/b.go", false}, {"**/*.go", "a/b/c.go", true}, {"**/*.go", "c.go", true}, {"src/**/*", "src/a/b", true}, {"src/**/*", "src/.x", true}, {"*.{js,ts}", "a.ts", true}, {"*.{js,ts}", "a.go", false},
		{"[ab].c", "b.c", true}, {"[!ab].c", "b.c", false}, {"Dockerfile", "x/Dockerfile", false}, {"a?c", "abc", true}, {"dir/**", "dir/a", true}, {"dir/**", "dir/a/b", false}} {
		if Glob(c.glob, c.path) != c.want {
			t.Errorf("%s on %s", c.glob, c.path)
		}
	}
}

func TestDuration(t *testing.T) {
	for s, want := range map[string]float64{"1h 30m": 5400, "3 mins 4 sec": 184, "90": 90, "1 week": 604800, "2h20min": 8400, "1 day and 2 hours": 93600, "1:30:00": 5400} {
		if d, ok := ParseDuration(s); !ok || d.Seconds() != want {
			t.Errorf("%s = %v %v", s, d, ok)
		}
	}
	if _, ok := ParseDuration("soon"); ok {
		t.Error("soon")
	}
}

const full = `
include:
  - local: /ci/*.yml
  - project: group/lib
    file: [/shared.yml]
  - component: example.com/group/lib/lint@1.0
    inputs: {stage: check, args: [--fast, "-v"]}
stages: [build, check, test, deploy]
default:
  image: alpine
  tags: [docker]
  retry: 1
variables:
  GLOBAL: one
  DOCUMENTED: {value: x, description: "a choice", options: [x, y]}
.base: &base
  before_script: [echo base]
  variables: {FROM_BASE: "1", BOTH: base}
.scripts:
  setup: [echo a, [echo b]]
build:
  extends: [.base, .from_lib]
  stage: build
  variables: {BOTH: job}
  script:
    - !reference [.scripts, setup]
    - make
  artifacts: {paths: [out], expire_in: 1 week, reports: {junit: r.xml}}
test:
  <<: *base
  needs: [build]
  parallel:
    matrix:
      - OS: [linux, mac]
        ARCH: amd64
  script: test $OS
  inherit: {default: [image], variables: [GLOBAL]}
report:
  needs:
    - job: test
      parallel: {matrix: [{OS: linux, ARCH: amd64}]}
      artifacts: false
  script: report
split: {script: x, parallel: 2, dependencies: []}
pages: {script: site, stage: deploy, when: manual, needs: [split]}
down: {stage: deploy, trigger: {project: a/b, strategy: depend}}
`

func TestLoad(t *testing.T) {
	c, err := load(t, full, fake{"me/app:ci/one.yml": "one: {script: from one, stage: build}\nvariables: {GLOBAL: zero, ONE: '1'}", "me/app:ci/deep/no.yml": "no: {script: x}",
		"group/lib:shared.yml": "include: more.yml\n.from_lib: {interruptible: true}", "group/lib:more.yml": "more: {script: [yes]}",
		"group/lib:templates/lint.yml": "spec:\n  inputs:\n    stage: {default: test}\n    args: {type: array}\n    n: {type: number, default: 3}\n---\n\"lint-$[[ inputs.stage | truncate(0,3) ]]\":\n  stage: $[[ inputs.stage ]]\n  script:\n    - run\n    - $[[ inputs.args ]]\n    - n=$[[ inputs.n ]]\n"}, nil)
	if err != nil {
		if !strings.Contains(err.Error(), "script") { // "more" has a boolean: yes
			t.Fatal(err)
		}
	} else {
		t.Fatal("a boolean isn't a script")
	}
	c, err = load(t, full, fake{"me/app:ci/one.yml": "one: {script: from one, stage: build}\nvariables: {GLOBAL: zero, ONE: '1'}",
		"group/lib:shared.yml": "include: more.yml\n.from_lib: {interruptible: true}", "group/lib:more.yml": "more: {script: ['yes']}",
		"group/lib:templates/lint.yml": "spec:\n  inputs:\n    stage: {default: test}\n    args: {type: array}\n    n: {type: number, default: 3}\n---\n\"lint-$[[ inputs.stage | truncate(0,3) ]]\":\n  stage: $[[ inputs.stage ]]\n  script:\n    - run\n    - $[[ inputs.args ]]\n    - n=$[[ inputs.n ]]\n"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	jobs := map[string]*Job{}
	for _, j := range c.Jobs {
		names = append(names, j.Name)
		jobs[j.Name] = j
	}
	if want := []string{"one", "more", "lint-che", "build", "test: [linux, amd64]", "test: [mac, amd64]", "report", "split 1/2", "split 2/2", "pages", "down"}; !slices.Equal(names, want) {
		t.Errorf("jobs %q", names)
	}
	js := func(v any) string { raw, _ := json.Marshal(v); return string(raw) }
	for _, x := range []struct{ what, got, want string }{
		{"stages", js(c.Stages), `[".pre","build","check","test","deploy",".post"]`},
		{"globals", js(c.Variables), `[{"key":"GLOBAL","value":"one"},{"key":"ONE","value":"1"},{"key":"DOCUMENTED","value":"x"}]`},
		{"build script", js(jobs["build"].Options.Get("script")), `["echo a","echo b","make"]`},
		{"build variables", js(jobs["build"].Variables), `[{"key":"FROM_BASE","value":"1"},{"key":"BOTH","value":"job"}]`},
		{"build image", js(jobs["build"].Options.Get("image")), `{"name":"alpine"}`},
		{"build artifacts", js(jobs["build"].Options.Get("artifacts")), `{"paths":["out"],"expire_in":"1 week","reports":{"junit":["r.xml"]}}`},
		{"build retry", js(jobs["build"].Options.Get("retry")), `{"max":1}`},
		{"lint script", js(jobs["lint-che"].Options.Get("script")), `["run","--fast","-v","n=3"]`},
		{"test needs", js(jobs["test: [mac, amd64]"].Needs), `[{"name":"build","artifacts":true,"optional":false}]`},
		{"test tags", js(jobs["test: [mac, amd64]"].Tags), `null`},
		{"test inherit", js(jobs["test: [mac, amd64]"].Inherit), `["GLOBAL"]`},
		{"test variables", js(jobs["test: [mac, amd64]"].Variables), `[{"key":"FROM_BASE","value":"1"},{"key":"BOTH","value":"base"},{"key":"OS","value":"mac"},{"key":"ARCH","value":"amd64"}]`},
		{"report needs", js(jobs["report"].Needs), `[{"name":"test: [linux, amd64]","artifacts":false,"optional":false}]`},
		{"pages needs", js(jobs["pages"].Needs), `[{"name":"split 1/2","artifacts":true,"optional":false},{"name":"split 2/2","artifacts":true,"optional":false}]`},
		{"pages artifacts", js(jobs["pages"].Options.Get("artifacts")), `{"paths":["public"]}`},
		{"pages ignored", js(jobs["pages"].AllowFailure), `true`},
		{"trigger", js(jobs["down"].Options), `{"trigger":{"project":"a/b","strategy":"depend"}}`},
	} {
		if x.got != x.want {
			t.Errorf("%s: %s", x.what, x.got)
		}
	}
	if jobs["build"].Interruptible == nil || !*jobs["build"].Interruptible {
		t.Error("interruptible of a nested include")
	}
}

func TestErrors(t *testing.T) {
	for content, want := range map[string]string{
		"a: {script: x, stage: nope}":                              "a job: chosen stage nope does not exist; available stages are .pre, build, test, deploy, .post",
		"a: {script: x, needs: [b]}":                               "a job: undefined need: b",
		"a: {script: x, stage: build, needs: [b]}\nb: {script: x}": "a job: need b is not defined in current or prior stages",
		"a: {script: x, needs: [b]}\nb: {script: x, needs: [a]}":   "The pipeline has circular dependencies",
		"a: {script: x, foo: 1}":                                   "jobs:a config contains unknown keys: foo",
		"a: {image: x}":                                            "jobs a config should implement the script:, run:, or trigger: keyword",
		".a: {script: x}":                                          "jobs config should contain at least one visible job",
		"a: {extends: b, script: x}":                               "a: unknown keys in `extends` (b)",
		"a: {extends: a, script: x}":                               "a: circular dependency detected in `extends`",
		"a: {script: x, rules: [{if: '$A =='}]}":                   "jobs:a:rules:rule if invalid expression syntax",
		"include: nope.yml\na: {script: x}":                        "Local file `nope.yml` does not exist!",
		"include: {project: x/y, file: a.yml}\na: {script: x}":     "Project `x/y` not found or access denied!",
		"a: [":                           "Invalid configuration format",
		"a: {script: !reference [b, c]}": `!reference ["b", "c"] could not be found`,
		"a: {script: x, environment: {name: p, on_stop: b}}":             "a job: on_stop job b is not defined",
		"spec: {inputs: {v: {}}}\n---\na: {script: 'x $[[ inputs.v ]]'}": "`v` input: required value has not been provided",
		"a: {script: x, rules: [{when: always}], only: [main]}":          "key may not be used with `rules`: only",
	} {
		if _, err := load(t, content, fake{}, nil); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", content, err)
		}
	}
}

func TestRules(t *testing.T) {
	c, err := load(t, "a:\n  script: x\n  rules:\n    - if: $X == '1'\n      when: manual\n      allow_failure: true\n    - changes: [src/**/*]\n      variables: {V: changed}\n    - exists: [go.mod]\n      when: delayed\n      start_in: 5 minutes\n", fake{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	decide := func(x string, changed []string, f fake) Decision {
		r := &Rules{Place: Place{"p", "s"}, Src: f, Changed: func(context.Context, string) ([]string, bool, error) { return changed, true, nil }}
		d, err := r.Decide(context.Background(), c.Jobs[0].Rules, "on_success", map[string]string{"X": x})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	if d := decide("1", nil, nil); d.When != "manual" || d.AllowFailure == nil || !*d.AllowFailure {
		t.Error("if", d)
	}
	if d := decide("", []string{"src/a.go"}, nil); d.When != "on_success" || len(d.Variables) != 1 {
		t.Error("changes", d)
	}
	if d := decide("", []string{"doc"}, fake{"p:go.mod": ""}); d.When != "delayed" || d.StartIn.Minutes() != 5 {
		t.Error("exists", d)
	}
	if d := decide("", []string{"doc"}, fake{}); d.Run {
		t.Error("none", d)
	}
	for ref, want := range map[string]bool{"branches": true, "tags": false, "main": true, "/^ma/": true, "pushes": true, "web": false, "main@p": true, "main@q": false} {
		r := &Rules{Branch: true, Ref: "main", Source: "push", Project: "p"}
		if ok, _ := r.Policy(context.Background(), NewMap("refs", []any{ref}), nil, nil); ok != want {
			t.Errorf("only %s", ref)
		}
	}
}
