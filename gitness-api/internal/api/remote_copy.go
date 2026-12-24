package api

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/core"
	"gitness-api/internal/db"
	"gitness-api/internal/gitx"
	"gitness-api/internal/remote"
)

const (
	copySlice    = 30 * time.Second // then the job gives its place, and goes on in another one
	copyWorkers  = 4                // each one has a connection to the database
	copyProblems = 200
	copyAuthors  = 1000            // the accounts made from the commits of a project
	copySkew     = 5 * time.Minute // between the clocks of the two instances
)

// The rows of the other instance which can't be found again by their number or their name here.
const (
	itemUser    = "user"
	itemGroup   = "group"
	itemProject = "project"
	itemNote    = "note"
	itemIssue   = "issue"
	itemMerge   = "merge_request"
	itemBoard   = "board"
)

// copier copies an instance. What it writes makes no noise: no mail, no webhook, no activity, no pipeline.
type copier struct {
	*API
	c     *remote.Client
	from  *instance
	run0  *remoteImport
	by    *core.User // who asked for the import
	admin bool
	mails bool
	// listing is set while the whole list of the accounts is read.
	listing bool
	ghost   int64

	mu       sync.Mutex
	current  string
	steps    map[string]*tally
	problems []string
	bad      int // all the problems, even the ones which aren't kept

	people sync.Mutex // one account at a time
	users  map[int64]int64
	known  map[string]string // address by name, from the commits of the project
	emails map[string]string // address by the part before the @
}

func (s *API) newCopier(ctx context.Context, i *remoteImport) (*copier, error) {
	from, err := core.Row[instance](ctx, s.Pool, `SELECT `+instanceColumns+` FROM gitness_remotes WHERE id = $1`, i.RemoteID)
	if err != nil || from == nil {
		return nil, err
	}
	token, err := s.Box.OpenGCM(from.Token, from.TokenIV)
	if err != nil {
		return nil, core.Final{Err: err}
	}
	k := &copier{API: s, c: s.remoteClient(ctx, from.URL, token, from.VerifyTLS), from: from, run0: i, admin: i.Admin, current: i.Current, steps: map[string]*tally{}, problems: []string{}, users: map[int64]int64{}}
	if err := errors.Join(json.Unmarshal(i.Steps, &k.steps), json.Unmarshal(i.Problems, &k.problems)); err != nil {
		return nil, core.Final{Err: err}
	}
	if k.by, err = s.UserByID(ctx, core.Deref(i.UserID)); err != nil {
		return nil, err
	}
	if k.mails, err = s.MailReady(ctx); err != nil {
		return nil, err
	}
	k.mails = k.mails && from.SendMails
	k.ghost, err = s.ghost(ctx)
	return k, err
}

// save writes how far the import is. It answers false once it's over, for instance when it was stopped.
func (k *copier) save(ctx context.Context, q db.Q, status string, message *string) (bool, error) {
	k.mu.Lock()
	steps, err := json.Marshal(k.steps)
	problems, err2 := json.Marshal(k.problems)
	current := k.current
	k.mu.Unlock()
	if err = errors.Join(err, err2); err != nil {
		return false, err
	}
	tag, err := q.Exec(ctx, `UPDATE gitness_remote_imports SET status = $2, current = $3, steps = $4, problems = $5, admin = $6, error = $7, finished_at = CASE WHEN $2 = 'running' THEN NULL ELSE now() END WHERE id = $1 AND status = 'running'`,
		k.run0.ID, status, current, steps, problems, k.admin, message)
	return tag.RowsAffected() > 0, err
}

func (k *copier) count(kind string, f func(s *tally)) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.steps[kind] == nil {
		k.steps[kind] = &tally{}
	}
	f(k.steps[kind])
}

func (k *copier) expect(kind string, n int) { k.count(kind, func(s *tally) { s.Total += n }) }

func (k *copier) made(kind string, created bool) {
	k.count(kind, func(s *tally) {
		s.Done++
		if created {
			s.Created++
		} else {
			s.Updated++
		}
	})
}

func (k *copier) at(what string) {
	k.mu.Lock()
	k.current = what
	k.mu.Unlock()
}

// problem notes what couldn't be copied: the rest goes on. The errors after which nothing can go on come back.
func (k *copier) problem(ctx context.Context, where string, err error) error {
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if remote.Unreachable(err) {
		return err
	}
	slog.Warn("a part of an import failed", "remote", k.from.Name, "part", where, "error", err)
	k.mu.Lock()
	defer k.mu.Unlock()
	k.bad++
	switch len(k.problems) {
	case copyProblems:
		k.problems = append(k.problems, "…")
	case copyProblems + 1:
	default:
		k.problems = append(k.problems, where+": "+importError(err))
	}
	return nil
}

