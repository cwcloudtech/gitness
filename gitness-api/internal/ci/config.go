package ci

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
)

// Variable of the configuration.
type Variable struct {
	Key         string   `json:"key"`
	Value       string   `json:"value"`
	Raw         bool     `json:"raw,omitempty"`
	Description string   `json:"-"`
	Options     []string `json:"-"`
	Prefilled   bool     `json:"-"`
}

// Need is a job another one waits for.
type Need struct {
	Name      string `json:"name"`
	Artifacts bool   `json:"artifacts"`
	Optional  bool   `json:"optional"`
	parallel  any
}

// Job of the configuration, once everything was merged and normalized.
type Job struct {
	Name     string
	Stage    string
	StageIdx int
	// Bridge starts another pipeline.
	Bridge       bool
	When         string
	AllowFailure bool
	Rules        []*Map
	HasRules     bool
	Only, Except *Map
	Variables    []Variable
	// Inherit is false, true or the names of the global variables.
	Inherit       any
	Needs         []Need
	HasNeeds      bool
	Tags          []string
	Environment   string
	Coverage      string
	Interruptible *bool
	ResourceGroup string
	IDTokens      *Map
	Cache         []any
	Options       *Map
}

// Config is a whole configuration.
type Config struct {
	Stages    []string
	Variables []Variable
	Jobs      []*Job
	Workflow  struct {
		Rules      []*Map
		HasRules   bool
		Name       string
		AutoCancel *Map
	}
	Warnings []string
	Included []Included
	// Spec is the header: the inputs of the pipeline.
	Spec *Map
	// Merged is the whole configuration, includes and extends done.
	Merged *Map
}

// Request is a configuration to read.
type Request struct {
	Content string
	Inputs  *Map
	Rules   *Rules
	Source  Source
	// Secrets are hidden in the messages.
	Secrets []string
}

const (
	maxNeeds    = 50
	maxParallel = 200
	maxExtends  = 10
)

var (
	defaultKeys    = []string{"after_script", "artifacts", "before_script", "cache", "hooks", "id_tokens", "image", "interruptible", "retry", "services", "tags", "timeout"}
	rootKeys       = []string{"default", "include", "before_script", "image", "services", "after_script", "variables", "stages", "cache", "workflow"}
	commonKeys     = []string{"extends", "stage", "only", "except", "rules", "variables", "inherit", "allow_failure", "when", "needs", "resource_group", "environment", "interruptible", "description"}
	jobKeys        = append([]string{"tags", "script", "image", "services", "start_in", "artifacts", "cache", "dependencies", "before_script", "after_script", "hooks", "coverage", "retry", "parallel", "timeout", "inputs", "release", "id_tokens", "publish", "pages", "manual_confirmation", "run"}, commonKeys...)
	bridgeKeys     = append([]string{"trigger", "parallel"}, commonKeys...)
	ruleKeys       = []string{"if", "changes", "exists", "when", "start_in", "allow_failure", "variables", "needs", "interruptible"}
	noVisibleJobs  = "jobs config should contain at least one visible job"
	reportKeys     = []string{"junit", "codequality", "sast", "secret_detection", "dependency_scanning", "container_scanning", "cluster_image_scanning", "dast", "performance", "browser_performance", "load_performance", "license_scanning", "metrics", "lsif", "dotenv", "terraform", "accessibility", "coverage_fuzzing", "api_fuzzing", "cyclonedx", "annotations", "repository_xray", "sarif", "requirements", "requirements_v2", "coverage_report"}
	whens          = []string{"on_success", "on_failure", "always", "manual", "delayed"}
	artifactKeys   = []string{"name", "untracked", "paths", "reports", "when", "expire_in", "expose_as", "exclude", "public", "access"}
	cacheKeys      = []string{"key", "untracked", "paths", "when", "policy", "unprotect", "fallback_keys"}
	environKeys    = []string{"name", "url", "action", "on_stop", "auto_stop_in", "kubernetes", "deployment_tier"}
	imageKeys      = []string{"docker", "kubernetes", "name", "entrypoint", "ports", "pull_policy"}
	serviceKeys    = append([]string{"command", "alias", "variables"}, imageKeys...)
	releaseKeys    = []string{"tag_name", "tag_message", "name", "description", "ref", "released_at", "milestones", "assets"}
	triggerKeys    = []string{"project", "branch", "strategy", "forward", "inputs", "include"}
	workflowKeys   = []string{"rules", "name", "auto_cancel"}
	workflowRule   = append([]string{"auto_cancel"}, ruleKeys...)
	artifactsWhens = []string{"on_success", "on_failure", "always"}
)

// OnlyNoVisibleJobs tells an empty configuration from a wrong one.
func OnlyNoVisibleJobs(err error) bool {
	var c configError
	return errors.As(err, &c) && len(c.list) == 1 && strings.HasSuffix(c.list[0], noVisibleJobs)
}

// Errors are the messages for the author of the configuration, nil for another failure.
func Errors(err error) []string {
	var c configError
	if errors.As(err, &c) {
		return c.list
	}
	return nil
}

// Load reads a configuration.
func Load(ctx context.Context, r Request) (*Config, error) {
	if strings.TrimSpace(r.Content) == "" {
		return nil, failf("Please provide content of .gitlab-ci.yml")
	}
	in := &includer{ctx: ctx, src: r.Source, rules: r.Rules, secrets: r.Secrets}
	m, spec, err := in.load(r.Content, r.Inputs, nil)
	if err != nil {
		return nil, err
	}
	if m, err = in.expand(m, r.Rules.Place, 0); err != nil {
		return nil, err
	}
	if m, err = extendAll(m); err != nil {
		return nil, err
	}
	ref := &references{root: m}
	v, err := ref.walk(m, nil)
	if err != nil {
		return nil, err
	}
	c := &checker{}
	out := c.root(v.(*Map))
	if len(c.errs) > 0 {
		return nil, configError{c.errs}
	}
	out.Included, out.Spec, out.Warnings = in.Included, spec, c.warnings
	return out, nil
}

