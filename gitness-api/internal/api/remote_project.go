package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/core"
	"gitness-api/internal/gitx"
	"gitness-api/internal/remote"
)

const longDownload = 2 * time.Hour // of a file, or of a repository

// source is a project being copied.
type source struct {
	*remote.Project
	here   *core.Project
	place  *place
	labels map[string]int64
	last   *time.Time // when the last whole copy began
	since  url.Values // what changed since then
	mu     sync.Mutex
}

func (p *source) path(tail string) string { return fmt.Sprintf("/projects/%d%s", p.ID, tail) }

// absent reports what the token can't read, or what the project doesn't have: there's nothing to copy.
func absent(err error) bool {
	code := remote.Code(err)
	return code == http.StatusNotFound || code == http.StatusForbidden
}

// project copies a project, or updates its copy.
func (k *copier) project(ctx context.Context, from *remote.Project) (created bool, err error) {
	began, bad := time.Now(), k.failures()
	p := &source{Project: from, since: url.Values{}}
	k.people.Lock()
	k.known, k.emails = nil, nil
	k.people.Unlock()
	if created, err = k.projectRow(ctx, p); err != nil {
		return created, err
	}
	where := func(part string) string { return from.FullPath + ", " + part }
	repo := k.Repo(p.here)
	if !from.EmptyRepo {
		if err := k.problem(ctx, where("repository"), k.repository(ctx, p, repo)); err != nil {
			return created, err
		}
	}
	authors := []gitx.Signature{}
	if !k.admin {
		if authors, err = repo.Authors(ctx); err != nil && ctx.Err() == nil {
			authors = nil
		}
		k.meet(authors)
	}
	for _, part := range []struct {
		name string
		do   func() error
	}{
		{"labels", func() error { return k.labels(ctx, p.place) }},
		{"milestones", func() error { return k.milestones(ctx, p.place) }},
		{"members", func() error { return k.projectMembers(ctx, p, created) }},
		{"protected branches", func() error { return k.protections(ctx, p, repo) }},
		{"wiki", func() error { return k.wiki(ctx, p) }},
		{"LFS", func() error { return k.lfs(ctx, p, repo) }},
		{"boards", func() error { return k.boards(ctx, p.place) }},
		{"issues", func() error { return k.issues(ctx, p) }},
		{"merge requests", func() error { return k.merges(ctx, p) }},
		{"releases", func() error { return k.releases(ctx, p, repo) }},
		{"authors", func() error { return k.authors(ctx, authors) }},
	} {
		if err := part.do(); err != nil && !absent(err) {
			if err := k.problem(ctx, where(part.name), err); err != nil {
				return created, err
			}
		}
	}
	if err := k.note(ctx, p.place, itemProject, from.ID); err != nil {
		return created, err
	}
	// What failed is tried again by the next import: it reads everything again.
	if k.failures() == bad {
		_, err = k.Pool.Exec(ctx, `UPDATE gitness_remote_items SET synced_at = $4 WHERE remote_id = $1 AND kind = $2 AND item_id = $3`, k.from.ID, itemProject, from.ID, began.Add(-copySkew))
	}
	return created, err
}

// namespaceOf finds where a project goes. The groups which the token doesn't list are created on the way.
func (k *copier) namespaceOf(ctx context.Context, p *remote.Project) (*core.Namespace, error) {
	if p.Namespace.Kind == "user" {
		u := p.Owner
		if u == nil || u.Username == "" {
			list := []remote.User{}
			if _, err := k.c.Get(ctx, "/users", url.Values{"username": {p.Namespace.FullPath}}, &list); err != nil && remote.Unreachable(err) {
				return nil, err
			}
			if u = nil; len(list) > 0 {
				u = &list[0]
			}
		}
		id, err := k.user(ctx, u)
		if err != nil {
			return nil, err
		}
		if id == k.ghost {
			return nil, core.InputError("the account of its owner can't be read")
		}
		here, err := k.UserByID(ctx, id)
		if err != nil || here == nil {
			return nil, err
		}
		return k.NamespaceByRef(ctx, here.Username)
	}
	id, err := k.local(ctx, itemGroup, p.Namespace.ID)
	if err != nil {
		return nil, err
	}
	if id != 0 {
		if n, err := k.NamespaceByRef(ctx, fmt.Sprint(id)); err != nil || n != nil {
			return n, err
		}
	}
	var last *core.Namespace
	for _, name := range strings.Split(p.Namespace.FullPath, "/") {
		full, level := name, core.VisibilityLevel(p.Visibility, core.Private)
		if last != nil {
			full, level = last.FullPath+"/"+name, min(level, last.VisibilityLevel)
		}
		n, err := k.NamespaceByRef(ctx, full)
		if err == nil && n == nil {
			n, err = k.CreateGroup(ctx, k.by, core.NewGroup{Name: name, Path: name, Parent: last, Visibility: level})
		}
		if err != nil {
			return nil, err
		}
		if n.Type != "Group" {
			return nil, core.InputError("a user has the path of its group")
		}
		last = n
	}
	return last, nil
}

