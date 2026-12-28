package api

import (
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/core"
	"gitness-api/internal/gitx"
	"gitness-api/internal/httpx"
)

func (s *API) commitView(p *core.Project, c gitx.Commit, stats bool) M {
	parents := c.Parents
	if parents == nil {
		parents = []string{}
	}
	m := M{"id": c.ID, "short_id": c.ID[:min(8, len(c.ID))], "created_at": c.CommittedDate.Format("2006-01-02T15:04:05.000-07:00"), "parent_ids": parents, "title": c.Title(), "message": c.Message,
		"author_name": c.AuthorName, "author_email": c.AuthorEmail, "authored_date": c.AuthoredDate.Format("2006-01-02T15:04:05.000-07:00"), "committer_name": c.CommitterName, "committer_email": c.CommitterEmail,
		"committed_date": c.CommittedDate.Format("2006-01-02T15:04:05.000-07:00"), "trailers": M{}, "extended_trailers": M{}, "web_url": s.WebURL("%s/-/commit/%s", p.FullPath, c.ID)}
	if stats {
		m["stats"] = M{"additions": c.Additions, "deletions": c.Deletions, "total": c.Total}
	}
	return m
}

func gitErr(err error, what string) error {
	var a gitx.ActionError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &a):
		return httpx.Invalid(string(a))
	case errors.Is(err, gitx.ErrNotFound):
		return httpx.NotFound(what)
	}
	return err
}

// ref is a revision parameter, the default branch without one.
func (s *API) ref(c *C, p *Project, name string) string {
	if v := c.P.Str(name); v != "" {
		return v
	}
	return s.Repo(p.Project).DefaultBranch(c.R.Context())
}

// updateRef checks the rights, then moves a reference.
func (s *API) updateRef(c *C, p *Project, ref, old, sha string) error {
	ctx := c.R.Context()
	change := core.RefChange{Old: old, New: sha, Ref: ref}
	repo := s.Repo(p.Project)
	if err := s.CanUpdateRef(ctx, p.Project, p.User, p.Level, change, false, func() bool { return !repo.IsAncestor(ctx, old, sha) }); err != nil {
		var refusal core.InputError
		if errors.As(err, &refusal) {
			return httpx.Forbidden(string(refusal))
		}
		return err
	}
	return asHTTP(s.WriteRef(ctx, p.Project, p.User, ref, old, sha))
}

func (s *API) branchView(ctx context.Context, p *Project, b gitx.RefInfo, prot []core.Protection, merged map[string]bool, head string) M {
	list := core.Match(prot, b.Name)
	canPush, devPush, devMerge := p.Can(Develop), len(list) == 0, len(list) == 0
	if len(list) > 0 {
		canPush = false
		for _, x := range list {
			canPush = canPush || p.User != nil && s.Allowed(ctx, x.Push, p.User, p.Level)
			for _, r := range x.Push {
				devPush = devPush || r.AccessLevel != nil && *r.AccessLevel == core.Developer
			}
			for _, r := range x.Merge {
				devMerge = devMerge || r.AccessLevel != nil && *r.AccessLevel == core.Developer
			}
		}
	}
	return M{"name": b.Name, "commit": s.commitView(p.Project, b.Commit, false), "merged": b.Name != head && merged[b.Name], "protected": len(list) > 0, "developers_can_push": len(list) > 0 && devPush,
		"developers_can_merge": len(list) > 0 && devMerge, "can_push": canPush, "default": b.Name == head, "web_url": s.WebURL("%s/-/tree/%s", p.FullPath, b.Name)}
}

func (s *API) branches(c *C, p *Project, one string) ([]M, error) {
	ctx, repo := c.R.Context(), s.Repo(p.Project)
	prefix, search := "refs/heads", c.P.Str("search")
	if one != "" {
		prefix, search = "refs/heads/"+one, ""
	}
	refs, err := repo.Refs(ctx, prefix, search, c.P.Str("sort"))
	if err != nil {
		return nil, err
	}
	prot, err := s.Protections(ctx, p.Project)
	if err != nil {
		return nil, err
	}
	head := repo.DefaultBranch(ctx)
	merged := repo.MergedInto(ctx, "refs/heads/"+head)
	out := []M{}
	for _, r := range refs {
		if one != "" {
			if r.Name != prefix { // a directory of branches, not the branch
				continue
			}
			r.Name = one
		}
		out = append(out, s.branchView(ctx, p, r, prot, merged, head))
	}
	return out, nil
}

func (s *API) tagView(p *core.Project, t gitx.RefInfo, release any, protected bool) M {
	target := t.Target
	if t.TagObject != "" {
		target = t.TagObject
	}
	return M{"name": t.Name, "message": t.Message, "target": target, "commit": s.commitView(p, t.Commit, false), "release": release, "protected": protected, "created_at": t.Created.Format("2006-01-02T15:04:05.000-07:00")}
}

func (s *API) tags(c *C, p *Project, one string) ([]M, error) {
	ctx := c.R.Context()
	prefix, search, sort := "refs/tags", c.P.Str("search"), c.P.Str("order_by")
	switch {
	case one != "":
		prefix, search = "refs/tags/"+one, ""
	case sort == "name" || sort == "version":
		sort = strings.TrimSuffix(sort+"_"+c.P.Str("sort"), "_")
	default:
		sort = map[string]string{"asc": "updated_asc"}[c.P.Str("sort")]
		if sort == "" {
			sort = "updated_desc"
		}
	}
	refs, err := s.Repo(p.Project).Refs(ctx, prefix, search, sort)
	if err != nil {
		return nil, err
	}
	type rel struct{ Tag, Description string }
	rels, err := core.Rows[rel](ctx, s.Pool, `SELECT tag, coalesce(description, '') description FROM releases WHERE project_id = $1`, p.ID)
	if err != nil {
		return nil, err
	}
	byTag := map[string]any{}
	for _, r := range rels {
		byTag[r.Tag] = M{"tag_name": r.Tag, "description": r.Description}
	}
	protected, err := core.Col[string](ctx, s.Pool, `SELECT name FROM protected_tags WHERE project_id = $1`, p.ID)
	if err != nil {
		return nil, err
	}
	out := []M{}
	for _, r := range refs {
		if one != "" {
			if r.Name != prefix {
				continue
			}
			r.Name = one
		}
		prot := false
		for _, n := range protected {
			prot = prot || core.WildcardMatch(n, r.Name)
		}
		out = append(out, s.tagView(p.Project, r, byTag[r.Name], prot))
	}
	return out, nil
}

