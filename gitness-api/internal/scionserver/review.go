package scionserver

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"gitness-api/internal/core"
	"gitness-api/internal/gitn"
	"gitness-api/internal/gitx"
	"gitness-api/internal/scion"
)

// MergeOptions is how a merge request is merged.
type MergeOptions struct {
	Target, Head string // commits
	Branch       string
	// Squash makes one changeset of the stack, under this message and this author.
	Squash        bool
	SquashMessage string
	Author        gitx.Signature
	// Message is for a stack with merges: it can't be rebased, a merge changeset brings it.
	Message string
	By      gitx.Signature
}

// Merged is what the target branch gets.
type Merged struct {
	SHA, MergeSHA, SquashSHA string
	landed                   []Landed
}

// With gives the changes which land to the move of the branch which follows.
func (m *Merged) With(ctx context.Context) context.Context {
	return context.WithValue(ctx, landedKey{}, m.landed)
}

func byGit(s gitx.Signature, message string) scion.Meta {
	_, offset := time.Now().Zone()
	return scion.Meta{Author: []byte(s.Name + " <" + s.Email + ">"), AuthorTime: scion.Time{Seconds: time.Now().Unix(), Zone: int64(offset / 60)}, Message: []byte(strings.TrimRight(message, "\n") + "\n")}
}

func isCode(err error, code string) bool {
	var e *scion.Error
	return errors.As(err, &e) && e.Code == code
}

func subcode(err error, code scion.Subcode) bool {
	var e *scion.Error
	return errors.As(err, &e) && e.Payload == any(code)
}

func (r *Repo) both(ctx context.Context, target, head string) (tip, top *Set, err error) {
	if tip, err = r.Adopt(ctx, target); err == nil {
		top, err = r.Adopt(ctx, head)
	}
	return tip, top, err
}

func (r *Repo) merge(ctx context.Context, tip, top *Set, o MergeOptions) (*Merged, error) {
	stack, _, err := r.above(ctx, tip, top)
	if subcode(err, "merge_in_stack") || err == nil && len(stack) > 0 && len(stack[0].Parents) == 0 {
		return r.join(ctx, tip, top, o)
	}
	if err != nil {
		return nil, err
	}
	if o.Squash && len(stack) > 1 {
		return r.squash(ctx, tip, top, stack, o)
	}
	target, _, fresh, err := r.stack(ctx, o.Branch, tip, top, true)
	if err != nil {
		return nil, err
	}
	s, err := r.Set(ctx, target)
	if err != nil {
		return nil, err
	}
	return &Merged{SHA: s.SHA, landed: fresh}, nil
}

// join merges with two parents, or squashes a history with merges.
func (r *Repo) join(ctx context.Context, tip, top *Set, o MergeOptions) (*Merged, error) {
	if o.Squash {
		return r.squash(ctx, tip, top, []*Set{top}, o)
	}
	s, err := r.Merge(ctx, tip, top, byGit(o.By, o.Message), newChange())
	if err != nil {
		return nil, err
	}
	return &Merged{SHA: s.SHA, MergeSHA: s.SHA, landed: []Landed{{Change: top.Change, Source: top.ID, Result: s.ID}}}, nil
}

func (r *Repo) squash(ctx context.Context, tip, top *Set, stack []*Set, o MergeOptions) (*Merged, error) {
	delta, err := r.mergeDelta(ctx, tip, top)
	if err != nil {
		return nil, err
	}
	root, err := r.apply(ctx, tip.Root, delta)
	if err != nil {
		return nil, err
	}
	m := byGit(o.Author, o.SquashMessage)
	m.Creator = []byte(r.by.Name)
	s, err := r.save(ctx, scion.Changeset{Parents: []scion.ID{tip.ID}, Root: root, Change: top.Change, Delta: delta}, &m, "", r.by.userID())
	if err != nil {
		return nil, err
	}
	out := &Merged{SHA: s.SHA, SquashSHA: s.SHA}
	var changes []scion.ChangeID
	for _, x := range stack {
		changes = append(changes, x.Change)
	}
	done, err := r.landings(ctx, o.Branch, changes)
	for _, x := range stack {
		if _, ok := done[x.Change]; !ok {
			out.landed = append(out.landed, Landed{Change: x.Change, Source: x.ID, Result: s.ID})
		}
	}
	return out, err
}

func conflictOr(err error) error {
	if isCode(err, scion.MergeConflict) {
		return errors.Join(gitx.ErrConflict, err)
	}
	return Refusal(err)
}

// MergeRequest computes the merge of a branch: its changes are rebased on the target, as with
// scion land. WriteRef then moves the target. The error is gitx.ErrConflict when it can't be done.
func (s *Store) MergeRequest(ctx context.Context, p *core.Project, u *core.User, o MergeOptions) (*Merged, error) {
	r := s.Open(p, ByUser(u))
	defer r.Close()
	tip, top, err := r.both(ctx, o.Target, o.Head)
	if err != nil {
		return nil, Refusal(err)
	}
	out, err := r.merge(ctx, tip, top, o)
	return out, conflictOr(err)
}

// Conflicts tells whether a merge would fail (gitx.ErrConflict), without keeping anything of it.
func (s *Store) Conflicts(ctx context.Context, p *core.Project, target, head, branch string) error {
	r := s.Open(p, ByUser(nil))
	defer r.Close()
	tip, top, err := r.both(ctx, target, head)
	if err != nil {
		return Refusal(err)
	}
	r.dry, r.texts = true, map[scion.ID][]byte{}
	_, err = r.merge(ctx, tip, top, MergeOptions{Branch: branch})
	if err != nil && (isCode(err, scion.AmbiguousMergeBase) || isCode(err, scion.AlreadyLanded)) {
		return errors.Join(gitx.ErrConflict, err)
	}
	return conflictOr(err)
}