// projectRow finds the copy of a project, or creates it.
func (k *copier) projectRow(ctx context.Context, p *source) (created bool, err error) {
	id, err := k.local(ctx, itemProject, p.ID)
	if err == nil && id != 0 {
		p.here, err = k.ProjectByID(ctx, id)
	}
	if err != nil {
		return false, err
	}
	if p.here == nil {
		n, err := k.namespaceOf(ctx, p.Project)
		if err != nil {
			return false, err
		}
		if n == nil {
			return false, core.InputError("its group wasn't copied")
		}
		full := n.FullPath + "/" + p.Path
		if p.here, err = k.ProjectByRef(ctx, full); err != nil {
			return false, err
		}
		if p.here != nil && !strings.EqualFold(p.here.FullPath, full) { // the former path of another one
			p.here = nil
		}
		if created = p.here == nil; created {
			level := core.VisibilityLevel(p.Visibility, core.Private)
			if n.Type == "Group" {
				level = min(level, n.VisibilityLevel)
			}
			if p.here, err = k.CreateProject(ctx, k.by, core.NewProject{Name: clean(p.Name), Path: p.Path, Description: clean(p.Description), Namespace: n, Visibility: level, DefaultBranch: p.DefaultBranch, CIConfigPath: p.CIConfigPath}); err != nil {
				return true, err
			}
			if err := k.settings(ctx, p); err != nil {
				return true, err
			}
		}
		if err := k.remember(ctx, k.Pool, itemProject, p.ID, p.here.ID); err != nil {
			return created, err
		}
	} else {
		at, err := core.One[*time.Time](ctx, k.Pool, `SELECT synced_at FROM gitness_remote_items WHERE remote_id = $1 AND kind = $2 AND item_id = $3`, k.from.ID, itemProject, p.ID)
		if err != nil {
			return false, err
		}
		if p.last = at; at != nil {
			p.since.Set("updated_after", at.UTC().Format(time.RFC3339))
		}
	}
	p.place = &place{path: p.path(""), name: p.FullPath, column: "project_id", id: p.here.ID, groups: p.here.TraversalIDs, kind: "Project", namespace: p.here.ProjectNamespaceID, created: created}
	if err := k.recall(ctx, p.place, itemProject, p.ID); err != nil {
		return created, err
	}
	about := M{"description": p.Description, "archived": p.Archived, "topics": p.Topics}
	return created, p.place.once("about", about, func(replace bool) error {
		if !replace {
			return nil
		}
		return k.about(ctx, p)
	})
}

func (k *copier) about(ctx context.Context, p *source) error {
	return k.Tx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE projects SET description = $2, archived = $3, updated_at = now() WHERE id = $1`, p.here.ID, clean(p.Description), p.Archived); err != nil {
			return err
		}
		return setTopics(ctx, tx, p.here.ID, p.Topics)
	})
}

// settings gives a new project the ones it has there.
func (k *copier) settings(ctx context.Context, p *source) error {
	return k.Tx(ctx, func(tx pgx.Tx) error {
		set := setter{table: "projects", key: "id", id: p.here.ID}
		if p.CreatedAt != nil {
			set.add("created_at", when(p.CreatedAt))
		}
		if p.LFSEnabled != nil {
			set.add("lfs_enabled", *p.LFSEnabled)
		}
		if p.RemoveBranch != nil {
			set.add("remove_source_branch_after_merge", *p.RemoveBranch)
		}
		set.add("only_allow_merge_if_pipeline_succeeds", p.PipelineSucceeds)
		set.add("only_allow_merge_if_all_discussions_are_resolved", p.Resolved)
		set.add("merge_requests_ff_only_enabled", p.MergeMethod == "ff")
		set.add("merge_requests_rebase_enabled", p.MergeMethod == "rebase_merge")
		if err := set.run(ctx, tx); err != nil {
			return err
		}
		f := setter{table: "project_features", key: "project_id", id: p.here.ID}
		for col, v := range map[string]string{"issues": p.IssuesLevel, "merge_requests": p.MergesLevel, "wiki": p.WikiLevel, "builds": p.BuildsLevel, "snippets": p.SnippetsLevel, "repository": p.RepositoryLevel, "releases": p.ReleasesLevel, "environments": p.EnvironmentsLevel} {
			if n, ok := map[string]int{"disabled": 0, "private": 10, "enabled": 20}[v]; ok {
				f.add(col+"_access_level", n)
			}
		}
		if err := f.run(ctx, tx); err != nil {
			return err
		}
		o := setter{table: "project_settings", key: "project_id", id: p.here.ID}
		if v, ok := map[string]int{"never": 0, "always": 1, "default_on": 2, "default_off": 3}[p.SquashOption]; ok {
			o.add("squash_option", v)
		}
		return o.run(ctx, tx)
	})
}

func (k *copier) gitRemote(path string) gitx.Remote {
	return gitx.Remote{URL: k.c.URL + "/" + path + ".git", Token: k.c.Token, VerifyTLS: k.from.VerifyTLS}
}

// gitProblem tells what git says, which never has the token.
func gitProblem(err error) error {
	var e *gitx.Error
	if errors.As(err, &e) && strings.TrimSpace(e.Stderr) != "" {
		lines := strings.Split(strings.TrimSpace(e.Stderr), "\n")
		return core.InputError("git: " + clean(lines[len(lines)-1]))
	}
	return err
}

func (k *copier) wiki(ctx context.Context, p *source) error {
	if p.WikiLevel == "disabled" || p.WikiEnabled != nil && !*p.WikiEnabled {
		return nil
	}
	var pages []json.RawMessage
	if _, err := k.c.Get(ctx, p.path("/wikis"), nil, &pages); err != nil || len(pages) == 0 {
		return err
	}
	repo := k.WikiRepo(p.here)
	if err := k.refs(ctx, p, repo, p.FullPath+".wiki", true); err != nil {
		return err
	}
	if repo.Ref(ctx, "HEAD") == "" { // GitLab's old wikis are on master
		if list, err := repo.RefMap(ctx, "refs/heads/"); err == nil {
			for name := range list {
				return repo.SetDefaultBranch(ctx, name)
			}
		}
	}
	return nil
}

var pointerRe = regexp.MustCompile(`\Aversion https://git-lfs\.github\.com/spec/v1\n(?:[a-z0-9.-]+ [^\n]*\n)*?oid sha256:([0-9a-f]{64})\nsize (\d+)\n`)

type lfsObject struct {
	OID  string `json:"oid"`
	Size int64  `json:"size"`
}

// lfs downloads the LFS objects which the project doesn't have yet.
func (k *copier) lfs(ctx context.Context, p *source, repo gitx.Repo) error {
	if p.LFSEnabled != nil && !*p.LFSEnabled || p.EmptyRepo {
		return nil
	}
	ids, err := repo.SmallBlobs(ctx, 120, 1024)
	if err != nil {
		return err
	}
	want := map[string]int64{}
	if err := repo.Heads(ctx, ids, 1024, func(_ int, head []byte) {
		if m := pointerRe.FindSubmatch(head); m != nil {
			want[string(m[1])], _ = strconv.ParseInt(string(m[2]), 10, 64)
		}
	}); err != nil {
		return err
	}
	if len(want) == 0 {
		return nil
	}
	have, err := core.Col[string](ctx, k.Pool, `SELECT l.oid FROM lfs_objects l JOIN lfs_objects_projects x ON x.lfs_object_id = l.id WHERE x.project_id = $1`, p.here.ID)
	if err != nil {
		return err
	}
	for _, oid := range have {
		delete(want, oid)
	}
	list := []lfsObject{}
	for oid, size := range want {
		list = append(list, lfsObject{oid, size})
	}
	for part := range slices.Chunk(list, 100) {
		if err := k.lfsPart(ctx, p, part); err != nil {
			return err
		}
	}
	return nil
}

func (k *copier) lfsPart(ctx context.Context, p *source, list []lfsObject) error {
	body, err := json.Marshal(M{"operation": "download", "transfers": []string{"basic"}, "objects": list})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, k.c.URL+"/"+p.FullPath+".git/info/lfs/objects/batch", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/vnd.git-lfs+json")
	req.Header.Set("Accept", "application/vnd.git-lfs+json")
	req.SetBasicAuth("oauth2", k.c.Token)
	res, err := k.c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return &remote.StatusError{Code: res.StatusCode, Path: "LFS"}
	}
	var out struct {
		Objects []struct {
			lfsObject
			Actions struct {
				Download *struct {
					Href   string
					Header map[string]string
				}
			}
			Error *struct{ Message string }
		}
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 16<<20)).Decode(&out); err != nil {
		return err
	}
	// A fork may have its objects from its origin only, which is copied after it: see LinkFork.
	later := false
	if p.ForkedFrom != nil {
		if later, err = core.One[bool](ctx, k.Pool, `SELECT EXISTS (SELECT 1 FROM gitness_remote_queue WHERE import_id = $1 AND (project->>'id')::bigint = $2)`, k.run0.ID, p.ForkedFrom.ID); err != nil {
			return err
		}
	}
	long := *k.c.HTTP
	long.Timeout = longDownload
	for _, o := range out.Objects {
		if !oidRe.MatchString(o.OID) || o.Actions.Download == nil {
			if later {
				continue
			}
			if err := k.problem(ctx, p.FullPath+", LFS "+o.OID, core.InputError("the instance doesn't have this object")); err != nil {
				return err
			}
			continue
		}
		if err := k.problem(ctx, p.FullPath+", LFS "+o.OID, func() error {
			// The headers are the ones the instance asks for: the files may be on another server, which never gets the token.
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, o.Actions.Download.Href, nil)
			if err != nil {
				return err
			}
			for name, v := range o.Actions.Download.Header {
				req.Header.Set(name, v)
			}
			if u, err := url.Parse(k.c.URL); err == nil && u.Host == req.URL.Host && u.Scheme == req.URL.Scheme && req.Header.Get("Authorization") == "" {
				req.SetBasicAuth("oauth2", k.c.Token)
			}
			res, err := long.Do(req)
			if err != nil {
				return err
			}
			defer res.Body.Close()
			if res.StatusCode != http.StatusOK {
				return &remote.StatusError{Code: res.StatusCode, Path: "LFS"}
			}
			in, err := k.Files.LFS.Receive(io.LimitReader(res.Body, o.Size+1))
			if err != nil {
				return err
			}
			defer in.Discard()
			if in.Size != o.Size || hex.EncodeToString(in.SHA256) != o.OID {
				return core.InputError("the object doesn't match its id")
			}
			_, err = k.SaveLFS(ctx, p.here.ID, o.OID, in)
			return err
		}()); err != nil {
			return err
		}
	}
	return nil
}