// signature is the identity of the commits made for the caller.
func signature(u *core.User) gitx.Signature { return gitx.Signature{Name: u.Name, Email: u.GitEmail()} }

// commitActions writes a commit on a branch, created from start_branch when needed.
func (s *API) commitActions(c *C, p *Project, branch, message string, actions []gitx.Action) (gitx.Commit, error) {
	ctx, repo := c.R.Context(), s.Repo(p.Project)
	var none gitx.Commit
	if !repo.ValidRefName(ctx, branch) {
		return none, httpx.Invalid("Invalid branch name")
	}
	old := repo.Ref(ctx, "refs/heads/"+branch)
	parent := old
	if old == "" {
		start := c.P.Str("start_branch")
		if start == "" {
			start = c.P.Str("start_sha")
		}
		if start == "" && !repo.IsEmpty(ctx) {
			return none, httpx.Invalid("You can only create or edit files when you are on a branch")
		}
		if start != "" {
			sha, err := repo.Resolve(ctx, start)
			if err != nil {
				return none, httpx.Invalid("Cannot find start branch")
			}
			parent = sha
		}
		old = gitx.ZeroSHA
	}
	by := signature(p.User)
	author := gitx.Signature{Name: c.P.Str("author_name"), Email: c.P.Str("author_email")}
	sha, err := repo.CommitActions(ctx, parent, message, author, by, actions)
	if err != nil {
		return none, gitErr(err, "File")
	}
	if err := s.updateRef(c, p, "refs/heads/"+branch, old, sha); err != nil {
		return none, err
	}
	return repo.CommitByRev(ctx, sha)
}

func filePath(c *C) string { return strings.Trim(c.Param("file_path"), "/") }

const fileParams = "branch* string Branch\ncommit_message* string Commit message\ncontent string Content\nencoding text|base64 Encoding of the content\nstart_branch string Branch to start from, when it's a new one\nauthor_name string Author\nauthor_email string Author's e-mail\nlast_commit_id string Refuse if the file has changed since this commit"