// RebaseBranch puts the changes of a branch on top of another commit, and gives the new head.
func (s *Store) RebaseBranch(ctx context.Context, p *core.Project, u *core.User, onto, head string) (string, error) {
	r := s.Open(p, ByUser(u))
	defer r.Close()
	tip, top, err := r.both(ctx, onto, head)
	if err != nil {
		return "", Refusal(err)
	}
	stack, _, err := r.above(ctx, tip, top)
	if err != nil {
		return "", Refusal(err)
	}
	for _, x := range stack {
		if tip, err = r.rebase(ctx, x, tip, true); err != nil {
			return "", conflictOr(err)
		}
	}
	return tip.SHA, nil
}

// LandedAs is the commit which brought a change to a branch, from any of its revisions. It's empty
// when the change isn't there.
func (s *Store) LandedAs(ctx context.Context, p *core.Project, branch, sha string) (string, error) {
	return core.One[string](ctx, s.Pool, `SELECT t.git_sha FROM gitness_scion_changesets c
		JOIN gitness_scion_landed l ON l.project_id = c.project_id AND l.change_id = c.change_id AND l.ref = $3
		JOIN gitness_scion_changesets t ON t.project_id = l.project_id AND t.id = l.result WHERE c.project_id = $1 AND c.git_sha = $2`, p.ID, sha, branch)
}

// Change is a change which was sent and isn't on any branch.
type Change struct {
	ID       scion.ChangeID
	Head     *Set
	Author   string
	Message  string
	Creator  *int64
	Sent     time.Time
	Revision int
}

// unlanded are the commits which were sent, and are neither on a branch nor under a tag.
func (r *Repo) unlanded(ctx context.Context) ([]string, error) {
	c, err := r.contents()
	if err != nil {
		return nil, err
	}
	tips, err := core.Col[string](ctx, r.q, `SELECT sha FROM gitness_scion_waiting WHERE project_id = $1 LIMIT 5000`, r.p.ID)
	if err != nil || len(tips) == 0 {
		return nil, err
	}
	history := gitn.Repo{DB: c}
	not, err := history.Tips(ctx, "refs/heads/", "refs/tags/")
	if err != nil {
		return nil, err
	}
	return history.Order(ctx, tips, not)
}

// Changes lists the last revision of the changes which wait, the latest first.
func (s *Store) Changes(ctx context.Context, p *core.Project) ([]Change, error) {
	r := s.Open(p, ByUser(nil))
	defer r.Close()
	shas, err := r.unlanded(ctx)
	if err != nil {
		return nil, err
	}
	type row struct {
		GitSha    string
		ChangeID  []byte
		UserID    *int64
		CreatedAt time.Time
		Revisions int
	}
	rows, err := core.Rows[row](ctx, s.Pool, `SELECT * FROM (SELECT DISTINCT ON (c.change_id) c.git_sha, c.change_id, c.user_id, c.created_at, count(*) OVER (PARTITION BY c.change_id)::int revisions
		FROM gitness_scion_changesets c WHERE c.project_id = $1 AND c.change_id IN (SELECT change_id FROM gitness_scion_changesets WHERE project_id = $1 AND git_sha = ANY($2) AND user_id IS NOT NULL)
		AND NOT EXISTS (SELECT 1 FROM gitness_scion_landed l WHERE l.project_id = $1 AND l.change_id = c.change_id) ORDER BY c.change_id, c.created_at DESC) x
		WHERE git_sha = ANY($2) ORDER BY created_at DESC LIMIT 500`, p.ID, shas)
	if err != nil || len(rows) == 0 {
		return []Change{}, err
	}
	shas = shas[:0]
	for _, w := range rows {
		shas = append(shas, w.GitSha)
	}
	sets, err := r.BySHA(ctx, shas...)
	if err != nil {
		return nil, err
	}
	var l []*Set
	for _, x := range sets {
		l = append(l, x)
	}
	metas, err := r.Metas(ctx, l...)
	if err != nil {
		return nil, err
	}
	out := []Change{}
	for _, w := range rows {
		c := Change{Head: sets[w.GitSha], Creator: w.UserID, Sent: w.CreatedAt, Revision: w.Revisions}
		if c.Head == nil || metas[c.Head.Meta] == nil {
			continue
		}
		c.ID = c.Head.Change
		c.Author, c.Message = string(metas[c.Head.Meta].Author), string(metas[c.Head.Meta].Message)
		out = append(out, c)
	}
	return out, nil
}

// Review makes the branch of a change, for its merge request. It then follows the revisions.
func (s *Store) Review(ctx context.Context, p *core.Project, change string) (branch, sha string, err error) {
	l, err := s.Changes(ctx, p)
	if err != nil {
		return "", "", err
	}
	i := slices.IndexFunc(l, func(c Change) bool { return len(change) >= 8 && strings.HasPrefix(c.ID.String(), change) })
	if i < 0 {
		return "", "", gitx.ErrNotFound
	}
	return ReviewBranch(l[i].ID), l[i].Head.SHA, nil
}

// IDs are the changeset and the change of a commit.
type IDs struct{ Changeset, Change string }

// Name gives the ids of commits. The ones which have none yet are absent.
func (s *Store) Name(ctx context.Context, p *core.Project, shas []string) (map[string]IDs, error) {
	r := s.Open(p, ByUser(nil))
	l, err := r.BySHA(ctx, shas...)
	out := map[string]IDs{}
	for sha, x := range l {
		out[sha] = IDs{x.ID.String(), x.Change.String()}
	}
	return out, err
}