func (k *copier) projectMembers(ctx context.Context, p *source, created bool) error {
	err := k.members(ctx, p.place)
	if !created {
		return err
	}
	// The project was created by who runs the import, who has no reason to be one of its members.
	if p.Namespace.Kind == "user" {
		owner, err2 := core.One[int64](ctx, k.Pool, `SELECT coalesce((SELECT owner_id FROM namespaces WHERE id = $1), 0)`, p.here.NamespaceID)
		if err = errors.Join(err, err2); owner != 0 {
			err = errors.Join(err, core.AddMember(ctx, k.Pool, "Project", p.here.ID, p.here.ProjectNamespaceID, owner, core.Owner, nil, &k.by.ID))
			p.place.copied = append(p.place.copied, owner)
		}
	}
	if !slices.Contains(p.place.copied, k.by.ID) {
		_, err2 := k.Pool.Exec(ctx, `DELETE FROM members WHERE source_type = 'Project' AND source_id = $1 AND user_id = $2`, p.here.ID, k.by.ID)
		err = errors.Join(err, err2)
	}
	return err
}

// protections protects the same branches, or the default one when the token can't tell.
func (k *copier) protections(ctx context.Context, p *source, repo gitx.Repo) error {
	list, err := remote.All[remote.ProtectedBranch](ctx, k.c, p.path("/protected_branches"), nil)
	if err != nil {
		if !absent(err) {
			return err
		}
		if name := repo.DefaultBranch(ctx); name != "" {
			list = []remote.ProtectedBranch{{Name: name}}
		}
	}
	have, err := core.Col[string](ctx, k.Pool, `SELECT name FROM protected_branches WHERE project_id = $1`, p.here.ID)
	if err != nil {
		return err
	}
	for _, b := range list {
		if b.Name == "" || slices.Contains(have, b.Name) {
			continue
		}
		push, merge := []int{}, []int{}
		for _, l := range b.Push {
			push = level(push, l.Level)
		}
		for _, l := range b.Merge {
			merge = level(merge, l.Level)
		}
		// Only for some users there, which gitness doesn't have: the closest is the maintainers.
		if len(push) == 0 {
			push = []int{core.Maintainer}
		}
		if len(merge) == 0 {
			merge = []int{core.Maintainer}
		}
		if err := k.Tx(ctx, func(tx pgx.Tx) error {
			return k.ProtectBranch(ctx, tx, p.here, b.Name, push, merge, b.Force)
		}); err != nil {
			return err
		}
	}
	return k.protectedTags(ctx, p)
}