// RepositoryRoutes adds the branches, the tags, the commits and the files.
func (s *API) RepositoryRoutes() {
	const base = "/projects/:id/repository"
	s.Add("GET", base+"/branches", "Repository", "List the branches", "search string Text, ^start or end$\nsort name_asc|updated_desc|updated_asc Order", "Branch[]", s.project(ReadCode, func(c *C, p *Project) error {
		list, err := s.branches(c, p, "")
		if err != nil {
			return err
		}
		return httpx.Slice(c, list)
	}))
	s.Add("GET", base+"/branches/:branch", "Repository", "A branch", "", "Branch", s.project(ReadCode, func(c *C, p *Project) error {
		list, err := s.branches(c, p, c.Param("branch"))
		if err != nil {
			return err
		}
		if len(list) == 0 {
			return httpx.NotFound("Branch")
		}
		return c.OK(list[0])
	}))
	s.Add("POST", base+"/branches", "Repository", "Create a branch", "branch* string Name\nref* string Branch, tag or commit", "Branch", s.project(Develop, func(c *C, p *Project) error {
		name, err := need(c, "branch")
		if err != nil {
			return err
		}
		ref, err := need(c, "ref")
		if err != nil {
			return err
		}
		ctx, repo := c.R.Context(), s.Repo(p.Project)
		if !repo.ValidRefName(ctx, name) || gitx.IsSHA(name) {
			return httpx.Invalid("Branch name is invalid")
		}
		if repo.Ref(ctx, "refs/heads/"+name) != "" {
			return httpx.Invalid("Branch already exists")
		}
		sha, err := repo.Resolve(ctx, ref)
		if err != nil {
			return httpx.Invalid("Invalid reference name: " + ref)
		}
		if err := s.updateRef(c, p, "refs/heads/"+name, gitx.ZeroSHA, sha); err != nil {
			return err
		}
		list, err := s.branches(c, p, name)
		if err != nil || len(list) == 0 {
			return errors.Join(errors.New("branch not found"), err)
		}
		return c.Created(list[0])
	}))
	s.Add("DELETE", base+"/branches/:branch", "Repository", "Delete a branch", "", "", s.project(Develop, func(c *C, p *Project) error {
		ref := "refs/heads/" + c.Param("branch")
		old := s.Repo(p.Project).Ref(c.R.Context(), ref)
		if old == "" {
			return httpx.NotFound("Branch")
		}
		if err := s.updateRef(c, p, ref, old, gitx.ZeroSHA); err != nil {
			return err
		}
		return c.NoContent()
	}))
	s.Add("DELETE", base+"/merged_branches", "Repository", "Delete the merged branches, except the protected ones", "", "Message", s.project(Develop, func(c *C, p *Project) error {
		ctx, repo := c.R.Context(), s.Repo(p.Project)
		head := repo.DefaultBranch(ctx)
		prot, err := s.Protections(ctx, p.Project)
		if err != nil {
			return err
		}
		for name := range repo.MergedInto(ctx, "refs/heads/"+head) {
			if name == "" || name == head || len(core.Match(prot, name)) > 0 {
				continue
			}
			ref := "refs/heads/" + name
			if err := s.WriteRef(ctx, p.Project, p.User, ref, repo.Ref(ctx, ref), gitx.ZeroSHA); err != nil {
				return err
			}
		}
		return c.JSON(202, M{"message": "202 Accepted"})
	}))
	s.protectedRoutes()

	s.Add("GET", base+"/tags", "Repository", "List the tags", "search string Text, ^start or end$\norder_by updated|name|version Order\nsort asc|desc Direction", "Tag[]", s.project(ReadCode, func(c *C, p *Project) error {
		list, err := s.tags(c, p, "")
		if err != nil {
			return err
		}
		return httpx.Slice(c, list)
	}))
	s.Add("GET", base+"/tags/:tag_name", "Repository", "A tag", "", "Tag", s.project(ReadCode, func(c *C, p *Project) error {
		list, err := s.tags(c, p, c.Param("tag_name"))
		if err != nil {
			return err
		}
		if len(list) == 0 {
			return httpx.NotFound("Tag")
		}
		return c.OK(list[0])
	}))
	s.Add("POST", base+"/tags", "Repository", "Create a tag", "tag_name* string Name\nref* string Branch or commit\nmessage string Message of an annotated tag", "Tag", s.project(Develop, func(c *C, p *Project) error {
		name, err := need(c, "tag_name")
		if err != nil {
			return err
		}
		ref, err := need(c, "ref")
		if err != nil {
			return err
		}
		if err := s.createTag(c, p, name, ref, c.P.Str("message")); err != nil {
			return err
		}
		list, err := s.tags(c, p, name)
		if err != nil || len(list) == 0 {
			return errors.Join(errors.New("tag not found"), err)
		}
		return c.Created(list[0])
	}))
	s.Add("DELETE", base+"/tags/:tag_name", "Repository", "Delete a tag", "", "", s.project(Develop, func(c *C, p *Project) error {
		ref := "refs/tags/" + c.Param("tag_name")
		old := s.Repo(p.Project).Ref(c.R.Context(), ref)
		if old == "" {
			return httpx.NotFound("Tag")
		}
		if err := s.updateRef(c, p, ref, old, gitx.ZeroSHA); err != nil {
			return err
		}
		return c.NoContent()
	}))

	s.Add("GET", base+"/commits", "Repository", "List the commits", "ref_name string Branch, tag or range\nsince datetime After this date\nuntil datetime Before this date\npath string File or directory\nauthor string Author\nsearch string Text of the message\nwith_stats boolean Added and removed lines\nall boolean Of every branch\nfirst_parent boolean Follow only the first parents", "Commit[]", s.project(ReadCode, func(c *C, p *Project) error {
		ctx, repo := c.R.Context(), s.Repo(p.Project)
		pg := c.Page()
		o := gitx.LogOptions{Path: c.P.Str("path"), Author: c.P.Str("author"), Search: c.P.Str("search"), Since: c.P.Str("since"), Until: c.P.Str("until"), Skip: pg.Offset(), Limit: pg.PerPage + 1, FirstParent: c.P.Bool("first_parent", false), Stats: c.P.Bool("with_stats", false), All: c.P.Bool("all", false)}
		ref := s.ref(c, p, "ref_name")
		if repo.IsEmpty(ctx) {
			return httpx.Slice(c, []M{})
		}
		if !strings.Contains(ref, "..") && !o.All {
			sha, err := repo.Resolve(ctx, ref)
			if err != nil {
				return httpx.NotFound("Commit")
			}
			ref = sha
		}
		list, err := repo.Log(ctx, ref, o)
		if err != nil {
			return gitErr(err, "Commit")
		}
		next := ""
		if len(list) > pg.PerPage { // GitLab doesn't count the commits either
			list, next = list[:pg.PerPage], strconv.Itoa(pg.Page+1)
			q := c.R.URL.Query()
			q.Set("page", next)
			q.Set("per_page", strconv.Itoa(pg.PerPage))
			c.W.Header().Set("Link", fmt.Sprintf(`<%s%s?%s>; rel="next"`, httpx.BaseURL(c.R), c.R.URL.EscapedPath(), q.Encode()))
		}
		c.W.Header().Set("X-Next-Page", next)
		c.W.Header().Set("X-Page", strconv.Itoa(pg.Page))
		c.W.Header().Set("X-Per-Page", strconv.Itoa(pg.PerPage))
		return c.OK(s.commitViews(ctx, p.Project, list, o.Stats))
	}))
	s.Add("POST", base+"/commits", "Repository", "Commit several changes at once", "branch* string Branch\ncommit_message* string Commit message\nactions* object[] Changes: action (create, update, delete, move, chmod), file_path, previous_path, content, encoding, execute_filemode, last_commit_id\nstart_branch string Branch to start from\nauthor_name string Author\nauthor_email string Author's e-mail", "Commit", s.project(Develop, func(c *C, p *Project) error {
		branch, err := need(c, "branch")
		if err != nil {
			return err
		}
		message, err := need(c, "commit_message")
		if err != nil {
			return err
		}
		var actions []gitx.Action
		for _, a := range c.P.Maps("actions") {
			actions = append(actions, gitx.Action{Action: a.Str("action"), FilePath: a.Str("file_path"), PreviousPath: a.Str("previous_path"), Content: a.Str("content"), Encoding: a.Str("encoding"), HasContent: a.Has("content"), LastCommitID: a.Str("last_commit_id"), Executable: a.Bool("execute_filemode", false)})
		}
		if len(actions) == 0 {
			return httpx.Missing("actions")
		}
		commit, err := s.commitActions(c, p, branch, message, actions)
		if err != nil {
			return err
		}
		return c.Created(s.commitView(p.Project, commit, true))
	}))
	s.Add("GET", base+"/commits/:sha", "Repository", "A commit", "", "Commit", s.project(ReadCode, func(c *C, p *Project) error {
		commit, err := s.Repo(p.Project).CommitByRev(c.R.Context(), c.Param("sha"))
		if err != nil {
			return gitErr(err, "Commit")
		}
		m := s.commitViews(c.R.Context(), p.Project, []gitx.Commit{commit}, true)[0]
		m["project_id"], m["status"], m["last_pipeline"] = p.ID, nil, nil
		if pl, err := s.lastPipeline(c.R.Context(), p.Project, commit.ID); err == nil && pl != nil && p.Can(ReadBuilds) {
			m["status"], m["last_pipeline"] = pl["status"], pl
		}
		return c.OK(m)
	}))
	s.Add("GET", base+"/commits/:sha/sequence", "Repository", "The number of commits up to this one, itself included", "first_parent boolean Only follow the first parent of the merges", "CommitSequence", s.project(ReadCode, func(c *C, p *Project) error {
		ctx, repo := c.R.Context(), s.Repo(p.Project)
		sha, err := repo.Resolve(ctx, c.Param("sha"))
		if err != nil {
			return httpx.NotFound("Commit")
		}
		n, err := sequenceOf(ctx, repo, sha, c.P.Bool("first_parent", false))
		if err != nil {
			return err
		}
		return c.OK(M{"count": n})
	}))
	s.Add("GET", base+"/commits/:sha/diff", "Repository", "The changes of a commit", "", "Diff[]", s.project(ReadCode, func(c *C, p *Project) error {
		ctx, repo := c.R.Context(), s.Repo(p.Project)
		commit, err := repo.CommitByRev(ctx, c.Param("sha"))
		if err != nil {
			return gitErr(err, "Commit")
		}
		from := ""
		if len(commit.Parents) > 0 {
			from = commit.Parents[0]
		}
		list, err := repo.Diff(ctx, from, commit.ID)
		if err != nil {
			return err
		}
		return httpx.Slice(c, list)
	}))
	s.Add("GET", base+"/commits/:sha/refs", "Repository", "The branches and the tags which have a commit", "type branch|tag|all Kind", "object[]", s.project(ReadCode, func(c *C, p *Project) error {
		ctx, repo := c.R.Context(), s.Repo(p.Project)
		sha, err := repo.Resolve(ctx, c.Param("sha"))
		if err != nil {
			return httpx.NotFound("Commit")
		}
		out := []M{}
		for _, k := range []string{"branch", "tag"} {
			if t := c.P.Str("type"); t != "" && t != "all" && t != k {
				continue
			}
			for _, n := range repo.Containing(ctx, sha, map[string]string{"branch": "refs/heads", "tag": "refs/tags"}[k]) {
				out = append(out, M{"type": k, "name": n})
			}
		}
		return httpx.Slice(c, out)
	}))
	for _, action := range []string{"cherry_pick", "revert"} {
		s.Add("POST", base+"/commits/:sha/"+action, "Repository", map[string]string{"cherry_pick": "Apply a commit on a branch", "revert": "Undo a commit on a branch"}[action], "branch* string Branch\nmessage string Commit message", "Commit", s.project(Develop, func(c *C, p *Project) error {
			branch, err := need(c, "branch")
			if err != nil {
				return err
			}
			ctx, repo := c.R.Context(), s.Repo(p.Project)
			sha, err := repo.Resolve(ctx, c.Param("sha"))
			if err != nil {
				return httpx.NotFound("Commit")
			}
			old := repo.Ref(ctx, "refs/heads/"+branch)
			if old == "" {
				return httpx.NotFound("Branch")
			}
			var made string
			if action == "revert" {
				made, err = repo.Revert(ctx, sha, old, signature(p.User))
			} else {
				made, err = repo.CherryPick(ctx, sha, old, c.P.Str("message"), signature(p.User))
			}
			if errors.Is(err, gitx.ErrConflict) {
				return &httpx.Error{Status: 400, Body: M{"message": "Sorry, we cannot " + strings.ReplaceAll(action, "_", "-") + " this commit automatically. It may have been already applied, or a more recent commit may have updated some of its content.", "error_code": "conflict"}}
			}
			if errors.Is(err, gitx.ErrEmpty) {
				what := map[string]string{"revert": "revert in", "cherry_pick": "cherry-pick into"}[action]
				return &httpx.Error{Status: 400, Body: M{"message": "There is nothing to " + what + " " + branch + ".", "error_code": "empty"}}
			}
			if err != nil {
				return gitErr(err, "Commit")
			}
			if err := s.updateRef(c, p, "refs/heads/"+branch, old, made); err != nil {
				return err
			}
			commit, err := repo.CommitByRev(ctx, made)
			if err != nil {
				return err
			}
			return c.Created(s.commitView(p.Project, commit, false))
		}))
	}

	s.Add("GET", base+"/tree", "Repository", "List a directory", "path string Directory\nref string Branch, tag or commit\nrecursive boolean With the sub-directories\nsearch string Words of the paths of the files to find, in all the directories", "TreeEntry[]", s.project(ReadCode, func(c *C, p *Project) error {
		ctx, repo := c.R.Context(), s.Repo(p.Project)
		if repo.IsEmpty(ctx) {
			return httpx.NotFound("Tree")
		}
		words := strings.Fields(strings.ToLower(c.P.Str("search")))
		list, err := repo.Tree(ctx, s.ref(c, p, "ref"), c.P.Str("path"), len(words) > 0 || c.P.Bool("recursive", false))
		if err != nil {
			return gitErr(err, "Tree")
		}
		if len(words) > 0 {
			list = findFiles(list, words)
		}
		return httpx.Slice(c, list)
	}))
	s.Add("GET", base+"/files/:file_path", "Repository", "A file, in Base64", "ref string Branch, tag or commit", "File", s.project(ReadCode, func(c *C, p *Project) error {
		ctx, repo := c.R.Context(), s.Repo(p.Project)
		ref, name := s.ref(c, p, "ref"), filePath(c)
		b, err := repo.Stat(ctx, ref, name)
		if err != nil {
			return httpx.NotFound("File")
		}
		data, err := repo.ReadFile(ctx, b.CommitID, name, 50<<20)
		if err != nil {
			return gitErr(err, "File")
		}
		last, _ := repo.LastChange(ctx, b.CommitID, name)
		h := c.W.Header()
		h.Set("X-Gitlab-Blob-Id", b.ID)
		h.Set("X-Gitlab-Commit-Id", b.CommitID)
		h.Set("X-Gitlab-File-Name", path.Base(name))
		h.Set("X-Gitlab-File-Path", name)
		h.Set("X-Gitlab-Last-Commit-Id", last)
		h.Set("X-Gitlab-Ref", ref)
		h.Set("X-Gitlab-Size", strconv.FormatInt(b.Size, 10))
		h.Set("X-Gitlab-Encoding", "base64")
		return c.OK(M{"file_name": path.Base(name), "file_path": name, "size": b.Size, "encoding": "base64", "content_sha256": sha256Hex(data), "ref": ref, "blob_id": b.ID, "commit_id": b.CommitID, "last_commit_id": last, "execute_filemode": b.Mode == "100755", "content": base64.StdEncoding.EncodeToString(data)})
	}))
	s.Add("GET", base+"/files/:file_path/raw", "Repository", "The content of a file", "ref string Branch, tag or commit", "binary", s.project(ReadCode, func(c *C, p *Project) error { return s.rawFile(c, p, s.ref(c, p, "ref"), filePath(c)) }))
	s.Add("GET", base+"/files/:file_path/blame", "Repository", "Who wrote each line", "ref string Branch, tag or commit", "object[]", s.project(ReadCode, func(c *C, p *Project) error {
		groups, err := s.Repo(p.Project).Blame(c.R.Context(), s.ref(c, p, "ref"), filePath(c))
		if err != nil {
			return gitErr(err, "File")
		}
		out := views(groups, func(b gitx.BlameLine) M {
			return M{"commit": s.commitView(p.Project, b.Commit, false), "lines": b.Lines}
		})
		s.addAuthors(c.R.Context(), views(out, func(m M) M { return m["commit"].(M) }))
		return c.OK(out)
	}))
	s.Add("GET", "/v1/projects/:id/code-search", "Repository", "Every line of the code which has a text, up to 2000", "search* string Text\nref string Branch, tag or commit\nmatch_case boolean With the same case\nwhole_word boolean Only the whole words", "CodeMatch[]", s.project(ReadCode, func(c *C, p *Project) error {
		term, err := need(c, "search")
		if err != nil {
			return err
		}
		ctx, repo := c.R.Context(), s.Repo(p.Project)
		if repo.IsEmpty(ctx) || strings.ContainsAny(term, "\x00\n") {
			return c.OK([]M{})
		}
		sha, err := repo.Resolve(ctx, s.ref(c, p, "ref"))
		if err != nil {
			return httpx.NotFound("Ref")
		}
		o := gitx.GrepOptions{Case: c.P.Bool("match_case", false), Word: c.P.Bool("whole_word", false), Limit: 2000}
		return c.OK(views(repo.Grep(ctx, sha, term, o), func(m gitx.GrepMatch) M {
			return M{"path": m.Path, "line": m.Line, "text": excerpt(m.Text, term)}
		}))
	}))
	write := func(action string) httpx.Handler {
		return s.project(Develop, func(c *C, p *Project) error {
			branch, err := need(c, "branch")
			if err != nil {
				return err
			}
			message, err := need(c, "commit_message")
			if err != nil {
				return err
			}
			if _, err := s.commitActions(c, p, branch, message, []gitx.Action{{Action: action, FilePath: filePath(c), Content: c.P.Str("content"), Encoding: c.P.Str("encoding"), HasContent: true, LastCommitID: c.P.Str("last_commit_id")}}); err != nil {
				return err
			}
			switch action {
			case "create":
				return c.Created(M{"file_path": filePath(c), "branch": branch})
			case "update":
				return c.OK(M{"file_path": filePath(c), "branch": branch})
			}
			return c.NoContent()
		})
	}
	s.Add("POST", base+"/files/:file_path", "Repository", "Create a file", fileParams, "object", write("create"))
	s.Add("PUT", base+"/files/:file_path", "Repository", "Change a file", fileParams, "object", write("update"))
	s.Add("DELETE", base+"/files/:file_path", "Repository", "Delete a file", fileParams, "", write("delete"))
	s.Add("GET", base+"/blobs/:sha/raw", "Repository", "The content of a blob", "", "binary", s.project(ReadCode, func(c *C, p *Project) error {
		if !gitx.IsSHA(c.Param("sha")) {
			return httpx.NotFound("Blob")
		}
		rawHeaders(c.W, "")
		if err := s.Repo(p.Project).CatFile(c.R.Context(), c.Param("sha"), c.W); err != nil {
			return httpx.NotFound("Blob")
		}
		return nil
	}))
	archive := s.project(ReadCode, func(c *C, p *Project) error { return s.archive(c, p, strings.TrimPrefix(c.Param("format"), ".")) })
	s.Add("GET", base+"/archive", "Repository", "Download the sources", "sha string Branch, tag or commit\npath string Only this directory", "binary", archive)
	s.Add("GET", base+"/archive.:format", "Repository", "Download the sources: zip, tar.gz, tgz or tar", "sha string Branch, tag or commit\npath string Only this directory", "binary", archive)
	s.Add("GET", base+"/compare", "Repository", "Compare two references", "from* string Reference\nto* string Reference\nstraight boolean Direct comparison, instead of from the common ancestor", "Compare", s.project(ReadCode, func(c *C, p *Project) error {
		ctx, repo := c.R.Context(), s.Repo(p.Project)
		from, err := repo.Resolve(ctx, c.P.Str("from"))
		if err != nil {
			return httpx.NotFound("Ref")
		}
		to, err := repo.Resolve(ctx, c.P.Str("to"))
		if err != nil {
			return httpx.NotFound("Ref")
		}
		base := from
		if !c.P.Bool("straight", false) {
			base = repo.MergeBase(ctx, from, to)
		}
		commits, err := repo.Log(ctx, from+".."+to, gitx.LogOptions{Limit: 1000})
		if err != nil {
			return err
		}
		reverse(commits)
		diffs, err := repo.Diff(ctx, base, to)
		if err != nil {
			return err
		}
		var last any
		if n := len(commits); n > 0 {
			last = s.commitView(p.Project, commits[n-1], false)
		}
		return c.OK(M{"commit": last, "commits": s.commitViews(ctx, p.Project, commits, false), "diffs": diffs, "compare_timeout": false, "compare_same_ref": from == to, "web_url": s.WebURL("%s/-/compare/%s...%s", p.FullPath, c.P.Str("from"), c.P.Str("to"))})
	}))
	s.Add("GET", base+"/merge_base", "Repository", "The common ancestor of references", "refs* string[] References", "Commit", s.project(ReadCode, func(c *C, p *Project) error {
		ctx, repo := c.R.Context(), s.Repo(p.Project)
		refs := c.P.List("refs")
		if len(refs) < 2 {
			return httpx.Missing("refs")
		}
		cur, err := repo.Resolve(ctx, refs[0])
		if err != nil {
			return httpx.BadRequest("Could not find ref: " + refs[0])
		}
		for _, r := range refs[1:] {
			sha, err := repo.Resolve(ctx, r)
			if err != nil {
				return httpx.BadRequest("Could not find ref: " + r)
			}
			if cur = repo.MergeBase(ctx, cur, sha); cur == "" {
				return httpx.NotFound("Merge Base")
			}
		}
		commit, err := repo.CommitByRev(ctx, cur)
		if err != nil {
			return gitErr(err, "Merge Base")
		}
		return c.OK(s.commitView(p.Project, commit, false))
	}))
	s.Add("GET", base+"/contributors", "Repository", "The authors of a branch, by number of commits", "ref string Branch\nsince datetime After this date\nuntil datetime Before this date\norder_by name|email|commits Order\nsort asc|desc Direction, asc by default as in GitLab", "object[]", s.project(ReadCode, func(c *C, p *Project) error {
		sha, err := s.Repo(p.Project).Resolve(c.R.Context(), s.ref(c, p, "ref"))
		if err != nil {
			return httpx.NotFound("Ref")
		}
		args := []string{"shortlog", "-s", "-n", "-e", "--no-merges"}
		for _, k := range []string{"since", "until"} {
			if v := c.P.Str(k); v != "" {
				args = append(args, "--"+k+"="+v)
			}
		}
		out, err := s.Repo(p.Project).Git(c.R.Context(), append(args, sha)...)
		if err != nil {
			return err
		}
		list := []M{}
		for _, l := range strings.Split(out, "\n") {
			n, who, ok := strings.Cut(strings.TrimSpace(l), "\t")
			name, email, ok2 := strings.Cut(who, " <")
			if ok && ok2 {
				count, _ := strconv.Atoi(n)
				list = append(list, M{"name": name, "email": strings.TrimSuffix(email, ">"), "commits": count, "additions": 0, "deletions": 0})
			}
		}
		slices.SortStableFunc(list, func(a, b M) int {
			switch by := c.P.Str("order_by"); by {
			case "name", "email":
				return strings.Compare(a[by].(string), b[by].(string))
			}
			return a["commits"].(int) - b["commits"].(int)
		})
		if c.P.Str("sort") == "desc" {
			slices.Reverse(list)
		}
		return httpx.Slice(c, list)
	}))
}