// extendAll does extends: the parents first, then the job.
func extendAll(root *Map) (*Map, error) {
	done := map[string]*Map{}
	var extend func(name string, chain []string) (*Map, error)
	extend = func(name string, chain []string) (*Map, error) {
		job := root.Get(name).(*Map)
		if x, ok := done[name]; ok {
			return x, nil
		}
		if !job.Has("extends") {
			return job, nil
		}
		if slices.Contains(chain, name) {
			return nil, failf("%s: circular dependency detected in `extends`", name)
		}
		if len(chain) > maxExtends {
			return nil, failf("%s: nesting too deep in `extends`", name)
		}
		var parents []string
		switch x := job.Get("extends").(type) {
		case string:
			parents = []string{x}
		case []any:
			for _, p := range x {
				parents = append(parents, text(p))
			}
		default:
			return nil, failf("%s: invalid base hashes in `extends`", name)
		}
		merged := NewMap()
		var unknown []string
		for _, p := range parents {
			if !root.Has(p) {
				unknown = append(unknown, p)
			}
		}
		if len(unknown) > 0 {
			return nil, failf("%s: unknown keys in `extends` (%s)", name, strings.Join(unknown, ", "))
		}
		for _, p := range parents {
			if _, ok := root.Get(p).(*Map); !ok {
				return nil, failf("%s: invalid base hashes in `extends`", name)
			}
			base, err := extend(p, append(chain[:len(chain):len(chain)], name))
			if err != nil {
				return nil, err
			}
			merged = deepMerge(merged, base)
		}
		merged = deepMerge(merged, job)
		done[name] = merged
		return merged, nil
	}
	out := NewMap()
	for _, k := range root.Keys {
		if _, ok := root.Get(k).(*Map); !ok {
			out.Set(k, root.Get(k))
			continue
		}
		x, err := extend(k, nil)
		if err != nil {
			return nil, err
		}
		out.Set(k, x)
	}
	return out, nil
}

type references struct {
	root *Map
	seen int
}

func (r *references) walk(v any, chain []string) (any, error) {
	switch x := v.(type) {
	case reference:
		if r.seen++; r.seen > maxNodes {
			return nil, failf("The parsed YAML is too big")
		}
		name := `!reference ["` + strings.Join(x, `", "`) + `"]`
		if len(x) == 0 {
			return nil, failf("!reference [] is not valid")
		}
		if slices.Contains(chain, name) {
			return nil, failf("%s is part of a circular chain", name)
		}
		var at any = r.root
		for _, k := range x {
			m, ok := at.(*Map)
			if !ok || m.Get(k) == nil {
				return nil, failf("%s could not be found", name)
			}
			at = m.Get(k)
		}
		return r.walk(at, append(chain[:len(chain):len(chain)], name))
	case []any:
		out := make([]any, len(x))
		for i, c := range x {
			n, err := r.walk(c, chain)
			if err != nil {
				return nil, err
			}
			out[i] = n
		}
		return out, nil
	case *Map:
		out := NewMap()
		for _, k := range x.Keys {
			n, err := r.walk(x.m[k], chain)
			if err != nil {
				return nil, err
			}
			out.Set(k, n)
		}
		return out, nil
	}
	return v, nil
}

type checker struct {
	errs, warnings []string
	defaults       *Map
	workflowRules  bool
}

func (c *checker) fail(format string, args ...any) {
	if len(c.errs) < 50 {
		c.errs = append(c.errs, fmt.Sprintf(format, args...))
	}
}

func (c *checker) keys(at string, m *Map, allowed []string) {
	var unknown []string
	for _, k := range m.Keys {
		if !slices.Contains(allowed, k) {
			unknown = append(unknown, k)
		}
	}
	if len(unknown) > 0 {
		c.fail("%s config contains unknown keys: %s", at, strings.Join(unknown, ", "))
	}
}

func isJob(v any) (job, bridge bool) {
	m, ok := v.(*Map)
	if !ok || m == nil {
		return false, false
	}
	if m.Has("script") || m.Has("run") {
		return true, false
	}
	return m.Has("trigger") || m.Has("needs"), true
}