func (k *copier) protectedTags(ctx context.Context, p *source) error {
	list, err := remote.All[remote.ProtectedTag](ctx, k.c, p.path("/protected_tags"), nil)
	if err != nil {
		if absent(err) {
			return nil
		}
		return err
	}
	for _, t := range list {
		create := []int{}
		for _, l := range t.Create {
			create = level(create, l.Level)
		}
		if len(create) == 0 {
			create = []int{core.Maintainer}
		}
		if t.Name == "" {
			continue
		}
		if _, err := k.Pool.Exec(ctx, `WITH t AS (INSERT INTO protected_tags (project_id, name, created_at, updated_at)
			SELECT $1::bigint, $2::text, now(), now() WHERE NOT EXISTS (SELECT 1 FROM protected_tags WHERE project_id = $1::bigint AND name = $2::text) RETURNING id)
			INSERT INTO protected_tag_create_access_levels (protected_tag_id, access_level, project_id, created_at, updated_at) SELECT t.id, l, $1::bigint, now(), now() FROM t, unnest($3::int[]) l`, p.here.ID, t.Name, create); err != nil {
			return err
		}
	}
	return nil
}

func level(list []int, l *int) []int {
	if l == nil || *l != 0 && *l != core.Developer && *l != core.Maintainer || slices.Contains(list, *l) {
		return list
	}
	return append(list, *l)
}

// each copies a list, several items at once. The first error after which nothing can go on ends it.
func each[T any](ctx context.Context, k *copier, kind, path string, q url.Values, name func(*T) string, do func(context.Context, *T) (created bool, err error)) error {
	pages := 0
	return remote.Each(ctx, k.c, path, q, func(list []T, total int) error {
		if pages++; pages == 1 && total > 0 {
			k.expect(kind, total)
		} else if total == 0 {
			k.expect(kind, len(list))
		}
		run, stop := context.WithCancelCause(ctx)
		defer stop(nil)
		var wg sync.WaitGroup
		work := make(chan *T)
		for range copyWorkers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for x := range work {
					created, err := do(run, x)
					if err == nil {
						k.made(kind, created)
						continue
					}
					k.count(kind, func(s *tally) { s.Done, s.Failed = s.Done+1, s.Failed+1 })
					if err := k.problem(run, name(x), err); err != nil {
						stop(err)
					}
				}
			}()
		}
		for n := range list {
			if run.Err() != nil {
				break
			}
			work <- &list[n]
		}
		close(work)
		wg.Wait()
		return context.Cause(run)
	})
}

func (k *copier) query(p *source) url.Values {
	q := url.Values{"scope": {"all"}, "state": {"all"}, "order_by": {"created_at"}, "sort": {"asc"}}
	for name, v := range p.since {
		q[name] = v
	}
	return q
}

// same tells whether an item which is here is the copy of the one there: they have the same number, but it
// may have been written here.
func same(a time.Time, b *time.Time) bool {
	return b != nil && a.UTC().Truncate(time.Millisecond).Equal(b.UTC().Truncate(time.Millisecond))
}

const notSame = core.InputError("another one with the same number was written here: it isn't changed")

// markOf is the mark of an issue or a merge request, without its date and the ones of its milestone.
func markOf(x any, i *remote.Issuable) (string, error) {
	at, mile := i.UpdatedAt, i.Milestone
	i.UpdatedAt = nil
	if mile != nil {
		i.Milestone = &remote.Milestone{ID: mile.ID}
	}
	defer func() { i.UpdatedAt, i.Milestone = at, mile }()
	return print(x)
}

func (k *copier) issues(ctx context.Context, p *source) (err error) {
	if p.IssuesLevel == "disabled" {
		return nil
	}
	if p.labels, err = k.labelIDs(ctx, p.place); err != nil {
		return err
	}
	return each(ctx, k, "issues", p.path("/issues"), k.query(p), func(i *remote.Issue) string { return fmt.Sprintf("%s#%d", p.FullPath, i.IID) },
		func(ctx context.Context, i *remote.Issue) (bool, error) { return k.issue(ctx, p, i) })
}

