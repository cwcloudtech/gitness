package core

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/db"
	"gitness-api/internal/gitx"
)

// The actions of the events.
const (
	ActionCreated, ActionUpdated, ActionClosed, ActionReopened, ActionPushed, ActionCommented = 1, 2, 3, 4, 5, 6
	ActionMerged, ActionJoined, ActionLeft, ActionDestroyed, ActionApproved                   = 7, 8, 9, 10, 12
)

// Event is a line of the activity.
type Event struct {
	Project, Group *int64
	Author         int64
	Action         int
	TargetType     string
	TargetID       int64
}

// Event writes a line of the activity.
func (a *App) Event(ctx context.Context, q db.Q, e Event) error {
	_, err := a.event(ctx, q, e)
	return err
}

func (a *App) event(ctx context.Context, q db.Q, e Event) (id int64, err error) {
	var tt *string
	var tid *int64
	if e.TargetType != "" {
		tt, tid = &e.TargetType, &e.TargetID
	}
	err = q.QueryRow(ctx, `INSERT INTO events (project_id, group_id, author_id, action, target_type, target_id, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, now(), now()) RETURNING id`, e.Project, e.Group, e.Author, e.Action, tt, tid).Scan(&id)
	if err == nil && e.Project != nil {
		_, err = q.Exec(ctx, `UPDATE projects SET last_activity_at = $2 WHERE id = $1`, *e.Project, Now())
	}
	return id, err
}

// RefChange is a reference moved by a push: a ZeroSHA side is a creation or a deletion.
type RefChange struct {
	Old, New, Ref string
	// Options are the push options (ci.skip, merge_request.create...).
	Options []string
	// Fixer: it comes from an agent which corrects a failed pipeline.
	Fixer bool `json:",omitempty"`
}

func (c RefChange) Created() bool { return strings.Trim(c.Old, "0") == "" }
func (c RefChange) Deleted() bool { return strings.Trim(c.New, "0") == "" }
func (c RefChange) IsTag() bool   { return strings.HasPrefix(c.Ref, "refs/tags/") }
func (c RefChange) IsBranch() bool {
	return strings.HasPrefix(c.Ref, "refs/heads/")
}

// Name is the branch or the tag.
func (c RefChange) Name() string {
	return strings.TrimPrefix(strings.TrimPrefix(c.Ref, "refs/heads/"), "refs/tags/")
}

// Protection is what a protected branch asks for. Absent, everything is open to the developers.
type Protection struct {
	ID          int64
	Name        string
	Push, Merge []AccessRule
	AllowForce  bool
}

// AccessRule is a role, a user or a group (0: nobody).
type AccessRule struct {
	ID          int64
	AccessLevel *int
	UserID      *int64
	GroupID     *int64
	DeployKeyID *int64
}

// WildcardMatch matches the names of the protected branches and tags: * is anything.
func WildcardMatch(pattern, name string) bool {
	if !strings.Contains(pattern, "*") {
		return pattern == name
	}
	parts := strings.Split(pattern, "*")
	if !strings.HasPrefix(name, parts[0]) {
		return false
	}
	name = name[len(parts[0]):]
	for _, p := range parts[1 : len(parts)-1] {
		i := strings.Index(name, p)
		if i < 0 {
			return false
		}
		name = name[i+len(p):]
	}
	return strings.HasSuffix(name, parts[len(parts)-1])
}

// Protections lists the protected branches of a project and of its groups.
func (a *App) Protections(ctx context.Context, p *Project) ([]Protection, error) {
	type row struct {
		ID             int64
		Name           string
		AllowForcePush bool
	}
	rows, err := Rows[row](ctx, a.Pool, `SELECT id, name, allow_force_push FROM protected_branches WHERE project_id = $1 OR namespace_id = ANY($2) ORDER BY name`, p.ID, p.TraversalIDs)
	if err != nil {
		return nil, err
	}
	out := make([]Protection, 0, len(rows))
	for _, r := range rows {
		pr := Protection{ID: r.ID, Name: r.Name, AllowForce: r.AllowForcePush}
		if pr.Push, err = Rows[AccessRule](ctx, a.Pool, `SELECT id, access_level, user_id, group_id, deploy_key_id FROM protected_branch_push_access_levels WHERE protected_branch_id = $1 ORDER BY id`, r.ID); err != nil {
			return nil, err
		}
		if pr.Merge, err = Rows[AccessRule](ctx, a.Pool, `SELECT id, access_level, user_id, group_id FROM protected_branch_merge_access_levels WHERE protected_branch_id = $1 ORDER BY id`, r.ID); err != nil {
			return nil, err
		}
		out = append(out, pr)
	}
	return out, nil
}

