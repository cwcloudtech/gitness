package skills

import (
	"context"
	"path"
	"slices"
	"strings"

	"gitness-api/internal/gitx"
)

// Local is a skill of a repository.
type Local struct {
	Name, Description string
	Path              string   // its directory
	Dirs              []string // where the agents look for it: a link sends to Path from the others
	From              *Locked  // where it was installed from, nil for the project's own
	Broken            string   // why the agents won't read it
}

// Workspace is the skills of a repository at a commit, and what changes in them.
type Workspace struct {
	Config *Config
	// ConfigPath is the name of the configuration, "" when the repository has none.
	ConfigPath string
	Skills     []Local

	repo    gitx.Repo
	sha     string
	entries []gitx.TreeEntry
	links   []string // the directories which hold a link
	remove  []string
	write   map[string]gitx.NewFile
}

// Change is what an installation did of a skill: added, updated, unchanged, removed, or kept
// when the project has its own version.
type Change struct {
	Name   string `json:"name"`
	Source string `json:"source"`
	Status string `json:"status"`
}

// Open reads the skills of a commit, "" in an empty repository.
func Open(ctx context.Context, repo gitx.Repo, sha string) (*Workspace, error) {
	w := &Workspace{repo: repo, sha: sha, write: map[string]gitx.NewFile{}}
	if sha != "" {
		var err error
		if w.entries, err = repo.Tree(ctx, sha, "", true); err != nil {
			return nil, err
		}
	}
	text, err := w.ConfigText(ctx)
	if err != nil {
		return nil, err
	}
	if w.Config, err = ParseConfig([]byte(text)); err != nil {
		return nil, err
	}
	return w, w.scan(ctx)
}

// ConfigText is the configuration as it's written, and finds its name.
func (w *Workspace) ConfigText(ctx context.Context) (string, error) {
	for _, p := range ConfigPaths {
		if isFile(w.entry(p)) {
			w.ConfigPath = p
			raw, err := w.read(ctx, p, MaxConfig)
			return string(raw), err
		}
	}
	return "", nil
}

// Configure changes the configuration. The file goes away with an empty text.
func (w *Workspace) Configure(ctx context.Context, text string) error {
	c, err := ParseConfig([]byte(text))
	if err != nil {
		return err
	}
	w.Config = c
	switch text = strings.TrimSpace(text); {
	case text != "":
		if w.ConfigPath == "" {
			w.ConfigPath = ConfigPaths[0]
		}
		w.put(w.ConfigPath, []byte(text+"\n"), false)
	case w.ConfigPath != "":
		w.remove, w.ConfigPath = append(w.remove, w.ConfigPath), ""
	}
	return w.scan(ctx)
}

func (w *Workspace) entry(p string) *gitx.TreeEntry {
	if i := slices.IndexFunc(w.entries, func(e gitx.TreeEntry) bool { return e.Path == p }); i >= 0 {
		return &w.entries[i]
	}
	return nil
}

func isFile(e *gitx.TreeEntry) bool { return e != nil && e.Type == "blob" && e.Mode != "120000" }

// read gives a file, nil when there is none.
func (w *Workspace) read(ctx context.Context, p string, limit int64) ([]byte, error) {
	e := w.entry(p)
	if !isFile(e) {
		return nil, nil
	}
	if e.Size > limit {
		return nil, refuse("%s is larger than %d KiB", p, limit>>10)
	}
	var b strings.Builder
	err := w.repo.CatFile(ctx, e.ID, &b)
	return append([]byte{}, b.String()...), err
}

// usable reports a directory where a file can be written: neither it nor a parent is a file or a link.
func (w *Workspace) usable(dir string) bool {
	for p := dir; p != "."; p = path.Dir(p) {
		if e := w.entry(p); e != nil && e.Type != "tree" {
			return false
		}
	}
	return true
}

