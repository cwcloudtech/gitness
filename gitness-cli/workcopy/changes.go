package workcopy

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"gitness-cli/scion"
	pb "gitness-cli/scion/scionpb"
)

// ErrNothing is a commit without any change.
var ErrNothing = errors.New("nothing to commit")

// Done tells what a command made.
type Done struct {
	Changeset string `json:"changeset"`
	ChangeID  string `json:"change_id,omitempty"`
	Files     int    `json:"files"`
	Uploaded  int    `json:"uploaded"`
	Moved     int    `json:"moved,omitempty"`
	Version   uint64 `json:"version,omitempty"`
}

func newMeta(author, message string) scion.Meta {
	now := time.Now()
	_, zone := now.Zone()
	return scion.Meta{Author: []byte(author), AuthorTime: scion.Time{Seconds: now.Unix(), Zone: int64(zone / 60)}, Message: []byte(strings.TrimRight(message, "\n") + "\n")}
}

// record sends the files as a changeset on a parent, and makes it the base. more are changes of files the
// working copy doesn't have. onlyPaths limits the files.
func (c *Copy) record(ctx context.Context, parents []scion.ID, before map[string]file, more []scion.Change, onlyPaths []string, m scion.Meta, change scion.ChangeID, empty bool) (*Done, error) {
	now, err := c.now()
	if err != nil {
		return nil, err
	}
	if len(onlyPaths) > 0 { // the other files stay as they are in the base
		for _, x := range compare(c.Files, now) {
			if within(x.Path, onlyPaths) {
				continue
			}
			if old, ok := c.Files[x.Path]; ok {
				now[x.Path] = old
			} else {
				delete(now, x.Path)
			}
		}
	}
	var delta []scion.Change
	var ids []scion.ID
	where := map[scion.ID]string{}
	for _, x := range compare(before, now) {
		// The server may have another file there, which this would replace.
		if x.Old == nil && !c.has(x.Path) && (c.Rebase == nil || !slices.Contains(c.Rebase.Outside, x.Path)) {
			return nil, fmt.Errorf("%s isn't in the folders of this working copy: gitness scion sparse add %s", x.Path, path.Dir(x.Path))
		}
		delta = append(delta, scion.Change{Path: x.Path, File: x.New})
		if x.New != nil {
			ids, where[x.New.ID] = append(ids, x.New.ID), x.Path
		}
	}
	delta = append(delta, more...)
	slices.SortFunc(delta, func(a, b scion.Change) int { return strings.Compare(a.Path, b.Path) })
	if len(delta) == 0 && !empty {
		return nil, ErrNothing
	}
	sent, err := c.Remote.upload(ctx, ids, func(id scion.ID) ([]byte, error) { return c.read(where[id], now[where[id]].Mode) })
	if err != nil {
		return nil, err
	}
	id, err := c.Remote.create(ctx, parents, delta, m, change)
	if err != nil {
		return nil, err
	}
	c.Base, c.Files = id.String(), now
	return &Done{Changeset: c.Base, ChangeID: change.String(), Files: len(delta), Uploaded: sent}, c.Save()
}

// Commit makes a changeset of the changes, on top of the current one. During a rebase, it goes on with it.
func (c *Copy) Commit(ctx context.Context, author, message string, paths []string) (*Done, error) {
	if c.Rebase != nil {
		return c.carryOn(ctx)
	}
	if message == "" {
		return nil, errors.New("a message is needed: -m \"What changes\"")
	}
	var change scion.ChangeID
	_, _ = rand.Read(change[:])
	return c.record(ctx, []scion.ID{c.Head()}, c.Files, nil, paths, newMeta(author, message), change, false)
}

func (c *Copy) tree(ctx context.Context, id scion.ID) (map[string]file, error) {
	s, err := c.Remote.Changeset(ctx, id)
	if err != nil {
		return nil, err
	}
	l, err := c.Remote.Files(ctx, s.Root, c.Folders, trees(c.Files))
	out := map[string]file{}
	for p, i := range l {
		out[p] = known(i)
	}
	return out, err
}

