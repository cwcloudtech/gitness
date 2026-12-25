package api

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"gitness-api/internal/core"
	"gitness-api/internal/gitx"
	"gitness-api/internal/httpx"
)

// The refs of the other instance have a place of their own in the repository, which nobody fetches: "now" is what
// was fetched last, "seen" what was already brought to the branches and the tags here, or refused.
func syncRefs(remote int64, when string) string { return fmt.Sprintf("refs/sync/%d/%s/", remote, when) }

// refConflict is a branch or a tag which was changed on both sides.
type refConflict struct {
	ID, RemoteID, ProjectID int64
	Wiki                    bool
	Ref                     string
	LocalSHA                string `db:"local_sha"`
	RemoteSHA               string `db:"remote_sha"`
	CreatedAt               time.Time
}

const conflictColumns = `id, remote_id, project_id, wiki, ref, local_sha, remote_sha, created_at`

func (k *copier) repository(ctx context.Context, p *source, repo gitx.Repo) error {
	if err := k.Writable(ctx, p.here.ID); err != nil {
		return err
	}
	if err := k.refs(ctx, p, repo, p.FullPath, false); err != nil {
		return err
	}
	if p.DefaultBranch != "" && repo.Ref(ctx, "refs/heads/"+p.DefaultBranch) != "" {
		if err := p.place.once("default_branch", p.DefaultBranch, func(replace bool) error {
			if !replace {
				return nil
			}
			return repo.SetDefaultBranch(ctx, p.DefaultBranch)
		}); err != nil {
			return err
		}
	}
	_, err := k.Pool.Exec(ctx, `UPDATE projects SET last_repository_updated_at = greatest(CASE WHEN $3 THEN NULL ELSE last_repository_updated_at END, $2), last_activity_at = greatest(CASE WHEN $3 THEN NULL ELSE last_activity_at END, $2) WHERE id = $1`, p.here.ID, when(p.LastActivityAt), p.place.created)
	return err
}

// moveRefs changes refs, all or none. The commits of the branches of a scion project become changesets.
func (s *API) moveRefs(ctx context.Context, p *core.Project, u *core.User, wiki bool, list ...gitx.RefUpdate) error {
	if wiki {
		return s.WikiRepo(p).UpdateRefs(ctx, list...)
	}
	if !p.Scion {
		return s.Repo(p).UpdateRefs(ctx, list...)
	}
	changes := make([]core.RefChange, len(list))
	for i, x := range list {
		changes[i] = core.RefChange{Ref: x.Ref, Old: x.Old, New: x.New}
		if x.Old == "" && changes[i].IsBranch() { // it must be a new one
			changes[i].Old = gitx.ZeroSHA
		}
	}
	return s.Scion.MoveRefs(ctx, p, u, changes)
}

// The four outcomes of a ref which is on both sides.
const (
	refSame    = iota
	refForward // the other instance has the most recent version, which has all of this one
	refAhead   // this instance has it
	refConflicts
)

// compareRefs tells which side has the most recent version of a branch or a tag. seen is the one which both had
// after the last import, empty when there's none.
func compareRefs(ctx context.Context, repo gitx.Repo, here, there, seen string, branch bool) int {
	switch {
	case here == there:
		return refSame
	case here == seen, branch && repo.IsAncestor(ctx, here, there):
		return refForward
	case there == seen, branch && repo.IsAncestor(ctx, there, here):
		return refAhead
	}
	return refConflicts
}