func (w *Workspace) scan(ctx context.Context) error {
	w.Skills, w.links = nil, nil
	raw, err := w.read(ctx, LockPath, maxMain)
	if err != nil {
		return err
	}
	lock, err := ParseLock(raw)
	if err != nil {
		return err
	}
	// Those of the configuration first: the directories of the agents may only have copies of them.
	var places []Entry
	dirs := []string{commonDir, claudeDir}
	for _, r := range w.Config.Repos {
		if r.Local() {
			places = append(places, r.Skills...)
			for _, e := range r.Skills {
				dirs = append(dirs, w.Config.dirs(e.destination)...)
			}
		}
	}
	for _, l := range lock.Skills {
		for _, p := range append([]string{l.Path}, l.Links...) {
			dirs = append(dirs, path.Dir(p))
		}
	}
	slices.Sort(dirs)
	for _, dir := range slices.Compact(dirs) {
		places = append(places, Entry{Path: dir})
	}
	for _, place := range places {
		for _, at := range place.search(w.entries) {
			main, err := w.read(ctx, path.Join(at, Main), maxMain)
			if err != nil {
				return err
			}
			if isLink(main) {
				w.links = append(w.links, at)
				continue
			}
			k := Local{Name: path.Base(at), Path: at, Dirs: w.Config.dirs(place.destination)}
			if w.find(k.Name) != nil {
				continue // the same one in the directory of another agent
			}
			m, _, ok, err := Split(string(main))
			k.Description = strings.TrimSpace(m.Description)
			switch {
			case err != nil:
				k.Broken = err.Error()
			case !ok:
				k.Broken = "its " + Main + " has no head with a name and a description"
			case CheckName(k.Name) != nil:
				k.Broken = CheckName(k.Name).Error()
			case m.Name != k.Name:
				k.Broken = "its " + Main + " has another name than its directory"
			case CheckDescription(k.Description) != nil:
				k.Broken = CheckDescription(k.Description).Error()
			}
			if i := slices.IndexFunc(lock.Skills, func(l Locked) bool { return l.Path == at }); i >= 0 {
				files, err := readDir(ctx, w.repo, w.entries, at)
				if l := lock.Skills[i]; err == nil && (Skill{Files: sorted(files)}).Digest() == l.Digest {
					k.From, k.Dirs = &l, []string{path.Dir(at)}
					for _, p := range l.Links {
						k.Dirs = append(k.Dirs, path.Dir(p))
					}
				}
			}
			w.Skills = append(w.Skills, k)
		}
	}
	return nil
}

func sorted(files []File) []File {
	slices.SortFunc(files, func(a, b File) int { return strings.Compare(a.Path, b.Path) })
	return files
}

func (w *Workspace) find(name string) *Local {
	if i := slices.IndexFunc(w.Skills, func(k Local) bool { return k.Name == name }); i >= 0 {
		return &w.Skills[i]
	}
	return nil
}

// Find gives a skill and its SKILL.md, nil when there is none with this name.
func (w *Workspace) Find(ctx context.Context, name string) (*Local, string, error) {
	k := w.find(name)
	if k == nil {
		return nil, "", nil
	}
	raw, err := w.read(ctx, k.Path+"/"+Main, maxMain)
	return k, string(raw), err
}

func (w *Workspace) put(p string, content []byte, executable bool) {
	w.write[p] = gitx.NewFile{Path: p, Content: content, Executable: executable}
}

func (w *Workspace) drop(name string) {
	w.Skills = slices.DeleteFunc(w.Skills, func(k Local) bool {
		if k.Name == name {
			w.remove = append(w.remove, k.Path)
		}
		return k.Name == name
	})
}

// home is the directory of a new skill of the project: the one which the configuration names for
// its own skills, else the one of the agents.
func (w *Workspace) home() (string, []string) {
	for _, r := range w.Config.Repos {
		for _, e := range r.Skills {
			if r.Local() && e.Path != "." && !isFile(w.entry(e.Path+"/"+Main)) {
				return e.Path, w.Config.dirs(e.destination)
			}
		}
	}
	dirs := w.Config.dirs(destination{})
	return dirs[0], dirs
}

func (w *Workspace) place(dir, name string) (string, error) {
	if !w.usable(dir + "/" + name) {
		return "", refuse("%s is a file or a link, the skills can't be written there", dir)
	}
	return dir + "/" + name, nil
}

// Remove deletes a skill, and tells whether it was there.
func (w *Workspace) Remove(name string) bool {
	found := w.find(name) != nil
	w.drop(name)
	return found
}

// Save writes a skill of the project, renamed from old when it's given. An installed one becomes
// the project's own: the next installation won't replace it.
func (w *Workspace) Save(ctx context.Context, old, name, description, body string) error {
	if err := CheckName(name); err != nil {
		return err
	}
	if err := CheckDescription(description); err != nil {
		return err
	}
	if err := CheckText(description + body); err != nil {
		return err
	}
	if len(body) > maxMain-maxDescription*8 {
		return refuse("the text of a skill has %d KiB at most", maxMain>>10)
	}
	var files []File
	last, text, err := w.Find(ctx, old)
	if err != nil {
		return err
	}
	if last != nil {
		if files, err = readDir(ctx, w.repo, w.entries, last.Path); err != nil {
			return err
		}
	}
	at, dirs := "", []string(nil)
	if last != nil && old == name {
		at, dirs = last.Path, last.Dirs
	} else if w.find(name) != nil {
		return refuse("there is already a skill named %s", name)
	} else {
		home, all := w.home()
		if at, err = w.place(home, name); err != nil {
			return err
		}
		dirs = all
	}
	w.drop(old)
	for _, f := range files {
		w.put(at+"/"+f.Path, f.Content, f.Executable)
	}
	w.put(at+"/"+Main, Render(name, description, body, text), false)
	w.Skills = append(w.Skills, Local{Name: name, Description: strings.TrimSpace(description), Path: at, Dirs: dirs})
	return nil
}