func reverse[T any](l []T) {
	for i, j := 0, len(l)-1; i < j; i, j = i+1, j-1 {
		l[i], l[j] = l[j], l[i]
	}
}

func rawHeaders(w http.ResponseWriter, name string) {
	h := w.Header()
	// Always as text or as a download: a file of a repository never runs on the site.
	ct := mime.TypeByExtension(path.Ext(name))
	if !strings.HasPrefix(ct, "image/") || strings.HasPrefix(ct, "image/svg") {
		ct = "text/plain; charset=utf-8"
	}
	h.Set("Content-Type", ct)
	h.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	h.Set("Content-Disposition", "inline")
}

func (s *API) rawFile(c *C, p *Project, ref, name string) error {
	repo := s.Repo(p.Project)
	b, err := repo.Stat(c.R.Context(), ref, name)
	if err != nil {
		return httpx.NotFound("File")
	}
	rawHeaders(c.W, name)
	c.W.Header().Set("Content-Length", strconv.FormatInt(b.Size, 10))
	if c.R.Method == http.MethodHead {
		return nil
	}
	return repo.CatFile(c.R.Context(), b.ID, c.W)
}

func (s *API) createTag(c *C, p *Project, name, ref, message string) error {
	ctx, repo := c.R.Context(), s.Repo(p.Project)
	if !repo.ValidRefName(ctx, name) {
		return httpx.Invalid("Tag name invalid")
	}
	if repo.Ref(ctx, "refs/tags/"+name) != "" {
		return httpx.Invalid("Tag " + name + " already exists")
	}
	sha, err := repo.Resolve(ctx, ref)
	if err != nil {
		return httpx.Invalid("Target " + ref + " is invalid")
	}
	change := core.RefChange{Old: gitx.ZeroSHA, New: sha, Ref: "refs/tags/" + name}
	if err := s.CanUpdateRef(ctx, p.Project, p.User, p.Level, change, false, nil); err != nil {
		var refusal core.InputError
		if errors.As(err, &refusal) {
			return httpx.Forbidden(string(refusal))
		}
		return err
	}
	if err := repo.CreateTag(ctx, name, sha, message, signature(p.User)); err != nil {
		return err
	}
	change.New = repo.Ref(ctx, change.Ref)
	s.AfterPush(ctx, p.Project, p.User, change)
	return nil
}