func (c *checker) root(m *Map) *Config {
	out := &Config{Merged: m}
	c.defaults = NewMap()
	if m.Has("default") {
		d, ok := m.Get("default").(*Map)
		if !ok && m.Get("default") != nil {
			c.fail("default config should be a hash")
		}
		if d != nil {
			c.keys("default", d, defaultKeys)
			c.defaults = d.Clone()
		}
	}
	for _, k := range []string{"before_script", "image", "services", "after_script", "cache"} {
		if !m.Has(k) {
			continue
		}
		if c.defaults.Has(k) {
			c.fail("%s config should not be defined both at the root and in default", k)
		}
		c.defaults.Set(k, m.Get(k))
	}
	if m.Has("variables") {
		if v, ok := m.Get("variables").(*Map); ok {
			out.Variables = c.variables("variables", v, true)
		} else if m.Get("variables") != nil {
			c.fail("variables config should be a hash")
		}
	}
	out.Stages = []string{"build", "test", "deploy"}
	if m.Get("stages") != nil {
		out.Stages = c.strings("stages", m.Get("stages"))
		if len(out.Stages) == 0 {
			c.fail("stages config should be an array of strings")
		}
	}
	out.Stages = append(append([]string{".pre"}, slices.DeleteFunc(slices.Clone(out.Stages), func(s string) bool { return s == ".pre" || s == ".post" })...), ".post")
	if w, ok := m.Get("workflow").(*Map); ok {
		c.keys("workflow", w, workflowKeys)
		out.Workflow.Name = strings.TrimSpace(text(w.Get("name")))
		out.Workflow.AutoCancel, _ = w.Get("auto_cancel").(*Map)
		if out.Workflow.HasRules = w.Has("rules"); out.Workflow.HasRules {
			out.Workflow.Rules = c.rules("workflow:rules", w.Get("rules"), []string{"always", "never"}, workflowRule)
		}
	} else if m.Get("workflow") != nil {
		c.fail("workflow config should be a hash")
	}
	c.workflowRules = out.Workflow.HasRules

	visible := false
	type raw struct {
		job      *Job
		parallel any
	}
	var list []raw
	for _, name := range m.Keys {
		v := m.Get(name)
		if slices.Contains(rootKeys, name) {
			if ok, _ := isJob(v); !ok || name == "default" || name == "variables" || name == "workflow" {
				continue
			}
		}
		if strings.HasPrefix(name, ".") {
			continue
		}
		ok, bridge := isJob(v)
		if !ok {
			c.fail("jobs %s config should implement the script:, run:, or trigger: keyword", name)
			continue
		}
		visible = true
		j, p := c.job(name, v.(*Map), bridge)
		list = append(list, raw{j, p})
	}
	if !visible {
		c.errs = append(c.errs, noVisibleJobs)
	}
	if len(c.errs) > 0 {
		return out
	}
	// parallel: the copies of a job, by its name.
	copies := map[string][]copyOf{}
	for _, r := range list {
		if r.parallel != nil {
			copies[r.job.Name] = c.copies(r.job.Name, r.parallel)
		}
	}
	if len(c.errs) > 0 {
		return out
	}
	for _, r := range list {
		all, has := copies[r.job.Name]
		if !has {
			c.normalize(r.job, copies)
			out.Jobs = append(out.Jobs, r.job)
			continue
		}
		for i, x := range all {
			j := *r.job
			j.Name, j.Options = x.name, r.job.Options.Clone()
			j.Options.Set("instance", int64(i+1))
			j.Options.Set("parallel", NewMap("total", int64(len(all))))
			j.Variables = overlay(r.job.Variables, x.vars)
			c.normalize(&j, copies)
			out.Jobs = append(out.Jobs, &j)
		}
	}
	c.logic(out)
	return out
}

type copyOf struct {
	name string
	vars []Variable
}

func overlay(base, over []Variable) []Variable {
	out := slices.Clone(base)
	for _, v := range over {
		if i := slices.IndexFunc(out, func(x Variable) bool { return x.Key == v.Key }); i >= 0 {
			out[i] = v
		} else {
			out = append(out, v)
		}
	}
	return out
}

func (c *checker) copies(name string, v any) []copyOf {
	at := "jobs:" + name + ":parallel"
	var out []copyOf
	switch x := v.(type) {
	case int64:
		if x < 1 || x > maxParallel {
			c.fail("%s config must be between 1 and %d", at, maxParallel)
			return nil
		}
		for i := range x {
			out = append(out, copyOf{name: fmt.Sprintf("%s %d/%d", name, i+1, x)})
		}
	case *Map:
		c.keys(at, x, []string{"matrix"})
		list, ok := x.Get("matrix").([]any)
		if !ok {
			c.fail("%s:matrix config should be an array of hashes", at)
			return nil
		}
		for _, e := range list {
			m, ok := e.(*Map)
			if !ok || m.Len() == 0 {
				c.fail("%s:matrix config should be an array of hashes", at)
				return nil
			}
			type partial struct {
				vars   []Variable
				labels []string
			}
			rows := []partial{{}}
			for _, k := range m.Keys {
				var next []partial
				for _, r := range rows {
					for _, val := range asList(m.Get(k)) {
						value, label := text(val), text(val)
						if a, ok := val.(*Map); ok {
							value, label = text(a.Get("value")), text(a.Get("alias"))
							if label == "" {
								label = value
							}
						}
						next = append(next, partial{append(r.vars[:len(r.vars):len(r.vars)], Variable{Key: k, Value: value}), append(r.labels[:len(r.labels):len(r.labels)], label)})
					}
				}
				if rows = next; len(rows) > maxParallel {
					break
				}
			}
			for _, r := range rows {
				out = append(out, copyOf{fmt.Sprintf("%s: [%s]", name, strings.Join(r.labels, ", ")), r.vars})
			}
			if len(out) > maxParallel {
				c.fail("%s:matrix config generates too many jobs (maximum is %d)", at, maxParallel)
				return nil
			}
		}
	default:
		c.fail("%s should be an integer or a hash", at)
	}
	return out
}