// refs fetches the branches and the tags, and brings here the most recent ones. What was changed on both sides
// waits for a decision.
func (k *copier) refs(ctx context.Context, p *source, repo gitx.Repo, path string, wiki bool) error {
	if !repo.Exists() {
		if _, err := repo.Create(ctx, first(p.DefaultBranch, "main")); err != nil {
			return err
		}
	}
	now, seen := syncRefs(k.from.ID, "now"), syncRefs(k.from.ID, "seen")
	long, stop := context.WithTimeout(ctx, longDownload)
	defer stop()
	spec := [][2]string{{"refs/heads/*", now + "heads/*"}, {"refs/tags/*", now + "tags/*"}}
	if !wiki {
		spec = append(spec, [2]string{"refs/merge-requests/*/head", now + "merge-requests/*/head"})
	}
	if err := repo.Fetch(long, k.gitRemote(path), spec...); err != nil {
		return gitProblem(err)
	}
	conflicts, moved := []refConflict{}, []string{}
	var failed error
	for _, kind := range []string{"heads/", "tags/"} {
		there, err := repo.RefMap(ctx, now+kind)
		if err != nil {
			return err
		}
		here, err := repo.RefMap(ctx, "refs/"+kind)
		if err != nil {
			return err
		}
		old, err := repo.RefMap(ctx, seen+kind)
		if err != nil {
			return err
		}
		work := [][]gitx.RefUpdate{}
		for name, sha := range there {
			ref, mark := "refs/"+kind+name, gitx.RefUpdate{Ref: seen + kind + name, New: sha, Old: old[name]}
			steps := []gitx.RefUpdate{}
			if here[name] == "" {
				if old[name] != sha { // otherwise it was removed here
					steps = append(steps, gitx.RefUpdate{Ref: ref, New: sha})
				}
			} else {
				switch compareRefs(ctx, repo, here[name], sha, old[name], kind == "heads/") {
				case refForward:
					steps = append(steps, gitx.RefUpdate{Ref: ref, New: sha, Old: here[name]})
					moved = append(moved, name)
				case refConflicts:
					conflicts = append(conflicts, refConflict{Ref: ref, LocalSHA: here[name], RemoteSHA: sha})
					continue
				}
			}
			if old[name] != sha {
				steps = append(steps, mark)
			}
			if len(steps) > 0 {
				work = append(work, steps)
			}
		}
		// All at once is much faster. One which can't be written, or which someone has just pushed, doesn't stop the others.
		if err := k.moveRefs(ctx, p.here, nil, wiki, slices.Concat(work...)...); err != nil {
			for _, steps := range work {
				if err := k.moveRefs(ctx, p.here, nil, wiki, steps...); err != nil {
					failed = core.InputError("the branch or the tag " + steps[0].Ref + " can't be written")
				}
			}
		}
	}
	names := []string{}
	for _, c := range conflicts {
		names = append(names, c.Ref)
		if _, err := k.Pool.Exec(ctx, `INSERT INTO gitness_remote_conflicts (remote_id, project_id, wiki, ref, local_sha, remote_sha) VALUES ($1, $2, $3, $4, $5, $6)
			ON CONFLICT (remote_id, project_id, wiki, ref) DO UPDATE SET local_sha = excluded.local_sha, remote_sha = excluded.remote_sha`, k.from.ID, p.here.ID, wiki, c.Ref, c.LocalSHA, c.RemoteSHA); err != nil {
			return err
		}
	}
	if _, err := k.Pool.Exec(ctx, `DELETE FROM gitness_remote_conflicts WHERE remote_id = $1 AND project_id = $2 AND wiki = $3 AND NOT ref = ANY($4)`, k.from.ID, p.here.ID, wiki, names); err != nil {
		return err
	}
	if !wiki && !p.place.created && len(moved) > 0 {
		// The merge requests which were opened here follow their branches.
		w := &core.Where{}
		w.Add("m.state_id = 1 AND m.target_project_id = ? AND (m.source_project_id = m.target_project_id AND m.source_branch = ANY(?) OR m.target_branch = ANY(?))", p.here.ID, moved, moved)
		list, err := k.API.merges(ctx, w, "ORDER BY m.id")
		if err != nil {
			return err
		}
		for n := range list {
			if _, err := k.refreshDiff(ctx, p.here, &list[n]); err != nil {
				return err
			}
			// It isn't a change made here: what its description became there must still win.
			if _, err := k.Pool.Exec(ctx, `UPDATE merge_requests SET updated_at = $2 WHERE id = $1 AND EXISTS (SELECT 1 FROM gitness_remote_items WHERE remote_id = $3 AND kind = $4 AND local_id = $1)`, list[n].ID, list[n].UpdatedAt, k.from.ID, itemMerge); err != nil {
				return err
			}
		}
	}
	return failed
}

// syncBranch is the branch which has the version of the other instance, for a merge request.
func syncBranch(r *instance, ref string) string {
	return "sync/" + core.PathOf(r.Name) + "/" + strings.TrimPrefix(ref, "refs/heads/")
}

func (s *API) conflictRepo(p *core.Project, x *refConflict) gitx.Repo {
	if x.Wiki {
		return s.WikiRepo(p)
	}
	return s.Repo(p)
}

