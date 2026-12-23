// Package openapi makes the OpenAPI document of the declared routes, and its Swagger UI page.
package openapi

import (
	_ "embed"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

type m = map[string]any

// Route is a documented route. Params has one parameter per line, "name* type Description";
// Returns names a schema, with [] for a list.
type Route struct {
	Method, Path, Tag, Summary, Params, Returns string
}

// Page is the Swagger UI, for the document at /openapi.json.
//
//go:embed page.html
var Page string

// Field is a line of the DSL: a parameter, or a field of a schema.
type Field struct {
	Name, Type, Description string
	Required                bool
	// Example follows " = " at the end of the description.
	Example string
}

// Parse reads the lines of the DSL.
func Parse(lines string) []Field {
	var out []Field
	for _, line := range strings.Split(lines, "\n") {
		name, rest, _ := strings.Cut(strings.TrimSpace(line), " ")
		if name == "" {
			continue
		}
		f := Field{Name: strings.TrimSuffix(name, "*"), Required: strings.HasSuffix(name, "*")}
		f.Type, f.Description, _ = strings.Cut(strings.TrimSpace(rest), " ")
		if i := strings.LastIndex(f.Description, " = "); i >= 0 {
			f.Description, f.Example = f.Description[:i], f.Description[i+3:]
		} else if v, ok := strings.CutPrefix(f.Description, "= "); ok {
			f.Description, f.Example = "", v
		}
		out = append(out, f)
	}
	return out
}

// schema is the JSON schema of a type of the DSL: a name with an upper case is another schema,
// and ? ends the type of a field which may be null.
func (d *document) schema(kind string) m {
	if t, ok := strings.CutSuffix(kind, "?"); ok {
		s := d.schema(t)
		if s["$ref"] != nil {
			s = m{"allOf": []m{s}}
		}
		s["nullable"] = true
		return s
	}
	if t, ok := strings.CutSuffix(kind, "[]"); ok {
		return m{"type": "array", "items": d.schema(t)}
	}
	if strings.Contains(kind, "|") {
		values := strings.Split(kind, "|")
		return m{"type": "string", "enum": values}
	}
	switch kind {
	case "string", "integer", "boolean", "number":
		return m{"type": kind}
	case "date":
		return m{"type": "string", "format": "date"}
	case "datetime":
		return m{"type": "string", "format": "date-time"}
	case "file":
		return m{"type": "string", "format": "binary"}
	case "object", "":
		return m{"type": "object", "additionalProperties": true}
	case "any":
		return m{}
	}
	if kind[0] >= 'A' && kind[0] <= 'Z' {
		d.use(kind)
		return m{"$ref": "#/components/schemas/" + kind}
	}
	return m{"type": "string"}
}

func (d *document) field(f Field) m {
	s := d.schema(f.Type)
	if f.Description == "" && f.Example == "" {
		return s
	}
	if s["$ref"] != nil {
		s = m{"allOf": []m{s}}
	}
	if f.Description != "" {
		s["description"] = f.Description
	}
	if f.Example != "" {
		s["example"] = example(f)
	}
	return s
}

func example(f Field) any {
	switch t := strings.TrimSuffix(f.Type, "?"); {
	case f.Example == "null":
		return nil
	case strings.HasSuffix(t, "[]"):
		list := []any{}
		for _, v := range strings.Split(f.Example, ",") {
			list = append(list, example(Field{Type: strings.TrimSuffix(t, "[]"), Example: strings.TrimSpace(v)}))
		}
		return list
	case t == "integer":
		if n, err := strconv.ParseInt(f.Example, 10, 64); err == nil {
			return n
		}
	case t == "number":
		if n, err := strconv.ParseFloat(f.Example, 64); err == nil {
			return n
		}
	case t == "boolean":
		return f.Example == "true"
	}
	return f.Example
}

type document struct{ schemas m }

// use adds a schema to the document, with the ones it needs.
func (d *document) use(name string) {
	if d.schemas[name] != nil {
		return
	}
	lines, known := Schemas[name]
	if !known {
		d.schemas[name] = m{"type": "object", "additionalProperties": true}
		return
	}
	s := m{"type": "object"}
	d.schemas[name] = s
	s["properties"] = d.properties(Parse(lines), s)
}

func (d *document) properties(fields []Field, s m) m {
	properties, required := m{}, []string{}
	for _, f := range fields {
		properties[f.Name] = d.field(f)
		if f.Required {
			required = append(required, f.Name)
		}
	}
	if len(required) > 0 {
		s["required"] = required
	}
	return properties
}

var pathParam = regexp.MustCompile(`:(\w+)`)

// Build makes the document.
func Build(routes []Route, version string) map[string]any {
	d := &document{schemas: m{}}
	paths, tags := m{}, []m{}
	var seen []string
	for _, r := range routes {
		path := pathParam.ReplaceAllString(r.Path, "{$1}")
		item, _ := paths[path].(m)
		if item == nil {
			item = m{}
			paths[path] = item
		}
		item[strings.ToLower(r.Method)] = d.operation(r, path)
		if !slices.Contains(seen, r.Tag) {
			seen = append(seen, r.Tag)
		}
	}
	slices.Sort(seen)
	for _, t := range seen {
		tags = append(tags, m{"name": t})
	}
	return m{
		"openapi": "3.0.3",
		"info": m{"title": "gitness API", "version": version,
			"description": "GitLab's REST API (`/api/v4`) and gitness's own routes (`/v1`).\n\nSign in with an access token, in the `Private-Token`, `X-Api-Key` or `Authorization: Bearer` header. A changing request made with the cookie of the interface needs the `X-Gitness-Csrf` header. An error 5xx gives a `cid` to find its cause in the logs."},
		"servers":  []m{{"url": "/"}},
		"tags":     tags,
		"paths":    paths,
		"security": []m{{"token": []string{}}, {"key": []string{}}, {"bearer": []string{}}, {}},
		"components": m{"schemas": d.schemas, "securitySchemes": m{
			"token":  m{"type": "apiKey", "in": "header", "name": "Private-Token"},
			"key":    m{"type": "apiKey", "in": "header", "name": "X-Api-Key"},
			"bearer": m{"type": "http", "scheme": "bearer"},
		}},
	}
}

func (d *document) operation(r Route, path string) m {
	fields := Parse(r.Params)
	params := []m{}
	for _, match := range pathParam.FindAllStringSubmatch(r.Path, -1) {
		f := Field{Name: match[1], Type: "integer"}
		switch {
		case f.Name == "id" && (strings.HasPrefix(path, "/api/v4/projects/") || strings.HasPrefix(path, "/api/v4/groups/") || strings.HasPrefix(path, "/api/v4/namespaces/")):
			f.Type, f.Description = "string", "Number, or URL-encoded path (group%2Fproject)"
		case f.Name != "id" && !strings.HasSuffix(f.Name, "id"):
			f.Type = "string"
		}
		if i := slices.IndexFunc(fields, func(p Field) bool { return p.Name == f.Name }); i >= 0 {
			f, fields = fields[i], slices.Delete(slices.Clone(fields), i, i+1)
		}
		params = append(params, d.param(f, "path", true))
	}
	op := m{"tags": []string{r.Tag}, "summary": r.Summary, "responses": d.responses(r)}
	switch r.Method {
	case "POST", "PUT", "PATCH":
		if len(fields) > 0 {
			op["requestBody"] = d.body(fields)
		}
	default:
		for _, f := range fields {
			params = append(params, d.param(f, "query", f.Required))
		}
		if r.Method == "GET" && strings.HasSuffix(r.Returns, "[]") {
			for _, f := range Parse("page integer Page, from 1\nper_page integer Results per page, 100 at most") {
				if !slices.ContainsFunc(fields, func(p Field) bool { return p.Name == f.Name }) {
					params = append(params, d.param(f, "query", false))
				}
			}
		}
	}
	if len(params) > 0 {
		op["parameters"] = params
	}
	return op
}

func (d *document) param(f Field, in string, required bool) m {
	p := m{"name": f.Name, "in": in, "required": required, "schema": d.schema(f.Type)}
	if strings.HasSuffix(f.Type, "[]") {
		p["name"], p["style"], p["explode"] = f.Name+"[]", "form", true
	}
	if f.Description != "" {
		p["description"] = f.Description
	}
	if f.Example != "" {
		p["example"] = example(f)
	}
	return p
}

func (d *document) body(fields []Field) m {
	s := m{"type": "object"}
	s["properties"] = d.properties(fields, s)
	kind := "application/json"
	if slices.ContainsFunc(fields, func(f Field) bool { return f.Type == "file" }) {
		kind = "multipart/form-data"
	}
	return m{"required": s["required"] != nil, "content": m{kind: m{"schema": s}}}
}

func (d *document) responses(r Route) m {
	fail := func(what string) m {
		return m{"description": what, "content": m{"application/json": m{"schema": d.schema("Error")}}}
	}
	out := m{"401": fail("A credential is missing or wrong"), "403": fail("Not allowed")}
	if strings.Contains(r.Path, ":") {
		out["404"] = fail("Not found, or not visible")
	}
	if r.Params != "" {
		out["400"] = fail("A parameter is missing or invalid")
	}
	status := "200"
	if r.Method == "POST" {
		// GitLab answers 201 to nearly every POST, gitness's own routes 200 or 201.
		if status = "201"; strings.HasPrefix(r.Path, "/v1/") {
			status = "2XX"
		}
	}
	ok := m{"description": "Success"}
	switch r.Returns {
	case "":
		status, ok = "204", m{"description": "Done"}
	case "Redirect":
		status, ok = "302", m{"description": "Redirection"}
	case "Text":
		ok["content"] = m{"text/plain": m{"schema": m{"type": "string"}}}
	case "File":
		ok["content"] = m{"application/octet-stream": m{"schema": m{"type": "string", "format": "binary"}}}
	default:
		ok["content"] = m{"application/json": m{"schema": d.schema(r.Returns)}}
	}
	if strings.HasSuffix(r.Returns, "[]") && strings.HasPrefix(r.Path, "/api/v4/") {
		ok["headers"] = m{"X-Total": m{"description": "Number of results", "schema": m{"type": "integer"}}, "X-Next-Page": m{"description": "Next page, empty on the last one", "schema": m{"type": "string"}}}
	}
	out[status] = ok
	return out
}