// Install puts the skills of the sources and of the groups in the place of those of the last time.
// The project's own win over those of the sources, which win over those of the groups.
func (w *Workspace) Install(list, groups []Found) ([]Change, error) {
	changes, before := []Change{}, map[string]Local{}
	for _, k := range slices.Clone(w.Skills) {
		if k.From != nil {
			before[k.Name] = k
			w.drop(k.Name)
		}
	}
	installed := map[string]bool{}
	for i, f := range append(slices.Clone(list), groups...) {
		if installed[f.Name] {
			if i < len(list) {
				return nil, refuse("several sources have a skill named %s: exclude it from one of them", f.Name)
			}
			continue
		}
		if len(f.Dirs) == 0 { // it's only for the computers of the users
			continue
		}
		installed[f.Name] = true
		if w.find(f.Name) != nil {
			changes = append(changes, Change{f.Name, f.Source, "kept"})
			continue
		}
		at, err := w.place(f.Dirs[0], f.Name)
		if err != nil {
			return nil, err
		}
		for _, file := range f.Files {
			w.put(at+"/"+file.Path, file.Content, file.Executable)
		}
		from := &Locked{Name: f.Name, Path: at, Source: f.Source, Revision: f.Revision, Digest: f.Digest()}
		w.Skills = append(w.Skills, Local{Name: f.Name, Description: f.Description, Path: at, Dirs: f.Dirs, From: from})
		status := "added"
		if old, ok := before[f.Name]; ok {
			status = "updated"
			if old.From.Digest == from.Digest {
				status = "unchanged"
			}
		}
		changes = append(changes, Change{f.Name, f.Source, status})
	}
	for name, k := range before {
		if !installed[name] {
			changes = append(changes, Change{name, k.From.Source, "removed"})
		}
	}
	slices.SortFunc(changes, func(a, b Change) int { return strings.Compare(a.Name, b.Name) })
	return changes, nil
}

// Commit writes the skills, the links to them and the lock. gitx.ErrEmpty when nothing changes.
func (w *Workspace) Commit(ctx context.Context, message string, by gitx.Signature) (string, error) {
	slices.SortFunc(w.Skills, func(a, b Local) int { return strings.Compare(a.Name, b.Name) })
	w.remove = append(w.remove, w.links...)
	var lock Lock
	var good []Local
	for _, k := range w.Skills {
		var links []string
		for _, dir := range k.Dirs {
			at := dir + "/" + k.Name
			if k.Broken != "" || at == k.Path || !w.usable(at) || w.entry(at) != nil && !slices.Contains(w.remove, at) {
				continue
			}
			w.put(at+"/"+Main, link(at+"/"+Main, k), false)
			links = append(links, at)
		}
		if k.From != nil {
			l := *k.From
			l.Links = links
			lock.Skills = append(lock.Skills, l)
		}
		if k.Broken == "" {
			good = append(good, k)
		}
	}
	if w.remove = append(w.remove, LockPath); len(lock.Skills) > 0 {
		w.put(LockPath, lock.Bytes(), false)
	}
	if err := w.instruct(ctx, good); err != nil {
		return "", err
	}
	files := make([]gitx.NewFile, 0, len(w.write))
	for _, f := range w.write {
		files = append(files, f)
	}
	return w.repo.Replace(ctx, w.sha, message, by, w.remove, files)
}

// instruct tells the agents about the skills in the files which they read first.
func (w *Workspace) instruct(ctx context.Context, list []Local) error {
	first := instructions[0]
	for i, at := range instructions {
		if e := w.entry(at); e != nil && !isFile(e) || !w.usable(path.Dir(at)) {
			continue // most often a link to the first one
		}
		raw, err := w.read(ctx, at, maxMain)
		if err != nil {
			return err
		}
		old, text := string(raw), ""
		switch {
		case len(list) == 0:
		case i == 0:
			text = listed(at, list)
		case strings.Contains(withBlock(old, ""), first):
			// it already sends there by itself
		default:
			text = pointer(at, first)
		}
		if text == "" && !strings.Contains(old, blockStart) {
			continue
		}
		if now := withBlock(old, text); now == "" {
			w.remove = append(w.remove, at)
		} else {
			w.put(at, []byte(now), false)
		}
	}
	return nil
}
