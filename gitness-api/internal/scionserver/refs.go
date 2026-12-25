package scionserver

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/core"
	"gitness-api/internal/db"
	"gitness-api/internal/gitn"
	"gitness-api/internal/gitx"
	"gitness-api/internal/scion"
)

// Ref is a branch.
type Ref struct {
	Name    string
	Target  scion.ID
	Version uint64
}

// Landed is a change of a branch.
type Landed struct {
	Change         scion.ChangeID
	Source, Result scion.ID
	Version        uint64
}

// Ref reads a branch, nil when it doesn't exist.
func (r *Repo) Ref(ctx context.Context, name string) (*Ref, error) {
	var b []byte
	var version int64
	err := r.q.QueryRow(ctx, `SELECT target, version FROM gitness_scion_refs WHERE project_id = $1 AND name = $2`, r.p.ID, name).Scan(&b, &version)
	if db.NotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	id, err := scion.ParseID(b)
	return &Ref{Name: name, Target: id, Version: uint64(max(version, 0))}, err // #nosec G115 -- not negative
}

func signed(v uint64) int64 { return int64(min(v, 1<<62)) } // #nosec G115 -- bounded

func noRef(name string) error { return scion.Errorf(scion.NotFound, "ref %q not found", name) }

var errBranch = scion.Invalid("invalid_ref_name", "a branch of scion has lowercase letters, digits, '.', '_', '-' and '/' only, and starts with a letter or a digit")

// move changes a branch. The moves of a same branch wait for each other, the ones of the others
// don't: only a conversion of the repository waits for all of them. f gives the new target from the current
// state (nil when the branch doesn't exist): the zero id deletes it, the same one changes nothing.
func (r *Repo) move(ctx context.Context, name string, f func(ctx context.Context, cur *Ref) (scion.ID, []Landed, error)) (version uint64, change core.RefChange, err error) {
	change = core.RefChange{Old: gitx.ZeroSHA, New: gitx.ZeroSHA, Ref: "refs/heads/" + name}
	if !scion.ValidRef(name) {
		return 0, change, errBranch
	}
	// The database has few connections: only the first of the line takes one.
	leave, err := r.s.lines.enter(ctx, fmt.Sprintf("%d:%s", r.p.ID, name))
	if err != nil {
		return 0, change, err
	}
	defer leave()
	for try := 1; ; try++ {
		err = r.within(ctx, func(tx pgx.Tx, in *contents) error {
			var err error
			version, change, err = r.moveIn(ctx, tx, in, name, f)
			return err
		})
		if try == 5 || !db.Deadlock(err) {
			return version, change, err
		}
		// Two branches were adding the same objects. What this try has added isn't there.
		r.objects, r.sets, r.pending = map[scion.ID]object{}, map[scion.ID]*Set{}, nil
		r.out, r.size, r.born, r.waiting, r.old = nil, 0, nil, nil, nil
	}
}

// within runs in a transaction, and shares what it has read once it has succeeded.
func (r *Repo) within(ctx context.Context, f func(tx pgx.Tx, in *contents) error) error {
	c, err := r.contents()
	if err != nil {
		return err
	}
	outer, git := r.q, r.git
	defer func() {
		r.q, r.git, r.tx = outer, git, false
		if err == nil {
			r.share(r.fresh...)
		}
		r.fresh = nil
	}()
	err = r.s.Tx(ctx, func(tx pgx.Tx) error {
		in := c.within(tx)
		r.q, r.tx, r.git.Native = tx, true, in
		return f(tx, in)
	})
	return err
}