// Allowed applies the rules to a user and their role.
func (a *App) Allowed(ctx context.Context, rules []AccessRule, u *User, level int) bool {
	for _, r := range rules {
		switch {
		case r.UserID != nil:
			if *r.UserID == u.ID && level >= Developer {
				return true
			}
		case r.GroupID != nil:
			if l, err := a.GroupAccess(ctx, u, *r.GroupID); err == nil && l >= Developer && level >= Developer {
				return true
			}
		case r.DeployKeyID != nil:
		case r.AccessLevel != nil && *r.AccessLevel > 0 && (level >= *r.AccessLevel || u.Admin):
			return true
		}
	}
	return false
}

// Match keeps the protections of a branch.
func Match(list []Protection, branch string) []Protection {
	var out []Protection
	for _, p := range list {
		if WildcardMatch(p.Name, branch) {
			out = append(out, p)
		}
	}
	return out
}

// ProtectedRef reports a protected branch or tag: the jobs get the protected variables there.
func (a *App) ProtectedRef(ctx context.Context, p *Project, name string, tag bool) (bool, error) {
	if tag {
		names, err := Col[string](ctx, a.Pool, `SELECT name FROM protected_tags WHERE project_id = $1`, p.ID)
		for _, n := range names {
			if WildcardMatch(n, name) {
				return true, err
			}
		}
		return false, err
	}
	list, err := a.Protections(ctx, p)
	return len(Match(list, name)) > 0, err
}

// CanUpdateRef tells why a push isn't allowed, or nil. merge is a merge from the interface.
func (a *App) CanUpdateRef(ctx context.Context, p *Project, u *User, level int, c RefChange, merge bool, isForce func() bool) error {
	if p.Archived {
		return InputError("The repository is archived: it's read-only.")
	}
	if level < Developer {
		return InputError("You are not allowed to push code to this project.")
	}
	if err := a.Writable(ctx, p.ID); err != nil {
		return err
	}
	switch {
	case c.IsTag():
		if !c.Created() && level < Maintainer {
			return InputError("You are not allowed to change existing tags on this project.")
		}
		type row struct {
			ID   int64
			Name string
		}
		rows, err := Rows[row](ctx, a.Pool, `SELECT id, name FROM protected_tags WHERE project_id = $1`, p.ID)
		if err != nil {
			return err
		}
		for _, r := range rows {
			if !WildcardMatch(r.Name, c.Name()) {
				continue
			}
			if !c.Created() {
				return InputError("Protected tags cannot be updated or deleted.")
			}
			rules, err := Rows[AccessRule](ctx, a.Pool, `SELECT id, access_level, user_id, group_id, deploy_key_id FROM protected_tag_create_access_levels WHERE protected_tag_id = $1`, r.ID)
			if err != nil {
				return err
			}
			if !a.Allowed(ctx, rules, u, level) {
				return InputError("You are not allowed to create this tag as it is protected.")
			}
		}
	case c.IsBranch():
		all, err := a.Protections(ctx, p)
		if err != nil {
			return err
		}
		matching := Match(all, c.Name())
		if len(matching) == 0 {
			return nil
		}
		if c.Deleted() {
			if level < Maintainer || c.Name() == a.Repo(p).DefaultBranch(ctx) {
				return InputError("You are not allowed to delete protected branches from this project.")
			}
			return nil
		}
		force := !c.Created() && !merge && isForce()
		for _, m := range matching {
			if force && !m.AllowForce {
				continue
			}
			if a.Allowed(ctx, m.Push, u, level) || (merge && a.Allowed(ctx, m.Merge, u, level)) {
				return nil
			}
		}
		if force {
			return InputError("You are not allowed to force push code to a protected branch on this project.")
		}
		return InputError("You are not allowed to push code to protected branches on this project.")
	default:
		return InputError("Only the branches and the tags can be pushed.")
	}
	return nil
}

