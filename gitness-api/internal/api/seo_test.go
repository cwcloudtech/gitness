package api

import (
	"strings"
	"testing"
)

func TestReadmeHTML(t *testing.T) {
	const raw = `# Store

[![build](https://ci.example.com/badge.svg)](https://ci.example.com)

A *small* shop, with a cart
and [its documentation](docs/README.md#start).

![screen](img/a.png) [site](https://example.com) [top](#store)

<script>alert(1)</script> [bad](javascript:alert(1))
`
	body, first := readmeHTML([]byte(raw), "https://x/a/b/-/blob/main/", "https://x/a/b/-/raw/main/")
	if first != "A small shop, with a cart and its documentation." {
		t.Errorf("first = %q", first)
	}
	for _, want := range []string{"<h1>Store</h1>", `href="https://x/a/b/-/blob/main/docs/README.md#start"`, `src="https://x/a/b/-/raw/main/img/a.png"`, `href="https://example.com"`, `href="#store"`} {
		if !strings.Contains(body, want) {
			t.Errorf("no %s in %s", want, body)
		}
	}
	for _, no := range []string{"<script", "javascript:"} {
		if strings.Contains(body, no) {
			t.Errorf("%s in %s", no, body)
		}
	}
}

func TestOneLine(t *testing.T) {
	if got := oneLine(" a\n b  c ", 5); got != "a b c" {
		t.Errorf("%q", got)
	}
	if got := oneLine("éééééé", 4); got != "ééé…" {
		t.Errorf("%q", got)
	}
}