func ruleViews(rules []core.AccessRule) []M {
	return views(rules, func(r core.AccessRule) M {
		text := "No one"
		switch l := core.Deref(r.AccessLevel); {
		case r.UserID != nil:
			text = "User"
		case r.GroupID != nil:
			text = "Group"
		case l == core.Developer:
			text = "Developers + Maintainers"
		case l == core.Maintainer:
			text = "Maintainers"
		}
		return M{"id": r.ID, "access_level": r.AccessLevel, "access_level_description": text, "user_id": r.UserID, "group_id": r.GroupID, "deploy_key_id": r.DeployKeyID}
	})
}

func (s *API) protectedRoutes() {
	const base = "/projects/:id/protected_branches"
	view := func(p core.Protection) M {
		return M{"id": p.ID, "name": p.Name, "push_access_levels": ruleViews(p.Push), "merge_access_levels": ruleViews(p.Merge), "allow_force_push": p.AllowForce, "code_owner_approval_required": false}
	}
	find := func(c *C, p *Project) (*core.Protection, error) {
		list, err := s.Protections(c.R.Context(), p.Project)
		if err != nil {
			return nil, err
		}
		for i := range list {
			if list[i].Name == c.Param("name") {
				return &list[i], nil
			}
		}
		return nil, httpx.NotFound("")
	}
	s.Add("GET", base, "Protected branches", "List the protected branches", "search string Name", "ProtectedBranch[]", s.project(Develop, func(c *C, p *Project) error {
		list, err := s.Protections(c.R.Context(), p.Project)
		if err != nil {
			return err
		}
		return httpx.Slice(c, views(list, view))
	}))
	s.Add("GET", base+"/:name", "Protected branches", "A protected branch", "", "ProtectedBranch", s.project(Develop, func(c *C, p *Project) error {
		x, err := find(c, p)
		if err != nil {
			return err
		}
		return c.OK(view(*x))
	}))
	s.Add("POST", base, "Protected branches", "Protect a branch or a pattern", "name* string Branch, * is a wildcard\npush_access_level integer 0 nobody, 30 developers, 40 maintainers\nmerge_access_level integer 0 nobody, 30 developers, 40 maintainers\nallow_force_push boolean Allow the forced pushes", "ProtectedBranch", s.project(Maintain, func(c *C, p *Project) error {
		name, err := need(c, "name")
		if err != nil {
			return err
		}
		ctx := c.R.Context()
		if n, err := core.One[int](ctx, s.Pool, `SELECT count(*) FROM protected_branches WHERE project_id = $1 AND name = $2`, p.ID, name); err != nil || n > 0 {
			if err != nil {
				return err
			}
			return httpx.Conflict("Protected branch '" + name + "' already exists")
		}
		err = s.Tx(ctx, func(tx pgx.Tx) error {
			return s.ProtectBranch(ctx, tx, p.Project, name, []int{c.P.Int("push_access_level", core.Maintainer)}, []int{c.P.Int("merge_access_level", core.Maintainer)}, c.P.Bool("allow_force_push", false))
		})
		if err != nil {
			return err
		}
		list, err := s.Protections(ctx, p.Project)
		if err != nil {
			return err
		}
		for _, x := range list {
			if x.Name == name {
				return c.Created(view(x))
			}
		}
		return httpx.NotFound("")
	}))
	s.Add("PATCH", base+"/:name", "Protected branches", "Change a protected branch", "allow_force_push boolean Allow the forced pushes\npush_access_level integer Who pushes\nmerge_access_level integer Who merges", "ProtectedBranch", s.project(Maintain, func(c *C, p *Project) error {
		x, err := find(c, p)
		if err != nil {
			return err
		}
		ctx := c.R.Context()
		if err := s.Tx(ctx, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `UPDATE protected_branches SET allow_force_push = $2, updated_at = now() WHERE id = $1`, x.ID, c.P.Bool("allow_force_push", x.AllowForce)); err != nil {
				return err
			}
			for _, k := range []string{"push", "merge"} {
				if c.P.Has(k + "_access_level") {
					if _, err := tx.Exec(ctx, `UPDATE protected_branch_`+k+`_access_levels SET access_level = $2, updated_at = now() WHERE protected_branch_id = $1 AND user_id IS NULL AND group_id IS NULL`, x.ID, c.P.Int(k+"_access_level", core.Maintainer)); err != nil {
						return err
					}
				}
			}
			return nil
		}); err != nil {
			return err
		}
		if x, err = find(c, p); err != nil {
			return err
		}
		return c.OK(view(*x))
	}))
	s.Add("DELETE", base+"/:name", "Protected branches", "Remove the protection of a branch", "", "", s.project(Maintain, func(c *C, p *Project) error {
		return s.deleted(c, "", `DELETE FROM protected_branches WHERE project_id = $1 AND name = $2`, p.ID, c.Param("name"))
	}))

	const tags = "/projects/:id/protected_tags"
	tagView := func(ctx context.Context, id int64, name string) (M, error) {
		rules, err := core.Rows[core.AccessRule](ctx, s.Pool, `SELECT id, access_level, user_id, group_id, deploy_key_id FROM protected_tag_create_access_levels WHERE protected_tag_id = $1`, id)
		return M{"name": name, "create_access_levels": ruleViews(rules)}, err
	}
	s.Add("GET", tags, "Protected tags", "List the protected tags", "", "ProtectedTag[]", s.project(Develop, func(c *C, p *Project) error {
		type row struct {
			ID   int64
			Name string
		}
		rows, err := core.Rows[row](c.R.Context(), s.Pool, `SELECT id, name FROM protected_tags WHERE project_id = $1 ORDER BY name`, p.ID)
		if err != nil {
			return err
		}
		out := []M{}
		for _, r := range rows {
			m, err := tagView(c.R.Context(), r.ID, r.Name)
			if err != nil {
				return err
			}
			out = append(out, m)
		}
		return httpx.Slice(c, out)
	}))
	s.Add("POST", tags, "Protected tags", "Protect a tag or a pattern", "name* string Tag, * is a wildcard\ncreate_access_level integer 0 nobody, 30 developers, 40 maintainers", "ProtectedTag", s.project(Maintain, func(c *C, p *Project) error {
		name, err := need(c, "name")
		if err != nil {
			return err
		}
		ctx := c.R.Context()
		var id int64
		err = s.Tx(ctx, func(tx pgx.Tx) error {
			n, err := core.One[int](ctx, tx, `SELECT count(*) FROM protected_tags WHERE project_id = $1 AND name = $2`, p.ID, name)
			if err == nil && n > 0 {
				return httpx.Conflict("Protected tag '" + name + "' already exists")
			}
			if err != nil {
				return err
			}
			if err := tx.QueryRow(ctx, `INSERT INTO protected_tags (project_id, name, created_at, updated_at) VALUES ($1, $2, now(), now()) RETURNING id`, p.ID, name).Scan(&id); err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `INSERT INTO protected_tag_create_access_levels (protected_tag_id, access_level, project_id, created_at, updated_at) VALUES ($1, $2, $3, now(), now())`, id, c.P.Int("create_access_level", core.Maintainer), p.ID)
			return err
		})
		if err != nil {
			return err
		}
		m, err := tagView(ctx, id, name)
		if err != nil {
			return err
		}
		return c.Created(m)
	}))
	s.Add("DELETE", tags+"/:name", "Protected tags", "Remove the protection of a tag", "", "", s.project(Maintain, func(c *C, p *Project) error {
		return s.deleted(c, "", `DELETE FROM protected_tags WHERE project_id = $1 AND name = $2`, p.ID, c.Param("name"))
	}))
}