// WriteRef moves a reference from the interface or the API, and tells everyone like a push.
// The rights were checked before.
func (a *App) WriteRef(ctx context.Context, p *Project, u *User, ref, old, sha string) error {
	c := RefChange{Old: old, New: sha, Ref: ref}
	if err := a.MoveRef(ctx, p, u, c); err != nil {
		return err
	}
	a.AfterPush(ctx, p, u, c)
	return nil
}

// MoveRef moves a reference, and tells nobody.
func (a *App) MoveRef(ctx context.Context, p *Project, u *User, c RefChange) error {
	if err := a.Writable(ctx, p.ID); err != nil {
		return err
	}
	if p.Scion && c.IsBranch() {
		return a.Scion.Move(ctx, p, u, c)
	}
	repo := a.Repo(p)
	if c.Deleted() {
		return repo.DeleteRef(ctx, c.Ref)
	}
	return repo.UpdateRef(ctx, c.Ref, c.New, c.Old)
}

// AfterPush does what follows a push: the default branch, the activity, the webhooks, the
// merge requests and the pipelines.
func (a *App) AfterPush(ctx context.Context, p *Project, u *User, c RefChange) {
	repo := a.Repo(p)
	if c.IsBranch() && c.Created() {
		if head := repo.DefaultBranch(ctx); head != c.Name() && repo.Ref(ctx, "refs/heads/"+head) == "" {
			_ = repo.SetDefaultBranch(ctx, c.Name())
		}
		if repo.DefaultBranch(ctx) == c.Name() {
			a.protectDefault(ctx, p)
		}
	}
	c.Fixer = strings.HasPrefix(TrailOf(ctx).Token, FixerTokenPrefix)
	task := Task{Project: p.ID}.With(c)
	if u != nil {
		task.User = u.ID
	}
	a.Later(ctx, "push", task)
	a.Later(ctx, "after_push", task)
}

func (a *App) pushJobs() {
	a.Handle("push", func(ctx context.Context, t Task, p *Project, u *User) error {
		var c RefChange
		if err := json.Unmarshal(t.Data, &c); err != nil {
			return err
		}
		commits, total := a.pushedCommits(ctx, a.Repo(p), c)
		if err := a.pushEvent(ctx, p, u, c, commits, total); err != nil {
			return err
		}
		_, _ = a.Pool.Exec(ctx, `UPDATE projects SET last_repository_updated_at = $2, last_activity_at = $2 WHERE id = $1`, p.ID, Now())
		kind := "push_events"
		if c.IsTag() {
			kind = "tag_push_events"
		}
		a.Hook(ctx, p, kind, a.PushPayload(ctx, p, u, c, commits, total))
		return nil
	})
	a.Handle("after_push", func(ctx context.Context, t Task, p *Project, u *User) error {
		var c RefChange
		if err := json.Unmarshal(t.Data, &c); err != nil {
			return err
		}
		// Two pushes at once on a merge request would both count its new commits.
		return a.WithLock(ctx, "push:"+strconv.FormatInt(p.ID, 10), time.Minute, func(ctx context.Context) error {
			for _, f := range a.OnPush {
				f(ctx, p, u, c)
			}
			return nil
		})
	})
}

func (a *App) protectDefault(ctx context.Context, p *Project) {
	name := a.Repo(p).DefaultBranch(ctx)
	if n, err := One[int](ctx, a.Pool, `SELECT count(*) FROM protected_branches WHERE project_id = $1`, p.ID); err != nil || n > 0 || name == "" {
		return
	}
	if err := a.Tx(ctx, func(tx pgx.Tx) error {
		return a.ProtectBranch(ctx, tx, p, name, []int{Maintainer}, []int{Maintainer}, false)
	}); err != nil {
		a.warn("default branch protection", err)
	}
}