// normalize replaces the names of the parallel jobs in needs and dependencies.
func (c *checker) normalize(j *Job, copies map[string][]copyOf) {
	matrix := func(s string) string {
		return blockRe.ReplaceAllStringFunc(s, func(b string) string {
			key, ok := strings.CutPrefix(strings.TrimSpace(b[3:len(b)-2]), "matrix.")
			if !ok {
				return b
			}
			for _, v := range j.Variables {
				if v.Key == key {
					return v.Value
				}
			}
			c.fail("%s job: '%s' does not exist in matrix configuration", j.Name, key)
			return b
		})
	}
	expand := func(list []Need) []Need {
		var out []Need
		for _, n := range list {
			n.Name = matrix(n.Name)
			all, ok := copies[n.Name]
			if !ok {
				out = append(out, n)
				continue
			}
			if m, ok := n.parallel.(*Map); ok {
				var walk func(v any) any
				walk = func(v any) any {
					switch x := v.(type) {
					case string:
						return matrix(x)
					case []any:
						l := make([]any, len(x))
						for i := range x {
							l[i] = walk(x[i])
						}
						return l
					case *Map:
						o := NewMap()
						for _, k := range x.Keys {
							o.Set(k, walk(x.Get(k)))
						}
						return o
					}
					return v
				}
				wanted := c.copies(n.Name, walk(m))
				// An alias changes the name of the job, not its variables.
				for i, w := range wanted {
					for _, x := range all {
						if slices.EqualFunc(sorted(x.vars), sorted(w.vars), func(a, b Variable) bool { return a.Key == b.Key && a.Value == b.Value }) {
							wanted[i].name = x.name
						}
					}
				}
				all = wanted
			}
			for _, x := range all {
				out = append(out, Need{Name: x.name, Artifacts: n.Artifacts, Optional: n.Optional})
			}
		}
		if len(out) > maxNeeds {
			c.fail("%s: one job can only need %d others, but you have listed %d. See needs keyword documentation for more details", j.Name, maxNeeds, len(out))
		}
		return out
	}
	j.Needs = expand(j.Needs)
	for i, r := range j.Rules {
		if r.Has("needs") {
			list, _, _, _ := readNeeds(r.Get("needs"))
			l := []any{}
			for _, n := range expand(list) {
				l = append(l, NewMap("job", n.Name, "artifacts", n.Artifacts, "optional", n.Optional))
			}
			j.Rules = slices.Clone(j.Rules)
			j.Rules[i] = r.Clone()
			j.Rules[i].Set("needs", l)
		}
	}
	if deps, ok := j.Options.Get("dependencies").([]any); ok {
		out := []any{}
		for _, d := range deps {
			if all, ok := copies[text(d)]; ok {
				for _, x := range all {
					out = append(out, x.name)
				}
			} else {
				out = append(out, d)
			}
		}
		j.Options.Set("dependencies", out)
	}
}

func sorted(l []Variable) []Variable {
	l = slices.Clone(l)
	sort.Slice(l, func(i, j int) bool { return l[i].Key < l[j].Key })
	return l
}

func (c *checker) job(name string, m *Map, bridge bool) (*Job, any) {
	at := "jobs:" + name
	j := &Job{Name: name, Bridge: bridge, Options: NewMap(), Inherit: true}
	if bridge {
		c.keys(at, m, bridgeKeys)
	} else {
		c.keys(at, m, jobKeys)
	}
	if len(name) > 255 {
		c.fail("%s name is too long (maximum is 255 characters)", at)
	}
	if m.Has("trigger") && (m.Has("script") || m.Has("run")) {
		c.fail("%s config these keys cannot be used together: script, trigger", at)
	}

	// The default section, unless the job refuses it.
	inherited := func(string) bool { return true }
	if in, ok := m.Get("inherit").(*Map); ok {
		switch x := in.Get("default").(type) {
		case bool:
			inherited = func(string) bool { return x }
		case []any:
			inherited = func(k string) bool { return slices.Contains(x, any(k)) }
		}
		switch x := in.Get("variables").(type) {
		case bool:
			j.Inherit = x
		case []any:
			j.Inherit = c.strings(at+":inherit:variables", x)
		}
	}
	full := m.Clone()
	for _, k := range c.defaults.Keys {
		if (!bridge || k == "interruptible") && !m.Has(k) && inherited(k) {
			full.Set(k, c.defaults.Get(k))
		}
	}
	m = full

	j.Stage = "test"
	if m.Get("stage") != nil {
		s, ok := m.Get("stage").(string)
		if !ok {
			c.fail("%s:stage config should be a string", at)
		}
		j.Stage = s
	}
	if v, ok := m.Get("variables").(*Map); ok {
		j.Variables = c.variables(at+":variables", v, false)
	} else if m.Get("variables") != nil {
		c.fail("%s:variables config should be a hash", at)
	}

	j.HasRules = m.Has("rules")
	if j.HasRules {
		j.Rules = c.rules(at+":rules", m.Get("rules"), append([]string{"never"}, whens...), ruleKeys)
		for _, k := range []string{"only", "except", "start_in"} {
			if m.Get(k) != nil {
				c.fail("%s config key may not be used with `rules`: %s", at, k)
			}
		}
		if n := len(j.Rules); n > 0 && !c.workflowRules {
			if l := j.Rules[n-1]; l.Len() == 1 && l.Has("when") && l.Get("when") != "never" {
				c.warnings = append(c.warnings, at+" may allow multiple pipelines to run for a single action due to `rules:when` clause with no `workflow:rules` - read more: https://docs.gitlab.com/ee/ci/jobs/job_troubleshooting.html#warning-job-may-allow-multiple-pipelines-to-run-for-a-single-action")
			}
		}
	}
	j.Only, j.Except = c.policy(at+":only", m.Get("only")), c.policy(at+":except", m.Get("except"))
	if !j.HasRules && (!c.workflowRules || m.Has("only")) {
		j.Only = deepMerge(NewMap("refs", []any{"branches", "tags"}), first(j.Only))
	}

	j.When = "on_success"
	if m.Get("when") != nil {
		j.When = text(m.Get("when"))
		allowed := whens
		if bridge {
			allowed = whens[:4]
		}
		if !slices.Contains(allowed, j.When) {
			c.fail("%s when should be one of: %s", at, strings.Join(allowed, ", "))
		}
	}
	if j.When == "delayed" && !j.HasRules {
		if d, ok := ParseDuration(text(m.Get("start_in"))); !ok {
			c.fail("%s start in should be a duration", at)
		} else if d > 7*24*time.Hour {
			c.fail("%s start in should not exceed the limit", at)
		}
		j.Options.Set("start_in", m.Get("start_in"))
	} else if m.Get("start_in") != nil && !j.HasRules {
		c.fail("%s start in must be blank", at)
	}
	j.AllowFailure = j.When == "manual"
	switch x := m.Get("allow_failure").(type) {
	case nil:
	case bool:
		j.AllowFailure = x
	case *Map:
		j.AllowFailure = false
		c.keys(at+":allow_failure", x, []string{"exit_codes"})
		j.Options.Set("allow_failure_criteria", NewMap("exit_codes", asList(x.Get("exit_codes"))))
	default:
		c.fail("%s allow failure should be a hash or a boolean value", at)
	}

	if m.Has("needs") {
		jobs, cross, up, errs := readNeeds(m.Get("needs"))
		for _, e := range errs {
			c.fail("%s:needs config %s", at, e)
		}
		j.Needs, j.HasNeeds = jobs, up == nil
		if len(cross) > 0 {
			if len(cross) > 5 {
				c.fail("%s:needs config must be less than or equal to 5", at)
			}
			j.Options.Set("cross_dependencies", cross)
		}
		if up != nil {
			j.Options.Set("bridge_needs", up)
		}
	}
	if bridge && !m.Has("trigger") && j.Options.Get("bridge_needs") == nil {
		c.fail("%s config should contain either a trigger or a needs:pipeline", at)
	}
	if v := m.Get("environment"); v != nil {
		env, ok := v.(*Map)
		if s, str := v.(string); str {
			env, ok = NewMap("name", s, "action", "start"), true
		}
		if !ok {
			c.fail("%s:environment config should be a hash or a string", at)
		} else {
			c.keys(at+":environment", env, environKeys)
			if j.Environment = text(env.Get("name")); j.Environment == "" {
				c.fail("%s:environment name can't be blank", at)
			}
			if a := env.Get("action"); a != nil && !slices.Contains([]string{"start", "stop", "prepare", "verify", "access"}, text(a)) {
				c.fail("%s:environment action should be start, stop, prepare, verify, or access", at)
			}
			j.Options.Set("environment", env)
		}
	}
	if v, ok := m.Get("interruptible").(bool); ok {
		j.Interruptible = &v
	} else if m.Get("interruptible") != nil {
		c.fail("%s:interruptible config should be a boolean value", at)
	}
	if j.ResourceGroup = text(m.Get("resource_group")); j.ResourceGroup != "" {
		j.Options.Set("resource_group_key", j.ResourceGroup)
	}
	if v := text(m.Get("description")); v != "" {
		j.Options.Set("description", v)
	}
	if bridge {
		if m.Has("trigger") {
			c.trigger(at+":trigger", m.Get("trigger"), j.Options)
		}
		return j, m.Get("parallel")
	}
	c.build(at, name, m, j)
	return j, m.Get("parallel")
}

