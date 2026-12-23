package ci

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"
)

//go:embed templates
var templates embed.FS

// DefaultNames are the files read when the project doesn't name one: gitness' own first,
// then GitLab's.
var DefaultNames = []string{".gitness-ci.yml", ".gitlab-ci.yml"}

// AutoDevOps is the configuration of a project which has no file and where it's enabled.
const AutoDevOps = "Auto-DevOps.gitlab-ci.yml"

// Template is a file of GitLab's templates.
func Template(name string) (string, bool) {
	raw, err := templates.ReadFile("templates/" + path.Clean(name))
	return string(raw), err == nil && strings.HasSuffix(name, ".gitlab-ci.yml")
}

// TemplateNames lists the templates which are complete files.
func TemplateNames() []string {
	var out []string
	_ = fs.WalkDir(templates, "templates", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, ".gitlab-ci.yml") {
			out = append(out, strings.TrimPrefix(p, "templates/"))
		}
		return nil
	})
	return out
}

// Place is where a file comes from: the local includes are read there.
type Place struct{ Project, SHA string }

// Source reads the files of the includes.
type Source interface {
	// File is a file of a project at a revision. ok is false when it doesn't exist.
	File(ctx context.Context, at Place, name string) (content string, ok bool, err error)
	// List is the files of a project at a revision.
	List(ctx context.Context, at Place) ([]string, error)
	// Resolve finds a project the author of the pipeline can read, and a revision of it.
	// The place is empty when the project isn't found, its SHA when the revision isn't.
	Resolve(ctx context.Context, project, ref string) (Place, error)
	// Remote downloads a file.
	Remote(ctx context.Context, url string) (string, error)
	// Component finds host/group/project/name@version: the place, and the name in it.
	Component(ctx context.Context, address string) (Place, string, error)
}

// Included is a file which was read, for the lint.
type Included struct {
	Type     string `json:"type"`
	Location string `json:"location"`
	Project  string `json:"context_project"`
	SHA      string `json:"context_sha"`
}

const (
	maxIncludes     = 150
	maxIncludeDepth = 100
)

type includer struct {
	ctx      context.Context
	src      Source
	rules    *Rules
	secrets  []string
	Included []Included
	count    int
}

// configError is shown to the author of the file.
type configError struct{ list []string }

func (e configError) Error() string { return strings.Join(e.list, ", ") }

func failf(format string, args ...any) error {
	return configError{[]string{fmt.Sprintf(format, args...)}}
}

// load reads a text: its header, its inputs, then its content.
func (in *includer) load(content string, given, component *Map) (*Map, *Map, error) {
	docs, err := parseDocs(content)
	if err != nil {
		return nil, nil, failf("%s", err)
	}
	spec, body := NewMap(), any(nil)
	if len(docs) > 0 {
		body = docs[0]
	}
	if len(docs) == 2 {
		head, _ := docs[0].(*Map)
		if x, ok := head.Get("spec").(*Map); ok || head.Has("spec") {
			spec, body = x, docs[1]
			if spec == nil {
				spec = NewMap()
			}
			if spec, err = in.header(spec); err != nil {
				return nil, nil, err
			}
		} else {
			body = docs[0]
		}
	} else if given.Len() > 0 && spec.Len() == 0 {
		return nil, nil, failf("Given inputs not defined in the `spec` section of the included configuration file")
	}
	if len(docs) == 2 {
		values, errs := inputValues(spec, given)
		if len(errs) > 0 {
			return nil, nil, configError{errs}
		}
		p := &interpolator{inputs: values, component: component, vars: in.rules.vars()}
		body = p.walk(body)
		if len(p.errs) > 0 {
			return nil, nil, configError{slices.Compact(p.errs)}
		}
	}
	if body == nil {
		return NewMap(), spec, nil
	}
	m, ok := body.(*Map)
	if !ok {
		return nil, nil, failf("Invalid configuration format")
	}
	return m, spec, nil
}

// header adds the inputs of the files of spec:include.
func (in *includer) header(spec *Map) (*Map, error) {
	list := asList(spec.Get("include"))
	if len(list) == 0 {
		return spec, nil
	}
	all := NewMap()
	for _, x := range list {
		inc, ok := x.(*Map)
		if !ok {
			inc = NewMap("local", x)
		}
		files, err := in.fetch(inc, in.rules.Place, 0)
		if err != nil {
			return nil, err
		}
		for _, f := range files {
			docs, err := parseDocs(f.content)
			if err != nil {
				return nil, failf("%s", err)
			}
			if m, ok := docs[0].(*Map); ok {
				if v, ok := m.Get("inputs").(*Map); ok {
					all = deepMerge(all, v)
				}
			}
		}
	}
	out := spec.Clone()
	if v, ok := spec.Get("inputs").(*Map); ok {
		all = deepMerge(all, v)
	}
	out.Set("inputs", all)
	return out, nil
}