// ProtectBranch protects a branch, by roles.
func (a *App) ProtectBranch(ctx context.Context, tx pgx.Tx, p *Project, name string, push, merge []int, force bool) error {
	id, err := One[int64](ctx, tx, `INSERT INTO protected_branches (project_id, name, allow_force_push, created_at, updated_at) VALUES ($1, $2, $3, $4, $4) RETURNING id`, p.ID, name, force, Now())
	if err != nil {
		return err
	}
	for table, levels := range map[string][]int{"push": push, "merge": merge} {
		for _, l := range levels {
			if _, err := tx.Exec(ctx, `INSERT INTO protected_branch_`+table+`_access_levels (protected_branch_id, access_level, protected_branch_project_id, created_at, updated_at) VALUES ($1, $2, $3, $4, $4)`, id, l, p.ID, Now()); err != nil {
				return err
			}
		}
	}
	return nil
}

// pushedCommits are the last 20 commits of a push, the oldest first, and how many there are.
func (a *App) pushedCommits(ctx context.Context, repo gitx.Repo, c RefChange) ([]gitx.Commit, int) {
	if c.Deleted() {
		return nil, 0
	}
	rng := c.Old + ".." + c.New
	if c.Created() {
		rng = c.New
		if head := repo.DefaultBranch(ctx); head != c.Name() && !c.IsTag() {
			if base := repo.Ref(ctx, "refs/heads/"+head); base != "" {
				rng = base + ".." + c.New
			}
		}
	}
	list, err := repo.Log(ctx, rng, gitx.LogOptions{Limit: 20})
	if err != nil {
		return nil, 0
	}
	for i, j := 0, len(list)-1; i < j; i, j = i+1, j-1 {
		list[i], list[j] = list[j], list[i]
	}
	return list, repo.Count(ctx, rng)
}

func (a *App) pushEvent(ctx context.Context, p *Project, u *User, c RefChange, commits []gitx.Commit, total int) error {
	return a.Tx(ctx, func(tx pgx.Tx) error {
		id, err := a.event(ctx, tx, Event{Project: &p.ID, Author: u.ID, Action: ActionPushed})
		if err != nil {
			return err
		}
		action, refType := 2, 0 // pushed, branch
		if c.Created() {
			action = 0
		} else if c.Deleted() {
			action = 1
		}
		if c.IsTag() {
			refType = 1
		}
		title := ""
		if n := len(commits); n > 0 {
			title = commits[n-1].Title()
		}
		if r := []rune(title); len(r) > 70 {
			title = string(r[:67]) + "..."
		}
		sha := func(s string) []byte {
			if strings.Trim(s, "0") == "" {
				return nil
			}
			b, _ := hex.DecodeString(s)
			return b
		}
		_, err = tx.Exec(ctx, `INSERT INTO push_event_payloads (event_id, commit_count, action, ref_type, commit_from, commit_to, ref, commit_title, project_id)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`, id, total, action, refType, sha(c.Old), sha(c.New), c.Name(), title, p.ID)
		return err
	})
}

// HookProject is the project of the webhooks.
func (a *App) HookProject(ctx context.Context, p *Project) map[string]any {
	return map[string]any{"id": p.ID, "name": p.Name, "description": Deref(p.Description), "web_url": a.WebURL("%s", p.FullPath), "avatar_url": a.ProjectAvatar(p),
		"git_ssh_url": a.Cfg.SSHURL(p.FullPath), "git_http_url": a.WebURL("%s.git", p.FullPath), "namespace": p.NamespaceName, "visibility_level": p.VisibilityLevel,
		"path_with_namespace": p.FullPath, "default_branch": a.Repo(p).DefaultBranch(ctx), "ci_config_path": Deref(p.CiConfigPath),
		"homepage": a.WebURL("%s", p.FullPath), "url": a.Cfg.SSHURL(p.FullPath), "ssh_url": a.Cfg.SSHURL(p.FullPath), "http_url": a.WebURL("%s.git", p.FullPath)}
}

// ProjectAvatar is the uploaded picture, nil without any.
func (a *App) ProjectAvatar(p *Project) any {
	return a.Picture("project", p.ID, p.Avatar, p.UpdatedAt)
}

// Picture is the address of a picture, nil without any. The date is GitLab's too: a new picture
// which has the name of the old one isn't hidden by the caches.
func (a *App) Picture(kind string, id int64, name *string, changed *time.Time) any {
	if Deref(name) == "" {
		return nil
	}
	at := a.WebURL("uploads/-/system/%s/avatar/%d/%s", kind, id, url.PathEscape(*name))
	if changed != nil {
		at += "?v=" + strconv.FormatInt(changed.Unix(), 10)
	}
	return at
}