func first(l ...*Map) *Map {
	for _, m := range l {
		if m != nil {
			return m
		}
	}
	return NewMap()
}

func (c *checker) trigger(at string, v any, opts *Map) {
	t, ok := v.(*Map)
	if s, str := v.(string); str {
		t, ok = NewMap("project", s), true
	}
	if !ok {
		c.fail("%s has to be either a string or a hash", at)
		return
	}
	c.keys(at, t, triggerKeys)
	if t.Has("include") == t.Has("project") {
		c.fail("%s config must specify either project or include", at)
	}
	if s := text(t.Get("strategy")); s != "" && s != "depend" && s != "mirror" {
		c.fail("%s strategy should be depend or mirror", at)
	}
	if len(asList(t.Get("include"))) > 3 {
		c.fail("%s:include config is too long (maximum is 3)", at)
	}
	opts.Set("trigger", t)
}

// build reads what only a job which runs has.
func (c *checker) build(at, name string, m *Map, j *Job) {
	o := j.Options
	script := func(k string) {
		if !m.Has(k) {
			return
		}
		if l, ok := commands(m.Get(k), 0); ok {
			o.Set(k, l)
		} else {
			c.fail("%s:%s config should be a string or a nested array of strings up to 10 levels deep", at, k)
		}
	}
	script("before_script")
	script("script")
	if l, _ := o.Get("script").([]any); m.Has("script") && len(l) == 0 {
		c.fail("%s script can't be blank", at)
	}
	if m.Has("run") {
		c.fail("%s run is not supported by this version", at)
	}
	script("after_script")
	if h, ok := m.Get("hooks").(*Map); ok {
		c.keys(at+":hooks", h, []string{"pre_get_sources_script"})
		if l, ok := commands(h.Get("pre_get_sources_script"), 0); ok {
			o.Set("hooks", NewMap("pre_get_sources_script", l))
		}
	}
	if m.Get("image") != nil {
		if v := c.image(at+":image", m.Get("image"), imageKeys); v != nil {
			o.Set("image", v)
		}
	}
	if m.Get("services") != nil {
		l, ok := m.Get("services").([]any)
		if !ok {
			c.fail("%s:services config should be a array", at)
		}
		out := []any{}
		for _, s := range l {
			if v := c.image(at+":services:service", s, serviceKeys); v != nil {
				if x, ok := s.(*Map); ok {
					if x.Has("alias") {
						v.Set("alias", x.Get("alias"))
					}
					if cmd, ok := commands(x.Get("command"), 0); ok && x.Get("command") != nil {
						v.Set("command", cmd)
					}
					if vars, ok := x.Get("variables").(*Map); ok {
						kv := NewMap()
						for _, y := range c.variables(at+":services:service:variables", vars, false) {
							kv.Set(y.Key, y.Value)
						}
						v.Set("variables", kv)
					}
				}
				out = append(out, v)
			}
		}
		o.Set("services", out)
	}
	if v := m.Get("tags"); v != nil {
		j.Tags = c.strings(at+":tags", v)
		if len(j.Tags) > 50 {
			c.fail("%s:tags config must be less than the limit of 50 tags", at)
		}
	}
	if v := m.Get("timeout"); v != nil {
		if d, ok := ParseDuration(text(v)); ok {
			o.Set("job_timeout", int64(d/time.Second))
		} else {
			c.fail("%s timeout should be a duration", at)
		}
	}
	switch x := m.Get("retry").(type) {
	case nil:
	case int64:
		if x < 0 || x > 2 {
			c.fail("%s:retry config must be less than or equal to 2", at)
		}
		o.Set("retry", NewMap("max", x))
	case *Map:
		c.keys(at+":retry", x, []string{"max", "when", "exit_codes"})
		if n, ok := x.Get("max").(int64); x.Has("max") && (!ok || n < 0 || n > 2) {
			c.fail("%s:retry max must be less than or equal to 2", at)
		}
		r := x.Clone()
		for _, k := range []string{"when", "exit_codes"} {
			if x.Get(k) != nil {
				r.Set(k, asList(x.Get(k)))
			} else {
				r.Delete(k)
			}
		}
		o.Set("retry", r)
	default:
		c.fail("%s:retry config has to be either an integer or a hash", at)
	}
	if v := m.Get("coverage"); v != nil {
		if _, err := rubyRegexp(text(v)); err != nil {
			c.fail("%s:coverage config must be a regular expression", at)
		} else {
			s := text(v)
			j.Coverage = strings.TrimSuffix(s[1:], "/")
		}
	}
	if v := m.Get("dependencies"); v != nil {
		l := c.strings(at+" dependencies", v)
		if len(l) > 0 && len(j.Needs) > 0 {
			var missing []string
			for _, d := range l {
				if !slices.ContainsFunc(j.Needs, func(n Need) bool { return n.Name == d }) {
					missing = append(missing, d)
				}
			}
			if len(missing) > 0 {
				c.fail("%s dependencies the %s should be part of needs", at, strings.Join(missing, ", "))
			}
		}
		o.Set("dependencies", v)
	}
	c.artifacts(at, name, m, o)
	j.Cache = c.caches(at+":cache", m.Get("cache"))
	if r, ok := m.Get("release").(*Map); ok {
		c.keys(at+":release", r, releaseKeys)
		for _, k := range []string{"tag_name", "description"} {
			if text(r.Get(k)) == "" {
				c.fail("%s:release %s can't be blank", at, strings.ReplaceAll(k, "_", " "))
			}
		}
		o.Set("release", r)
	} else if m.Get("release") != nil {
		c.fail("%s:release config should be a hash", at)
	}
	if t, ok := m.Get("id_tokens").(*Map); ok {
		for _, k := range t.Keys {
			if x, ok := t.Get(k).(*Map); !ok || x.Get("aud") == nil {
				c.fail("%s:id_tokens:%s config missing required keys: aud", at, k)
			}
		}
		j.IDTokens = t
	}
	for _, k := range []string{"manual_confirmation", "publish", "pages"} {
		if m.Get(k) != nil {
			o.Set(k, m.Get(k))
		}
	}
}

