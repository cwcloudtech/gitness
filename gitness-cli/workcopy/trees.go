package workcopy

import (
	"cmp"
	"slices"
	"strings"

	"gitness-cli/scion"
)

// folder is a directory of the working copy, as it is in the current changeset.
type folder struct {
	files   []scion.Entry
	folders map[string]folder
}

func (f folder) each(dir string, do func(string, scion.Info)) {
	for _, x := range f.files {
		do(dir+x.Name, x.Info)
	}
	for name, x := range f.folders {
		x.each(dir+name+"/", do)
	}
}

// trees gives the directories of files by their id, which only depends on what is in them: a directory
// which has the same id on the server is the same, and doesn't need to be read there.
func trees(files map[string]file) map[scion.ID]folder {
	type entry struct {
		path string
		info scion.Info
	}
	l := make([]entry, 0, len(files))
	for p, f := range files {
		l = append(l, entry{p, f.info()})
	}
	slices.SortFunc(l, func(a, b entry) int { return cmp.Compare(a.path, b.path) })
	out := make(map[scion.ID]folder, len(files)/8)
	var build func(l []entry, skip int) (scion.ID, folder)
	build = func(l []entry, skip int) (scion.ID, folder) {
		f, t := folder{folders: map[string]folder{}}, scion.Tree{}
		for len(l) > 0 {
			name, _, inside := strings.Cut(l[0].path[skip:], "/")
			if !inside {
				e := scion.Entry{Name: name, Info: l[0].info}
				f.files, t.Entries, l = append(f.files, e), append(t.Entries, e), l[1:]
				continue
			}
			n, prefix := 1, l[0].path[:skip+len(name)+1]
			for n < len(l) && strings.HasPrefix(l[n].path, prefix) {
				n++
			}
			id, sub := build(l[:n], len(prefix))
			f.folders[name] = sub
			t.Entries, l = append(t.Entries, scion.Entry{Name: name, Info: scion.Info{Mode: scion.Dir, ID: id}}), l[n:]
		}
		slices.SortFunc(t.Entries, func(a, b scion.Entry) int { return cmp.Compare(a.Name, b.Name) })
		id := scion.HashID(scion.TreeKind, t.Encode())
		out[id] = f
		return id, f
	}
	if len(l) > 0 {
		build(l, 0)
	}
	return out
}