// tell notes something which isn't a failure.
func (k *copier) tell(text string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if len(k.problems) < copyProblems {
		k.problems = append(k.problems, text)
	}
}

func (k *copier) failures() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.bad
}

// meet notes the names and the addresses of the commits: the API only gives them to an administrator.
func (k *copier) meet(list []gitx.Signature) {
	k.people.Lock()
	defer k.people.Unlock()
	k.known, k.emails = map[string]string{}, map[string]string{}
	for _, a := range slices.Backward(list) { // the most active last: they win
		name, _, ok := strings.Cut(a.Email, "@")
		if !ok || strings.Contains(a.Email, "noreply") {
			continue
		}
		k.known[strings.ToLower(a.Name)], k.emails[name] = a.Email, a.Email
	}
}

// run does a part of the import. more is false at its end.
func (k *copier) run(ctx context.Context, action string) (more bool, err error) {
	if k.by == nil || !k.by.Admin || !k.by.Active() {
		return false, core.InputError("who asked for the import isn't an administrator anymore")
	}
	if action == "" {
		return true, k.prepare(ctx)
	}
	type row struct {
		Position int
		Project  []byte
	}
	for end := time.Now().Add(copySlice); time.Now().Before(end); {
		next, err := core.Row[row](ctx, k.Pool, `SELECT position, project FROM gitness_remote_queue WHERE import_id = $1 AND NOT done ORDER BY position LIMIT 1`, k.run0.ID)
		if err != nil {
			return true, err
		}
		if next == nil {
			k.at("")
			return false, k.linkForks(ctx)
		}
		var p remote.Project
		if err := json.Unmarshal(next.Project, &p); err != nil {
			return true, err
		}
		k.at(p.FullPath)
		created, err := k.project(ctx, &p)
		if ctx.Err() != nil {
			return true, ctx.Err()
		}
		if err != nil {
			k.count("projects", func(s *tally) { s.Done, s.Failed = s.Done+1, s.Failed+1 })
			if err := k.problem(ctx, p.FullPath, err); err != nil {
				return true, err
			}
		} else {
			k.made("projects", created)
		}
		if _, err := k.Pool.Exec(ctx, `UPDATE gitness_remote_queue SET done = true WHERE import_id = $1 AND position = $2`, k.run0.ID, next.Position); err != nil {
			return true, err
		}
	}
	return true, nil
}

