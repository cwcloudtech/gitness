package ci

import (
	"context"
	"slices"
	"strings"
	"time"
)

// Rules evaluates rules, only and except for a pipeline.
type Rules struct {
	Place Place
	Ref   string
	// Kind of reference
	Tag, Branch bool
	// Source is GitLab's name: push, web, merge_request_event...
	Source  string
	Project string
	// Vars are the variables known before the jobs exist.
	Vars map[string]string
	// Changed is the files modified by the pipeline, or since a reference. known is false
	// when it can't be told: then the rules are true.
	Changed func(ctx context.Context, since string) (files []string, known bool, err error)
	Src     Source

	files map[Place][]string
}

func (r *Rules) vars() map[string]string {
	if r.Vars == nil {
		r.Vars = map[string]string{}
	}
	return r.Vars
}

// Decision is what the rules say of a job.
type Decision struct {
	Run           bool
	When          string
	StartIn       time.Duration
	AllowFailure  *bool
	Interruptible *bool
	Variables     []Variable
	Needs         []Need
	HasNeeds      bool
	AutoCancel    *Map
}

const maxComparisons = 50_000

func flatten(v any, out []*Map) []*Map {
	switch x := v.(type) {
	case *Map:
		if x != nil {
			out = append(out, x)
		}
	case []any:
		for _, c := range x {
			out = flatten(c, out)
		}
	}
	return out
}

// Decide takes the first rule which applies. No rule: the job isn't added.
func (r *Rules) Decide(ctx context.Context, rules []*Map, when string, vars map[string]string) (Decision, error) {
	for _, rule := range rules {
		ok, err := r.match(ctx, rule, vars, r.Place)
		if err != nil {
			return Decision{}, err
		}
		if !ok {
			continue
		}
		d := Decision{When: when}
		if w := text(rule.Get("when")); w != "" {
			d.When = w
		}
		d.Run = d.When != "never"
		if d.When == "delayed" {
			d.StartIn, _ = ParseDuration(text(rule.Get("start_in")))
		}
		if v, ok := rule.Get("allow_failure").(bool); ok {
			d.AllowFailure = &v
		}
		if v, ok := rule.Get("interruptible").(bool); ok {
			d.Interruptible = &v
		}
		if v, ok := rule.Get("variables").(*Map); ok {
			d.Variables = readVariables(v)
		}
		if rule.Has("needs") {
			d.Needs, _, _, _ = readNeeds(rule.Get("needs"))
			d.HasNeeds = true
		}
		d.AutoCancel, _ = rule.Get("auto_cancel").(*Map)
		return d, nil
	}
	return Decision{When: "never"}, nil
}

func (r *Rules) match(ctx context.Context, rule *Map, vars map[string]string, at Place) (bool, error) {
	if rule.Has("if") && !Truthful(text(rule.Get("if")), vars) {
		return false, nil
	}
	if rule.Has("changes") {
		ok, err := r.changes(ctx, rule.Get("changes"), vars)
		if err != nil || !ok {
			return false, err
		}
	}
	if rule.Has("exists") {
		ok, err := r.exists(ctx, rule.Get("exists"), vars, at)
		if err != nil || !ok {
			return false, err
		}
	}
	return true, nil
}

// included is for the rules of an include: only always and never.
func (r *Rules) included(ctx context.Context, rules any, at Place) (bool, error) {
	for _, rule := range flatten(rules, nil) {
		ok, err := r.match(ctx, rule, r.vars(), at)
		if err != nil {
			return false, err
		}
		if ok {
			return text(rule.Get("when")) != "never", nil
		}
	}
	return false, nil
}

func expandAll(v any, vars map[string]string) []string {
	var out []string
	for _, x := range asList(v) {
		out = append(out, Expand(text(x), vars, false))
	}
	return out
}