func asList(v any) []any {
	switch x := v.(type) {
	case nil:
		return nil
	case []any:
		return x
	}
	return []any{v}
}

// expand replaces the include key by the content of the files. The file itself wins.
func (in *includer) expand(m *Map, at Place, depth int) (*Map, error) {
	if !m.Has("include") {
		return m, nil
	}
	if depth > maxIncludeDepth {
		return nil, failf("Maximum of %d nested includes are allowed!", maxIncludeDepth)
	}
	out := NewMap()
	for _, x := range asList(m.Get("include")) {
		inc, ok := x.(*Map)
		if !ok {
			s, ok := x.(string)
			if !ok {
				return nil, failf("Include `%s` needs to match exactly one accessor!", text(x))
			}
			key := "local"
			if strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") {
				key = "remote"
			}
			inc = NewMap(key, s)
		}
		if inc.Has("rules") {
			ok, err := in.rules.included(in.ctx, inc.Get("rules"), at)
			if err != nil {
				return nil, err
			}
			if !ok {
				continue
			}
		}
		files, err := in.fetch(inc, at, depth)
		if err != nil {
			return nil, err
		}
		for _, f := range files {
			given, _ := inc.Get("inputs").(*Map)
			sub, _, err := in.load(f.content, given, f.component)
			if err != nil {
				var c configError
				if errors.As(err, &c) {
					return nil, failf("`%s`: %s", f.name, c.Error())
				}
				return nil, err
			}
			if sub.Len() == 0 {
				return nil, failf("Included file `%s` contains no configuration!", f.name)
			}
			if sub, err = in.expand(sub, f.at, depth+1); err != nil {
				return nil, err
			}
			out = deepMerge(out, sub)
		}
	}
	own := m.Clone()
	own.Delete("include")
	return deepMerge(out, own), nil
}

type file struct {
	name, content string
	at            Place
	component     *Map
}

var ymlRe = regexp.MustCompile(`(?i).+\.(yml|yaml)$`)