// Amend makes a new revision of the current changeset: its change keeps the same id.
func (c *Copy) Amend(ctx context.Context, message string) (*Done, error) {
	if c.Rebase != nil {
		return nil, ErrConflicts
	}
	set, err := c.Remote.Changeset(ctx, c.Head())
	if err != nil {
		return nil, err
	}
	if len(set.Parents) != 1 {
		return nil, errors.New("only a changeset with one parent can be amended")
	}
	landed, err := c.landed(ctx, c.Head())
	if err != nil {
		return nil, err
	}
	if landed {
		return nil, fmt.Errorf("this changeset is already on %s: commit on top of it", c.Ref)
	}
	if l, err := c.Status(); err != nil {
		return nil, err
	} else if len(l) == 0 && message == "" {
		return nil, ErrNothing
	}
	e, err := c.Remote.entry(ctx, c.Head())
	if err != nil {
		return nil, err
	}
	if message != "" {
		e.author.Message = []byte(strings.TrimRight(message, "\n") + "\n")
	}
	before, err := c.tree(ctx, set.Parents[0])
	if err != nil {
		return nil, err
	}
	return c.record(ctx, set.Parents, before, c.outside(set.Delta), nil, e.author, set.Change, true)
}

func (c *Copy) isIn(ctx context.Context, id, tip scion.ID) (bool, error) {
	out, err := c.Remote.query.IsAncestor(ctx, &pb.IsAncestorRequest{A: id[:], B: tip[:]})
	return err == nil && out.Result, err
}

func (c *Copy) landed(ctx context.Context, id scion.ID) (bool, error) {
	tip, err := c.Remote.Resolve(ctx, c.Ref)
	if err != nil {
		if code(err, scion.NotFound) {
			return false, nil
		}
		return false, err
	}
	return c.isIn(ctx, id, tip)
}

// Stack lists the changesets of the working copy which aren't in another one, the oldest first.
func (c *Copy) Stack(ctx context.Context, tip scion.ID) ([]scion.ID, error) {
	var out []scion.ID
	for id := c.Head(); ; {
		in, err := c.isIn(ctx, id, tip)
		if err != nil {
			return nil, err
		}
		if in {
			slices.Reverse(out)
			return out, nil
		}
		s, err := c.Remote.Changeset(ctx, id)
		if err != nil {
			return nil, err
		}
		if len(s.Parents) != 1 {
			return nil, fmt.Errorf("%s is a merge: it can't be rebased", id.Short())
		}
		out, id = append(out, id), s.Parents[0]
	}
}

// RebaseOn moves the changesets of the working copy on another one.
func (c *Copy) RebaseOn(ctx context.Context, onto scion.ID) (*Done, error) {
	if err := c.clean(); err != nil {
		return nil, err
	}
	stack, err := c.Stack(ctx, onto)
	if err != nil {
		return nil, err
	}
	return c.move(ctx, c.Base, onto, stack)
}

// move rebases changesets one by one. from is where to go back.
func (c *Copy) move(ctx context.Context, from string, onto scion.ID, stack []scion.ID) (*Done, error) {
	for i, id := range stack {
		out, err := c.Remote.write.Rebase(ctx, &pb.RebaseRequest{Changeset: id[:], Onto: onto[:]})
		switch {
		case err == nil:
			if onto, err = scion.ParseID(out.ChangesetId); err != nil {
				return nil, err
			}
		case code(err, scion.EmptyChange): // what it changes is already there
		case code(err, scion.MergeConflict):
			return nil, c.pause(ctx, from, onto, stack[i:], err)
		default:
			return nil, err
		}
	}
	written, removed, err := c.Goto(ctx, onto)
	if err != nil {
		return nil, err
	}
	return &Done{Changeset: c.Base, Files: written + removed, Moved: len(stack)}, nil
}