func (c *checker) artifacts(at, name string, m *Map, o *Map) {
	at += ":artifacts"
	a, ok := m.Get("artifacts").(*Map)
	if !ok && m.Get("artifacts") != nil {
		c.fail("%s config should be a hash", at)
		return
	}
	if a != nil {
		c.keys(at, a, artifactKeys)
		a = a.Clone()
		if w := text(a.Get("when")); w != "" && !slices.Contains(artifactsWhens, w) {
			c.fail("%s when should be one of: %s", at, strings.Join(artifactsWhens, ", "))
		}
		if e := text(a.Get("expire_in")); e != "" && e != "never" {
			if _, ok := ParseDuration(e); !ok {
				c.fail("%s expire in should be a duration", at)
			}
		}
		for _, k := range []string{"paths", "exclude"} {
			if a.Get(k) != nil {
				if _, ok := a.Get(k).([]any); !ok {
					c.fail("%s %s should be an array of strings", at, k)
				}
				l := []any{}
				for _, s := range c.strings(at+" "+k, a.Get(k)) {
					l = append(l, s)
				}
				a.Set(k, l)
			}
		}
		if r, ok := a.Get("reports").(*Map); ok {
			c.keys(at+":reports", r, reportKeys)
			out := NewMap()
			for _, k := range r.Keys {
				if k == "coverage_report" {
					out.Set(k, r.Get(k))
				} else if r.Get(k) != nil {
					out.Set(k, asList(r.Get(k)))
				}
			}
			a.Set("reports", out)
		}
		for _, k := range slices.Clone(a.Keys) {
			if a.Get(k) == nil {
				a.Delete(k)
			}
		}
	}
	pages := m.Get("pages")
	if name == "pages" && pages != false || pages != nil && pages != false {
		dir := text(m.Get("publish"))
		if p, ok := pages.(*Map); ok && p.Get("publish") != nil {
			dir = text(p.Get("publish"))
		}
		if dir == "" {
			dir = "public"
		}
		if a == nil {
			a = NewMap()
		}
		l, _ := a.Get("paths").([]any)
		if !slices.Contains(l, any(dir)) {
			a.Set("paths", append(l[:len(l):len(l)], dir))
		}
	}
	if a != nil {
		o.Set("artifacts", a)
	}
}