// archive sends the sources of a revision.
func (s *API) archive(c *C, p *Project, format string) error {
	if format == "" {
		format = "tar.gz"
	}
	kind, ok := map[string]string{"zip": "zip", "tar": "tar", "tar.gz": "tar.gz", "tgz": "tar.gz"}[format]
	if !ok {
		return httpx.NotFound("File")
	}
	ref := s.ref(c, p, "sha")
	repo := s.Repo(p.Project)
	sha, err := repo.Resolve(c.R.Context(), ref)
	if err != nil {
		return httpx.NotFound("File")
	}
	name := core.ArchiveName(p.Project, ref, sha)
	c.W.Header().Set("Content-Type", "application/octet-stream")
	c.W.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name + "." + format}))
	return repo.Archive(c.R.Context(), sha, kind, name, strings.Trim(c.P.Str("path"), "/"), c.W)
}

// excerpt is the part of a line around what was found: the lines of a minified file are huge.
func excerpt(line, term string) string {
	const before, size = 60, 240
	line = strings.TrimSpace(line)
	if len(line) <= size {
		return line
	}
	at := max(0, strings.Index(strings.ToLower(line), strings.ToLower(term)))
	from := min(max(0, at-before), len(line)-1)
	return strings.ToValidUTF8(line[from:min(len(line), from+size)], "")
}