// pause writes what could be merged and the conflicts, for a person to solve.
func (c *Copy) pause(ctx context.Context, from string, onto scion.ID, stack []scion.ID, reason error) error {
	var e *Error
	if !errors.As(reason, &e) || e.Conflicts == nil {
		return reason
	}
	if _, _, err := c.Goto(ctx, onto); err != nil {
		return err
	}
	// A change may touch files which this working copy doesn't have: they come for the time of the rebase.
	var outside []string
	for _, x := range e.Conflicts.CleanEntries {
		outside = append(outside, string(x.Path))
	}
	for _, x := range e.Conflicts.Conflicts {
		outside = append(outside, string(x.Path))
	}
	if outside = slices.DeleteFunc(outside, c.has); len(outside) > 0 {
		set, err := c.Remote.Changeset(ctx, onto)
		if err != nil {
			return err
		}
		if err := c.bring(ctx, set.Root, outside); err != nil {
			return errors.Join(err, c.leave(), c.Save())
		}
	}
	for _, x := range e.Conflicts.CleanEntries {
		p, i := string(x.Path), info(x.Entry)
		if err := c.take(ctx, p, i); err != nil {
			return err
		}
	}
	c.Rebase = &Rebase{From: from, Current: stack[0].String(), Outside: outside}
	for _, id := range stack[1:] {
		c.Rebase.Rest = append(c.Rebase.Rest, id.String())
	}
	for _, x := range e.Conflicts.Conflicts {
		p := string(x.Path)
		if err := safe(p); err != nil {
			return err
		}
		c.Rebase.Conflicts = append(c.Rebase.Conflicts, p)
		base, ours, theirs := info(x.Base), info(x.Ours), info(x.Theirs)
		switch x.Kind {
		case "modify_delete": // the version which still exists stays, to delete or to keep
			if ours == nil {
				if err := c.take(ctx, p, theirs); err != nil {
					return err
				}
			}
			continue
		case "content", "add_add":
		default: // the one of the target stays
			continue
		}
		if ours == nil || theirs == nil || ours.Mode == scion.Symlink || theirs.Mode == scion.Symlink {
			continue
		}
		var texts [3][]byte
		for i, side := range []*scion.Info{base, ours, theirs} {
			var err error
			if texts[i], err = c.Remote.blob(ctx, side); err != nil {
				return err
			}
		}
		if scion.Binary(texts[1]) || scion.Binary(texts[2]) {
			continue
		}
		if err := c.put(p, ours.Mode, scion.Marked(texts[0], texts[1], texts[2])); err != nil {
			return err
		}
	}
	return errors.Join(ErrConflicts, c.Save())
}

func (c *Copy) take(ctx context.Context, p string, i *scion.Info) error {
	if err := safe(p); err != nil {
		return err
	}
	if i == nil {
		return c.remove(p)
	}
	data, err := c.Remote.blob(ctx, i)
	if err != nil {
		return err
	}
	return c.put(p, i.Mode, data)
}

// Resolve marks files as solved.
func (c *Copy) Resolve(paths []string) (left []string, err error) {
	if c.Rebase == nil {
		return nil, errors.New("no rebase waits")
	}
	for _, p := range paths {
		i := slices.Index(c.Rebase.Conflicts, p)
		if i < 0 {
			return nil, fmt.Errorf("%s has no conflict", p)
		}
		c.Rebase.Conflicts = slices.Delete(c.Rebase.Conflicts, i, i+1)
	}
	return c.Rebase.Conflicts, c.Save()
}

