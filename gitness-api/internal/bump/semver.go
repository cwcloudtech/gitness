package bump

import (
	"cmp"
	"regexp"
	"strings"
)

// semverRe is the one of semver.org: the numbers, what comes before the release, the build.
var semverRe = regexp.MustCompile(`^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(?:-((?:0|[1-9]\d*|\d*[A-Za-z-][0-9A-Za-z-]*)(?:\.(?:0|[1-9]\d*|\d*[A-Za-z-][0-9A-Za-z-]*))*))?(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?$`)

// TagVersion is the version in the name of a git tag: 1.2.3 for 1.2.3 and for v1.2.3. False for any other name.
func TagVersion(tag string) (string, bool) {
	v := strings.TrimPrefix(tag, "v")
	return v, len(v) <= 128 && semverRe.MatchString(v)
}

// Newer reports whether a is a later version than b. False when one of them isn't a version.
func Newer(a, b string) bool {
	x, y := semverRe.FindStringSubmatch(a), semverRe.FindStringSubmatch(b)
	if x == nil || y == nil {
		return false
	}
	for i := 1; i <= 3; i++ {
		if c := number(x[i], y[i]); c != 0 {
			return c > 0
		}
	}
	if x[4] == "" || y[4] == "" { // 1.2.3-rc.1 comes before 1.2.3
		return x[4] == "" && y[4] != ""
	}
	p, q := strings.Split(x[4], "."), strings.Split(y[4], ".")
	for i := range min(len(p), len(q)) {
		if c := identifier(p[i], q[i]); c != 0 {
			return c > 0
		}
	}
	return len(p) > len(q)
}

// number compares two numbers of any size, without zeros before them.
func number(a, b string) int {
	return cmp.Or(cmp.Compare(len(a), len(b)), strings.Compare(a, b))
}

func identifier(a, b string) int {
	x, y := strings.Trim(a, "0123456789") == "", strings.Trim(b, "0123456789") == ""
	switch {
	case x && y:
		return number(a, b)
	case x:
		return -1
	case y:
		return 1
	}
	return strings.Compare(a, b)
}
