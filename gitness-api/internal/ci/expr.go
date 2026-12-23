package ci

import (
	"errors"
	"regexp"
	"strings"
)

// The expressions of rules:if and of only:variables.

type token struct {
	kind string // ( ) op var string regex input null bool
	text string
}

var (
	exprSpace = regexp.MustCompile(`^\s+`)
	exprLexer = []struct {
		kind string
		re   *regexp.Regexp
	}{
		{"(", regexp.MustCompile(`^\(`)}, {")", regexp.MustCompile(`^\)`)},
		{"input", regexp.MustCompile(`^\$\[\[\s*inputs\.[\w-]+\s*\]\]`)},
		{"var", regexp.MustCompile(`^\$\w+`)},
		{"string", regexp.MustCompile(`^("(?:[^"]*)"|'(?:[^']*)')`)},
		{"regex", regexp.MustCompile(`^/([^/\\]|\\.)*/[ismU]*`)},
		{"null", regexp.MustCompile(`^null\b`)}, {"bool", regexp.MustCompile(`^(true|false)\b`)},
		{"op", regexp.MustCompile(`^(==|=~|!=|!~|&&|\|\||!)`)},
	}
	errExpr = errors.New("invalid expression syntax")
)

const maxTokens = 100

func lex(s string) ([]token, error) {
	var out []token
	for {
		s = s[len(exprSpace.FindString(s)):]
		if s == "" {
			return out, nil
		}
		found := false
		for _, l := range exprLexer {
			if m := l.re.FindString(s); m != "" {
				out, s, found = append(out, token{l.kind, m}), s[len(m):], true
				break
			}
		}
		if !found || len(out) > maxTokens {
			return nil, errExpr
		}
	}
}

// node is an operator or a value.
type exprNode struct {
	token
	left, right *exprNode
}

func parseExpr(s string) (*exprNode, error) {
	list, err := lex(s)
	if err != nil {
		return nil, err
	}
	p := exprParser{list: list}
	n, err := p.or()
	if err != nil {
		return nil, err
	}
	if p.pos != len(p.list) {
		return nil, errExpr
	}
	return n, nil
}

type exprParser struct {
	list []token
	pos  int
}

func (p *exprParser) take(ops ...string) (token, bool) {
	if p.pos < len(p.list) {
		t := p.list[p.pos]
		for _, o := range ops {
			if t.kind == o || t.kind == "op" && t.text == o {
				p.pos++
				return t, true
			}
		}
	}
	return token{}, false
}

func (p *exprParser) binary(next func() (*exprNode, error), ops ...string) (*exprNode, error) {
	n, err := next()
	for err == nil {
		t, ok := p.take(ops...)
		if !ok {
			return n, nil
		}
		var r *exprNode
		if r, err = next(); err == nil {
			n = &exprNode{t, n, r}
		}
	}
	return nil, err
}

func (p *exprParser) or() (*exprNode, error)  { return p.binary(p.and, "||") }
func (p *exprParser) and() (*exprNode, error) { return p.binary(p.compare, "&&") }
func (p *exprParser) compare() (*exprNode, error) {
	return p.binary(p.unary, "==", "!=", "=~", "!~")
}

func (p *exprParser) unary() (*exprNode, error) {
	if t, ok := p.take("!"); ok {
		n, err := p.unary()
		return &exprNode{t, n, nil}, err
	}
	if _, ok := p.take("("); ok {
		n, err := p.or()
		if err != nil {
			return nil, err
		}
		if _, ok := p.take(")"); !ok {
			return nil, errExpr
		}
		return n, nil
	}
	if t, ok := p.take("var", "string", "regex", "null", "bool", "input"); ok {
		return &exprNode{token: t}, nil
	}
	return nil, errExpr
}

type pattern struct{ re *regexp.Regexp }

func truthy(v any) bool { return v != nil && v != false }

// present is Rails' present?.
func present(v any) bool {
	if s, ok := v.(string); ok {
		return strings.TrimSpace(s) != ""
	}
	return truthy(v)
}

func (n *exprNode) eval(vars map[string]string) (any, error) {
	switch n.kind {
	case "var":
		if v, ok := vars[n.text[1:]]; ok {
			return v, nil
		}
		return nil, nil
	case "string":
		return n.text[1 : len(n.text)-1], nil
	case "null", "input":
		return nil, nil
	case "bool":
		return n.text == "true", nil
	case "regex":
		re, err := rubyRegexp(n.text)
		return pattern{re}, err
	}
	l, err := n.left.eval(vars)
	if err != nil {
		return nil, err
	}
	switch n.text {
	case "!":
		return !present(l), nil
	case "&&":
		if !truthy(l) {
			return l, nil
		}
		return n.right.eval(vars)
	case "||":
		if truthy(l) {
			return l, nil
		}
		return n.right.eval(vars)
	}
	r, err := n.right.eval(vars)
	if err != nil {
		return nil, err
	}
	switch n.text {
	case "==":
		return same(l, r), nil
	case "!=":
		return !same(l, r), nil
	}
	ok := false
	switch x := r.(type) {
	case pattern:
		ok = x.re.MatchString(text(l))
	case string:
		// A variable may hold a pattern.
		if re, err := rubyRegexp(x); err == nil {
			ok = re.MatchString(text(l))
		} else {
			ok = strings.Contains(x, text(l))
		}
	}
	return ok == (n.text == "=~"), nil
}

func same(a, b any) bool {
	_, x := a.(bool)
	_, y := b.(bool)
	if x != y && a != nil && b != nil {
		return text(a) == text(b)
	}
	if p, ok := a.(pattern); ok {
		q, ok := b.(pattern)
		return ok && p.re.String() == q.re.String()
	}
	if _, ok := b.(pattern); ok {
		return false
	}
	return a == b
}

// rubyRegexp reads /pattern/flags. Both use RE2.
func rubyRegexp(s string) (*regexp.Regexp, error) {
	end := strings.LastIndexByte(s, '/')
	if len(s) < 2 || s[0] != '/' || end < 1 {
		return nil, errExpr
	}
	flags := ""
	for _, f := range s[end+1:] {
		switch f {
		case 'i', 's', 'U':
			flags += string(f)
		case 'm': // Ruby's m is s elsewhere
			flags += "ms"
		default:
			return nil, errExpr
		}
	}
	p := s[1:end]
	if flags != "" {
		p = "(?" + flags + ")" + p
	}
	return regexp.Compile(p)
}

// ValidExpression tells whether an expression can be read.
func ValidExpression(s string) bool {
	n, err := parseExpr(s)
	return err == nil && n.check() == nil
}

func (n *exprNode) check() error {
	if n == nil {
		return nil
	}
	if n.kind == "regex" {
		if _, err := rubyRegexp(n.text); err != nil {
			return err
		}
	}
	if err := n.left.check(); err != nil {
		return err
	}
	return n.right.check()
}

// Truthful evaluates a condition: an invalid one is false.
func Truthful(s string, vars map[string]string) bool {
	n, err := parseExpr(s)
	if err != nil {
		return false
	}
	v, err := n.eval(vars)
	if _, ok := v.(pattern); ok {
		return err == nil
	}
	return err == nil && present(v)
}