func (c *Copy) carryOn(ctx context.Context) (*Done, error) {
	b := c.Rebase
	if len(b.Conflicts) > 0 {
		return nil, fmt.Errorf("still in conflict: %s", strings.Join(b.Conflicts, ", "))
	}
	done := &Done{}
	if b.Current != "" {
		current, err := scion.ParseText(b.Current)
		if err != nil {
			return nil, err
		}
		e, err := c.Remote.entry(ctx, current)
		if err != nil {
			return nil, err
		}
		made, err := c.record(ctx, []scion.ID{c.Head()}, c.Files, nil, nil, e.author, e.change, false)
		if err != nil && !errors.Is(err, ErrNothing) {
			return nil, err
		}
		if made != nil {
			done = made
		}
		// The next ones are kept until they're moved: a failure doesn't lose them.
		b.Current = ""
		if err := c.Save(); err != nil {
			return nil, err
		}
	}
	if len(b.Rest) > 0 {
		var rest []scion.ID
		for _, s := range b.Rest {
			id, err := scion.ParseText(s)
			if err != nil {
				return nil, err
			}
			rest = append(rest, id)
		}
		moved, err := c.move(ctx, b.From, c.Head(), rest)
		if err != nil {
			return nil, err
		}
		done = moved
	}
	done.Changeset, c.Rebase = c.Base, nil
	return done, errors.Join(c.leave(), c.Save())
}

// Abort goes back to where the rebase began. The changes made to solve it are lost.
func (c *Copy) Abort(ctx context.Context) error {
	if c.Rebase == nil {
		return errors.New("no rebase waits")
	}
	from, err := scion.ParseText(c.Rebase.From)
	if err != nil {
		return err
	}
	if err := c.discard(ctx); err != nil {
		return err
	}
	c.Rebase = nil
	_, _, err = c.Goto(ctx, from)
	return err
}

// discard puts the files back as they are in the current changeset.
func (c *Copy) discard(ctx context.Context) error {
	l, err := c.Status()
	if err != nil {
		return err
	}
	return c.restore(ctx, l)
}

// Restore gives up the changes of some files.
func (c *Copy) Restore(ctx context.Context, paths []string) (int, error) {
	l, err := c.Status()
	if err != nil {
		return 0, err
	}
	l = slices.DeleteFunc(l, func(x Change) bool { return !within(x.Path, paths) })
	if err := c.restore(ctx, l); err != nil {
		return 0, err
	}
	return len(l), c.Save()
}

func (c *Copy) restore(ctx context.Context, l []Change) error {
	for _, x := range l { // first what is in the way
		if x.Old == nil {
			if err := c.remove(x.Path); err != nil {
				return err
			}
		}
	}
	for _, x := range l {
		if x.Old == nil {
			continue
		}
		if err := c.take(ctx, x.Path, x.Old); err != nil {
			return err
		}
		f := c.Files[x.Path]
		c.stamp(x.Path, &f)
		c.Files[x.Path] = f
	}
	return nil
}

// Land puts the changesets of the working copy on a branch, then follows it.
func (c *Copy) Land(ctx context.Context, ref string) (*Done, error) {
	if err := c.clean(); err != nil {
		return nil, err
	}
	head := c.Head()
	if tip, err := c.Remote.Resolve(ctx, ref); err == nil {
		if there, err := c.isIn(ctx, head, tip); err != nil || there {
			return &Done{Changeset: head.String()}, err
		}
	} else if !code(err, scion.NotFound) {
		return nil, err
	}
	out, err := c.Remote.write.Land(ctx, &pb.LandRequest{Ref: ref, Head: head[:]})
	if code(err, scion.MergeConflict) {
		return nil, fmt.Errorf("%s has other changes of the same lines: gitness scion rebase --onto %s", ref, ref)
	}
	if err != nil {
		return nil, err
	}
	target, err := scion.ParseID(out.Target)
	if err != nil {
		return nil, err
	}
	written, removed, err := c.Goto(ctx, target)
	return &Done{Changeset: target.String(), Files: written + removed, Moved: len(out.Landed), Version: out.Version}, err
}

// Show gives a changeset with its patches, against its first parent.
func (r *Remote) Show(ctx context.Context, id scion.ID) (*Entry, []Patch, error) {
	e, err := r.entry(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	var parent scion.ID
	if len(e.Parents) > 0 {
		if parent, err = scion.ParseText(e.Parents[0]); err != nil {
			return nil, nil, err
		}
	}
	l, err := r.Compare(ctx, parent, id)
	return e, l, err
}