func (k *copier) issue(ctx context.Context, p *source, x *remote.Issue) (created bool, err error) {
	author, err := k.userOr(ctx, x.Author)
	if err != nil {
		return false, err
	}
	people, err := k.usersOf(ctx, x.Assignees)
	if err != nil {
		return false, err
	}
	state, closed, closer := 1, (*time.Time)(nil), (*int64)(nil)
	if x.State == "closed" {
		if state, closed = 2, x.ClosedAt; x.Closer != nil {
			id, err := k.userOr(ctx, x.Closer)
			if err != nil {
				return false, err
			}
			closer = &id
		}
	}
	kind := int64(1)
	for id, name := range issueTypes {
		if name == x.Type {
			kind = id
		}
	}
	mark, err := markOf(x, &x.Issuable)
	if err != nil {
		return false, err
	}
	i := &Issuable{ProjectID: p.here.ID, IID: x.IID, Kind: issueKind}
	err = k.Tx(ctx, func(tx pgx.Tx) error {
		old, err := core.Row[dated](ctx, tx, `SELECT id, created_at, updated_at FROM issues WHERE project_id = $1 AND iid = $2 FOR UPDATE`, p.here.ID, x.IID)
		if err != nil {
			return err
		}
		mile, err := k.milestone(ctx, tx, p, x.Milestone)
		if err != nil {
			return err
		}
		args := []any{clean(x.Title), clean(x.Description), author, state, mile, x.Confidential, date(x.DueDate), date(x.StartDate), kind, closed, closer, when(x.UpdatedAt), x.Locked, x.TimeStats.Estimate}
		if created = old == nil; created {
			if err := tx.QueryRow(ctx, `INSERT INTO issues (title, description, author_id, state_id, milestone_id, confidential, due_date, start_date, work_item_type_id, closed_at, closed_by_id, updated_at, discussion_locked, time_estimate, project_id, namespace_id, namespace_traversal_ids, iid, created_at, relative_position)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20) RETURNING id`,
				append(args, p.here.ID, p.here.ProjectNamespaceID, append(slices.Clone(p.here.TraversalIDs), p.here.ProjectNamespaceID), x.IID, when(x.CreatedAt), min(x.IID*513, 1<<30))...).Scan(&i.ID); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO issue_metrics (issue_id, created_at, updated_at, namespace_id) VALUES ($1, now(), now(), $2)`, i.ID, p.here.ProjectNamespaceID); err != nil {
				return err
			}
		} else {
			i.ID = old.ID
			stays, err := k.stays(ctx, tx, p, fmt.Sprintf("%s#%d", p.FullPath, x.IID), itemIssue, x.ID, mark, old, x.CreatedAt, x.UpdatedAt)
			if err != nil {
				return err
			}
			if stays {
				return k.mark(ctx, tx, itemIssue, x.ID, i.ID, mark)
			}
			if _, err := tx.Exec(ctx, `UPDATE issues SET title = $1, description = $2, author_id = $3, state_id = $4, milestone_id = $5, confidential = $6, due_date = $7, start_date = $8, work_item_type_id = $9, closed_at = $10, closed_by_id = $11, updated_at = $12, discussion_locked = $13, time_estimate = $14,
				title_html = NULL, description_html = NULL, lock_version = coalesce(lock_version, 0) + 1 WHERE id = $15`, append(args, i.ID)...); err != nil {
				return err
			}
		}
		if err := k.setLabels(ctx, tx, p, i, x.Labels); err != nil {
			return err
		}
		if err := k.setPeople(ctx, tx, p, i, "issue_assignees", people); err != nil {
			return err
		}
		return k.mark(ctx, tx, itemIssue, x.ID, i.ID, mark)
	})
	if err != nil {
		return created, err
	}
	return created, errors.Join(k.notes(ctx, p, i, fmt.Sprintf("/issues/%d/discussions", x.IID)), k.uploads(ctx, p, x.Description))
}

func (k *copier) milestone(ctx context.Context, tx pgx.Tx, p *source, m *remote.Milestone) (*int64, error) {
	if m == nil {
		return nil, nil
	}
	cond, id := `project_id = $1 AND iid = $2`, p.here.ID
	if m.GroupID != nil {
		var err error
		if id, err = k.local(ctx, itemGroup, *m.GroupID); err != nil {
			return nil, err
		}
		cond = `group_id = $1 AND iid = $2`
	}
	here, err := core.One[int64](ctx, tx, `SELECT coalesce((SELECT id FROM milestones WHERE `+cond+`), 0)`, id, m.IID)
	if err != nil || here == 0 {
		return nil, err
	}
	return &here, nil
}

func (k *copier) setLabels(ctx context.Context, tx pgx.Tx, p *source, i *Issuable, names []string) error {
	ids := []int64{}
	for _, name := range names {
		name = clean(name)
		p.mu.Lock()
		id := p.labels[name]
		p.mu.Unlock()
		if id == 0 { // one of a group which isn't copied. Another worker may add it too
			if _, err := k.Pool.Exec(ctx, `INSERT INTO labels (title, color, project_id, type, created_at, updated_at) VALUES ($1, $2, $3, 'ProjectLabel', now(), now()) ON CONFLICT DO NOTHING`, name, labelColor(name), p.here.ID); err != nil {
				return err
			}
			var err error
			if id, err = core.One[int64](ctx, k.Pool, `SELECT id FROM labels WHERE project_id = $1 AND title = $2 LIMIT 1`, p.here.ID, name); err != nil {
				return err
			}
			p.mu.Lock()
			p.labels[name] = id
			p.mu.Unlock()
		}
		ids = append(ids, id)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM label_links WHERE target_type = $1 AND target_id = $2 AND NOT label_id = ANY($3)`, i.Kind, i.ID, ids); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO label_links (label_id, target_id, target_type, created_at, updated_at, namespace_id) SELECT x, $2::bigint, $1::text, now(), now(), $4 FROM (SELECT DISTINCT unnest($3::bigint[]) x) l
		WHERE NOT EXISTS (SELECT 1 FROM label_links WHERE target_type = $1 AND target_id = $2 AND label_id = x)`, i.Kind, i.ID, ids, p.here.ProjectNamespaceID)
	return err
}

func (k *copier) setPeople(ctx context.Context, tx pgx.Tx, p *source, i *Issuable, table string, ids []int64) error {
	if _, err := tx.Exec(ctx, `DELETE FROM `+table+` WHERE `+i.column()+` = $1 AND NOT user_id = ANY($2)`, i.ID, ids); err != nil {
		return err
	}
	scope, at, id := "project_id, created_at", ", now()", p.here.ID
	if table == "issue_assignees" {
		scope, at, id = "namespace_id", "", p.here.ProjectNamespaceID
	}
	_, err := tx.Exec(ctx, `INSERT INTO `+table+` (`+i.column()+`, user_id, `+scope+`) SELECT $1, x, $3`+at+` FROM unnest($2::bigint[]) x ON CONFLICT DO NOTHING`, i.ID, ids, id)
	return err
}

var discussionRe = regexp.MustCompile(`^[0-9a-f]{40}$`)

// notes copies the comments and the threads of an issue or a merge request.
func (k *copier) notes(ctx context.Context, p *source, i *Issuable, path string) error {
	texts := []string{}
	err := remote.Each(ctx, k.c, p.path(path), nil, func(list []remote.Discussion[position], _ int) error {
		ids := []int64{}
		for _, d := range list {
			for _, n := range d.Notes {
				ids = append(ids, n.ID)
			}
		}
		type item struct{ ItemID, LocalID int64 }
		rows, err := core.Rows[item](ctx, k.Pool, `SELECT item_id, local_id FROM gitness_remote_items WHERE remote_id = $1 AND kind = $2 AND item_id = ANY($3)`, k.from.ID, itemNote, ids)
		if err != nil {
			return err
		}
		have := map[int64]int64{}
		for _, r := range rows {
			have[r.ItemID] = r.LocalID
		}
		type person struct{ author, resolver int64 }
		people := map[int64]person{}
		for _, d := range list { // before the transaction: it may create an account
			for _, n := range d.Notes {
				var w person
				if w.author, err = k.userOr(ctx, n.Author); err != nil {
					return err
				}
				if n.ResolvedBy != nil {
					if w.resolver, err = k.userOr(ctx, n.ResolvedBy); err != nil {
						return err
					}
				}
				people[n.ID] = w
			}
		}
		return k.Tx(ctx, func(tx pgx.Tx) error {
			for _, d := range list {
				if !discussionRe.MatchString(d.ID) {
					h := sha256.Sum256([]byte(fmt.Sprintf("%s/%d/%s", k.c.URL, p.ID, d.ID)))
					d.ID = hex.EncodeToString(h[:20])
				}
				for _, n := range d.Notes {
					if n.ID == 0 {
						continue
					}
					texts = append(texts, n.Body)
					var pos, code *string
					kind := n.Type
					if n.Position != nil && n.Position.HeadSHA != "" && n.Position.PositionType != "" {
						pos, code = core.Ptr(clean(n.Position.yaml())), core.Ptr(n.Position.lineCode())
					} else if kind == "DiffNote" {
						kind = "DiscussionNote"
					}
					if kind != "DiffNote" && kind != "DiscussionNote" {
						kind, pos, code = "", nil, nil
					}
					at, by := (*time.Time)(nil), (*int64)(nil)
					if n.Resolved {
						if at = n.ResolvedAt; at == nil {
							at = n.UpdatedAt
						}
						if id := people[n.ID].resolver; id != 0 {
							by = &id
						}
					}
					if id := have[n.ID]; id != 0 {
						tag, err := tx.Exec(ctx, `UPDATE notes SET note = $2, note_html = NULL, resolved_at = $3, resolved_by_id = $4, updated_at = $5 WHERE id = $1 AND updated_at < $5`, id, clean(n.Body), utc(at), by, when(n.UpdatedAt))
						if err != nil {
							return err
						}
						if tag.RowsAffected() > 0 {
							continue
						}
						if on, err := core.One[bool](ctx, tx, `SELECT EXISTS (SELECT 1 FROM notes WHERE id = $1)`, id); err != nil {
							return err
						} else if on { // the same, or changed here since then
							continue
						}
					}
					// Another import may have brought it: the same instance added again, or another token of it.
					id, err := core.One[int64](ctx, tx, `SELECT coalesce((SELECT id FROM notes n WHERE noteable_type = $1 AND noteable_id = $2 AND discussion_id = $3 AND date_trunc('milliseconds', created_at) = date_trunc('milliseconds', $4::timestamp)
						AND NOT EXISTS (SELECT 1 FROM gitness_remote_items WHERE remote_id = $5 AND kind = $6 AND local_id = n.id) ORDER BY id LIMIT 1), 0)`, i.Kind, i.ID, d.ID, when(n.CreatedAt), k.from.ID, itemNote)
					if err != nil {
						return err
					}
					if id != 0 {
						if err := k.remember(ctx, tx, itemNote, n.ID, id); err != nil {
							return err
						}
						continue
					}
					internal := n.Internal || n.Confidential
					id, err = core.One[int64](ctx, tx, `INSERT INTO notes (note, noteable_type, noteable_id, author_id, project_id, type, discussion_id, position, original_position, line_code, confidential, internal, system, resolved_at, resolved_by_id, created_at, updated_at)
						VALUES ($1, $2, $3, $4, $5, nullif($6, ''), $7, $8, $8, $9, nullif($10, false), $10, $11, $12, $13, $14, $15) RETURNING id`,
						clean(n.Body), i.Kind, i.ID, people[n.ID].author, p.here.ID, kind, d.ID, pos, code, internal, n.System, utc(at), by, when(n.CreatedAt), when(n.UpdatedAt))
					if err != nil {
						return err
					}
					if err := k.remember(ctx, tx, itemNote, n.ID, id); err != nil {
						return err
					}
				}
			}
			return nil
		})
	})
	if err != nil {
		return err
	}
	return k.uploads(ctx, p, texts...)
}

func utc(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	return core.Ptr(when(t))
}

var uploadRe = regexp.MustCompile(`/uploads/([0-9a-f]{32})/([^\s/()\[\]"'<>?#]+)`)

// uploads copies the files which the texts show, under the same address.
func (k *copier) uploads(ctx context.Context, p *source, texts ...string) error {
	done := map[string]bool{}
	for _, text := range texts {
		for _, m := range uploadRe.FindAllStringSubmatch(text, -1) {
			if done[m[0]] {
				continue
			}
			done[m[0]] = true
			if err := k.problem(ctx, p.FullPath+", "+clean(m[0]), k.attachment(ctx, p, m[1], m[2])); err != nil {
				return err
			}
		}
	}
	return nil
}

func (k *copier) attachment(ctx context.Context, p *source, secret, written string) error {
	name, err := url.PathUnescape(written)
	if err != nil || fileName(name) != name {
		return core.InputError("this name of a file isn't allowed")
	}
	if on, err := core.One[bool](ctx, k.Pool, `SELECT EXISTS (SELECT 1 FROM uploads WHERE model_type = 'Project' AND model_id = $1 AND uploader = 'FileUploader' AND secret = $2)`, p.here.ID, secret); err != nil || on {
		return err
	}
	tail := "/uploads/" + secret + "/" + url.PathEscape(name)
	r, err := k.c.Open(ctx, "/api/v4"+p.path(tail))
	if err != nil && absent(err) { // GitLab's API doesn't give them before 17.4
		r, err = k.c.Open(ctx, "/"+p.FullPath+tail)
	}
	if err != nil {
		return err
	}
	defer r.Close()
	var key, row string
	in, store, err := k.saveUpload(ctx, io.LimitReader(r, maxUpload), func(store int) string {
		key, row = k.uploadKey(p.here, store, secret+"/"+name)
		return key
	})
	if err != nil {
		return err
	}
	_, err = k.Pool.Exec(ctx, `INSERT INTO uploads (size, path, checksum, model_id, model_type, uploader, created_at, store, secret, version, uploaded_by_user_id, project_id) VALUES ($1, $2, $3, $4::bigint, 'Project', 'FileUploader', now(), $7, $5, 2, $6, $4::bigint)`, in.Size, row, hex.EncodeToString(in.SHA256), p.here.ID, secret, k.by.ID, store)
	return err
}

func (k *copier) merges(ctx context.Context, p *source) (err error) {
	if p.MergesLevel == "disabled" {
		return nil
	}
	if p.labels, err = k.labelIDs(ctx, p.place); err != nil {
		return err
	}
	return each(ctx, k, "merge_requests", p.path("/merge_requests"), k.query(p), func(m *remote.MergeRequest) string { return fmt.Sprintf("%s!%d", p.FullPath, m.IID) },
		func(ctx context.Context, m *remote.MergeRequest) (bool, error) { return k.merge(ctx, p, m) })
}

func (k *copier) merge(ctx context.Context, p *source, short *remote.MergeRequest) (created bool, err error) {
	x := &remote.MergeRequest{}
	if _, err := k.c.Get(ctx, p.path(fmt.Sprintf("/merge_requests/%d", short.IID)), nil, x); err != nil { // the list hasn't the commits
		return false, err
	}
	author, err := k.userOr(ctx, x.Author)
	if err != nil {
		return false, err
	}
	assignees, err := k.usersOf(ctx, x.Assignees)
	if err != nil {
		return false, err
	}
	reviewers, err := k.usersOf(ctx, x.Reviewers)
	if err != nil {
		return false, err
	}
	by := func(u *remote.User) (*int64, error) {
		if u == nil {
			return nil, nil
		}
		id, err := k.userOr(ctx, u)
		return &id, err
	}
	if x.MergeUser == nil {
		x.MergeUser = x.Merger
	}
	merger, err := by(x.MergeUser)
	if err != nil {
		return false, err
	}
	closer, err := by(x.Closer)
	if err != nil {
		return false, err
	}
	state := map[string]int{"closed": 2, "merged": 3}[x.State]
	if state == 0 {
		state = 1
	}
	from := &p.here.ID
	if x.SourceProject == nil {
		from = nil
	} else if *x.SourceProject != p.ID {
		id, err := k.local(ctx, itemProject, *x.SourceProject)
		if err != nil {
			return false, err
		}
		if from = nil; id != 0 {
			from = &id
		}
	}
	mark, err := markOf(x, &x.Issuable)
	if err != nil {
		return false, err
	}
	i, kept := &Issuable{ProjectID: p.here.ID, IID: x.IID, Kind: mrKind}, false
	if err := k.Tx(ctx, func(tx pgx.Tx) error {
		old, err := core.Row[dated](ctx, tx, `SELECT id, created_at, updated_at FROM merge_requests WHERE target_project_id = $1 AND iid = $2 FOR UPDATE`, p.here.ID, x.IID)
		if err != nil {
			return err
		}
		mile, err := k.milestone(ctx, tx, p, x.Milestone)
		if err != nil {
			return err
		}
		args := []any{clean(x.Title), clean(x.Description), author, from, clean(x.SourceBranch), clean(x.TargetBranch), mile, x.Squash, x.Draft || isDraft(x.Title), state, x.MergeSHA, x.SquashSHA, merger, x.Locked, x.TimeStats.Estimate}
		if created = old == nil; created {
			if err := tx.QueryRow(ctx, `INSERT INTO merge_requests (title, description, author_id, source_project_id, source_branch, target_branch, milestone_id, squash, draft, state_id, merge_commit_sha, squash_commit_sha, merge_user_id, discussion_locked, time_estimate, target_project_id, iid, created_at, updated_at, merge_status)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, nullif($11, ''), decode(nullif($12, ''), 'hex'), $13, $14, $15, $16, $17, $18, $18, 'unchecked') RETURNING id`, append(args, p.here.ID, x.IID, when(x.CreatedAt))...).Scan(&i.ID); err != nil {
				return err
			}
		} else {
			i.ID = old.ID
			if kept, err = k.stays(ctx, tx, p, fmt.Sprintf("%s!%d", p.FullPath, x.IID), itemMerge, x.ID, mark, old, x.CreatedAt, x.UpdatedAt); err != nil {
				return err
			}
			if kept {
				return nil
			}
			if _, err := tx.Exec(ctx, `UPDATE merge_requests SET title = $1, description = $2, author_id = $3, source_project_id = coalesce($4, source_project_id), source_branch = $5, target_branch = $6, milestone_id = $7, squash = $8, draft = $9, state_id = $10, merge_commit_sha = nullif($11, ''), squash_commit_sha = decode(nullif($12, ''), 'hex'), merge_user_id = $13, discussion_locked = $14, time_estimate = $15,
				title_html = NULL, description_html = NULL, lock_version = coalesce(lock_version, 0) + 1 WHERE id = $16`, append(args, i.ID)...); err != nil {
				return err
			}
		}
		if err := k.setLabels(ctx, tx, p, i, x.Labels); err != nil {
			return err
		}
		if err := k.setPeople(ctx, tx, p, i, "merge_request_assignees", assignees); err != nil {
			return err
		}
		return k.setPeople(ctx, tx, p, i, "merge_request_reviewers", reviewers)
	}); err != nil {
		return created, err
	}
	notes := func() error {
		return errors.Join(k.notes(ctx, p, i, fmt.Sprintf("/merge_requests/%d/discussions", x.IID)), k.uploads(ctx, p, x.Description))
	}
	seen := func() error { // only once its changes are here: they are tried again otherwise
		return k.Tx(ctx, func(tx pgx.Tx) error { return k.mark(ctx, tx, itemMerge, x.ID, i.ID, mark) })
	}
	if kept {
		return created, errors.Join(seen(), notes())
	}
	diff := k.versions(ctx, p, x, i)
	if diff == nil {
		diff = seen()
	}
	// The dates come last: a new version changes them.
	if _, err := k.Pool.Exec(ctx, `INSERT INTO merge_request_metrics (merge_request_id, target_project_id, created_at, updated_at, merged_at, merged_by_id, latest_closed_at, latest_closed_by_id) VALUES ($1, $2, now(), now(), $3, $4, $5, $6)
		ON CONFLICT (merge_request_id) DO UPDATE SET merged_at = $3, merged_by_id = $4, latest_closed_at = $5, latest_closed_by_id = $6, updated_at = now()`, i.ID, p.here.ID, utc(x.MergedAt), merger, utc(x.ClosedAt), closer); err != nil {
		return created, err
	}
	if _, err := k.Pool.Exec(ctx, `UPDATE merge_requests SET updated_at = $2 WHERE id = $1`, i.ID, when(x.UpdatedAt)); err != nil {
		return created, err
	}
	return created, errors.Join(diff, notes())
}

// versions gives a merge request its changes, from the commits which were fetched.
func (k *copier) versions(ctx context.Context, p *source, x *remote.MergeRequest, i *Issuable) error {
	if x.Refs == nil || x.Refs.Head == "" {
		return nil // it never had a commit
	}
	repo := k.Repo(p.here)
	start := first(x.Refs.Start, x.Refs.Base)
	missing := []string{}
	for _, sha := range []string{x.Refs.Head, start, x.Refs.Base} {
		if !gitx.IsSHA(sha) {
			return core.InputError("its commits aren't known")
		}
		if repo.Ref(ctx, sha+"^{commit}") == "" && !slices.Contains(missing, sha) {
			missing = append(missing, sha)
		}
	}
	if len(missing) > 0 { // the ones of a deleted branch
		if err := repo.FetchCommits(ctx, k.gitRemote(p.FullPath), missing...); err != nil {
			return core.InputError("its commits aren't in the repository anymore: its changes aren't shown")
		}
	}
	m, err := k.mergeByID(ctx, i.ID)
	if err != nil || m == nil {
		return err
	}
	head := core.Deref(m.HeadSHA)
	if head != "" && head != x.Refs.Head && repo.IsAncestor(ctx, x.Refs.Head, head) {
		return nil // commits were added here
	}
	if err := repo.UpdateRef(ctx, fmt.Sprintf("refs/merge-requests/%d/head", x.IID), x.Refs.Head, ""); err != nil {
		return err
	}
	if head != x.Refs.Head || core.Deref(m.StartSHA) != start {
		if err := k.saveDiff(ctx, p.here, m, x.Refs.Base, start, x.Refs.Head); err != nil {
			return err
		}
		if _, err := k.Pool.Exec(ctx, `UPDATE merge_requests SET updated_at = $2 WHERE id = $1`, m.ID, m.UpdatedAt); err != nil {
			return err
		}
	}
	if m.StateID != 1 {
		return nil
	}
	return k.setClosing(ctx, p.here, m)
}

func (k *copier) releases(ctx context.Context, p *source, repo gitx.Repo) error {
	if p.ReleasesLevel == "disabled" {
		return nil
	}
	return each(ctx, k, "releases", p.path("/releases"), nil, func(r *remote.Release) string { return p.FullPath + ", release " + r.Tag }, func(ctx context.Context, r *remote.Release) (created bool, err error) {
		author, err := k.userOr(ctx, r.Author)
		if err != nil {
			return false, err
		}
		at := r.ReleasedAt
		if at == nil {
			at = r.CreatedAt
		}
		about := M{"name": r.Name, "description": r.Description, "released_at": at, "links": r.Assets.Links, "milestones": len(r.Milestones)}
		if err := p.place.once("release:"+r.Tag, about, func(replace bool) error {
			return k.Tx(ctx, func(tx pgx.Tx) error {
				type row struct {
					ID      int64
					Created bool
				}
				if !replace {
					if on, err := core.One[bool](ctx, tx, `SELECT EXISTS (SELECT 1 FROM releases WHERE project_id = $1 AND tag = $2)`, p.here.ID, r.Tag); err != nil || on {
						return err
					}
				}
				x, err := core.Row[row](ctx, tx, `INSERT INTO releases (tag, name, description, project_id, author_id, sha, released_at, created_at, updated_at) VALUES ($1, $2, nullif($3, ''), $4, $5, nullif($6, ''), $7, $8, now())
				ON CONFLICT (project_id, tag) DO UPDATE SET name = $2, description = nullif($3, ''), description_html = NULL, sha = nullif($6, ''), released_at = $7, updated_at = now() RETURNING id, xmax = 0 AS created`,
					clean(r.Tag), clean(first(r.Name, r.Tag)), clean(r.Description), p.here.ID, author, repo.Ref(ctx, "refs/tags/"+r.Tag+"^{commit}"), when(at), when(r.CreatedAt))
				if err != nil {
					return err
				}
				created = x.Created
				for _, l := range r.Assets.Links {
					kind := 0
					for n, name := range linkTypes {
						if name == l.Type {
							kind = n
						}
					}
					if _, err := tx.Exec(ctx, `INSERT INTO release_links (release_id, name, url, link_type, project_id, created_at, updated_at) VALUES ($1, $2, $3, $4, $5, now(), now()) ON CONFLICT DO NOTHING`, x.ID, clean(l.Name), clean(l.URL), kind, p.here.ID); err != nil {
						return err
					}
				}
				for n := range r.Milestones {
					id, err := k.milestone(ctx, tx, p, &r.Milestones[n])
					if err != nil {
						return err
					}
					if id == nil {
						continue
					}
					if _, err := tx.Exec(ctx, `INSERT INTO milestone_releases (release_id, milestone_id, project_id) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`, x.ID, *id, p.here.ID); err != nil {
						return err
					}
				}
				return nil
			})
		}); err != nil {
			return created, err
		}
		return created, k.uploads(ctx, p, r.Description)
	})
}