// prepare copies the accounts and the groups, and lists the projects.
func (k *copier) prepare(ctx context.Context) error {
	me, err := k.checkInstance(ctx, k.c, "")
	if err != nil {
		return core.InputError("the instance can't be read with this token anymore")
	}
	k.admin = me.IsAdmin
	if k.admin && k.from.SendMails && !k.mails {
		k.problems = append(k.problems, "This instance sends no e-mail: the new accounts get no link to choose their password")
	}
	// A former attempt may have died half way.
	k.steps = map[string]*tally{}
	if k.admin && k.from.GroupPath == "" {
		k.at("users")
		k.listing = true
		if err := remote.Each(ctx, k.c, "/users", url.Values{"humans": {"true"}, "without_project_bots": {"true"}, "order_by": {"id"}, "sort": {"asc"}}, func(list []remote.User, _ int) error {
			for n := range list {
				if !list[n].Person() {
					continue
				}
				k.expect("users", 1)
				if _, err := k.user(ctx, &list[n]); err != nil {
					k.count("users", func(s *tally) { s.Done, s.Failed = s.Done+1, s.Failed+1 })
					if err := k.problem(ctx, "@"+list[n].Username, err); err != nil {
						return err
					}
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	k.listing = false
	k.at("groups")
	groups, err := k.groups(ctx)
	if err != nil {
		return err
	}
	for n := range groups {
		g := &groups[n]
		if !g.Outside {
			k.expect("groups", 1)
		}
		created, err := k.group(ctx, g)
		if err != nil {
			k.count("groups", func(s *tally) { s.Done, s.Failed = s.Done+1, s.Failed+1 })
			if err := k.problem(ctx, g.FullPath, err); err != nil {
				return err
			}
		} else if !g.Outside {
			k.made("groups", created)
		}
	}
	k.at("projects")
	projects, err := k.projects(ctx)
	if err != nil {
		return err
	}
	k.expect("projects", len(projects))
	return k.Tx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM gitness_remote_queue WHERE import_id = $1`, k.run0.ID); err != nil {
			return err
		}
		for n, p := range projects {
			raw, err := json.Marshal(p)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO gitness_remote_queue (import_id, position, project) VALUES ($1, $2, $3)`, k.run0.ID, n, noNull(string(raw))); err != nil {
				return err
			}
		}
		return nil
	})
}

// groups lists the groups to copy, the parents first.
func (k *copier) groups(ctx context.Context) ([]remote.Group, error) {
	if k.from.GroupPath == "" {
		q := url.Values{"all_available": {"true"}}
		if !k.admin { // otherwise, all the public groups of a site like gitlab.com
			q = url.Values{"min_access_level": {"10"}}
		}
		list, err := remote.All[remote.Group](ctx, k.c, "/groups", q)
		return parentsFirst(list), err
	}
	list := []remote.Group{}
	parts := strings.Split(k.from.GroupPath, "/")
	for n := range parts {
		var g remote.Group
		if _, err := k.c.Get(ctx, "/groups/"+url.PathEscape(strings.Join(parts[:n+1], "/")), url.Values{"with_projects": {"false"}}, &g); err != nil {
			return nil, err
		}
		g.Outside = n < len(parts)-1
		list = append(list, g)
	}
	below, err := remote.All[remote.Group](ctx, k.c, fmt.Sprintf("/groups/%d/descendant_groups", list[len(list)-1].ID), nil)
	return parentsFirst(append(list, below...)), err
}

func parentsFirst(list []remote.Group) []remote.Group {
	slices.SortStableFunc(list, func(a, b remote.Group) int {
		return cmp.Or(strings.Count(a.FullPath, "/")-strings.Count(b.FullPath, "/"), strings.Compare(a.FullPath, b.FullPath))
	})
	return list
}

// projects lists the projects to copy: the forks first, whose branches the merge requests of the others need.
func (k *copier) projects(ctx context.Context) ([]remote.Project, error) {
	list := []remote.Project{}
	if k.from.GroupPath != "" {
		var err error
		if list, err = remote.All[remote.Project](ctx, k.c, "/groups/"+url.PathEscape(k.from.GroupPath)+"/projects", url.Values{"include_subgroups": {"true"}, "with_shared": {"false"}, "order_by": {"id"}, "sort": {"asc"}}); err != nil {
			return nil, err
		}
	} else {
		q := url.Values{"order_by": {"id"}, "sort": {"asc"}, "per_page": {"100"}}
		if !k.admin {
			q.Set("membership", "true")
		}
		for { // GitLab refuses the far pages of a long list
			var page []remote.Project
			if _, err := k.c.Get(ctx, "/projects", q, &page); err != nil {
				return nil, err
			}
			if len(page) == 0 {
				break
			}
			list = append(list, page...)
			q.Set("id_after", fmt.Sprint(page[len(page)-1].ID))
		}
	}
	list = slices.DeleteFunc(list, func(p remote.Project) bool { return p.DeletedOn != "" })
	slices.SortStableFunc(list, func(a, b remote.Project) int {
		rank := func(p remote.Project) int {
			if p.ForkedFrom != nil {
				return 0
			}
			return 1
		}
		return rank(a) - rank(b)
	})
	return list, nil
}

// local finds what was copied from an item, 0 when it wasn't.
func (k *copier) local(ctx context.Context, kind string, id int64) (int64, error) {
	return core.One[int64](ctx, k.Pool, `SELECT coalesce((SELECT local_id FROM gitness_remote_items WHERE remote_id = $1 AND kind = $2 AND item_id = $3), 0)`, k.from.ID, kind, id)
}

func (k *copier) remember(ctx context.Context, q db.Q, kind string, id, local int64) error {
	_, err := q.Exec(ctx, `INSERT INTO gitness_remote_items (remote_id, kind, item_id, local_id) VALUES ($1, $2, $3, $4)
		ON CONFLICT (remote_id, kind, item_id) DO UPDATE SET local_id = excluded.local_id, synced_at = CASE WHEN gitness_remote_items.local_id = excluded.local_id THEN gitness_remote_items.synced_at END`, k.from.ID, kind, id, local)
	return err
}

const unknownEmail = "@unknown.invalid"

// user gives the account of someone here, and creates it when there's none with the same address or the same
// username. The existing accounts aren't changed. What a robot did goes to the ghost user.
func (k *copier) user(ctx context.Context, u *remote.User) (int64, error) {
	if !u.Person() {
		return k.ghost, nil
	}
	k.people.Lock()
	defer k.people.Unlock()
	if id := k.users[u.ID]; id != 0 {
		return id, nil
	}
	id, err := k.local(ctx, itemUser, u.ID)
	if err != nil {
		return 0, err
	}
	if id != 0 {
		found, err := k.UserByID(ctx, id)
		if err != nil {
			return 0, err
		}
		if found != nil {
			if err := k.addressed(ctx, u, found); err != nil {
				return 0, err
			}
			k.users[u.ID] = id
			if k.listing {
				k.made("users", false)
			}
			return id, nil
		}
	}
	if k.admin && u.Email == "" { // the author of a text comes without its address
		var full remote.User
		if _, err := k.c.Get(ctx, fmt.Sprintf("/users/%d", u.ID), nil, &full); err == nil && full.ID == u.ID {
			if u = &full; !u.Person() {
				return k.ghost, nil
			}
		} else if remote.Unreachable(err) {
			return 0, err
		}
	}
	email := first(u.Email, u.PublicEmail)
	if email == "" {
		email = first(k.known[strings.ToLower(u.Name)], k.emails[strings.ToLower(u.Username)])
	}
	found, err := k.UserByLogin(ctx, u.Username)
	if email != "" && err == nil {
		var same *core.User
		if same, err = k.UserByLogin(ctx, email); same != nil {
			found = same
		}
	}
	if err != nil {
		return 0, err
	}
	created := found == nil
	if created {
		if found, err = k.newUser(ctx, u, email); err != nil {
			return 0, err
		}
	}
	if found.IsBot() {
		return k.ghost, nil
	}
	if err := k.addressed(ctx, u, found); err != nil {
		return 0, err
	}
	if err := k.remember(ctx, k.Pool, itemUser, u.ID, found.ID); err != nil {
		return 0, err
	}
	k.users[u.ID] = found.ID
	k.counted(created)
	return found.ID, nil
}

// counted adds an account to the progress: with a whole list of them, its size is known before.
func (k *copier) counted(created bool) {
	if !k.listing {
		k.expect("users", 1)
	}
	k.made("users", created)
}

// newUser creates an account. Only an administrator's token gives sure addresses: with another one, an
// address comes from the commits, where anyone writes the one they want, so an administrator approves the account.
func (k *copier) newUser(ctx context.Context, u *remote.User, email string) (*core.User, error) {
	sure := k.admin && u.Email != ""
	n := core.NewUser{Username: u.Username, Name: clean(u.Name), Email: email, External: u.External, CanCreateGroup: u.CanCreateGroup == nil || *u.CanCreateGroup, ProjectsLimit: 100000, Confirmed: sure, State: "blocked_pending_approval"}
	if email == "" {
		n.Email = u.Username + unknownEmail
	}
	if sure {
		n.State = "active"
		if u.State != "active" {
			n.State = "blocked"
		}
	}
	created, err := k.account(ctx, n)
	if err != nil {
		if !errors.Is(err, core.ErrTaken) {
			err = core.InputError(err.Error())
		}
		return nil, err
	}
	if sure && n.State == "active" && k.mails {
		k.accountMail(ctx, created.ID, mailWelcome, "")
	}
	return created, nil
}

// userOr gives the account of an author, or the ghost when it can't be created.
// addressed opens an account which an import made without being sure of its address, once an administrator's token tells it.
func (k *copier) addressed(ctx context.Context, u *remote.User, here *core.User) error {
	if !k.admin || !strings.Contains(u.Email, "@") || u.State != "active" || !strings.HasSuffix(here.Email, unknownEmail) && !strings.EqualFold(here.Email, u.Email) || here.State != "blocked_pending_approval" {
		return nil
	}
	tag, err := k.Pool.Exec(ctx, `UPDATE users SET email = lower($2), state = 'active', confirmed_at = now(), updated_at = now() WHERE id = $1 AND password_automatically_set
		AND NOT EXISTS (SELECT 1 FROM users WHERE lower(email) = lower($2) AND id <> $1) AND NOT EXISTS (SELECT 1 FROM emails WHERE lower(email) = lower($2) AND user_id <> $1)`, here.ID, u.Email)
	if err == nil && tag.RowsAffected() > 0 && k.mails {
		k.accountMail(ctx, here.ID, mailWelcome, "")
	}
	return err
}

// account creates one whose password nobody chose: its person gets a link for it, now or once it's approved.
func (k *copier) account(ctx context.Context, n core.NewUser) (*core.User, error) {
	u, err := k.CreateUser(ctx, n)
	if err == nil {
		_, err = k.Pool.Exec(ctx, `UPDATE users SET password_automatically_set = true WHERE id = $1`, u.ID)
	}
	return u, err
}

func (k *copier) userOr(ctx context.Context, u *remote.User) (int64, error) {
	id, err := k.user(ctx, u)
	if err != nil {
		name := ""
		if u != nil {
			name = "@" + u.Username
		}
		if err := k.problem(ctx, name, err); err != nil {
			return 0, err
		}
		id = k.ghost
		k.people.Lock()
		k.users[u.ID] = id
		k.people.Unlock()
	}
	return id, nil
}

func (k *copier) usersOf(ctx context.Context, list []*remote.User) ([]int64, error) {
	out := []int64{}
	for _, u := range list {
		id, err := k.userOr(ctx, u)
		if err != nil {
			return nil, err
		}
		if id != k.ghost && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out, nil
}

// authors creates the accounts of those who wrote the commits, which an administrator then approves:
// it's all a token which isn't an administrator's tells about them.
func (k *copier) authors(ctx context.Context, list []gitx.Signature) error {
	if len(list) > copyAuthors {
		return core.InputError(fmt.Sprintf("%d authors in the commits: their accounts aren't created", len(list)))
	}
	for _, a := range list {
		if !strings.Contains(a.Email, "@") || strings.Contains(a.Email, "noreply") || strings.Contains(a.Name, "[bot]") {
			continue
		}
		if u, err := k.UserByLogin(ctx, a.Email); err != nil || u != nil {
			if err != nil {
				return err
			}
			continue
		}
		// The account of the API with the same name was waiting for its address.
		tag, err := k.Pool.Exec(ctx, `UPDATE users SET email = $1, updated_at = now() WHERE id = (SELECT u.id FROM users u JOIN gitness_remote_items i ON i.local_id = u.id AND i.kind = 'user' AND i.remote_id = $2
			WHERE lower(u.name) = lower($3) AND u.email LIKE '%`+unknownEmail+`' ORDER BY u.id LIMIT 1) AND NOT EXISTS (SELECT 1 FROM emails WHERE lower(email) = $1)`, a.Email, k.from.ID, a.Name)
		if err != nil {
			return err
		}
		if tag.RowsAffected() > 0 {
			continue
		}
		name := core.PathOf(a.Email[:strings.Index(a.Email, "@")])
		for n, try := 1, name; n <= 5; n++ {
			_, err = k.account(ctx, core.NewUser{Username: try, Name: clean(a.Name), Email: a.Email, CanCreateGroup: true, ProjectsLimit: 100000, State: "blocked_pending_approval"})
			if !errors.Is(err, core.ErrTaken) {
				break
			}
			try = fmt.Sprintf("%s%d", name, n)
		}
		if err == nil {
			k.counted(true)
		} else if ctx.Err() != nil {
			return ctx.Err()
		} // an address or a name which can't be the one of an account
	}
	return nil
}

// group copies a group, with its labels, its milestones, its members and its boards.
func (k *copier) group(ctx context.Context, g *remote.Group) (created bool, err error) {
	var parent *core.Namespace
	full := g.Path
	if g.ParentID != nil {
		id, err := k.local(ctx, itemGroup, *g.ParentID)
		if err == nil && id != 0 {
			parent, err = k.NamespaceByRef(ctx, fmt.Sprint(id))
		}
		if err != nil {
			return false, err
		}
		if parent == nil {
			if parent, err = k.NamespaceByRef(ctx, g.FullPath[:max(0, strings.LastIndex(g.FullPath, "/"))]); err != nil {
				return false, err
			}
		}
		if parent == nil || parent.Type != "Group" {
			return false, core.InputError("its parent group wasn't copied")
		}
		full = parent.FullPath + "/" + g.Path
	}
	var here *core.Namespace
	id, err := k.local(ctx, itemGroup, g.ID)
	if err == nil && id != 0 {
		here, err = k.NamespaceByRef(ctx, fmt.Sprint(id))
	}
	if err == nil && here == nil {
		here, err = k.NamespaceByRef(ctx, full)
	}
	if err != nil {
		return false, err
	}
	if here != nil && here.Type != "Group" {
		return false, core.InputError("a user has this path")
	}
	if created = here == nil; created {
		level := core.VisibilityLevel(g.Visibility, core.Private)
		if parent != nil {
			level = min(level, parent.VisibilityLevel)
		}
		if here, err = k.CreateGroup(ctx, k.by, core.NewGroup{Name: clean(g.Name), Path: g.Path, Description: clean(g.Description), Parent: parent, Visibility: level}); err != nil {
			return false, err
		}
	}
	if err := k.remember(ctx, k.Pool, itemGroup, g.ID, here.ID); err != nil {
		return created, err
	}
	o := place{path: fmt.Sprintf("/groups/%d", g.ID), name: g.FullPath, column: "group_id", id: here.ID, groups: here.TraversalIDs, kind: "Namespace", namespace: here.ID, created: created}
	if err := k.recall(ctx, &o, itemGroup, g.ID); err != nil {
		return created, err
	}
	if err := o.once("description", g.Description, func(replace bool) error {
		if created || !replace || g.Outside {
			return nil
		}
		_, err := k.Pool.Exec(ctx, `UPDATE namespace_details SET description = $2, updated_at = now() WHERE namespace_id = $1`, here.ID, clean(g.Description))
		return err
	}); err != nil {
		return created, err
	}
	parts := []func(context.Context, *place) error{k.labels, k.milestones}
	if !g.Outside {
		parts = append(parts, k.members, k.boards)
	}
	for _, part := range parts {
		if err := part(ctx, &o); err != nil {
			if err := k.problem(ctx, g.FullPath, err); err != nil {
				return created, err
			}
		}
	}
	if err := k.note(ctx, &o, itemGroup, g.ID); err != nil {
		return created, err
	}
	if created && !g.Outside {
		// Who runs the import only stays when the group would have no owner.
		_, err = k.Pool.Exec(ctx, `DELETE FROM members m WHERE source_type = 'Namespace' AND source_id = $1 AND user_id = $2 AND NOT ($2 = ANY($3))
			AND EXISTS (SELECT 1 FROM members WHERE source_type = 'Namespace' AND source_id = $1 AND access_level = 50 AND user_id <> $2)`, here.ID, k.by.ID, o.copied)
	}
	return created, err
}

// place is the group or the project whose labels, milestones, members and boards are copied.
type place struct {
	path, name string // there
	column     string
	id         int64
	groups     []int64 // the group and its parents, whose labels it has too
	kind       string
	namespace  int64
	created    bool
	copied     []int64 // the members

	mu   sync.Mutex
	seen map[string]string
}

// once writes a thing which has no date, when it isn't as the last import saw it there: what was changed here
// since then stays. replace is false when it was never seen, and what is already here must stay.
func (o *place) once(key string, v any, write func(replace bool) error) error {
	mark, err := print(v)
	if err != nil {
		return err
	}
	o.mu.Lock()
	old, known := o.seen[key]
	o.mu.Unlock()
	if old == mark {
		return nil
	}
	if err := write(known || o.created); err != nil {
		return err
	}
	o.mu.Lock()
	o.seen[key] = mark
	o.mu.Unlock()
	return nil
}

// recall and note keep what an import saw for the next one.
func (k *copier) recall(ctx context.Context, o *place, kind string, id int64) error {
	raw, err := core.One[[]byte](ctx, k.Pool, `SELECT seen FROM gitness_remote_items WHERE remote_id = $1 AND kind = $2 AND item_id = $3`, k.from.ID, kind, id)
	o.seen = map[string]string{}
	if err == nil && len(raw) > 0 {
		err = json.Unmarshal(raw, &o.seen)
	}
	return err
}

func (k *copier) note(ctx context.Context, o *place, kind string, id int64) error {
	raw, err := json.Marshal(o.seen)
	if err != nil {
		return err
	}
	_, err = k.Pool.Exec(ctx, `UPDATE gitness_remote_items SET seen = $4 WHERE remote_id = $1 AND kind = $2 AND item_id = $3`, k.from.ID, kind, id, noNull(string(raw)))
	return err
}

func (k *copier) labels(ctx context.Context, o *place) error {
	q, kind := url.Values{"only_group_labels": {"true"}, "include_ancestor_groups": {"false"}}, "GroupLabel"
	if o.kind == "Project" {
		q, kind = url.Values{"include_ancestor_groups": {"false"}}, "ProjectLabel"
	}
	type label struct { // gitness gives the ones of the parents too
		remote.Label
		IsProject *bool `json:"is_project_label"`
	}
	return remote.Each(ctx, k.c, o.path+"/labels", q, func(list []label, _ int) error {
		for _, l := range list {
			if l.IsProject != nil && *l.IsProject != (o.kind == "Project") {
				continue
			}
			color := l.Color
			if !colorRe.MatchString(color) {
				color = labelColor(l.Name)
			}
			if err := o.once("label:"+l.Name, l.Label, func(replace bool) error {
				args := []any{o.id, clean(l.Name), color, clean(l.Description)}
				if replace {
					tag, err := k.Pool.Exec(ctx, `UPDATE labels SET color = $3, description = nullif($4, ''), updated_at = now() WHERE `+o.column+` = $1 AND title = $2`, args...)
					if err != nil || tag.RowsAffected() > 0 {
						return err
					}
				}
				_, err := k.Pool.Exec(ctx, `INSERT INTO labels (`+o.column+`, title, color, description, type, created_at, updated_at) VALUES ($1, $2, $3, nullif($4, ''), $5, now(), now()) ON CONFLICT DO NOTHING`, append(args, kind)...)
				return err
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

// dated is what tells which side has the last change of something.
type dated struct {
	ID                   int64
	CreatedAt, UpdatedAt time.Time
}

// newer reports a row which was changed here after its last change there: it stays.
func (d *dated) newer(there *time.Time) bool { return d.UpdatedAt.After(when(there)) }

// print is a short mark of a content, to see that it changed.
func print(v any) (string, error) {
	raw, err := json.Marshal(v)
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:8]), err
}

// stays tells whether an issue or a merge request which is here is left as it is. Its date alone isn't enough: a new
// comment changes it there, which must not bring an old title back. What was changed on both sides is told, and the
// last change wins.
func (k *copier) stays(ctx context.Context, tx pgx.Tx, p *source, what, kind string, id int64, mark string, old *dated, created, updated *time.Time) (bool, error) {
	type row struct {
		LocalID int64
		Mark    string
	}
	last, err := core.Row[row](ctx, tx, `SELECT local_id, coalesce(seen->>'mark', '') mark FROM gitness_remote_items WHERE remote_id = $1 AND kind = $2 AND item_id = $3`, k.from.ID, kind, id)
	if err != nil {
		return false, err
	}
	if last == nil || last.LocalID != old.ID {
		if !same(old.CreatedAt, created) {
			return false, notSame
		}
		return old.newer(updated), nil // what the import didn't bring itself
	}
	if last.Mark == mark {
		return true, nil
	}
	if p.last == nil || !old.UpdatedAt.After(p.last.Add(copySkew)) {
		return old.newer(updated), nil
	}
	if old.newer(updated) {
		k.tell(what + ": changed on both sides, the version of this instance is the most recent one and stays")
		return true, nil
	}
	k.tell(what + ": changed on both sides, the version of the other instance is the most recent one and replaces it")
	return false, nil
}

func (k *copier) mark(ctx context.Context, tx pgx.Tx, kind string, id, local int64, mark string) error {
	_, err := tx.Exec(ctx, `INSERT INTO gitness_remote_items (remote_id, kind, item_id, local_id, seen) VALUES ($1, $2, $3, $4, jsonb_build_object('mark', $5::text))
		ON CONFLICT (remote_id, kind, item_id) DO UPDATE SET local_id = excluded.local_id, seen = excluded.seen`, k.from.ID, kind, id, local, mark)
	return err
}

func (k *copier) milestones(ctx context.Context, o *place) error {
	return remote.Each(ctx, k.c, o.path+"/milestones", nil, func(list []remote.Milestone, _ int) error {
		for _, m := range list {
			if (m.GroupID == nil) != (o.kind == "Project") {
				continue
			}
			state := "active"
			if m.State == "closed" {
				state = "closed"
			}
			old, err := core.Row[dated](ctx, k.Pool, `SELECT id, created_at, updated_at FROM milestones WHERE `+o.column+` = $1 AND iid = $2`, o.id, m.IID)
			if err != nil {
				return err
			}
			args := []any{o.id, m.IID, clean(m.Title), clean(m.Description), state, date(m.DueDate), date(m.StartDate), when(m.UpdatedAt)}
			switch {
			case old == nil:
				_, err = k.Pool.Exec(ctx, `INSERT INTO milestones (`+o.column+`, iid, title, description, state, due_date, start_date, updated_at, created_at) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`, append(args, when(m.CreatedAt))...)
			case !same(old.CreatedAt, m.CreatedAt):
				err = k.problem(ctx, fmt.Sprintf("%s%%%d", o.name, m.IID), notSame)
			case !old.newer(m.UpdatedAt):
				_, err = k.Pool.Exec(ctx, `UPDATE milestones SET title = $3, description = $4, state = $5, due_date = $6, start_date = $7, updated_at = $8 WHERE `+o.column+` = $1 AND iid = $2`, args...)
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
}

func (k *copier) members(ctx context.Context, o *place) error {
	return remote.Each(ctx, k.c, o.path+"/members", nil, func(list []remote.Member, _ int) error {
		for n := range list {
			m := &list[n]
			id, err := k.userOr(ctx, &m.User)
			if err != nil {
				return err
			}
			level := m.AccessLevel
			if id == k.ghost || level < core.Guest || level > core.Owner {
				continue
			}
			o.copied = append(o.copied, id)
			if err := o.once(fmt.Sprintf("member:%d", m.ID), M{"level": level, "until": m.ExpiresAt}, func(replace bool) error {
				if !replace {
					if on, err := core.One[bool](ctx, k.Pool, `SELECT EXISTS (SELECT 1 FROM members WHERE source_type = $1 AND source_id = $2 AND user_id = $3)`, o.kind, o.id, id); err != nil || on {
						return err
					}
				}
				return core.AddMember(ctx, k.Pool, o.kind, o.id, o.namespace, id, level, date(m.ExpiresAt), &k.by.ID)
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

// labelIDs are the labels which can be used in a place, by name: its own win over the ones of its groups.
func (k *copier) labelIDs(ctx context.Context, o *place) (map[string]int64, error) {
	type row struct {
		ID    int64
		Title string
	}
	rows, err := core.Rows[row](ctx, k.Pool, `SELECT id, title FROM labels WHERE `+o.column+` = $1 OR group_id = ANY($2) ORDER BY coalesce(`+o.column+` = $1, false), id`, o.id, o.groups)
	out := map[string]int64{}
	for _, r := range rows {
		out[r.Title] = r.ID
	}
	return out, err
}

func (k *copier) boards(ctx context.Context, o *place) error {
	list, err := remote.All[remote.Board](ctx, k.c, o.path+"/boards", nil)
	if err != nil || len(list) == 0 {
		return err
	}
	labels, err := k.labelIDs(ctx, o)
	if err != nil {
		return err
	}
	for _, b := range list {
		k.expect("boards", 1)
		created := false
		if err := o.once(fmt.Sprintf("board:%d", b.ID), b, func(replace bool) (err error) {
			created, err = k.board(ctx, o, &b, labels, replace)
			return err
		}); err != nil {
			return err
		}
		k.made("boards", created)
	}
	return nil
}

func (k *copier) board(ctx context.Context, o *place, b *remote.Board, labels map[string]int64, replace bool) (created bool, err error) {
	id, err := k.local(ctx, itemBoard, b.ID)
	if err != nil {
		return false, err
	}
	return created, k.Tx(ctx, func(tx pgx.Tx) error {
		here, err := core.One[int64](ctx, tx, `SELECT coalesce((SELECT id FROM boards WHERE `+o.column+` = $1 AND (id = $2 OR lower(name) = lower($3)) ORDER BY id <> $2, id LIMIT 1), 0)`, o.id, id, clean(b.Name))
		if err != nil {
			return err
		}
		if created = here == 0; created {
			if here, err = core.One[int64](ctx, tx, `INSERT INTO boards (name, `+o.column+`, created_at, updated_at) VALUES ($1, $2, now(), now()) RETURNING id`, clean(b.Name), o.id); err != nil {
				return err
			}
		}
		if err := k.remember(ctx, tx, itemBoard, b.ID, here); err != nil || !created && !replace {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE boards SET name = $2, hide_backlog_list = $3, hide_closed_list = $4, updated_at = now() WHERE id = $1`, here, clean(b.Name), b.HideBacklog, b.HideClosed); err != nil {
			return err
		}
		kept := []int64{}
		for _, l := range b.Lists {
			if l.Label == nil || labels[clean(l.Label.Name)] == 0 {
				continue // a list of a person or of a milestone, which gitness doesn't have
			}
			label := labels[clean(l.Label.Name)]
			kept = append(kept, label)
			if _, err := tx.Exec(ctx, `INSERT INTO lists (board_id, label_id, list_type, position, max_issue_count, `+o.column+`, created_at, updated_at) VALUES ($1, $2, 1, $3, $4, $5, now(), now())
				ON CONFLICT (board_id, label_id) DO UPDATE SET position = excluded.position, max_issue_count = excluded.max_issue_count, updated_at = now()`, here, label, l.Position, l.Max, o.id); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, `DELETE FROM lists WHERE board_id = $1 AND list_type = 1 AND NOT label_id = ANY($2)`, here, kept)
		return err
	})
}

// linkForks ties the forks to their origin, once both are here.
func (k *copier) linkForks(ctx context.Context) error {
	type row struct{ Fork, Origin int64 }
	rows, err := core.Rows[row](ctx, k.Pool, `SELECT f.id fork, o.id origin FROM gitness_remote_queue q
		JOIN gitness_remote_items a ON a.remote_id = $2 AND a.kind = 'project' AND a.item_id = (q.project->>'id')::bigint JOIN projects f ON f.id = a.local_id
		JOIN gitness_remote_items b ON b.remote_id = $2 AND b.kind = 'project' AND b.item_id = (q.project->'forked_from_project'->>'id')::bigint JOIN projects o ON o.id = b.local_id
		WHERE q.import_id = $1 AND f.id <> o.id AND NOT EXISTS (SELECT 1 FROM fork_network_members WHERE project_id = f.id)`, k.run0.ID, k.from.ID)
	if err != nil {
		return err
	}
	for _, r := range rows {
		if err := k.Tx(ctx, func(tx pgx.Tx) error { return core.LinkFork(ctx, tx, r.Fork, r.Origin) }); err != nil {
			return err
		}
	}
	return nil
}

func noNull(json string) string { return strings.ReplaceAll(json, `\u0000`, "") }

// clean makes a text fit for PostgreSQL.
func clean(s string) string { return strings.ToValidUTF8(strings.ReplaceAll(s, "\x00", ""), "?") }

func date(s string) *time.Time {
	t, err := time.Parse(time.DateOnly, s[:min(len(s), 10)])
	if err != nil {
		return nil
	}
	return &t
}

// when is a date as in GitLab's columns, now when it's unknown.
func when(t *time.Time) time.Time {
	if t == nil {
		return core.Now()
	}
	return t.UTC().Truncate(time.Microsecond)
}