func (in *includer) fetch(inc *Map, at Place, depth int) ([]file, error) {
	vars := in.rules.vars()
	get := func(k string) string { return in.expandVar(text(inc.Get(k)), vars) }
	kinds := 0
	kind := ""
	for _, k := range []string{"local", "remote", "template", "component", "artifact"} {
		if inc.Has(k) {
			kinds, kind = kinds+1, k
		}
	}
	if inc.Has("project") || kinds == 0 && inc.Has("file") {
		kinds, kind = kinds+1, "project"
	}
	if kinds != 1 {
		return nil, failf("Include `%s` needs to match exactly one accessor!", in.mask(text(inc)))
	}
	add := func(kind, name, content string, from Place, component *Map) (file, error) {
		if in.count++; in.count > maxIncludes {
			return file{}, failf("Maximum of %d nested includes are allowed!", maxIncludes)
		}
		in.Included = append(in.Included, Included{Type: kind, Location: in.mask(name), Project: at.Project, SHA: at.SHA})
		return file{name, content, from, component}, nil
	}
	read := func(kind, name string, from Place, label string) (file, error) {
		content, ok, err := in.src.File(in.ctx, from, name)
		if err != nil {
			return file{}, err
		}
		if !ok {
			return file{}, failf("%s `%s` does not exist!", label, in.mask(name))
		}
		if strings.TrimSpace(content) == "" {
			return file{}, failf("%s `%s` is empty!", label, in.mask(name))
		}
		return add(kind, name, content, from, nil)
	}
	one := func(f file, err error) ([]file, error) { return []file{f}, err }
	badName := func(name string) error {
		if !ymlRe.MatchString(path.Base(name)) {
			return failf("Included file `%s` does not have YAML extension!", in.mask(name))
		}
		return nil
	}

	switch kind {
	case "local":
		name := strings.TrimLeft(get("local"), "/")
		if err := badName(name); err != nil {
			return nil, err
		}
		if !strings.Contains(name, "*") {
			return one(read("local", name, at, "Local file"))
		}
		all, err := in.src.List(in.ctx, at)
		if err != nil {
			return nil, err
		}
		var out []file
		for _, p := range all {
			if wild(name, p) && ymlRe.MatchString(p) {
				f, err := read("local", p, at, "Local file")
				if err != nil {
					return nil, err
				}
				out = append(out, f)
			}
		}
		return out, nil
	case "project":
		project, ref := strings.ToLower(get("project")), get("ref")
		if ref == "" {
			ref = "HEAD"
		}
		from, err := in.src.Resolve(in.ctx, project, ref)
		if err != nil {
			return nil, err
		}
		if from.Project == "" {
			return nil, failf("Project `%s` not found or access denied! Make sure any includes in the pipeline configuration are correctly defined.", in.mask(project))
		}
		if from.SHA == "" {
			return nil, failf("Project `%s` reference `%s` does not exist!", in.mask(project), in.mask(ref))
		}
		var out []file
		for _, x := range asList(inc.Get("file")) {
			name := strings.TrimLeft(in.expandVar(text(x), vars), "/")
			if err := badName(name); err != nil {
				return nil, err
			}
			f, err := read("project", name, from, fmt.Sprintf("Project `%s` file", in.mask(project)))
			if err != nil {
				return nil, err
			}
			out = append(out, f)
		}
		if len(out) == 0 {
			return nil, failf("Include `%s` needs to match exactly one accessor!", in.mask(text(inc)))
		}
		return out, nil
	case "remote":
		url := get("remote")
		if err := badName(strings.SplitN(url, "?", 2)[0]); err != nil {
			return nil, err
		}
		content, err := in.src.Remote(in.ctx, url)
		if err != nil {
			return nil, failf("Remote file `%s` could not be fetched because of %s!", in.mask(url), err)
		}
		if want := text(inc.Get("integrity")); want != "" {
			sum := sha256.Sum256([]byte(content))
			if want != "sha256-"+base64.StdEncoding.EncodeToString(sum[:]) {
				return nil, failf("Remote file `%s` failed integrity check!", in.mask(url))
			}
		}
		return one(add("remote", url, content, Place{}, nil))
	case "template":
		name := get("template")
		content, ok := Template(name)
		if !ok {
			return nil, failf("Template file `%s` is not a valid location!", in.mask(name))
		}
		return one(add("template", name, content, at, nil))
	case "component":
		address := get("component")
		from, name, err := in.src.Component(in.ctx, address)
		if err != nil {
			return nil, failf("Component '%s' - %s", in.mask(address), err)
		}
		if from.SHA == "" {
			return nil, failf("Component '%s' - content not found", in.mask(address))
		}
		for _, p := range []string{"templates/" + name + ".yml", "templates/" + name + "/template.yml"} {
			content, ok, err := in.src.File(in.ctx, from, p)
			if err != nil {
				return nil, err
			}
			if ok {
				version := address[strings.LastIndex(address, "@")+1:]
				return one(add("component", address, content, from, NewMap("name", name, "sha", from.SHA, "version", version, "reference", version)))
			}
		}
		return nil, failf("Component '%s' - content not found", in.mask(address))
	}
	files, ok := in.src.(Artifacts)
	if !ok {
		return nil, failf("Local file `%s` does not exist!", in.mask(get("artifact")))
	}
	job, name := get("job"), get("artifact")
	content, ok, err := files.Artifact(in.ctx, job, name)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, failf("Job `%s` not found in parent pipeline or does not have artifacts, or the file `%s` does not exist!", in.mask(job), in.mask(name))
	}
	return one(add("artifact", name, content, at, nil))
}

// Artifacts reads a file made by a job of the parent pipeline, for the child pipelines.
type Artifacts interface {
	Artifact(ctx context.Context, job, name string) (string, bool, error)
}

// wild is the matching of the local includes: * stays in a directory, ** doesn't.
func wild(glob, p string) bool {
	q := regexp.QuoteMeta(glob)
	q = strings.ReplaceAll(q, `\*\*`, `.*?`)
	q = strings.ReplaceAll(q, `\*`, `[^/]*?`)
	re, err := regexp.Compile("^" + q + "$")
	return err == nil && re.MatchString(p)
}

func (in *includer) expandVar(s string, vars map[string]string) string { return Expand(s, vars, false) }

// mask hides the masked variables in the messages.
func (in *includer) mask(s string) string {
	for _, v := range in.secrets {
		if len(v) >= 8 {
			s = strings.ReplaceAll(s, v, "[MASKED]")
		}
	}
	return s
}