// findFiles keeps the files whose path has all the words: first the ones with the last word in their name, then the
// shortest paths.
func findFiles(list []gitx.TreeEntry, words []string) []gitx.TreeEntry {
	list = slices.DeleteFunc(list, func(e gitx.TreeEntry) bool {
		path := strings.ToLower(e.Path)
		return e.Type != "blob" || slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(path, w) })
	})
	elsewhere := func(e gitx.TreeEntry) int {
		if strings.Contains(strings.ToLower(e.Name), words[len(words)-1]) {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(list, func(a, b gitx.TreeEntry) int {
		return cmp.Or(cmp.Compare(elsewhere(a), elsewhere(b)), cmp.Compare(len(a.Path), len(b.Path)))
	})
	return list
}

type sequenceKey struct {
	sha         string
	firstParent bool
}

// sequences keeps the counts: the one of a commit never changes, and takes seconds in a very big repository.
var sequences = struct {
	sync.Mutex
	of map[sequenceKey]int
}{of: map[sequenceKey]int{}}

func sequenceOf(ctx context.Context, repo gitx.Repo, sha string, firstParent bool) (int, error) {
	key := sequenceKey{sha, firstParent}
	sequences.Lock()
	n, known := sequences.of[key]
	sequences.Unlock()
	if known {
		return n, nil
	}
	n, err := repo.Sequence(ctx, sha, firstParent)
	if err != nil {
		return 0, err
	}
	sequences.Lock()
	defer sequences.Unlock()
	if len(sequences.of) >= 5000 {
		clear(sequences.of)
	}
	sequences.of[key] = n
	return n, nil
}