// HookUser is the user of the webhooks.
func (a *App) HookUser(u *User) map[string]any {
	email := u.PublicEmail
	if email == "" {
		email = "[REDACTED]"
	}
	return map[string]any{"id": u.ID, "name": u.Name, "username": u.Username, "avatar_url": a.AvatarURL(u), "email": email}
}

// HookRepository is the repository of the webhooks.
func (a *App) HookRepository(p *Project) map[string]any {
	return map[string]any{"name": p.Name, "url": a.Cfg.SSHURL(p.FullPath), "description": Deref(p.Description), "homepage": a.WebURL("%s", p.FullPath)}
}

// HookCommit is a commit of the webhooks.
func (a *App) HookCommit(p *Project, c gitx.Commit) map[string]any {
	return map[string]any{"id": c.ID, "message": c.Message, "title": c.Title(), "timestamp": c.CommittedDate.Format(time.RFC3339),
		"url": a.WebURL("%s/-/commit/%s", p.FullPath, c.ID), "author": map[string]any{"name": c.AuthorName, "email": c.AuthorEmail}}
}

// PushPayload is the body of the push and tag webhooks.
func (a *App) PushPayload(ctx context.Context, p *Project, u *User, c RefChange, commits []gitx.Commit, total int) map[string]any {
	kind := "push"
	if c.IsTag() {
		kind = "tag_push"
	}
	repo := a.Repo(p)
	list := make([]map[string]any, 0, len(commits))
	for _, commit := range commits {
		m := a.HookCommit(p, commit)
		added, modified, removed := []string{}, []string{}, []string{}
		changes, _ := repo.Changed(ctx, "", commit.ID)
		for _, x := range changes {
			switch x.Status {
			case "A":
				added = append(added, x.Path)
			case "M", "T":
				modified = append(modified, x.Path)
			case "D":
				removed = append(removed, x.Path)
			}
		}
		m["added"], m["modified"], m["removed"] = added, modified, removed
		list = append(list, m)
	}
	var checkout any
	message := any(nil)
	if !c.Deleted() {
		checkout = c.New
		if c.IsTag() {
			checkout = repo.Ref(ctx, c.New+"^{commit}")
			if refs, err := repo.Refs(ctx, c.Ref, "", ""); err == nil && len(refs) == 1 && refs[0].Message != "" {
				message = refs[0].Message
			}
		}
	}
	project := a.HookProject(ctx, p)
	repository := a.HookRepository(p)
	repository["git_http_url"], repository["git_ssh_url"], repository["visibility_level"] = project["git_http_url"], project["git_ssh_url"], p.VisibilityLevel
	return map[string]any{"object_kind": kind, "event_name": kind, "before": c.Old, "after": c.New, "ref": c.Ref, "ref_protected": func() bool { b, _ := a.ProtectedRef(ctx, p, c.Name(), c.IsTag()); return b }(),
		"checkout_sha": checkout, "message": message, "user_id": u.ID, "user_name": u.Name, "user_username": u.Username, "user_email": u.PublicEmail, "user_avatar": a.AvatarURL(u),
		"project_id": p.ID, "project": project, "commits": list, "total_commits_count": total, "push_options": pushOptions(c.Options), "repository": repository}
}

func pushOptions(list []string) map[string]any {
	out := map[string]any{}
	for _, o := range list {
		key, value, ok := strings.Cut(o, "=")
		ns, name, two := strings.Cut(key, ".")
		if !two {
			continue
		}
		m, _ := out[ns].(map[string]any)
		if m == nil {
			m = map[string]any{}
			out[ns] = m
		}
		if ok {
			m[name] = value
		} else {
			m[name] = true
		}
	}
	return out
}

func (a *App) warn(what string, err error) {
	if err != nil && !errors.Is(err, context.Canceled) {
		logWarn(what, err)
	}
}

// ArchiveName is the directory of a downloaded archive.
func ArchiveName(p *Project, ref, sha string) string {
	return fmt.Sprintf("%s-%s-%s", p.Path, strings.ReplaceAll(path.Clean(ref), "/", "-"), sha)
}
