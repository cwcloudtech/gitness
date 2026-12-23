package ci

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

var globs sync.Map // string -> *regexp.Regexp

// Glob is File.fnmatch with PATHNAME, DOTMATCH and EXTGLOB.
func Glob(glob, path string) bool {
	if re, ok := globs.Load(glob); ok {
		return re.(*regexp.Regexp).MatchString(path)
	}
	re, err := regexp.Compile("^(?:" + globPattern(glob) + ")$")
	if err != nil {
		re = regexp.MustCompile("^" + regexp.QuoteMeta(glob) + "$")
	}
	globs.Store(glob, re)
	return re.MatchString(path)
}

func globPattern(g string) string {
	var b strings.Builder
	depth := 0
	for i := 0; i < len(g); i++ {
		switch c := g[i]; {
		case strings.HasPrefix(g[i:], "**/") && (i == 0 || g[i-1] == '/'):
			b.WriteString(`(?:[^/]*/)*`)
			i += 2
		case c == '*':
			for i+1 < len(g) && g[i+1] == '*' {
				i++
			}
			b.WriteString(`[^/]*`)
		case c == '?':
			b.WriteString(`[^/]`)
		case c == '[':
			if end := strings.IndexByte(g[i+1:], ']'); end > 0 {
				set := g[i+1 : i+1+end]
				neg := ""
				if set[0] == '!' || set[0] == '^' {
					neg, set = "^", set[1:]
				}
				b.WriteString("[" + neg + strings.ReplaceAll(strings.ReplaceAll(set, `\`, `\\`), "[", `\[`) + "]")
				i += end + 1
			} else {
				b.WriteString(`\[`)
			}
		case c == '{' && strings.IndexByte(g[i:], '}') > 0:
			b.WriteString("(?:")
			depth++
		case c == '}' && depth > 0:
			b.WriteString(")")
			depth--
		case c == ',' && depth > 0:
			b.WriteString("|")
		case c == '\\' && i+1 < len(g):
			i++
			b.WriteString(regexp.QuoteMeta(g[i : i+1]))
		case c < 0x80:
			b.WriteString(regexp.QuoteMeta(string(c)))
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

var (
	durationRe = regexp.MustCompile(`^(\d+(?:\.\d+)?)\s*([a-z]*)`)
	units      = map[string]float64{"": 1, "s": 1, "sec": 1, "secs": 1, "second": 1, "seconds": 1, "m": 60, "min": 60, "mins": 60, "minute": 60, "minutes": 60,
		"h": 3600, "hr": 3600, "hrs": 3600, "hour": 3600, "hours": 3600, "d": 86400, "dy": 86400, "day": 86400, "days": 86400, "w": 604800, "week": 604800, "weeks": 604800,
		"mo": 2592000, "mos": 2592000, "month": 2592000, "months": 2592000, "y": 31557600, "yr": 31557600, "yrs": 31557600, "year": 31557600, "years": 31557600}
	words = map[string]string{"a": "1", "an": "1", "one": "1", "two": "2", "three": "3", "four": "4", "five": "5", "six": "6", "seven": "7", "eight": "8", "nine": "9", "ten": "10"}
)

// ParseDuration reads "1h 30m", "2 weeks and 3 days", "1:30:00" or seconds.
func ParseDuration(s string) (time.Duration, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return 0, false
	}
	if strings.Contains(s, ":") {
		total := 0.0
		for _, p := range strings.Split(s, ":") {
			n, err := strconv.ParseFloat(p, 64)
			if err != nil {
				return 0, false
			}
			total = total*60 + n
		}
		return time.Duration(total * float64(time.Second)), true
	}
	f := strings.FieldsFunc(s, func(r rune) bool { return r == ' ' || r == ',' || r == '\t' })
	kept := f[:0]
	for _, w := range f {
		if w == "and" || w == "with" || w == "plus" {
			continue
		}
		if n, ok := words[w]; ok {
			w = n
		}
		kept = append(kept, w)
	}
	s = strings.Join(kept, " ")
	total := 0.0
	for s != "" {
		m := durationRe.FindStringSubmatch(s)
		if m == nil {
			return 0, false
		}
		n, _ := strconv.ParseFloat(m[1], 64)
		u, ok := units[m[2]]
		if !ok {
			return 0, false
		}
		total += n * u
		s = strings.TrimSpace(s[len(m[0]):])
	}
	if total > math.MaxInt64/float64(time.Second) {
		return 0, false
	}
	return time.Duration(total * float64(time.Second)), true
}