func (c *checker) caches(at string, v any) []any {
	if v == nil {
		return nil
	}
	list, ok := v.([]any)
	if !ok {
		list = []any{v}
	}
	if len(list) > 4 {
		c.fail("%s config no more than 4 caches can be created", at)
	}
	var out []any
	for _, e := range list {
		m, ok := e.(*Map)
		if !ok {
			c.fail("%s config should be a hash", at)
			continue
		}
		if m.Len() == 0 {
			continue
		}
		c.keys(at, m, cacheKeys)
		x := m.Clone()
		for _, d := range []struct {
			k string
			v any
		}{{"key", "default"}, {"unprotect", false}, {"policy", "pull-push"}, {"when", "on_success"}, {"fallback_keys", []any{}}} {
			if x.Get(d.k) == nil {
				x.Set(d.k, d.v)
			}
		}
		if k, ok := x.Get("key").(*Map); ok {
			c.keys(at+":key", k, []string{"files", "files_commits", "prefix"})
		} else {
			x.Set("key", text(x.Get("key")))
		}
		if w := text(x.Get("when")); !slices.Contains(artifactsWhens, w) {
			c.fail("%s when should be one of: %s", at, strings.Join(artifactsWhens, ", "))
		}
		out = append(out, x)
	}
	return out
}

func (c *checker) image(at string, v any, allowed []string) *Map {
	switch x := v.(type) {
	case string:
		return NewMap("name", x)
	case *Map:
		c.keys(at, x, allowed)
		if text(x.Get("name")) == "" {
			c.fail("%s name can't be blank", at)
		}
		out := NewMap("name", text(x.Get("name")))
		if x.Get("entrypoint") != nil {
			out.Set("entrypoint", asList(x.Get("entrypoint")))
		}
		opts := NewMap()
		for _, k := range []string{"docker", "kubernetes"} {
			if x.Get(k) != nil {
				opts.Set(k, x.Get(k))
			}
		}
		if opts.Len() > 0 {
			out.Set("executor_opts", opts)
		}
		if x.Get("pull_policy") != nil {
			l := asList(x.Get("pull_policy"))
			for _, p := range l {
				if !slices.Contains([]string{"always", "never", "if-not-present"}, text(p)) {
					c.fail("%s:pull_policy config should be one of: always, never, if-not-present", at)
				}
			}
			out.Set("pull_policy", l)
		}
		return out
	}
	c.fail("%s config should be a hash or a string", at)
	return nil
}

func commands(v any, depth int) ([]any, bool) {
	if depth > 10 {
		return nil, false
	}
	switch x := v.(type) {
	case string:
		return []any{x}, true
	case []any:
		out := []any{}
		for _, e := range x {
			l, ok := commands(e, depth+1)
			if !ok {
				return nil, false
			}
			out = append(out, l...)
		}
		return out, true
	}
	return nil, false
}

// strings reads an array of strings, with one level of nesting for the references.
func (c *checker) strings(at string, v any) []string {
	var out []string
	var walk func(v any, depth int)
	walk = func(v any, depth int) {
		switch x := v.(type) {
		case []any:
			for _, e := range x {
				walk(e, depth+1)
			}
		case nil:
		default:
			if isScalar(x) {
				out = append(out, text(x))
			} else {
				c.fail("%s config should be an array of strings", at)
			}
		}
	}
	walk(v, 0)
	return out
}

func (c *checker) variables(at string, m *Map, root bool) []Variable {
	for _, k := range m.Keys {
		v := m.Get(k)
		x, ok := v.(*Map)
		switch {
		case !ok && !isScalar(v) && v != nil, v == nil:
			c.fail("%s:%s config should be a string or a hash", at, k)
		case ok:
			allowed := []string{"value", "expand"}
			if root {
				allowed = append(allowed, "description", "options")
			}
			var extra []string
			for _, y := range x.Keys {
				if !slices.Contains(allowed, y) {
					extra = append(extra, y)
				}
			}
			if len(extra) > 0 {
				c.fail("%s:%s config uses invalid data keys: %s", at, k, strings.Join(extra, ", "))
			}
			if l, ok := x.Get("options").([]any); ok && !slices.ContainsFunc(l, func(o any) bool { return text(o) == text(x.Get("value")) }) {
				c.fail("%s:%s config value must be present in options", at, k)
			}
		}
	}
	return readVariables(m)
}

func readVariables(m *Map) []Variable {
	var out []Variable
	for _, k := range m.Keys {
		v := Variable{Key: k, Value: text(m.Get(k))}
		if x, ok := m.Get(k).(*Map); ok {
			v = Variable{Key: k, Value: text(x.Get("value")), Raw: x.Get("expand") == false, Description: text(x.Get("description")), Prefilled: x.Has("description")}
			for _, o := range asList(x.Get("options")) {
				v.Options = append(v.Options, text(o))
			}
		}
		out = append(out, v)
	}
	return out
}

func (c *checker) policy(at string, v any) *Map {
	switch x := v.(type) {
	case nil:
		return nil
	case string:
		return NewMap("refs", []any{x})
	case []any:
		return NewMap("refs", x)
	case *Map:
		c.keys(at, x, []string{"refs", "kubernetes", "variables", "changes"})
		for _, e := range asList(x.Get("variables")) {
			if !ValidExpression(text(e)) {
				c.fail("%s variables Invalid expression syntax", at)
			}
		}
		return x
	}
	c.fail("%s has to be either an array of conditions or a hash", at)
	return nil
}

func (c *checker) rules(at string, v any, when, keys []string) []*Map {
	if _, ok := v.([]any); !ok {
		c.fail("%s config should be an array", at)
		return nil
	}
	list := flatten(v, nil)
	for _, r := range list {
		at := at + ":rule"
		c.keys(at, r, keys)
		if r.Has("if") && !ValidExpression(text(r.Get("if"))) {
			c.fail("%s if invalid expression syntax", at)
		}
		w := text(r.Get("when"))
		if w != "" && !slices.Contains(when, w) {
			c.fail("%s when unknown value: %s", at, w)
		}
		if w == "delayed" {
			if _, ok := ParseDuration(text(r.Get("start_in"))); !ok {
				c.fail("%s start in should be a duration", at)
			}
		} else if r.Has("start_in") {
			c.fail("%s config contains disallowed keys: start_in", at)
		}
		if _, ok := r.Get("allow_failure").(bool); !ok && r.Get("allow_failure") != nil {
			c.fail("%s allow failure should be a boolean value", at)
		}
	}
	return list
}

