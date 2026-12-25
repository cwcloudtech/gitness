package bump

import (
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strings"
)

// Creds stands for the credentials in the address of a repository.
const Creds = "$$CREDS"

// Folder is copied from the project to the other repository.
type Folder struct {
	Source string `json:"source"`
	Target string `json:"target"`
	// Keep never changes a file which is already there: only the missing ones are added.
	Keep bool `json:"keep"`
}

var (
	versionRe   = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z._+-]{0,127}$`)
	migrationRe = regexp.MustCompile(`^([VU][0-9]+(?:[._][0-9]+)*)__.+\.sql(\.conf)?$`)
	tagRe       = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,199}$`)
)

// Version reads the first line which isn't empty of a version file.
func Version(data []byte) (string, error) {
	for _, l := range strings.Split(string(data), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			if !versionRe.MatchString(l) {
				return "", errors.New("its first line isn't a version")
			}
			return l, nil
		}
	}
	return "", errors.New("it's empty")
}

// ValidTag reports the name of a key, or a path to it.
func ValidTag(s string) bool { return tagRe.MatchString(s) && !strings.Contains(s, "..") }

// ValidPrefix reports what may be written before a version.
func ValidPrefix(s string) bool { return s == "" || versionRe.MatchString(s) }

// CleanPath is the path of a file or of a folder of a repository.
func CleanPath(p string) (string, error) {
	c := strings.TrimPrefix(path.Clean("/"+strings.TrimSpace(p)), "/")
	first, _, _ := strings.Cut(strings.ToLower(c), "/")
	if c == "" || first == ".git" || strings.Contains(p, "..") || strings.ContainsAny(p, "\x00\n\r") {
		return "", fmt.Errorf("invalid path: %q", p)
	}
	return c, nil
}

// Migration is the version of a versioned migration of Flyway (V12, U12), empty for any other file. Once
// a database has run it, it can't change: Flyway keeps its checksum, and refuses to start with another one.
func Migration(name string) string {
	if m := migrationRe.FindStringSubmatch(name); m != nil {
		return m[1]
	}
	return ""
}

// Address checks the address of a repository, and puts $$CREDS in it when it isn't there. alone allows a server
// without the path of a repository: a scion server which isn't gitness only has one.
func Address(s string, alone bool) (string, error) {
	s = strings.TrimSpace(s)
	scheme, rest, ok := strings.Cut(s, "://")
	scheme = strings.ToLower(scheme)
	if !ok || scheme != "https" && scheme != "http" {
		return "", errors.New("the address of the repository begins with https:// or http://")
	}
	rest = strings.TrimPrefix(rest, Creds+"@")
	u, err := url.Parse(scheme + "://" + rest)
	if err != nil || u.Hostname() == "" || strings.Trim(u.Path, "/") == "" && !alone || u.RawQuery != "" || u.Fragment != "" || strings.Contains(rest, Creds) {
		return "", errors.New("this isn't the address of a repository")
	}
	if u.User != nil {
		return "", errors.New("no credentials in the address: put them in a CI/CD variable, " + Creds + " stands for it")
	}
	return scheme + "://" + Creds + "@" + rest, nil
}

// Link is an address without $$CREDS: git gets the credentials in another way.
func Link(address string) string { return strings.Replace(address, Creds+"@", "", 1) }

var credentialsRe = regexp.MustCompile(`^[^\s:]+:\S+$`)

// Credentials reads the value of a variable, USERNAME:PASSWORD. As in an address, some characters may be escaped.
func Credentials(value string) (user, password string, ok bool) {
	if value = strings.TrimSpace(value); !credentialsRe.MatchString(value) {
		return "", "", false
	}
	user, password, _ = strings.Cut(value, ":")
	if x, err := url.PathUnescape(user); err == nil {
		user = x
	}
	if x, err := url.PathUnescape(password); err == nil {
		password = x
	}
	return user, password, true
}
