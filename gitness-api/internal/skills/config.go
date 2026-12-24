package skills

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	// LockPath tells which skills were installed, and from where: only these are replaced or
	// removed, as long as nobody changed them.
	LockPath = ".gitness/skills.lock"

	// MaxConfig is the size of a configuration.
	MaxConfig = 64 << 10

	maxSources = 20
)

// ConfigPaths are the names of the configuration, the first one is given to a new one. It's the
// file of pollen (https://github.com/groupbees/pollen), in the version 2 of its format.
var ConfigPaths = []string{"pollen.yaml", "pollen.yml"}

// The directories of the skills of the agents: Claude Code has its own, the others share one.
const (
	commonDir = ".agents/skills"
	claudeDir = ".claude/skills"
)

// instructions are the files which the agents read first. The first one lists the skills, the
// others send there: each agent has its own habit.
var instructions = []string{"AGENTS.md", "AGENT.md", "CLAUDE.md", "GEMINI.md", ".github/copilot-instructions.md"}

// words is one value, or a list.
type words []string

func (w *words) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		*w = words{n.Value}
		return nil
	}
	return n.Decode((*[]string)(w))
}

// destination is where the skills of an entry go.
type destination struct {
	Clients words `yaml:"clients"`
	Targets words `yaml:"targets"`
}

func (d destination) check() error {
	if len(d.Clients) > 0 && len(d.Targets) > 0 {
		return refuse("clients and targets can't be used together")
	}
	for _, c := range d.Clients {
		if c != "all" && c != "claude-code" && c != "opencode" {
			return refuse("the client %q is unknown: all, claude-code or opencode", c)
		}
	}
	return nil
}

// Dirs are the directories of the skills which no entry describes.
func (c *Config) Dirs() []string { return c.dirs(destination{}) }

// dirs are the directories of the repository, the first one holds the skills. The targets out
// of the repository only make sense on a computer: there may be none left.
func (c *Config) dirs(d destination) []string {
	var out []string
	if len(d.Targets) > 0 {
		for _, t := range d.Targets {
			if t = path.Clean(t); safePath(t) && t[0] != '~' && t != ".gitness" && !strings.HasPrefix(t, ".gitness/") && !slices.Contains(out, t) {
				out = append(out, t)
			}
		}
		return out
	}
	clients := d.Clients
	if len(clients) == 0 {
		clients = c.Clients
	}
	all := len(clients) == 0 || slices.Contains(clients, "all")
	if all || slices.Contains(clients, "opencode") {
		out = append(out, commonDir)
	}
	if all || slices.Contains(clients, "claude-code") {
		out = append(out, claudeDir)
	}
	return out
}

// Config is a pollen.yaml.
type Config struct {
	Version   int         `yaml:"version"`
	Clients   words       `yaml:"clients"`
	Repos     []Repo      `yaml:"repos"`
	Discovery []Discovery `yaml:"discovery"`
}

// Repo is a git repository, or "local" for the one of the file.
type Repo struct {
	Repo     string      `yaml:"repo"`
	Revision string      `yaml:"revision"`
	Skills   []Entry     `yaml:"skills"`
	Agents   []yaml.Node `yaml:"agents"` // read by pollen only
}

// Entry is a directory of a repository.
type Entry struct {
	Path        string `yaml:"path"`
	Recurse     bool   `yaml:"recurse"`
	Exclude     string `yaml:"exclude"`
	destination `yaml:",inline"`

	exclude *regexp.Regexp
}

// Discovery is an address which publishes its skills.
type Discovery struct {
	URL     string `yaml:"url"`
	Exclude string `yaml:"exclude"`
	Skills  []struct {
		Name   string `yaml:"name"`
		Digest string `yaml:"digest"`
	} `yaml:"skills"`
	destination `yaml:",inline"`

	exclude *regexp.Regexp
}

const local = "local"

// Local tells whether it's the repository of the file itself.
func (r Repo) Local() bool { return r.Repo == local }

func (r Repo) String() string {
	if r.Revision == "" {
		return r.Repo
	}
	return r.Repo + " (" + r.Revision + ")"
}

var (
	refRe    = regexp.MustCompile(`^\w[\w./+-]*$`)
	digestRe = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
)