// readNeeds separates the needs of this pipeline, of others, and of a bridge.
func readNeeds(v any) (jobs []Need, cross []any, up *Map, errs []string) {
	for _, e := range flattenList(v) {
		switch x := e.(type) {
		case string:
			jobs = append(jobs, Need{Name: x, Artifacts: true})
		case *Map:
			artifacts := x.Get("artifacts") != false
			switch {
			case x.Has("job") && !x.Has("project") && !x.Has("ref") && !x.Has("pipeline"):
				if _, ok := x.Get("parallel").(int64); ok {
					errs = append(errs, `cannot use "parallel: <number>".`)
				}
				jobs = append(jobs, Need{Name: text(x.Get("job")), Artifacts: artifacts, Optional: x.Get("optional") == true, parallel: x.Get("parallel")})
			case x.Has("job"): // of another project or another pipeline
				d := x.Clone()
				d.Set("artifacts", artifacts)
				cross = append(cross, d)
			case x.Has("pipeline"):
				up = x
			default:
				errs = append(errs, "has an unsupported type")
			}
		default:
			errs = append(errs, "can only be a Hash or an Array")
		}
	}
	return jobs, cross, up, errs
}

func flattenList(v any) []any {
	l, ok := v.([]any)
	if !ok {
		if v == nil {
			return nil
		}
		return []any{v}
	}
	var out []any
	for _, e := range l {
		if s, ok := e.([]any); ok {
			out = append(out, flattenList(s)...)
		} else {
			out = append(out, e)
		}
	}
	return out
}

// logic checks what binds the jobs together. The first mistake ends it, like in GitLab.
func (c *checker) logic(out *Config) {
	if len(c.errs) > 0 {
		return
	}
	jobs := map[string]*Job{}
	for _, j := range out.Jobs {
		jobs[j.Name] = j
	}
	stage := func(j *Job) int { return slices.Index(out.Stages, j.Stage) }
	depends := func(j *Job, name, kind string, optional bool) bool {
		d := jobs[name]
		if d == nil {
			if !optional {
				c.fail("%s job: undefined %s: %s", j.Name, kind, name)
			}
			return optional
		}
		if stage(d) > stage(j) {
			c.fail("%s job: %s %s is not defined in current or prior stages", j.Name, kind, name)
			return false
		}
		return true
	}
	needs := func(j *Job, list []Need) bool {
		count := map[string]int{}
		var twice []string
		for _, n := range list {
			if !depends(j, n.Name, "need", n.Optional) {
				return false
			}
			if count[n.Name]++; count[n.Name] == 2 {
				twice = append(twice, n.Name)
			}
		}
		if len(twice) > 0 {
			c.fail("%s has the following needs duplicated: %s.", j.Name, strings.Join(twice, ", "))
		}
		return len(twice) == 0
	}
	for _, j := range out.Jobs {
		if j.StageIdx = stage(j); j.StageIdx < 0 {
			c.fail("%s job: chosen stage %s does not exist; available stages are %s", j.Name, j.Stage, strings.Join(out.Stages, ", "))
			return
		}
	}
	for _, j := range out.Jobs {
		for _, d := range asList(j.Options.Get("dependencies")) {
			if !depends(j, text(d), "dependency", false) {
				return
			}
		}
		if !needs(j, j.Needs) {
			return
		}
		for _, r := range j.Rules {
			if l, _, _, _ := readNeeds(r.Get("needs")); !needs(j, l) {
				return
			}
		}
		if t, ok := j.Options.Get("trigger").(*Map); ok {
			for _, x := range asList(t.Get("include")) {
				if m, ok := x.(*Map); ok && m.Has("job") && !depends(j, text(m.Get("job")), "dependency", false) {
					return
				}
			}
		}
		if env, ok := j.Options.Get("environment").(*Map); ok && env.Get("on_stop") != nil {
			name := text(env.Get("on_stop"))
			stop := jobs[name]
			if stop == nil {
				c.fail("%s job: on_stop job %s is not defined", j.Name, name)
				return
			}
			e, _ := stop.Options.Get("environment").(*Map)
			switch {
			case e == nil:
				c.fail("%s job: on_stop job %s does not have environment defined", j.Name, name)
			case stop.Environment != j.Environment:
				c.fail("%s job: on_stop job %s have different environment name", j.Name, name)
			case text(e.Get("action")) != "stop":
				c.fail("%s job: on_stop job %s needs to have action stop defined", j.Name, name)
			}
			if len(c.errs) > 0 {
				return
			}
		}
	}
	// Circular needs, in a same stage.
	state := map[string]int{}
	var visit func(j *Job, chain []string) bool
	visit = func(j *Job, chain []string) bool {
		if state[j.Name] == 2 {
			return true
		}
		if state[j.Name] == 1 {
			if chain[len(chain)-1] == j.Name {
				c.fail("The pipeline has circular dependencies: self-dependency: %s", j.Name)
			} else {
				c.fail("The pipeline has circular dependencies: topological sort failed: %q", chain[slices.Index(chain, j.Name):])
			}
			return false
		}
		state[j.Name] = 1
		for _, n := range j.Needs {
			if d := jobs[n.Name]; d != nil && !visit(d, append(chain, j.Name)) {
				return false
			}
		}
		state[j.Name] = 2
		return true
	}
	for _, j := range out.Jobs {
		if !visit(j, nil) {
			return
		}
	}
}