// conflictViews lists the conflicts of an instance, without the ones which were resolved since the import.
func (s *API) conflictViews(ctx context.Context, r *instance) ([]M, error) {
	list, err := core.Rows[refConflict](ctx, s.Pool, `SELECT `+conflictColumns+` FROM gitness_remote_conflicts WHERE remote_id = $1 ORDER BY project_id, wiki, ref LIMIT 500`, r.ID)
	if err != nil {
		return nil, err
	}
	out := []M{}
	for n := range list {
		x := &list[n]
		p, err := s.ProjectByID(ctx, x.ProjectID)
		if err != nil {
			return nil, err
		}
		if p == nil {
			continue
		}
		repo, branch := s.conflictRepo(p, x), strings.HasPrefix(x.Ref, "refs/heads/")
		here := repo.Ref(ctx, x.Ref)
		if here == "" || compareRefs(ctx, repo, here, x.RemoteSHA, "", branch) != refConflicts {
			// Merged since then: it's what the next import would see.
			if _, err := s.Pool.Exec(ctx, `DELETE FROM gitness_remote_conflicts WHERE id = $1`, x.ID); err != nil {
				return nil, err
			}
			continue
		}
		side := func(sha, other string) (M, time.Time) {
			m, at := M{"sha": sha, "commits": repo.Count(ctx, other+".."+sha)}, time.Time{}
			if c, err := repo.CommitByRev(ctx, sha); err == nil {
				at = c.CommittedDate
				m["title"], m["author_name"], m["committed_date"] = c.Title(), c.AuthorName, httpx.Time(&at)
			}
			return m, at
		}
		local, a := side(here, x.RemoteSHA)
		other, b := side(x.RemoteSHA, here)
		kind := map[bool]string{true: "branch", false: "tag"}[branch]
		if x.Wiki {
			kind = "wiki"
		}
		m := M{"id": x.ID, "project": M{"id": p.ID, "path_with_namespace": p.FullPath, "web_url": s.WebURL("%s", p.FullPath)}, "kind": kind,
			"name": strings.TrimPrefix(strings.TrimPrefix(x.Ref, "refs/heads/"), "refs/tags/"), "here": local, "there": other, "most_recent": map[bool]string{true: "there", false: "here"}[b.After(a)], "merge_request": nil}
		if kind == "branch" {
			iid, err := core.One[int64](ctx, s.Pool, `SELECT coalesce((SELECT iid FROM merge_requests WHERE state_id = 1 AND target_project_id = $1 AND source_project_id = $1 AND source_branch = $2 ORDER BY id DESC LIMIT 1), 0)`, p.ID, syncBranch(r, x.Ref))
			if err != nil {
				return nil, err
			}
			if iid != 0 {
				m["merge_request"] = M{"iid": iid, "web_url": s.WebURL("%s/-/merge_requests/%d", p.FullPath, iid)}
			}
		}
		out = append(out, m)
	}
	return out, nil
}

// resolveConflict does what an administrator decides.
func (s *API) resolveConflict(c *C, u *core.User, r *instance, x *refConflict) error {
	ctx := c.R.Context()
	p, err := s.ProjectByID(ctx, x.ProjectID)
	if err != nil {
		return err
	}
	if p == nil {
		return httpx.NotFound("Project")
	}
	core.TrailOf(ctx).Target = p.FullPath
	repo := s.conflictRepo(p, x)
	name, branch := strings.CutPrefix(x.Ref, "refs/heads/")
	settled := func() error {
		if err := repo.UpdateRef(ctx, syncRefs(r.ID, "seen")+strings.TrimPrefix(x.Ref, "refs/"), x.RemoteSHA, ""); err != nil {
			return err
		}
		if _, err := s.Pool.Exec(ctx, `DELETE FROM gitness_remote_conflicts WHERE id = $1`, x.ID); err != nil {
			return err
		}
		return c.NoContent()
	}
	switch c.P.Str("resolution") {
	case "here":
		return settled()
	case "there":
		// The replaced commits can still be found by their id.
		if err := repo.UpdateRef(ctx, "refs/keep-around/"+x.LocalSHA, x.LocalSHA, ""); err != nil {
			return err
		}
		if err := s.moveRefs(ctx, p, u, x.Wiki, gitx.RefUpdate{Ref: x.Ref, New: x.RemoteSHA, Old: x.LocalSHA}); err != nil {
			if repo.Ref(ctx, x.Ref) != x.LocalSHA {
				return httpx.Conflict("this branch has changed since the import: import again to compare it")
			}
			return err
		}
		if !x.Wiki {
			s.AfterPush(ctx, p, u, core.RefChange{Old: x.LocalSHA, New: x.RemoteSHA, Ref: x.Ref})
		}
		return settled()
	case "merge_request":
		if !branch || x.Wiki {
			return httpx.Invalid("only a branch can have a merge request")
		}
		source := syncBranch(r, x.Ref)
		old := repo.Ref(ctx, "refs/heads/"+source)
		switch {
		case old == "", old != x.RemoteSHA && repo.IsAncestor(ctx, old, x.RemoteSHA):
			if err := s.moveRefs(ctx, p, u, false, gitx.RefUpdate{Ref: "refs/heads/" + source, New: x.RemoteSHA, Old: old}); err != nil {
				return err
			}
			if old == "" {
				old = strings.Repeat("0", len(x.RemoteSHA))
			}
			s.AfterPush(ctx, p, u, core.RefChange{Old: old, New: x.RemoteSHA, Ref: "refs/heads/" + source})
		case !repo.IsAncestor(ctx, x.RemoteSHA, old):
			return httpx.Conflict("the branch " + source + " has commits of its own: merge it or delete it first")
		}
		mine, err := s.load(c, fmt.Sprint(p.ID))
		if err != nil {
			return err
		}
		c.P = httpx.Params{"source_branch": source, "target_branch": name, "remove_source_branch": true,
			"title":       "Merge " + name + " of " + r.Name,
			"description": fmt.Sprintf("`%s` was changed on both sides: here, and in %s/%s. This merge request brings the commits of the other instance.", name, r.URL, p.FullPath)}
		return s.createMerge(c, mine)
	}
	return httpx.Invalid("resolution must be merge_request, there or here")
}