func (r *Repo) moveIn(ctx context.Context, tx pgx.Tx, in *contents, name string, f func(ctx context.Context, cur *Ref) (scion.ID, []Landed, error)) (version uint64, change core.RefChange, err error) {
	change = core.RefChange{Old: gitx.ZeroSHA, New: gitx.ZeroSHA, Ref: "refs/heads/" + name}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, fmt.Sprintf("scion:%d:%s", r.p.ID, name)); err != nil {
		return version, change, err
	}
	var since time.Time
	if err := tx.QueryRow(ctx, `SELECT created_at FROM gitness_scion_repositories WHERE project_id = $1 FOR KEY SHARE`, r.p.ID).Scan(&since); err != nil {
		return version, change, err
	}
	if r.p.ScionSince != nil && !since.Equal(*r.p.ScionSince) {
		return version, change, scion.Errorf(scion.Unavailable, "the repository was converted meanwhile: try again")
	}
	cur, err := r.Ref(ctx, name)
	if err != nil {
		return version, change, err
	}
	var old []byte
	if cur != nil {
		version = cur.Version
		s, err := r.Set(ctx, cur.Target)
		if err != nil {
			return version, change, err
		}
		change.Old, old = s.SHA, cur.Target[:]
	}
	target, landed, err := f(ctx, cur)
	if err != nil {
		return version, change, err
	}
	if cur != nil && cur.Target == target || cur == nil && target.IsZero() {
		change.New = change.Old
		return version, change, nil
	}
	if cur == nil {
		// A branch which comes back goes on from its last version.
		if err := tx.QueryRow(ctx, `SELECT coalesce(max(version), 0) FROM gitness_scion_ref_log WHERE project_id = $1 AND name = $2`, r.p.ID, name).Scan(&version); err != nil {
			return version, change, err
		}
	}
	version++
	batch := &pgx.Batch{}
	var now []byte
	if target.IsZero() {
		batch.Queue(`DELETE FROM gitness_scion_refs WHERE project_id = $1 AND name = $2`, r.p.ID, name)
	} else {
		s, err := r.Set(ctx, target)
		if err != nil {
			return version, change, err
		}
		change.New, now = s.SHA, target[:]
		batch.Queue(`INSERT INTO gitness_scion_refs (project_id, name, target, version) VALUES ($1, $2, $3, $4)
			ON CONFLICT (project_id, name) DO UPDATE SET target = excluded.target, version = excluded.version, updated_at = now()`, r.p.ID, name, now, signed(version))
	}
	batch.Queue(`INSERT INTO gitness_scion_ref_log (project_id, name, version, old_target, new_target, principal, user_id) VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		r.p.ID, name, signed(version), old, now, r.by.Name, r.by.userID())
	for i := range landed {
		l := &landed[i]
		batch.Queue(`INSERT INTO gitness_scion_landed (project_id, ref, change_id, source, result, version) VALUES ($1, $2, $3, $4, $5, $6)`,
			r.p.ID, name, l.Change[:], l.Source[:], l.Result[:], signed(version))
	}
	if len(landed) > 0 { // their changes don't wait anymore
		var sources [][]byte
		for i := range landed {
			sources = append(sources, landed[i].Source[:])
		}
		batch.Queue(`DELETE FROM gitness_scion_waiting w USING gitness_scion_changesets c WHERE w.project_id = $1 AND c.project_id = $1 AND c.id = ANY($2) AND w.sha = c.git_sha`, r.p.ID, sources)
	}
	if err := tx.SendBatch(ctx, batch).Close(); err != nil {
		return version, change, err
	}
	to := change.New
	if target.IsZero() {
		to = ""
	}
	return version, change, in.Move(ctx, []gitn.Update{{Ref: change.Ref, New: to}})
}

// CreateRef adds a branch.
func (r *Repo) CreateRef(ctx context.Context, name string, target scion.ID) (uint64, core.RefChange, error) {
	return r.move(ctx, name, func(ctx context.Context, cur *Ref) (scion.ID, []Landed, error) {
		if cur != nil {
			return target, nil, scion.Invalid("ref_exists", "ref %q already exists", name)
		}
		_, err := r.Set(ctx, target)
		return target, nil, err
	})
}

func mismatch(cur *Ref, expected uint64) error {
	return &scion.Error{Code: scion.RefVersionMismatch, Message: fmt.Sprintf("ref %q is at version %d, expected %d", cur.Name, cur.Version, expected), Payload: scion.RefState{Version: cur.Version, Target: cur.Target}}
}

// UpdateRef moves a branch which is still at the expected version.
func (r *Repo) UpdateRef(ctx context.Context, name string, expected uint64, target scion.ID, force bool) (uint64, core.RefChange, error) {
	return r.move(ctx, name, func(ctx context.Context, cur *Ref) (scion.ID, []Landed, error) {
		if cur == nil {
			return target, nil, noRef(name)
		}
		if cur.Version != expected {
			return target, nil, mismatch(cur, expected)
		}
		l, err := r.Sets(ctx, target, cur.Target)
		if err != nil {
			return target, nil, err
		}
		if l[target] == nil {
			return target, nil, missing("changeset", target)
		}
		if !force && !r.ancestor(ctx, l[cur.Target], l[target]) {
			return target, nil, scion.Errorf(scion.NotFastForward, "the update of %q is not a fast-forward", name)
		}
		return target, nil, nil
	})
}

// DeleteRef removes a branch.
func (r *Repo) DeleteRef(ctx context.Context, name string, expected uint64) (core.RefChange, error) {
	_, change, err := r.move(ctx, name, func(_ context.Context, cur *Ref) (scion.ID, []Landed, error) {
		if cur == nil {
			return scion.ID{}, nil, noRef(name)
		}
		if cur.Version != expected {
			return scion.ID{}, nil, mismatch(cur, expected)
		}
		return scion.ID{}, nil, nil
	})
	return change, err
}

// landings reads what already landed on a branch, among these changes.
func (r *Repo) landings(ctx context.Context, name string, changes []scion.ChangeID) (map[scion.ChangeID]Landed, error) {
	var ids [][]byte
	for i := range changes {
		ids = append(ids, changes[i][:])
	}
	rows, err := r.q.Query(ctx, `SELECT x.change_id, x.source, x.result, x.version FROM unnest($3::bytea[]) k (v)
		CROSS JOIN LATERAL (SELECT * FROM gitness_scion_landed WHERE project_id = $1 AND ref = $2 AND change_id = k.v LIMIT 1) x`, r.p.ID, name, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[scion.ChangeID]Landed{}
	for rows.Next() {
		var c, s, t []byte
		var version int64
		if err := rows.Scan(&c, &s, &t, &version); err != nil {
			return nil, err
		}
		l := Landed{Version: uint64(max(version, 0))} // #nosec G115 -- not negative
		copy(l.Change[:], c)
		copy(l.Source[:], s)
		copy(l.Result[:], t)
		out[l.Change] = l
	}
	return out, rows.Err()
}

// Result is a branch after a landing.
type Result struct {
	Target  scion.ID
	Version uint64
	Landed  []Landed
	Change  core.RefChange
}

// try lands without keeping anything, before the branch is locked: a conflict doesn't make the other
// landings wait, and what is needed is then in the cache.
func (r *Repo) try(ctx context.Context, name string, head scion.ID, allowEmpty bool) error {
	d := r.s.Open(r.p, r.by)
	defer d.Close()
	d.dry, d.texts = true, map[scion.ID][]byte{}
	cur, err := d.Ref(ctx, name)
	if err != nil || cur == nil {
		return err
	}
	l, err := d.Sets(ctx, cur.Target, head)
	if err != nil || l[cur.Target] == nil || l[head] == nil {
		return err
	}
	_, _, _, err = d.stack(ctx, name, l[cur.Target], l[head], allowEmpty)
	return err
}

// Land rebases a change, and the ones below which aren't there yet, on a branch. create makes the
// branch when it doesn't exist, which the protocol leaves to CreateRef.
func (r *Repo) Land(ctx context.Context, name string, head scion.ID, allowEmpty, create bool) (*Result, error) {
	if err := r.try(ctx, name, head, allowEmpty); err != nil {
		return nil, err
	}
	out := &Result{}
	version, change, err := r.move(ctx, name, func(ctx context.Context, cur *Ref) (scion.ID, []Landed, error) {
		top, err := r.Set(ctx, head)
		if err != nil {
			return head, nil, err
		}
		if cur == nil {
			if !create {
				return head, nil, noRef(name)
			}
			out.Target = head
			return head, nil, nil
		}
		tip, err := r.Set(ctx, cur.Target)
		if err != nil {
			return head, nil, err
		}
		var fresh []Landed
		out.Target, out.Landed, fresh, err = r.stack(ctx, name, tip, top, allowEmpty)
		return out.Target, fresh, err
	})
	out.Version, out.Change = version, change
	for i := range out.Landed {
		if out.Landed[i].Version == 0 {
			out.Landed[i].Version = version
		}
	}
	return out, err
}

// above lists the changesets of a stack which aren't on a branch yet, the oldest first.
func (r *Repo) above(ctx context.Context, tip, top *Set) (stack []*Set, changes []scion.ChangeID, err error) {
	for s := top; !r.ancestor(ctx, s, tip); {
		if len(s.Parents) > 1 {
			return nil, nil, scion.Invalid("merge_in_stack", "%s has several parents: it can't be landed", s.ID.Short())
		}
		if slices.Contains(changes, s.Change) {
			return nil, nil, scion.Invalid("duplicate", "the change %s is twice in the stack", s.Change)
		}
		stack, changes = append(stack, s), append(changes, s.Change)
		if len(s.Parents) == 0 {
			break
		}
		if s, err = r.Set(ctx, s.Parents[0]); err != nil {
			return nil, nil, err
		}
	}
	slices.Reverse(stack)
	slices.Reverse(changes)
	return stack, changes, nil
}

func (r *Repo) stack(ctx context.Context, name string, tip, top *Set, allowEmpty bool) (target scion.ID, all, fresh []Landed, err error) {
	stack, changes, err := r.above(ctx, tip, top)
	if err != nil {
		return target, nil, nil, err
	}
	if len(stack) == 0 {
		// Already there as it is.
		stack, changes = []*Set{top}, []scion.ChangeID{top.Change}
		done, err := r.landings(ctx, name, changes)
		if l, ok := done[top.Change]; ok && err == nil {
			return tip.ID, []Landed{l}, nil, nil
		}
		return tip.ID, nil, nil, err
	}
	done, err := r.landings(ctx, name, changes)
	if err != nil {
		return target, nil, nil, err
	}
	onto := tip
	for _, s := range stack {
		if l, ok := done[s.Change]; ok {
			if l.Source != s.ID && l.Result != s.ID {
				return target, nil, nil, &scion.Error{Code: scion.AlreadyLanded, Message: fmt.Sprintf("the change %s already landed on %q", s.Change, name),
					Payload: scion.Landed{Change: l.Change, Source: l.Source, Result: l.Result, Version: l.Version}}
			}
			all = append(all, l)
			continue
		}
		next := s
		if len(s.Parents) == 0 {
			return target, nil, nil, scion.Invalid("multi_parent", "a changeset without a parent can't be landed")
		}
		if next, err = r.rebase(ctx, s, onto, allowEmpty); err != nil {
			return target, nil, nil, err
		}
		l := Landed{Change: s.Change, Source: s.ID, Result: next.ID}
		all, fresh, onto = append(all, l), append(fresh, l), next
	}
	return onto.ID, all, fresh, nil
}

// LogEntry is a move of a branch.
type LogEntry struct {
	Version   uint64
	Old, New  []byte
	Principal string
	At        time.Time
	Landed    []Landed
}

// RefLog lists the moves of a branch, the oldest first. from is the first version to give.
func (r *Repo) RefLog(ctx context.Context, name string, from uint64, limit int) ([]LogEntry, error) {
	rows, err := r.q.Query(ctx, `SELECT version, old_target, new_target, principal, at FROM gitness_scion_ref_log
		WHERE project_id = $1 AND name = $2 AND version >= $3 ORDER BY version LIMIT $4`, r.p.ID, name, signed(from), limit)
	if err != nil {
		return nil, err
	}
	var out []LogEntry
	var version int64
	var e LogEntry
	if _, err := pgx.ForEachRow(rows, []any{&version, &e.Old, &e.New, &e.Principal, &e.At}, func() error {
		e.Version = uint64(max(version, 0)) // #nosec G115 -- not negative
		out = append(out, e)
		e = LogEntry{}
		return nil
	}); err != nil || len(out) == 0 {
		return nil, err
	}
	rows, err = r.q.Query(ctx, `SELECT change_id, source, result, version FROM gitness_scion_landed WHERE project_id = $1 AND ref = $2 AND version BETWEEN $3 AND $4 ORDER BY version`,
		r.p.ID, name, signed(out[0].Version), signed(out[len(out)-1].Version))
	if err != nil {
		return nil, err
	}
	var c, s, t []byte
	_, err = pgx.ForEachRow(rows, []any{&c, &s, &t, &version}, func() error {
		l := Landed{Version: uint64(max(version, 0))} // #nosec G115 -- not negative
		copy(l.Change[:], c)
		copy(l.Source[:], s)
		copy(l.Result[:], t)
		if i := slices.IndexFunc(out, func(e LogEntry) bool { return e.Version == l.Version }); i >= 0 {
			out[i].Landed = append(out[i].Landed, l)
		}
		return nil
	})
	return out, err
}

var (
	suffix  = regexp.MustCompile(`([~^])([0-9]*)$`)
	atVer   = regexp.MustCompile(`^(.+)@([0-9]{1,18})$`)
	gitSpec = regexp.MustCompile(`^git:([0-9a-f]{40})$`)
)

func badRevision(rev string) error {
	return scion.Invalid("invalid_revision", "%q isn't a revision", rev)
}

// Resolve finds the changeset of a revision: an id or its beginning, a branch, branch@version,
// git:commit, then ~n and ^n.
func (r *Repo) Resolve(ctx context.Context, rev string) (*Set, error) {
	base := rev
	var steps [][]string
	for m := suffix.FindStringSubmatch(base); m != nil; m = suffix.FindStringSubmatch(base) {
		steps = append(steps, m)
		base = strings.TrimSuffix(base, m[0])
	}
	s, err := r.resolveBase(ctx, base)
	if err != nil {
		return nil, err
	}
	slices.Reverse(steps)
	for _, m := range steps {
		n := 1
		if m[2] != "" {
			if n, err = strconv.Atoi(m[2]); err != nil || n > 1_000_000 {
				return nil, badRevision(rev)
			}
		}
		times, parent := n, 0
		if m[1] == "^" {
			if times, parent = 1, n-1; n == 0 {
				return nil, badRevision(rev)
			}
		}
		for range times {
			if parent >= len(s.Parents) {
				return nil, scion.Errorf(scion.NotFound, "%q goes before the first changeset", rev)
			}
			if s, err = r.Set(ctx, s.Parents[parent]); err != nil {
				return nil, err
			}
		}
	}
	return s, nil
}

func (r *Repo) resolveBase(ctx context.Context, rev string) (*Set, error) {
	if m := gitSpec.FindStringSubmatch(rev); m != nil {
		l, err := r.BySHA(ctx, m[1])
		if err == nil && l[m[1]] == nil {
			err = scion.Errorf(scion.NotFound, "no changeset comes from the commit %s", m[1])
		}
		return l[m[1]], err
	}
	if m := atVer.FindStringSubmatch(rev); m != nil && scion.ValidRef(m[1]) {
		id, err := r.At(ctx, m[1], uint64(number(m[2]))) // #nosec G115 -- digits
		if err != nil {
			return nil, err
		}
		return r.Set(ctx, id)
	}
	if len(rev) == 66 && strings.HasPrefix(rev, "c1") {
		id, err := scion.ParseText(rev)
		if err != nil {
			return nil, err
		}
		return r.Set(ctx, id)
	}
	if scion.ValidRef(rev) {
		if ref, err := r.Ref(ctx, rev); err != nil {
			return nil, err
		} else if ref != nil {
			return r.Set(ctx, ref.Target)
		}
	}
	if hex, ok := strings.CutPrefix(rev, "c1"); ok && len(hex) >= 8 && len(hex) < 64 && scion.IsHex(hex) {
		var low, high scion.ID
		for i, fill := range []string{"0", "f"} {
			id, err := scion.ParseText("c1" + hex + strings.Repeat(fill, 64-len(hex)))
			if err != nil {
				return nil, err
			}
			if i == 0 {
				low = id
			} else {
				high = id
			}
		}
		rows, err := core.Col[[]byte](ctx, r.q, `SELECT id FROM gitness_scion_changesets WHERE project_id = $1 AND id BETWEEN $2 AND $3 ORDER BY id LIMIT 16`, r.p.ID, low[:], high[:])
		if err != nil {
			return nil, err
		}
		var ids []scion.ID
		for _, b := range rows {
			id, err := scion.ParseID(b)
			if err != nil {
				return nil, err
			}
			ids = append(ids, id)
		}
		switch len(ids) {
		case 0:
			return nil, scion.Errorf(scion.NotFound, "no changeset starts with %s", rev)
		case 1:
			return r.Set(ctx, ids[0])
		}
		return nil, &scion.Error{Code: scion.InvalidArgument, Message: fmt.Sprintf("%s is the beginning of several changesets", rev), Payload: ids}
	}
	if set, err := r.Tag(ctx, rev); set != nil || err != nil {
		return set, err
	}
	if !scion.ValidRef(rev) {
		return nil, badRevision(rev)
	}
	return nil, noRef(rev)
}

// Tag is the changeset of a tag, nil when there's none. The protocol of scion has branches only: its clients
// read a tag by its name, where they would give a branch, and a branch of the same name comes first.
func (r *Repo) Tag(ctx context.Context, name string) (*Set, error) {
	sha := r.git.Ref(ctx, "refs/tags/"+name)
	if sha == "" {
		return nil, nil
	}
	l, err := gitn.Repo{DB: r.git.Native}.CommitsOf(ctx, []string{sha})
	if err != nil || len(l) == 0 {
		return nil, err // on a file or a directory
	}
	return r.Adopt(ctx, l[0])
}

// At is where a branch was.
func (r *Repo) At(ctx context.Context, name string, version uint64) (scion.ID, error) {
	b, err := core.One[[]byte](ctx, r.q, `SELECT new_target FROM gitness_scion_ref_log WHERE project_id = $1 AND name = $2 AND version = $3`, r.p.ID, name, signed(version))
	if err != nil {
		return scion.ID{}, err
	}
	if len(b) == 0 {
		return scion.ID{}, scion.Errorf(scion.NotFound, "ref %q has no version %d", name, version)
	}
	return scion.ParseID(b)
}