func (r *Rules) changes(ctx context.Context, v any, vars map[string]string) (bool, error) {
	since, re := "", ""
	list := v
	if m, ok := v.(*Map); ok {
		list, since, re = m.Get("paths"), Expand(text(m.Get("compare_to")), vars, false), text(m.Get("regexp"))
	}
	if r.Changed == nil {
		return true, nil
	}
	files, known, err := r.Changed(ctx, since)
	if err != nil {
		return false, err
	}
	if !known {
		return true, nil
	}
	if re != "" {
		return matchAny(re, files), nil
	}
	paths := expandAll(list, vars)
	if len(files)*len(paths) > maxComparisons {
		return true, nil
	}
	for _, f := range files {
		for _, p := range paths {
			if Glob(p, f) {
				return true, nil
			}
		}
	}
	return false, nil
}

func matchAny(re string, files []string) bool {
	x, err := rubyRegexp(re)
	return err == nil && slices.ContainsFunc(files, x.MatchString)
}

func (r *Rules) exists(ctx context.Context, v any, vars map[string]string, at Place) (bool, error) {
	list, re := v, ""
	if m, ok := v.(*Map); ok {
		list, re = m.Get("paths"), text(m.Get("regexp"))
		if p := Expand(text(m.Get("project")), vars, false); p != "" {
			ref := Expand(text(m.Get("ref")), vars, false)
			if ref == "" {
				ref = "HEAD"
			}
			from, err := r.Src.Resolve(ctx, strings.ToLower(p), ref)
			if err != nil {
				return false, err
			}
			if from.Project == "" {
				return false, failf("rules:exists:project `%s` is not a valid project path", p)
			}
			if from.SHA == "" {
				return false, failf("rules:exists:ref `%s` is not a valid ref in project `%s`", ref, p)
			}
			at = from
		}
	}
	if at.Project == "" {
		at = r.Place
	}
	files, ok := r.files[at]
	if !ok {
		var err error
		if files, err = r.Src.List(ctx, at); err != nil {
			return false, err
		}
		if r.files == nil {
			r.files = map[Place][]string{}
		}
		r.files[at] = files
	}
	if re != "" {
		return matchAny(re, files), nil
	}
	var patterns []string
	for _, p := range expandAll(list, vars) {
		p = strings.TrimPrefix(p, "/")
		if !strings.ContainsAny(p, "*?[{") {
			// An exact name: a file, not a directory.
			if slices.Contains(files, p) {
				return true, nil
			}
			continue
		}
		patterns = append(patterns, p)
	}
	if len(files)*len(patterns) > maxComparisons {
		return true, nil
	}
	for _, p := range patterns {
		for _, f := range files {
			if Glob(p, f) {
				return true, nil
			}
		}
	}
	return false, nil
}

// Policy is only and except: refs, variables, changes and kubernetes.
func (r *Rules) Policy(ctx context.Context, only, except *Map, vars map[string]string) (bool, error) {
	check := func(m *Map, all bool) (bool, error) {
		if m == nil {
			return all, nil
		}
		result := all
		for _, k := range m.Keys {
			ok := false
			switch k {
			case "refs":
				ok = slices.ContainsFunc(asList(m.Get(k)), func(p any) bool { return r.ref(text(p)) })
			case "variables":
				ok = slices.ContainsFunc(asList(m.Get(k)), func(e any) bool { return Truthful(text(e), vars) })
			case "changes":
				var err error
				if ok, err = r.changes(ctx, m.Get(k), vars); err != nil {
					return false, err
				}
			case "kubernetes":
				ok = vars["KUBECONFIG"] != ""
			}
			if all && !ok {
				return false, nil
			}
			result = result || ok
		}
		return result, nil
	}
	ok, err := check(only, true)
	if err != nil || !ok {
		return false, err
	}
	out, err := check(except, false)
	return !out, err
}

func (r *Rules) ref(p string) bool {
	p, project, has := strings.Cut(p, "@")
	if has && project != r.Project {
		return false
	}
	source := strings.TrimSuffix(r.Source, "_event")
	switch {
	case r.Tag && p == "tags", r.Branch && p == "branches", p == source, p == source+"s", strings.HasSuffix(source, "sh") && p == source+"es":
		return true
	case !r.Tag && !r.Branch:
		return false
	}
	if re, err := rubyRegexp(p); err == nil {
		return re.MatchString(r.Ref)
	}
	return p == r.Ref
}