// ParseConfig reads a configuration and refuses what isn't understood.
func ParseConfig(raw []byte) (*Config, error) {
	if len(raw) > MaxConfig {
		return nil, refuse("%s is larger than %d KiB", ConfigPaths[0], MaxConfig>>10)
	}
	var c Config
	if len(bytes.TrimSpace(raw)) == 0 {
		return &c, nil
	}
	d := yaml.NewDecoder(bytes.NewReader(raw))
	d.KnownFields(true)
	err := d.Decode(&c)
	if err != nil && !errors.Is(err, io.EOF) {
		var head struct {
			Version int `yaml:"version"`
		}
		if yaml.Unmarshal(raw, &head) != nil || head.Version == 2 {
			return nil, refuse("%s: %s", ConfigPaths[0], strings.TrimPrefix(strings.Join(strings.Fields(err.Error()), " "), "yaml: "))
		}
		c.Version = head.Version
	}
	if c.Version != 2 && err != nil || c.Version != 2 && c.Version != 0 || c.Version == 0 && len(c.Repos)+len(c.Discovery) > 0 {
		return nil, refuse("%s must start with \"version: 2\". `pollen config migrate` converts an older one", ConfigPaths[0])
	}
	if len(c.Repos)+len(c.Discovery) > maxSources {
		return nil, refuse("%s has more than %d sources", ConfigPaths[0], maxSources)
	}
	if err := (destination{Clients: c.Clients}).check(); err != nil {
		return nil, refuse("%s: %v", ConfigPaths[0], err)
	}
	for i := range c.Repos {
		if err := c.Repos[i].check(); err != nil {
			return nil, refuse("%s, repos, entry %d: %v", ConfigPaths[0], i+1, err)
		}
	}
	for i := range c.Discovery {
		if err := c.Discovery[i].check(); err != nil {
			return nil, refuse("%s, discovery, entry %d: %v", ConfigPaths[0], i+1, err)
		}
	}
	return &c, nil
}

func compile(pattern string) (*regexp.Regexp, error) {
	if pattern == "" {
		return nil, nil
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil, refuse("the regular expression %q is invalid", pattern)
	}
	return re, nil
}

func (r *Repo) check() error {
	if r.Repo == "" {
		return refuse("repo is missing")
	}
	if len(r.Skills)+len(r.Agents) == 0 {
		return refuse("skills is missing")
	}
	if r.Local() {
		if r.Revision != "" {
			return refuse("a local repo has no revision")
		}
	} else {
		if r.Revision == "" {
			return refuse("revision is missing: a tag, a branch or a commit")
		}
		if !refRe.MatchString(r.Revision) || strings.Contains(r.Revision, "..") {
			return refuse("the revision %q is invalid", r.Revision)
		}
		if err := checkAddress(r.Repo); err != nil {
			return err
		}
	}
	for i := range r.Skills {
		e := &r.Skills[i]
		if e.Path == "" {
			return refuse("path is missing")
		}
		if e.Path = path.Clean(e.Path); e.Path != "." && !safePath(e.Path) {
			return refuse("the path %q is invalid", e.Path)
		}
		var err error
		if e.exclude, err = compile(e.Exclude); err != nil {
			return err
		}
		if err := e.destination.check(); err != nil {
			return err
		}
	}
	return nil
}

func (d *Discovery) check() error {
	if err := checkAddress(d.URL); err != nil {
		return err
	}
	if u, err := url.Parse(d.URL); err != nil || strings.Trim(u.Path, "/") != "" {
		return refuse("%q must only have a host: the path is always %s", d.URL, wellKnownPath)
	}
	if d.Exclude != "" && len(d.Skills) > 0 {
		return refuse("skills and exclude can't be used together")
	}
	for _, k := range d.Skills {
		if err := CheckName(k.Name); err != nil {
			return err
		}
		if k.Digest != "" && !digestRe.MatchString(k.Digest) {
			return refuse("the digest of %s must be sha256: and 64 hexadecimal digits", k.Name)
		}
	}
	var err error
	if d.exclude, err = compile(d.Exclude); err != nil {
		return err
	}
	return d.destination.check()
}

func checkAddress(address string) error {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Hostname() == "" || u.RawQuery != "" || u.Fragment != "" {
		return refuse("%q must be an http or https address", address)
	}
	if u.User != nil { // the file is for everyone who reads the repository
		return refuse("an address can't hold a credential")
	}
	return nil
}

// Lock is a .gitness/skills.lock.
type Lock struct {
	Skills []Locked `json:"skills"`
}

// Locked is an installed skill. Revision is a commit, or the digest which the index gave.
type Locked struct {
	Name     string   `json:"name"`
	Path     string   `json:"path"`
	Links    []string `json:"links,omitempty"` // the other directories which send there
	Source   string   `json:"source"`
	Revision string   `json:"revision,omitempty"`
	Digest   string   `json:"digest"`
}

// ParseLock reads a lock, empty when there is none.
func ParseLock(raw []byte) (Lock, error) {
	var l Lock
	if len(bytes.TrimSpace(raw)) == 0 {
		return l, nil
	}
	if json.Unmarshal(raw, &l) != nil {
		return l, refuse("%s is invalid: delete it, or take back its last version", LockPath)
	}
	for _, k := range l.Skills {
		if CheckName(k.Name) != nil || !safePath(k.Path) || slices.ContainsFunc(k.Links, func(p string) bool { return !safePath(p) }) {
			return l, refuse("%s has an invalid skill: %q", LockPath, k.Name)
		}
	}
	return l, nil
}

// Bytes is the file.
func (l Lock) Bytes() []byte {
	raw, _ := json.MarshalIndent(l, "", "  ") // only strings
	return append(raw, '\n')
}
