package pages

import (
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// maxRules is how many lines of _redirects are read.
const maxRules = 1000

// rule is a line of the file _redirects: from to status.
type rule struct {
	from   []string
	to     *url.URL
	status int
}

func parseRules(text string) (out []rule) {
	for line := range strings.Lines(text) {
		line, _, _ = strings.Cut(line, "#")
		f := strings.Fields(line)
		if len(f) < 2 || len(f) > 3 || !strings.HasPrefix(f[0], "/") {
			continue
		}
		r := rule{from: parts(f[0]), status: 301}
		if len(f) == 3 {
			r.status, _ = strconv.Atoi(f[2])
		}
		to, err := url.Parse(f[1])
		if err != nil || !slices.Contains([]int{200, 301, 302, 307, 308}, r.status) {
			continue
		}
		local := to.Scheme == "" && to.Host == "" && strings.HasPrefix(to.Path, "/")
		if web := (to.Scheme == "https" || to.Scheme == "http") && to.Host != ""; !local && (!web || r.status == 200) {
			continue
		}
		if i := slices.Index(r.from, "*"); i >= 0 && i != len(r.from)-1 { // only at the end
			continue
		}
		r.to = to
		if out = append(out, r); len(out) == maxRules {
			break
		}
	}
	return out
}

func parts(p string) []string { return strings.Split(strings.Trim(p, "/"), "/") }

// match gives where a path goes, with what the * and the :names of the rule stand for.
func (r *rule) match(p string) (*url.URL, bool) {
	in := parts(p)
	var pairs []string
	for i, want := range r.from {
		if want == "*" {
			pairs = append(pairs, ":splat", strings.Join(in[min(i, len(in)):], "/"))
			in = in[:min(i, len(in))]
			break
		}
		if i >= len(in) {
			return nil, false
		}
		if len(want) > 1 && want[0] == ':' && in[i] != "" {
			pairs = append(pairs, want, in[i])
		} else if want != in[i] {
			return nil, false
		}
	}
	if len(in) > len(r.from) {
		return nil, false
	}
	to := *r.to
	to.Path, to.RawPath = fill(to.Path, pairs, func(s string) string { return s }), ""
	to.RawQuery = fill(to.RawQuery, pairs, url.QueryEscape)
	if to.Host == "" { // never another host: //example.com would be one
		to.Path = "/" + strings.TrimLeft(to.Path, "/")
	}
	return &to, true
}

// fill replaces the names, the longest first: :id is also the beginning of :idea.
func fill(s string, pairs []string, as func(string) string) string {
	if !strings.Contains(s, ":") {
		return s
	}
	var names []string
	values := map[string]string{}
	for i := 0; i < len(pairs); i += 2 {
		names = append(names, pairs[i])
		values[pairs[i]] = as(pairs[i+1])
	}
	slices.SortFunc(names, func(a, b string) int { return len(b) - len(a) })
	var l []string
	for _, n := range names {
		l = append(l, n, values[n])
	}
	return strings.NewReplacer(l...).Replace(s)
}
