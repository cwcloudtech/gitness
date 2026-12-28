package api

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"gopkg.in/yaml.v3"

	"gitness-api/internal/core"
	"gitness-api/internal/db"
	"gitness-api/internal/gitx"
	"gitness-api/internal/httpx"
	"gitness-api/internal/scionserver"
)

type mergeRequest struct {
	Issuable
	SourceBranch, TargetBranch string
	SourceProjectID            *int64
	MergeStatus                string
	MergeError, MergeParams    *string
	AutoMerge                  bool
	MergeUserID                *int64
	MergeCommitSHA             *string `db:"merge_commit_sha"`
	SquashCommitSHA            *string `db:"squash_commit_sha"`
	MergedCommitSHA            *string `db:"merged_commit_sha"`
	Squash, Draft              bool
	AllowCollaboration         bool
	PreparedAt                 *time.Time
	HeadPipelineID             *int64
	MergedAt, ClosedAt         *time.Time
	MergedByID, ClosedByID     *int64
	BaseSHA                    *string `db:"base_sha"`
	StartSHA                   *string `db:"start_sha"`
	HeadSHA                    *string `db:"head_sha"`
	FilesCount                 *int16
	UpdatedByID                *int64
	LastEditedAt               *time.Time
	LastEditedByID             *int64
}

const mergeSelect = `SELECT m.id, coalesce(m.iid, 0) iid, m.target_project_id project_id, coalesce(m.title, '') title, m.description, m.state_id, m.author_id, m.milestone_id, m.created_at, m.updated_at, coalesce(m.time_estimate, 0) time_estimate, m.discussion_locked,
	coalesce(m.lock_version, 0) lock_version, 'MergeRequest' kind, false confidential, m.source_branch, m.target_branch, m.source_project_id, m.merge_status, m.merge_error, m.merge_params, m.merge_when_pipeline_succeeds auto_merge, m.merge_user_id,
	m.merge_commit_sha, encode(m.squash_commit_sha, 'hex') squash_commit_sha, encode(m.merged_commit_sha, 'hex') merged_commit_sha, m.squash, m.draft, coalesce(m.allow_maintainer_to_push, true) allow_collaboration, m.prepared_at, m.head_pipeline_id,
	x.merged_at, x.latest_closed_at closed_at, x.merged_by_id, x.latest_closed_by_id closed_by_id, d.base_commit_sha base_sha, d.start_commit_sha start_sha, d.head_commit_sha head_sha, d.files_count, m.updated_by_id, m.last_edited_at, m.last_edited_by_id
	FROM merge_requests m JOIN projects p ON p.id = m.target_project_id JOIN namespaces n ON n.id = p.namespace_id
	LEFT JOIN merge_request_metrics x ON x.merge_request_id = m.id LEFT JOIN merge_request_diffs d ON d.id = m.latest_merge_request_diff_id `

func (s *API) merges(ctx context.Context, w *core.Where, tail string) ([]mergeRequest, error) {
	return core.Rows[mergeRequest](ctx, s.Pool, mergeSelect+`WHERE `+w.SQL()+` `+tail, w.Args...)
}

func (s *API) mergeByID(ctx context.Context, id int64) (*mergeRequest, error) {
	return core.Row[mergeRequest](ctx, s.Pool, mergeSelect+`WHERE m.id = $1`, id)
}

var draftRe = regexp.MustCompile(`(?i)^\s*(?:\[draft\]|\(draft\)|draft:|\[wip\]|wip:)\s*`)

func isDraft(title string) bool { return draftRe.MatchString(title) }

func undraft(title string) string {
	for isDraft(title) {
		title = draftRe.ReplaceAllString(title, "")
	}
	return title
}

// params are the options of the merge, a YAML hash in GitLab's database.
func (m *mergeRequest) params() map[string]any {
	out := map[string]any{}
	_ = yaml.Unmarshal([]byte(strings.ReplaceAll(core.Deref(m.MergeParams), "!ruby/hash:ActiveSupport::HashWithIndifferentAccess", "")), &out)
	return out
}

func truthy(v any) bool { t := fmt.Sprint(v); return t == "1" || t == "true" }

func (s *API) mergeViews(ctx context.Context, list []mergeRequest, details bool) ([]M, error) {
	base, extra := []*Issuable{}, []int64{}
	for i := range list {
		base = append(base, &list[i].Issuable)
		extra = append(extra, core.Deref(list[i].MergedByID), core.Deref(list[i].ClosedByID), core.Deref(list[i].MergeUserID))
	}
	r, err := s.related(ctx, mrKind, base, extra...)
	if err != nil {
		return nil, err
	}
	out := []M{}
	for i := range list {
		m := &list[i]
		v := s.issuableView(&m.Issuable, r, details)
		params := m.params()
		force := truthy(params["force_remove_source_branch"])
		mergedBy := s.person(r.users, m.MergedByID)
		mergeUser := mergedBy
		if mergeUser == nil {
			mergeUser = s.person(r.users, m.MergeUserID)
		}
		status := "not_open"
		p := r.projects[m.ProjectID]
		squashOnMerge := m.Squash
		if p != nil {
			if status, err = s.detailedStatus(ctx, p, m); err != nil {
				return nil, err
			}
			squashOnMerge = squashFor(p, m.Squash)
		}
		var closedBy, closedAt any
		if m.StateID == 2 {
			closedBy, closedAt = s.person(r.users, m.ClosedByID), httpx.Time(m.ClosedAt)
		}
		merge(v, M{"merged_by": mergedBy, "merge_user": mergeUser, "merged_at": httpx.Time(m.MergedAt), "closed_by": closedBy, "closed_at": closedAt, "target_branch": m.TargetBranch, "source_branch": m.SourceBranch,
			"reviewers": s.people(r.users, r.reviewers[m.ID]), "source_project_id": m.SourceProjectID, "target_project_id": m.ProjectID, "draft": m.Draft, "work_in_progress": m.Draft, "merge_when_pipeline_succeeds": m.AutoMerge,
			"merge_status": m.MergeStatus, "detailed_merge_status": status, "merge_after": nil, "sha": m.HeadSHA, "merge_commit_sha": m.MergeCommitSHA, "squash_commit_sha": m.SquashCommitSHA, "should_remove_source_branch": params["should_remove_source_branch"],
			"force_remove_source_branch": force, "prepared_at": httpx.Time(m.PreparedAt), "reference": "!" + strconv.FormatInt(m.IID, 10), "squash": m.Squash, "squash_on_merge": squashOnMerge, "has_conflicts": m.MergeStatus == "cannot_be_merged",
			"blocking_discussions_resolved": true, "approvals_before_merge": nil})
		if core.Deref(m.SourceProjectID) != m.ProjectID {
			v["allow_collaboration"], v["allow_maintainer_to_push"] = m.AllowCollaboration, m.AllowCollaboration
		}
		out = append(out, v)
	}
	return out, nil
}

func squashFor(p *core.Project, asked bool) bool {
	switch {
	case p.SquashOption == nil:
		return asked
	case *p.SquashOption == 0: // never
		return false
	case *p.SquashOption == 1: // always
		return true
	}
	return asked
}

func visibleMerges(w *core.Where, u *core.User) {
	core.VisibleProjects(w, u)
	const open = `(SELECT f.merge_requests_access_level >= 20 AND f.repository_access_level >= 20 FROM project_features f WHERE f.project_id = p.id)`
	if u == nil {
		w.Add(open)
	} else if !u.Admin {
		w.Add(open+` OR (n.type <> 'Group' AND n.owner_id = ?) OR p.id IN (SELECT id FROM gitness_member_projects(?) WHERE level >= 20)`, u.ID, u.ID)
	}
}

func (s *API) listMerges(c *C, w *core.Where) error {
	ctx := c.R.Context()
	visibleMerges(w, core.AuthOf(c).User)
	if err := s.filterIssuables(c, w, mrKind, "m"); err != nil {
		return err
	}
	for _, f := range []string{"source_branch", "target_branch"} {
		if v := c.P.Str(f); v != "" {
			w.Add("m."+f+" = ?", v)
		}
	}
	if v := c.P.Str("draft") + c.P.Str("wip"); v != "" {
		w.Add("m.draft = ?", v == "true" || v == "yes")
	}
	reviewer := `EXISTS (SELECT 1 FROM merge_request_reviewers a JOIN users z ON z.id = a.user_id WHERE a.merge_request_id = m.id`
	switch v := c.P.Str("reviewer_id"); strings.ToLower(v) {
	case "":
	case "none":
		w.Add("NOT " + reviewer + ")")
	case "any":
		w.Add(reviewer + ")")
	default:
		w.Add(reviewer+" AND a.user_id = ?)", c.P.Int64("reviewer_id", 0))
	}
	if v := c.P.Str("reviewer_username"); v != "" {
		w.Add(reviewer+" AND lower(z.username) = lower(?))", v)
	}
	total, err := core.One[int](ctx, s.Pool, `SELECT count(*) FROM merge_requests m JOIN projects p ON p.id = m.target_project_id JOIN namespaces n ON n.id = p.namespace_id WHERE `+w.SQL(), w.Args...)
	if err != nil {
		return err
	}
	pg := c.Page()
	list, err := s.merges(ctx, w, issuableOrder(c, "m")+fmt.Sprintf(" LIMIT %d OFFSET %d", pg.PerPage, pg.Offset()))
	if err != nil {
		return err
	}
	out, err := s.mergeViews(ctx, list, c.P.Bool("with_labels_details", false))
	if err != nil {
		return err
	}
	return c.Paginated(pg, total, out)
}

func (s *API) aMerge(h func(c *C, p *Project, m *mergeRequest) error) httpx.Handler {
	return s.anIssuable(mrKind, func(c *C, p *Project, i *Issuable) error {
		m, err := s.mergeByID(c.R.Context(), i.ID)
		if err != nil {
			return err
		}
		return h(c, p, m)
	})
}

func (s *API) mergeView(c *C, p *Project, iid int64) (M, error) {
	ctx := c.R.Context()
	i, err := s.issuable(ctx, s.Pool, mrKind, p.ID, iid)
	if err != nil || i == nil {
		return nil, err
	}
	m, err := s.mergeByID(ctx, i.ID)
	if err != nil {
		return nil, err
	}
	s.checkMergeable(ctx, p.Project, m)
	out, err := s.mergeViews(ctx, []mergeRequest{*m}, false)
	if err != nil {
		return nil, err
	}
	v := out[0]
	pipe, err := s.headPipeline(ctx, m)
	if err != nil {
		return nil, err
	}
	resolved, err := s.discussionsResolved(ctx, m.ID)
	if err != nil {
		return nil, err
	}
	first, _ := core.One[bool](ctx, s.Pool, `SELECT NOT EXISTS (SELECT 1 FROM merge_requests WHERE target_project_id = $1 AND author_id = $2 AND state_id = 3)`, p.ID, core.Deref(m.AuthorID))
	merge(v, M{"subscribed": s.subscribed(ctx, p.User, i), "changes_count": strconv.Itoa(int(core.Deref(m.FilesCount))), "latest_build_started_at": nil, "latest_build_finished_at": nil, "first_deployed_to_production_at": nil, "pipeline": pipe, "head_pipeline": pipe,
		"diff_refs": M{"base_sha": m.BaseSHA, "head_sha": m.HeadSHA, "start_sha": m.StartSHA}, "merge_error": m.MergeError, "first_contribution": first, "lock_version": m.LockVersion, "blocking_discussions_resolved": resolved,
		"user": M{"can_merge": s.canMerge(ctx, p, m), "can_update": p.mayEdit(i)}})
	if c.P.Bool("include_rebase_in_progress", false) {
		v["rebase_in_progress"] = false
	}
	if c.P.Bool("include_diverged_commits_count", false) && m.StateID == 1 {
		v["diverged_commits_count"] = s.Repo(p.Project).Count(ctx, core.Deref(m.HeadSHA)+"..refs/heads/"+m.TargetBranch)
	}
	return v, nil
}

func (s *API) discussionsResolved(ctx context.Context, id int64) (bool, error) {
	return core.One[bool](ctx, s.Pool, `SELECT NOT EXISTS (SELECT 1 FROM notes WHERE noteable_type = 'MergeRequest' AND noteable_id = $1 AND NOT system AND resolved_at IS NULL AND type IN ('DiscussionNote', 'DiffNote', 'LegacyDiffNote'))`, id)
}

// canMerge applies the protections of the target branch.
func (s *API) canMerge(ctx context.Context, p *Project, m *mergeRequest) bool {
	if p.User == nil {
		return false
	}
	return s.CanUpdateRef(ctx, p.Project, p.User, p.Level, core.RefChange{Old: "1", New: "1", Ref: "refs/heads/" + m.TargetBranch}, true, func() bool { return false }) == nil
}

// checkMergeable looks for conflicts when the branches have moved.
func (s *API) checkMergeable(ctx context.Context, p *core.Project, m *mergeRequest) {
	if m.StateID != 1 || m.MergeStatus == "can_be_merged" || m.MergeStatus == "cannot_be_merged" || m.HeadSHA == nil {
		return
	}
	repo := s.Repo(p)
	status, target := "cannot_be_merged", repo.Ref(ctx, "refs/heads/"+m.TargetBranch)
	if target != "" && core.Deref(m.FilesCount) > 0 {
		var err error
		if p.Scion {
			err = s.Changesets.Conflicts(ctx, p, target, *m.HeadSHA, m.TargetBranch)
		} else {
			_, _, err = repo.MergeTree(ctx, target, *m.HeadSHA, "")
		}
		if err == nil {
			status = "can_be_merged"
		} else if !errors.Is(err, gitx.ErrConflict) {
			s.Warn("merge check", err)
			return
		}
	}
	m.MergeStatus = status
	_, err := s.Pool.Exec(ctx, `UPDATE merge_requests SET merge_status = $2 WHERE id = $1 AND latest_merge_request_diff_id = (SELECT max(id) FROM merge_request_diffs WHERE merge_request_id = $1 AND diff_type = 1)`, m.ID, status)
	s.Warn("merge status", err)
}

// detailedStatus is why a merge request can't be merged, or mergeable.
func (s *API) detailedStatus(ctx context.Context, p *core.Project, m *mergeRequest) (string, error) {
	switch {
	case m.StateID != 1:
		return "not_open", nil
	case m.MergeStatus == "unchecked" || m.MergeStatus == "cannot_be_merged_recheck":
		return "unchecked", nil
	case m.MergeStatus == "checking":
		return "checking", nil
	case m.HeadSHA == nil || core.Deref(m.FilesCount) == 0:
		return "commits_status", nil
	case m.Draft:
		return "draft_status", nil
	case m.MergeStatus != "can_be_merged":
		return "conflict", nil
	}
	if p.OnlyIfDiscussionsResolved {
		if ok, err := s.discussionsResolved(ctx, m.ID); err != nil || !ok {
			return "discussions_not_resolved", err
		}
	}
	if (p.FfOnly || p.RebaseMerge) && !p.Scion { // scion rebases by itself
		repo := s.Repo(p)
		if !squashFor(p, m.Squash) && !repo.IsAncestor(ctx, "refs/heads/"+m.TargetBranch, *m.HeadSHA) {
			return "need_rebase", nil
		}
	}
	if p.OnlyIfPipelineSucceeds {
		pipe, err := s.headPipeline(ctx, m)
		if err != nil {
			return "", err
		}
		switch {
		case pipe == nil:
			return "ci_must_pass", nil
		case pipe["status"] == "success":
		case slices.Contains([]string{"created", "pending", "running", "preparing", "waiting_for_resource"}, fmt.Sprint(pipe["status"])):
			return "ci_still_running", nil
		default:
			return "ci_must_pass", nil
		}
	}
	return "mergeable", nil
}

type mergeDiff struct {
	ID                int64
	Base, Start, Head string
	State             string
	CommitsCount      int
	FilesCount        int
	CreatedAt         *time.Time
}

const diffSelect = `SELECT id, coalesce(base_commit_sha, '') base, coalesce(start_commit_sha, base_commit_sha, '') AS start, coalesce(head_commit_sha, '') head, coalesce(state, '') state, coalesce(commits_count, 0) commits_count, coalesce(files_count, 0)::int files_count, created_at FROM merge_request_diffs `

func (s *API) lastDiff(ctx context.Context, mergeID int64) (*mergeDiff, error) {
	return core.Row[mergeDiff](ctx, s.Pool, diffSelect+`WHERE id = (SELECT latest_merge_request_diff_id FROM merge_requests WHERE id = $1)`, mergeID)
}

// refreshDiff records the commits and the changes of a merge request after a push. It
// returns the number of new commits.
func (s *API) refreshDiff(ctx context.Context, p *core.Project, m *mergeRequest) (int, error) {
	repo := s.Repo(p)
	ref := fmt.Sprintf("refs/merge-requests/%d/head", m.IID)
	src, err := s.ProjectByID(ctx, core.Deref(m.SourceProjectID))
	if err != nil || src == nil {
		return 0, err
	}
	head := s.Repo(src).Ref(ctx, "refs/heads/"+m.SourceBranch)
	if head == "" {
		return 0, nil
	}
	if src.ID != p.ID { // the commits of a fork are copied in the target repository
		if err := repo.FetchFrom(ctx, s.Repo(src), head); err != nil {
			return 0, err
		}
	}
	if err := repo.UpdateRef(ctx, ref, head, ""); err != nil {
		return 0, err
	}
	start := repo.Ref(ctx, "refs/heads/"+m.TargetBranch)
	if start == "" {
		return 0, nil
	}
	old := core.Deref(m.HeadSHA)
	if old == head && core.Deref(m.StartSHA) == start {
		return 0, nil
	}
	if err := s.saveDiff(ctx, p, m, repo.MergeBase(ctx, start, head), start, head); err != nil {
		return 0, err
	}
	fresh := 0
	if old != "" && old != head {
		fresh = repo.Count(ctx, old+".."+head)
	}
	return fresh, nil
}

// saveDiff records a version of a merge request.
func (s *API) saveDiff(ctx context.Context, p *core.Project, m *mergeRequest, base, start, head string) error {
	repo, old := s.Repo(p), core.Deref(m.HeadSHA)
	diffs, err := repo.Diff(ctx, base, head)
	if err != nil {
		return err
	}
	commits := repo.Count(ctx, start+".."+head)
	// Git would drop the replaced versions otherwise.
	if err := repo.UpdateRef(ctx, "refs/keep-around/"+head, head, ""); err != nil {
		return err
	}
	list, err := repo.Log(ctx, start+".."+head, gitx.LogOptions{Limit: 5000})
	if err != nil {
		return err
	}
	shas, order := make([]string, len(list)), make([]int, len(list))
	authored, committed, texts := make([]time.Time, len(list)), make([]time.Time, len(list)), make([]string, len(list))
	for i, x := range list {
		shas[i], order[i], authored[i], committed[i], texts[i] = x.ID, i, x.AuthoredDate.UTC(), x.CommittedDate.UTC(), strings.ToValidUTF8(strings.ReplaceAll(x.Message, "\x00", ""), "?")
	}
	state := "collected"
	if len(diffs) == 0 {
		state = "empty"
	}
	added, removed := 0, 0
	for _, d := range diffs {
		added, removed = added+d.Additions, removed+d.Deletions
	}
	err = s.Tx(ctx, func(tx pgx.Tx) error {
		var id int64
		if err := tx.QueryRow(ctx, `INSERT INTO merge_request_diffs (state, merge_request_id, project_id, created_at, updated_at, base_commit_sha, start_commit_sha, head_commit_sha, real_size, commits_count, files_count, sorted) VALUES ($1, $2, $3, now(), now(), $4, $5, $6, $7, $8, least($9, 32767), true) RETURNING id`,
			state, m.ID, p.ID, base, start, head, strconv.Itoa(len(diffs)), commits, len(diffs)).Scan(&id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE merge_requests SET latest_merge_request_diff_id = $2, merge_status = 'unchecked', prepared_at = coalesce(prepared_at, now()), updated_at = CASE WHEN $3 THEN now() ELSE updated_at END WHERE id = $1`, m.ID, id, old != head); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO merge_request_diff_commits (merge_request_diff_id, relative_order, sha, authored_date, committed_date, message, project_id) SELECT $1, x.n, decode(x.sha, 'hex'), x.a, x.c, x.m, $2 FROM unnest($3::int[], $4::text[], $5::timestamp[], $6::timestamp[], $7::text[]) AS x(n, sha, a, c, m)`,
			id, p.ID, order, shas, authored, committed, texts); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO merge_request_metrics (merge_request_id, target_project_id, created_at, updated_at, added_lines, removed_lines, commits_count) VALUES ($1, $2, now(), now(), $3, $4, $5)
			ON CONFLICT (merge_request_id) DO UPDATE SET added_lines = $3, removed_lines = $4, commits_count = $5, updated_at = now()`, m.ID, p.ID, added, removed, commits)
		return err
	})
	if err != nil {
		return err
	}
	m.BaseSHA, m.StartSHA, m.HeadSHA, m.FilesCount, m.MergeStatus = &base, &start, &head, core.Ptr(int16(min(len(diffs), 32767))), "unchecked"
	return nil
}

// MergesAfterPush refreshes the merge requests of a branch which has moved.
func (s *API) MergesAfterPush(ctx context.Context, p *core.Project, u *core.User, change core.RefChange) {
	if !change.IsBranch() || change.Deleted() || u == nil {
		return
	}
	s.Warn("merge requests of a push", s.pushedMerges(ctx, p, u, change))
	if change.Name() == s.Repo(p).DefaultBranch(ctx) && !change.Created() {
		s.Warn("issues closed by a push", s.closeFromCommits(ctx, p, u, change))
	}
}

func (s *API) pushedMerges(ctx context.Context, p *core.Project, u *core.User, change core.RefChange) error {
	w := &core.Where{}
	w.Add("m.state_id = 1 AND ((m.source_project_id = ? AND m.source_branch = ?) OR (m.target_project_id = ? AND m.target_branch = ?))", p.ID, change.Name(), p.ID, change.Name())
	list, err := s.merges(ctx, w, "ORDER BY m.id")
	if err != nil {
		return err
	}
	for i := range list {
		m := &list[i]
		target, err := s.ProjectByID(ctx, m.ProjectID)
		if err != nil || target == nil {
			return err
		}
		repo := s.Repo(target)
		if m.ProjectID == p.ID && m.TargetBranch == change.Name() && m.HeadSHA != nil && core.Deref(m.FilesCount) > 0 && repo.IsAncestor(ctx, *m.HeadSHA, change.New) {
			// Merged by hand, from the command line.
			if err := s.markMerged(ctx, target, u, m, "", "", change.New, true); err != nil {
				return err
			}
			continue
		}
		if target.Scion && m.ProjectID == p.ID && m.TargetBranch == change.Name() && m.HeadSHA != nil {
			if done, err := s.landed(ctx, target, u, m); err != nil || done {
				if err != nil {
					return err
				}
				continue
			}
		}
		old := core.Deref(m.HeadSHA)
		fresh, err := s.refreshDiff(ctx, target, m)
		if err != nil {
			return err
		}
		if core.Deref(m.SourceProjectID) != p.ID || m.SourceBranch != change.Name() || old == core.Deref(m.HeadSHA) {
			continue
		}
		if m.AutoMerge { // new commits need a new decision
			if _, err := s.Pool.Exec(ctx, `UPDATE merge_requests SET merge_when_pipeline_succeeds = false, merge_user_id = NULL WHERE id = $1`, m.ID); err != nil {
				return err
			}
			if err := s.systemNote(ctx, s.Pool, u, target, &m.Issuable, "merge", "aborted automatic merge because source branch was updated. Learn more"); err != nil {
				return err
			}
		}
		if fresh > 0 {
			commits, _ := repo.Log(ctx, old+".."+*m.HeadSHA, gitx.LogOptions{Limit: 100})
			text := fmt.Sprintf("added %d commit%s\n\n<ul>", fresh, map[bool]string{true: "", false: "s"}[fresh == 1])
			reverse(commits)
			for _, x := range commits {
				text += "<li>" + x.ID[:8] + " - " + strings.NewReplacer("<", "&lt;", ">", "&gt;", "&", "&amp;").Replace(x.Title()) + "</li>"
			}
			if err := s.systemNote(ctx, s.Pool, u, target, &m.Issuable, "commit", text+"</ul>"); err != nil {
				return err
			}
		}
		s.mergeHook(ctx, u, target, m.ID, "update", nil, M{"oldrev": old})
		if fresh > 0 {
			s.tell(ctx, target, u.ID, m.ID, "push_to_merge_request", mailEvent{Kind: mrKind})
		}
		if s.OnMergeRequest != nil {
			s.OnMergeRequest(ctx, target, u, m.ID)
		}
	}
	return nil
}

var closeRe = regexp.MustCompile(`(?i)\b(?:clos(?:e[sd]?|ing)|fix(?:e[sd]|ing)?|resolv(?:e[sd]?|ing)|implement(?:s|ed|ing)?):? +((?:(?:issues? +)?[\w./-]*#\d+(?:(?: *,? +and +| *,? *)?))+)`)
var issueRe = regexp.MustCompile(`([\w./-]*)#(\d+)`)

// closedBy lists the issues of a project that a text closes ("Closes #12, #13").
func (s *API) closedBy(ctx context.Context, p *core.Project, text string) ([]*Issuable, error) {
	out := []*Issuable{}
	for _, m := range closeRe.FindAllStringSubmatch(text, -1) {
		for _, r := range issueRe.FindAllStringSubmatch(m[1], -1) {
			if r[1] != "" && !strings.EqualFold(r[1], p.FullPath) && !strings.EqualFold(r[1], p.Path) {
				continue
			}
			iid, _ := strconv.ParseInt(r[2], 10, 64)
			i, err := s.issuable(ctx, s.Pool, issueKind, p.ID, iid)
			if err != nil {
				return nil, err
			}
			if i != nil && !slices.ContainsFunc(out, func(x *Issuable) bool { return x.ID == i.ID }) {
				out = append(out, i)
			}
		}
	}
	return out, nil
}

func (s *API) closeFromCommits(ctx context.Context, p *core.Project, u *core.User, change core.RefChange) error {
	commits, err := s.Repo(p).Log(ctx, change.Old+".."+change.New, gitx.LogOptions{Limit: 100})
	if err != nil {
		return err
	}
	level, err := s.ProjectAccess(ctx, u, p)
	if err != nil {
		return err
	}
	for _, x := range commits {
		if err := s.crossReference(ctx, u, p, x.ID[:8], x.Message); err != nil {
			return err
		}
		issues, err := s.closedBy(ctx, p, x.Message)
		if err != nil {
			return err
		}
		for _, i := range issues {
			if level >= core.Planner || core.Deref(i.AuthorID) == u.ID {
				if err := s.setIssueState(ctx, u, p, i, 2, x.ID); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (s *API) setClosing(ctx context.Context, p *core.Project, m *mergeRequest) error {
	issues, err := s.closedBy(ctx, p, core.Deref(m.Description))
	if err != nil {
		return err
	}
	return s.Tx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM merge_requests_closing_issues WHERE merge_request_id = $1 AND from_mr_description`, m.ID); err != nil {
			return err
		}
		for _, i := range issues {
			if _, err := tx.Exec(ctx, `INSERT INTO merge_requests_closing_issues (merge_request_id, issue_id, created_at, updated_at, from_mr_description, project_id) VALUES ($1, $2, now(), now(), true, $3)`, m.ID, i.ID, p.ID); err != nil {
				return err
			}
		}
		return nil
	})
}

// commitMessage fills the template of the project, or GitLab's default.
func (s *API) commitMessage(ctx context.Context, p *core.Project, m *mergeRequest, by *core.User, squash bool) string {
	tpl := core.Deref(p.MergeCommitTemplate)
	if squash {
		if tpl = core.Deref(p.SquashCommitTemplate); tpl == "" {
			tpl = "%{title}"
		}
	} else if tpl == "" {
		tpl = "Merge branch '%{source_branch}' into '%{target_branch}'\n\n%{title}\n\n%{issues}\n\nSee merge request %{reference}"
	}
	repo := s.Repo(p)
	commits, _ := repo.Log(ctx, "refs/heads/"+m.TargetBranch+".."+core.Deref(m.HeadSHA), gitx.LogOptions{Limit: 100})
	first := m.Title
	all, co := []string{}, []string{}
	for _, x := range commits {
		all = append(all, "* "+strings.TrimSpace(x.Message))
		if who := "Co-authored-by: " + x.AuthorName + " <" + x.AuthorEmail + ">"; !slices.Contains(co, who) {
			co = append(co, who)
		}
		first = strings.TrimSpace(x.Message)
	}
	issues := ""
	if l, err := s.closedBy(ctx, p, core.Deref(m.Description)); err == nil && len(l) > 0 {
		issues = "Closes " + strings.Join(views(l, func(i *Issuable) string { return "#" + strconv.FormatInt(i.IID, 10) }), ", ")
	}
	approved, _ := core.Col[string](ctx, s.Pool, `SELECT 'Approved-by: ' || u.name || ' <' || u.email || '>' FROM approvals a JOIN users u ON u.id = a.user_id WHERE a.merge_request_id = $1 ORDER BY a.id`, m.ID)
	merger := ""
	if by != nil {
		merger = by.Name + " <" + by.GitEmail() + ">"
	}
	text := strings.NewReplacer("%{source_branch}", m.SourceBranch, "%{target_branch}", m.TargetBranch, "%{title}", m.Title, "%{description}", core.Deref(m.Description), "%{issues}", issues, "%{reference}", fmt.Sprintf("%s!%d", p.FullPath, m.IID),
		"%{local_reference}", fmt.Sprintf("!%d", m.IID), "%{url}", s.WebURL("%s/-/merge_requests/%d", p.FullPath, m.IID), "%{first_commit}", first, "%{first_multiline_commit}", first, "%{first_multiline_commit_description}", "", "%{source_project_id}", strconv.FormatInt(core.Deref(m.SourceProjectID), 10),
		"%{all_commits}", strings.Join(all, "\n\n"), "%{approved_by}", strings.Join(approved, "\n"), "%{merged_by}", merger, "%{co_authored_by}", strings.Join(co, "\n"), "%{merge_request_author}", "").Replace(tpl)
	return strings.TrimSpace(regexp.MustCompile(`\n{3,}`).ReplaceAllString(text, "\n\n"))
}

type mergeOptions struct {
	Message, SquashMessage string
	Squash, RemoveSource   *bool
}

// doMerge merges for good.
func (s *API) doMerge(ctx context.Context, p *core.Project, u *core.User, m *mergeRequest, o mergeOptions) error {
	// Two merges at once would lose one of them: one at a time per branch.
	return s.WithLock(ctx, fmt.Sprintf("merge:%d:%s", p.ID, m.TargetBranch), time.Minute, func(ctx context.Context) error {
		return s.mergeNow(ctx, p, u, m, o)
	})
}

func (s *API) mergeNow(ctx context.Context, p *core.Project, u *core.User, m *mergeRequest, o mergeOptions) error {
	repo := s.Repo(p)
	target, head := repo.Ref(ctx, "refs/heads/"+m.TargetBranch), core.Deref(m.HeadSHA)
	if target == "" || head == "" {
		return httpx.Fail(405, "405 Method Not Allowed")
	}
	squash := m.Squash
	if o.Squash != nil {
		squash = *o.Squash
	}
	squash = squashFor(p, squash)
	by := signature(u)
	source, squashSHA, mergeSHA, result := head, "", "", ""
	var err error
	if p.Scion {
		done, err := s.mergeChangesets(ctx, p, u, m, o, squash, target, head)
		if err != nil {
			return err
		}
		mergeSHA, squashSHA, result = done.MergeSHA, done.SquashSHA, done.SHA
		ctx = done.With(ctx)
	} else if squash && repo.Count(ctx, target+".."+head) > 1 {
		msg := o.SquashMessage
		if msg == "" {
			msg = s.commitMessage(ctx, p, m, u, true)
		}
		author := by
		if a, _ := s.UserByID(ctx, core.Deref(m.AuthorID)); a != nil {
			author = signature(a)
		}
		base := repo.MergeBase(ctx, target, head)
		parent := base
		if p.FfOnly || p.RebaseMerge {
			parent = target
		}
		sha, err := repo.Squash(ctx, base, head, parent, msg, author, by)
		if err != nil {
			return conflictErr(err)
		}
		source, squashSHA = sha, sha
	}
	switch {
	case p.Scion:
	case p.FfOnly:
		if !repo.IsAncestor(ctx, target, source) {
			return httpx.Fail(405, "405 Method Not Allowed")
		}
		result = source
	default:
		if p.RebaseMerge && !repo.IsAncestor(ctx, target, source) {
			return httpx.Fail(405, "405 Method Not Allowed")
		}
		msg := o.Message
		if msg == "" {
			msg = s.commitMessage(ctx, p, m, u, false)
		}
		if mergeSHA, err = repo.Merge(ctx, target, source, msg, by); err != nil {
			return conflictErr(err)
		}
		result = mergeSHA
	}
	remove := truthy(m.params()["force_remove_source_branch"]) || truthy(m.params()["should_remove_source_branch"])
	if o.RemoveSource != nil {
		remove = *o.RemoveSource
	}
	// Recorded before the push: it would see the branch as merged by hand.
	if err := s.markMerged(ctx, p, u, m, mergeSHA, squashSHA, result, false); err != nil {
		return err
	}
	if err := s.WriteRef(ctx, p, u, "refs/heads/"+m.TargetBranch, target, result); err != nil {
		_, _ = s.Pool.Exec(ctx, `UPDATE merge_requests SET state_id = 1, merge_commit_sha = NULL, squash_commit_sha = NULL, merged_commit_sha = NULL WHERE id = $1`, m.ID)
		return err
	}
	if remove && core.Deref(m.SourceProjectID) == p.ID && m.SourceBranch != repo.DefaultBranch(ctx) {
		ref := "refs/heads/" + m.SourceBranch
		if prot, err := s.Protections(ctx, p); err == nil && len(core.Match(prot, m.SourceBranch)) == 0 && repo.Ref(ctx, ref) == head {
			s.Warn("source branch deletion", s.WriteRef(ctx, p, u, ref, head, gitx.ZeroSHA))
		}
	}
	return nil
}

// mergeChangesets lands the changes of a merge request on its target, as scion land does.
func (s *API) mergeChangesets(ctx context.Context, p *core.Project, u *core.User, m *mergeRequest, o mergeOptions, squash bool, target, head string) (*scionserver.Merged, error) {
	message, squashed := o.Message, o.SquashMessage
	if message == "" {
		message = s.commitMessage(ctx, p, m, u, false)
	}
	if squashed == "" {
		squashed = s.commitMessage(ctx, p, m, u, true)
	}
	author := signature(u)
	if a, _ := s.UserByID(ctx, core.Deref(m.AuthorID)); a != nil {
		author = signature(a)
	}
	done, err := s.Changesets.MergeRequest(ctx, p, u, scionserver.MergeOptions{Target: target, Head: head, Branch: m.TargetBranch, Squash: squash, SquashMessage: squashed, Author: author, Message: message, By: signature(u)})
	return done, asHTTP(conflictErr(err))
}

func conflictErr(err error) error {
	if errors.Is(err, gitx.ErrConflict) {
		return httpx.Fail(406, "Branch cannot be merged")
	}
	return err
}

func (s *API) markMerged(ctx context.Context, p *core.Project, u *core.User, m *mergeRequest, mergeSHA, squashSHA, result string, manual bool) error {
	if err := s.Tx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE merge_requests SET state_id = 3, merge_commit_sha = nullif($2, ''), squash_commit_sha = CASE WHEN $3 = '' THEN NULL ELSE decode($3, 'hex') END, merged_commit_sha = decode($4, 'hex'), merge_user_id = $5, merge_when_pipeline_succeeds = false,
			merge_error = NULL, merge_status = 'can_be_merged', updated_at = now() WHERE id = $1 AND state_id = 1`, m.ID, mergeSHA, squashSHA, result, u.ID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return httpx.Fail(405, "405 Method Not Allowed")
		}
		if _, err := tx.Exec(ctx, `INSERT INTO merge_request_metrics (merge_request_id, target_project_id, created_at, updated_at, merged_at, merged_by_id) VALUES ($1, $2, now(), now(), now(), $3::bigint) ON CONFLICT (merge_request_id) DO UPDATE SET merged_at = now(), merged_by_id = $3, updated_at = now()`, m.ID, p.ID, u.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE todos SET state = 'done', updated_at = now() WHERE target_type = 'MergeRequest' AND target_id = $1 AND state = 'pending'`, m.ID); err != nil {
			return err
		}
		if err := s.stateEvent(ctx, tx, u, p, &m.Issuable, 3, map[bool]string{true: result}[manual]); err != nil {
			return err
		}
		return s.Event(ctx, tx, core.Event{Project: &p.ID, Author: u.ID, Action: core.ActionMerged, TargetType: mrKind, TargetID: m.ID})
	}); err != nil {
		return err
	}
	m.StateID = 3
	s.Later(ctx, "merged", core.Task{User: u.ID, Project: p.ID, ID: m.ID})
	return nil
}

func (s *API) mergeHookData(ctx context.Context, p *core.Project, m *mergeRequest) (attrs, people M, err error) {
	r, err := s.related(ctx, mrKind, []*Issuable{&m.Issuable})
	if err != nil {
		return nil, nil, err
	}
	src, err := s.ProjectByID(ctx, core.Deref(m.SourceProjectID))
	if err != nil {
		return nil, nil, err
	}
	var last, source any
	if src != nil {
		source = s.HookProject(ctx, src)
	}
	if m.HeadSHA != nil {
		if x, err := s.Repo(p).CommitByRev(ctx, *m.HeadSHA); err == nil {
			last = s.HookCommit(p, x)
		}
	}
	list := func(ids []int64) ([]int64, []M) {
		if ids == nil {
			ids = []int64{}
		}
		return ids, views(ids, func(id int64) M {
			if u := r.users[id]; u != nil {
				return s.HookUser(u)
			}
			return M{}
		})
	}
	assignees, a := list(r.assignees[m.ID])
	reviewers, b := list(r.reviewers[m.ID])
	people = M{}
	var first any
	if len(a) > 0 {
		people["assignees"], first = a, assignees[0]
	}
	if len(b) > 0 {
		people["reviewers"] = b
	}
	status, err := s.detailedStatus(ctx, p, m)
	if err != nil {
		return nil, nil, err
	}
	resolved, _ := s.discussionsResolved(ctx, m.ID)
	prot, _ := s.ProtectedRef(ctx, p, m.TargetBranch, false)
	spent := r.spent[m.ID]
	return M{"id": m.ID, "iid": m.IID, "title": m.Title, "description": m.Description, "author_id": m.AuthorID, "assignee_id": first, "assignee_ids": assignees, "reviewer_ids": reviewers, "milestone_id": m.MilestoneID, "state_id": m.StateID, "state": m.State(),
		"created_at": hookTime(m.CreatedAt), "updated_at": hookTime(m.UpdatedAt), "last_edited_at": hookTime(m.LastEditedAt), "last_edited_by_id": m.LastEditedByID, "updated_by_id": m.UpdatedByID, "prepared_at": hookTime(m.PreparedAt), "merged_at": hookTime(m.MergedAt),
		"source_branch": m.SourceBranch, "target_branch": m.TargetBranch, "source_project_id": m.SourceProjectID, "target_project_id": m.ProjectID, "source": source, "target": s.HookProject(ctx, p), "target_branch_protected": prot, "last_commit": last,
		"merge_status": m.MergeStatus, "detailed_merge_status": status, "merge_error": m.MergeError, "merge_params": m.params(), "merge_user_id": m.MergeUserID, "merge_when_pipeline_succeeds": m.AutoMerge, "merge_commit_sha": m.MergeCommitSHA, "squash_commit_sha": m.SquashCommitSHA,
		"draft": m.Draft, "work_in_progress": m.Draft, "head_pipeline_id": m.HeadPipelineID, "blocking_discussions_resolved": resolved, "first_contribution": false, "file_count": core.Deref(m.FilesCount), "system": false, "labels": views(r.labels[m.ID], label.hook),
		"time_estimate": m.TimeEstimate, "total_time_spent": spent, "time_change": 0, "human_time_estimate": humanTime(m.TimeEstimate), "human_total_time_spent": humanTime(spent), "human_time_change": nil, "url": s.WebURL("%s/-/merge_requests/%d", p.FullPath, m.IID)}, people, nil
}

func (s *API) mergeHook(ctx context.Context, u *core.User, p *core.Project, id int64, action string, changes, extra M) {
	m, err := s.mergeByID(ctx, id)
	if err != nil || m == nil {
		s.Warn("merge request webhook", err)
		return
	}
	attrs, people, err := s.mergeHookData(ctx, p, m)
	if err != nil {
		s.Warn("merge request webhook", err)
		return
	}
	if changes == nil {
		changes = M{}
	}
	attrs["action"] = action
	merge(attrs, extra)
	s.Hook(ctx, p, "merge_requests_events", merge(M{"object_kind": "merge_request", "event_type": "merge_request", "user": s.HookUser(u), "project": s.HookProject(ctx, p), "repository": s.HookRepository(p), "object_attributes": attrs, "labels": attrs["labels"], "changes": changes}, people))
}

func (s *API) reviewerParam(c *C) ([]int64, bool) {
	return c.P.Ints("reviewer_ids"), c.P.Has("reviewer_ids")
}

func (s *API) createMerge(c *C, p *Project) error {
	ctx, u := c.R.Context(), p.User
	target := p
	if v := c.P.Str("target_project_id"); v != "" && v != strconv.FormatInt(p.ID, 10) {
		var err error
		if target, err = s.load(c, v); err != nil {
			return err
		}
		if !target.Can(ReadMRs) {
			return httpx.NotFound("Project")
		}
	}
	source, err := need(c, "source_branch")
	if err != nil {
		return err
	}
	branch, err := need(c, "target_branch")
	if err != nil {
		return err
	}
	title, err := need(c, "title")
	if err != nil {
		return err
	}
	if source == branch && p.ID == target.ID {
		return httpx.Invalid([]string{"You can't use same project/branch for source and target"})
	}
	if s.Repo(p.Project).Ref(ctx, "refs/heads/"+source) == "" {
		return httpx.Invalid([]string{"Source branch \"" + source + "\" does not exist"})
	}
	if s.Repo(target.Project).Ref(ctx, "refs/heads/"+branch) == "" {
		return httpx.Invalid([]string{"Target branch \"" + branch + "\" does not exist"})
	}
	open, err := core.Col[int64](ctx, s.Pool, `SELECT iid FROM merge_requests WHERE state_id = 1 AND source_project_id = $1 AND source_branch = $2 AND target_project_id = $3 AND target_branch = $4`, p.ID, source, target.ID, branch)
	if err != nil {
		return err
	}
	if len(open) > 0 {
		return httpx.Conflict(fmt.Sprintf("Another open merge request already exists for this source branch: !%d", open[0]))
	}
	mile, err := s.milestoneParam(ctx, target.Project, c.P.Int64("milestone_id", 0))
	if err != nil {
		return err
	}
	remove := "1"
	if !c.P.Bool("remove_source_branch", target.RemoveSourceBranch == nil || *target.RemoveSourceBranch) {
		remove = "0"
	}
	desc := c.P.StrPtr("description")
	i := &Issuable{ProjectID: target.ID, Title: title, Description: desc, StateID: 1, AuthorID: &u.ID, MilestoneID: mile, Kind: mrKind}
	if err := s.Tx(ctx, func(tx pgx.Tx) error {
		var err error
		if i.IID, err = db.NextIID(ctx, tx, "project_id", target.ID, db.IIDMergeRequests, "merge_requests", "target_project_id", target.ID); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO merge_requests (title, description, author_id, source_project_id, target_project_id, source_branch, target_branch, iid, milestone_id, squash, draft, merge_params, allow_maintainer_to_push, merge_status, state_id, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, 'unchecked', 1, now(), now()) RETURNING id`, title, desc, u.ID, p.ID, target.ID, source, branch, i.IID, mile, c.P.Bool("squash", false), isDraft(title),
			"---\nforce_remove_source_branch: '"+remove+"'\n", c.P.Bool("allow_collaboration", true)).Scan(&i.ID); err != nil {
			return err
		}
		if _, err := s.applyLabels(c, tx, u, target, i); err != nil {
			return err
		}
		if ids, ok := s.assigneeParam(c); ok {
			added, _, err := s.setPeople(ctx, tx, u, target.Project, i, "merge_request_assignees", ids)
			if err != nil {
				return err
			}
			if err := s.todo(ctx, tx, target.Project, i, u.ID, todoAssigned, nil, added...); err != nil {
				return err
			}
		}
		if ids, ok := s.reviewerParam(c); ok {
			added, _, err := s.setPeople(ctx, tx, u, target.Project, i, "merge_request_reviewers", ids)
			if err != nil {
				return err
			}
			if err := s.todo(ctx, tx, target.Project, i, u.ID, todoReview, nil, added...); err != nil {
				return err
			}
		}
		if err := s.mention(ctx, tx, target.Project, i, u.ID, nil, core.Deref(desc)); err != nil {
			return err
		}
		return s.Event(ctx, tx, core.Event{Project: &target.ID, Author: u.ID, Action: core.ActionCreated, TargetType: mrKind, TargetID: i.ID})
	}); err != nil {
		return err
	}
	m, err := s.mergeByID(ctx, i.ID)
	if err != nil {
		return err
	}
	if _, err := s.refreshDiff(ctx, target.Project, m); err != nil {
		return err
	}
	if err := s.setClosing(ctx, target.Project, m); err != nil {
		return err
	}
	s.Later(ctx, "merge_created", core.Task{User: u.ID, Project: target.ID, ID: i.ID})
	s.Warn("label of AI auto dev", s.devProposed(ctx, core.AuthOf(c)))
	v, err := s.mergeView(c, target, i.IID)
	if err != nil {
		return err
	}
	return c.Created(v)
}

func (s *API) updateMerge(c *C, p *Project, i *Issuable) error {
	ctx, u := c.R.Context(), p.User
	if !p.mayEdit(i) {
		return httpx.Forbidden("")
	}
	m, err := s.mergeByID(ctx, i.ID)
	if err != nil {
		return err
	}
	changes, set := M{}, setter{table: "merge_requests", key: "id", id: i.ID}
	change := func(name string, old, now any) { changes[name] = M{"previous": old, "current": now} }
	title := strings.TrimSpace(c.P.Str("title"))
	if c.P.Has("title") && title == "" {
		return httpx.Invalid(M{"title": []string{"can't be blank"}})
	}
	if title != "" && title != i.Title {
		change("title", i.Title, title)
		set.add("title", title)
		set.add("title_html", nil)
		if d := isDraft(title); d != m.Draft {
			change("draft", m.Draft, d)
			set.add("draft", d)
		}
	}
	if c.P.Has("description") && c.P.Str("description") != core.Deref(i.Description) {
		change("description", i.Description, c.P.Str("description"))
		set.add("description", c.P.Str("description"))
		set.add("description_html", nil)
		set.add("last_edited_at", core.Now())
		set.add("last_edited_by_id", u.ID)
		m.Description = core.Ptr(c.P.Str("description"))
	}
	set.bool(c, "discussion_locked", "discussion_locked")
	set.bool(c, "squash", "squash")
	set.bool(c, "allow_collaboration", "allow_maintainer_to_push")
	if c.P.Has("remove_source_branch") {
		params := m.params()
		params["force_remove_source_branch"] = map[bool]string{true: "1", false: "0"}[c.P.Bool("remove_source_branch", false)]
		b, _ := yaml.Marshal(params)
		set.add("merge_params", "---\n"+string(b))
	}
	mile := i.MilestoneID
	if c.P.Has("milestone_id") {
		if mile, err = s.milestoneParam(ctx, p.Project, c.P.Int64("milestone_id", 0)); err != nil {
			return err
		}
		if core.Deref(mile) != core.Deref(i.MilestoneID) {
			change("milestone_id", i.MilestoneID, mile)
			set.add("milestone_id", mile)
		}
	}
	branch := c.P.Str("target_branch")
	if branch != "" && branch != m.TargetBranch {
		if m.StateID != 1 || s.Repo(p.Project).Ref(ctx, "refs/heads/"+branch) == "" {
			return httpx.Invalid([]string{"Target branch \"" + branch + "\" does not exist"})
		}
		change("target_branch", m.TargetBranch, branch)
		set.add("target_branch", branch)
	}
	set.add("updated_by_id", u.ID)
	set.add("updated_at", core.Now())
	set.add("lock_version", i.LockVersion+1)
	event := 0
	switch v := c.P.Str("state_event"); {
	case v == "close" && i.StateID == 1:
		event = 2
		set.add("state_id", 2)
		set.add("merge_when_pipeline_succeeds", false)
		change("state_id", 1, 2)
	case v == "reopen" && i.StateID == 2:
		event = 5
		set.add("state_id", 1)
		set.add("merge_status", "unchecked")
		change("state_id", 2, 1)
	}
	if err := s.Tx(ctx, func(tx pgx.Tx) error {
		if err := set.run(ctx, tx); err != nil {
			return err
		}
		if err := s.milestoneEvent(ctx, tx, u, p.Project, i, i.MilestoneID, mile); err != nil {
			return err
		}
		if changes["title"] != nil {
			text := "changed title from **" + i.Title + "** to **" + title + "**"
			if changes["draft"] != nil {
				text = map[bool]string{true: "marked this merge request as **draft**", false: "marked this merge request as **ready**"}[isDraft(title)]
			}
			if err := s.systemNote(ctx, tx, u, p.Project, i, "title", text); err != nil {
				return err
			}
		}
		if changes["target_branch"] != nil {
			if err := s.systemNote(ctx, tx, u, p.Project, i, "branch", "changed target branch from `"+m.TargetBranch+"` to `"+branch+"`"); err != nil {
				return err
			}
		}
		if changes["description"] != nil {
			if err := s.systemNote(ctx, tx, u, p.Project, i, "description", "changed the description"); err != nil {
				return err
			}
		}
		people := func(table, name string, action int, ids []int64, ok bool) error {
			if !ok {
				return nil
			}
			added, removed, err := s.setPeople(ctx, tx, u, p.Project, i, table, ids)
			if err != nil {
				return err
			}
			if len(added)+len(removed) > 0 {
				change(name, removed, added)
			}
			return s.todo(ctx, tx, p.Project, i, u.ID, action, nil, added...)
		}
		ids, ok := s.assigneeParam(c)
		if err := people("merge_request_assignees", "assignees", todoAssigned, ids, ok); err != nil {
			return err
		}
		ids, ok = s.reviewerParam(c)
		if err := people("merge_request_reviewers", "reviewers", todoReview, ids, ok); err != nil {
			return err
		}
		if event > 0 {
			if err := s.stateEvent(ctx, tx, u, p.Project, i, event, ""); err != nil {
				return err
			}
			action := core.ActionReopened
			if event == 2 {
				action = core.ActionClosed
				if _, err := tx.Exec(ctx, `INSERT INTO merge_request_metrics (merge_request_id, target_project_id, created_at, updated_at, latest_closed_at, latest_closed_by_id) VALUES ($1, $2, now(), now(), now(), $3::bigint) ON CONFLICT (merge_request_id) DO UPDATE SET latest_closed_at = now(), latest_closed_by_id = $3, updated_at = now()`, i.ID, p.ID, u.ID); err != nil {
					return err
				}
			}
			if err := s.Event(ctx, tx, core.Event{Project: &p.ID, Author: u.ID, Action: action, TargetType: mrKind, TargetID: i.ID}); err != nil {
				return err
			}
		}
		old, err := s.labelsOf(ctx, tx, mrKind, []int64{i.ID})
		if err != nil {
			return err
		}
		changed, err := s.applyLabels(c, tx, u, p, i)
		if err != nil || !changed {
			return err
		}
		now, err := s.labelsOf(ctx, tx, mrKind, []int64{i.ID})
		change("labels", views(old[i.ID], label.hook), views(now[i.ID], label.hook))
		return err
	}); err != nil {
		return err
	}
	if changes["description"] != nil {
		if err := s.setClosing(ctx, p.Project, m); err != nil {
			return err
		}
	}
	if changes["target_branch"] != nil || event == 5 {
		m.TargetBranch = first(branch, m.TargetBranch)
		if _, err := s.refreshDiff(ctx, p.Project, m); err != nil {
			return err
		}
	}
	if len(changes) > 0 {
		s.Later(ctx, "merge_hook", core.Task{User: u.ID, Project: p.ID, ID: i.ID, Action: map[int]string{0: "update", 2: "close", 5: "reopen"}[event], Changes: changes})
	}
	if changes["description"] != nil {
		s.callAI(c, p, i, 0, i.AuthorID, core.Deref(i.Description), c.P.Str("description"))
	}
	v, err := s.mergeView(c, p, i.IID)
	if err != nil {
		return err
	}
	return c.OK(v)
}

// first is the first text which isn't empty.
func first(l ...string) string {
	for _, v := range l {
		if v != "" {
			return v
		}
	}
	return ""
}

func (s *API) acceptMerge(c *C, p *Project, m *mergeRequest) error {
	ctx := c.R.Context()
	if p.User != nil && p.Converting {
		return httpx.Forbidden(string(core.ErrConverting))
	}
	if p.User == nil || !s.canMerge(ctx, p, m) {
		return httpx.Unauthorized()
	}
	if sha := c.P.Str("sha"); sha != "" && sha != core.Deref(m.HeadSHA) {
		return httpx.Conflict("SHA does not match HEAD of source branch: " + core.Deref(m.HeadSHA))
	}
	s.checkMergeable(ctx, p.Project, m)
	status, err := s.detailedStatus(ctx, p.Project, m)
	if err != nil {
		return err
	}
	var o mergeOptions
	o.Message, o.SquashMessage = c.P.Str("merge_commit_message"), c.P.Str("squash_commit_message")
	if c.P.Has("squash") {
		o.Squash = core.Ptr(c.P.Bool("squash", false))
	}
	if c.P.Has("should_remove_source_branch") {
		o.RemoveSource = core.Ptr(c.P.Bool("should_remove_source_branch", false))
	}
	if c.P.Bool("auto_merge", c.P.Bool("merge_when_pipeline_succeeds", false)) && (status == "ci_still_running" || status == "mergeable") {
		pipe, err := s.headPipeline(ctx, m)
		if err != nil {
			return err
		}
		if pipe != nil && slices.Contains([]string{"created", "pending", "running", "preparing", "waiting_for_resource"}, fmt.Sprint(pipe["status"])) {
			params := m.params()
			params["auto_merge_strategy"] = "merge_when_checks_pass"
			if o.Message != "" {
				params["commit_message"] = o.Message
			}
			if o.SquashMessage != "" {
				params["squash_commit_message"] = o.SquashMessage
			}
			if o.RemoveSource != nil {
				params["should_remove_source_branch"] = *o.RemoveSource
			}
			b, _ := yaml.Marshal(params)
			if _, err := s.Pool.Exec(ctx, `UPDATE merge_requests SET merge_when_pipeline_succeeds = true, merge_user_id = $2, merge_params = $3, squash = $4, updated_at = now() WHERE id = $1`, m.ID, p.User.ID, "---\n"+string(b), o.Squash != nil && *o.Squash || o.Squash == nil && m.Squash); err != nil {
				return err
			}
			if err := s.systemNote(ctx, s.Pool, p.User, p.Project, &m.Issuable, "merge", "enabled an automatic merge when all merge checks for "+core.Deref(m.HeadSHA)+" pass"); err != nil {
				return err
			}
			s.tell(ctx, p.Project, p.User.ID, m.ID, "merge_when_pipeline_succeeds", mailEvent{Kind: mrKind})
			v, err := s.mergeView(c, p, m.IID)
			if err != nil {
				return err
			}
			return c.OK(v)
		}
	}
	if status != "mergeable" {
		if status == "conflict" {
			return httpx.Fail(406, "Branch cannot be merged")
		}
		return httpx.Fail(405, "405 Method Not Allowed")
	}
	if err := s.doMerge(ctx, p.Project, p.User, m, o); err != nil {
		return err
	}
	v, err := s.mergeView(c, p, m.IID)
	if err != nil {
		return err
	}
	return c.OK(v)
}

// AutoMerge merges what waited for this pipeline.
func (s *API) AutoMerge(ctx context.Context, p *core.Project, sha string) {
	w := &core.Where{}
	w.Add("m.state_id = 1 AND m.merge_when_pipeline_succeeds AND d.head_commit_sha = ? AND (m.source_project_id = ? OR m.target_project_id = ?)", sha, p.ID, p.ID)
	list, err := s.merges(ctx, w, "")
	s.Warn("auto-merge", err)
	for i := range list {
		m := &list[i]
		target, err := s.ProjectByID(ctx, m.ProjectID)
		if err != nil || target == nil {
			continue
		}
		u, err := s.UserByID(ctx, core.Deref(m.MergeUserID))
		if err != nil || u == nil {
			continue
		}
		level, err := s.ProjectAccess(ctx, u, target)
		s.Warn("auto-merge", err)
		s.checkMergeable(ctx, target, m)
		status, err := s.detailedStatus(ctx, target, m)
		s.Warn("auto-merge", err)
		if status != "mergeable" || !s.canMerge(ctx, &Project{Project: target, Level: level, User: u}, m) {
			continue
		}
		params := m.params()
		o := mergeOptions{}
		o.Message, _ = params["commit_message"].(string)
		o.SquashMessage, _ = params["squash_commit_message"].(string)
		if err := s.doMerge(ctx, target, u, m, o); err != nil {
			s.Warn("auto-merge", err)
			_, _ = s.Pool.Exec(ctx, `UPDATE merge_requests SET merge_error = $2 WHERE id = $1`, m.ID, "the automatic merge failed")
		}
	}
}

const mergeFilters = "state opened|closed|merged|all State\nlabels string[] Labels, None or Any\nmilestone string Title of the milestone\nscope created_by_me|assigned_to_me|reviews_for_me|all Scope\nauthor_id integer Author\nauthor_username string Author\nassignee_id string Assignee id, None or Any\nreviewer_id string Reviewer id, None or Any\nreviewer_username string Reviewer\nsource_branch string Source branch\ntarget_branch string Target branch\ndraft yes|no Drafts\nsearch string Text of the title and the description\niids integer[] Numbers\ncreated_after datetime Created after\ncreated_before datetime Created before\nupdated_after datetime Changed after\nupdated_before datetime Changed before\norder_by created_at|updated_at|title Order\nsort asc|desc Direction"

const mergeFields = "description string Markdown\nlabels string[] Labels, separated by commas (developers, ignored for the others)\nassignee_ids integer[] Assignees\nreviewer_ids integer[] Reviewers\nmilestone_id integer Milestone (0: none)\nsquash boolean Squash the commits\nremove_source_branch boolean Delete the source branch after the merge\nallow_collaboration boolean Members of the target project may push"

// MergeRoutes adds the merge requests.
func (s *API) MergeRoutes() {
	s.Add("GET", "/merge_requests", "Merge requests", "List the merge requests of every project (default: mine)", mergeFilters, "MergeRequest[]", s.signedIn(func(c *C, u *core.User) error {
		if c.P.Str("scope") == "" {
			c.P["scope"] = "created_by_me"
		}
		return s.listMerges(c, &core.Where{})
	}))
	s.Add("GET", "/groups/:id/merge_requests", "Merge requests", "List the merge requests of a group", mergeFilters, "MergeRequest[]", s.group(0, func(c *C, g *Group) error {
		w := &core.Where{}
		w.Add("n.traversal_ids @> ? AND NOT p.archived", []int64{g.ID})
		return s.listMerges(c, w)
	}))
	s.Add("GET", "/projects/:id/merge_requests", "Merge requests", "List the merge requests of a project", mergeFilters, "MergeRequest[]", s.project(ReadMRs, func(c *C, p *Project) error {
		w := &core.Where{}
		w.Add("m.target_project_id = ?", p.ID)
		return s.listMerges(c, w)
	}))
	s.Add("POST", "/projects/:id/merge_requests", "Merge requests", "Create a merge request", "source_branch* string Source branch\ntarget_branch* string Target branch\ntitle* string Title. Draft: at the start makes a draft\ntarget_project_id integer Target project, for a fork\n"+mergeFields, "MergeRequest", s.project(Develop, s.createMerge))
	const one = "/projects/:id/merge_requests/:merge_request_iid"
	s.Add("GET", one, "Merge requests", "A merge request", "include_diverged_commits_count boolean With the number of commits behind\ninclude_rebase_in_progress boolean With the state of the rebase", "MergeRequest", s.anIssuable(mrKind, func(c *C, p *Project, i *Issuable) error {
		v, err := s.mergeView(c, p, i.IID)
		if err != nil {
			return err
		}
		return c.OK(v)
	}))
	s.Add("PUT", one, "Merge requests", "Change a merge request", "title string Title\ntarget_branch string Target branch\n"+mergeFields+"\nadd_labels string[] Labels to add (developers)\nremove_labels string[] Labels to remove (developers)\nstate_event close|reopen Close or reopen\ndiscussion_locked boolean Only the members comment", "MergeRequest", s.anIssuable(mrKind, s.updateMerge))
	s.Add("DELETE", one, "Merge requests", "Delete a merge request", "", "", s.anIssuable(mrKind, func(c *C, p *Project, i *Issuable) error {
		if !p.Can(Own) {
			return httpx.Forbidden("")
		}
		if err := s.Tx(c.R.Context(), func(tx pgx.Tx) error { return deleteIssuable(c.R.Context(), tx, i) }); err != nil {
			return err
		}
		return c.NoContent()
	}))
	s.Add("PUT", one+"/merge", "Merge requests", "Merge", "merge_commit_message string Message of the merge commit\nsquash_commit_message string Message of the squash commit\nsquash boolean Squash the commits\nshould_remove_source_branch boolean Delete the source branch\nauto_merge boolean Merge once the pipeline succeeds\nsha string Refuse if the source branch has moved", "MergeRequest", s.aMerge(s.acceptMerge))
	s.Add("POST", one+"/cancel_merge_when_pipeline_succeeds", "Merge requests", "Cancel the automatic merge", "", "MergeRequest", s.aMerge(func(c *C, p *Project, m *mergeRequest) error {
		if !p.mayEdit(&m.Issuable) {
			return httpx.Forbidden("")
		}
		if _, err := s.Pool.Exec(c.R.Context(), `UPDATE merge_requests SET merge_when_pipeline_succeeds = false, merge_user_id = NULL, updated_at = now() WHERE id = $1`, m.ID); err != nil {
			return err
		}
		v, err := s.mergeView(c, p, m.IID)
		if err != nil {
			return err
		}
		return c.Created(v)
	}))
	s.Add("PUT", one+"/rebase", "Merge requests", "Rebase the source branch on the target branch", "skip_ci boolean Without a pipeline", "object", s.aMerge(func(c *C, p *Project, m *mergeRequest) error {
		ctx := c.R.Context()
		src, err := s.ProjectByID(ctx, core.Deref(m.SourceProjectID))
		if err != nil {
			return err
		}
		if m.StateID != 1 || src == nil {
			return httpx.Fail(405, "405 Method Not Allowed")
		}
		level, err := s.ProjectAccess(ctx, p.User, src)
		if err != nil {
			return err
		}
		repo := s.Repo(p.Project)
		head := core.Deref(m.HeadSHA)
		var sha string
		if onto := repo.Ref(ctx, "refs/heads/"+m.TargetBranch); p.Scion {
			sha, err = s.Changesets.RebaseBranch(ctx, p.Project, p.User, onto, head)
		} else {
			sha, err = repo.Rebase(ctx, onto, head, signature(p.User))
		}
		if errors.Is(err, gitx.ErrConflict) {
			_, _ = s.Pool.Exec(ctx, `UPDATE merge_requests SET merge_error = $2 WHERE id = $1`, m.ID, "Rebase failed: Rebase locally, resolve all conflicts, then push the branch.")
			return httpx.Conflict("Rebase failed: Rebase locally, resolve all conflicts, then push the branch.")
		}
		if err != nil {
			return asHTTP(err)
		}
		change := core.RefChange{Old: head, New: sha, Ref: "refs/heads/" + m.SourceBranch}
		if err := s.CanUpdateRef(ctx, src, p.User, level, change, false, func() bool { return true }); err != nil {
			return httpx.Forbidden(err.Error())
		}
		if src.ID != p.ID {
			if err := s.Repo(src).FetchFrom(ctx, repo, sha); err != nil {
				return err
			}
		}
		if err := s.WriteRef(ctx, src, p.User, change.Ref, head, sha); err != nil {
			return err
		}
		return c.JSON(202, M{"rebase_in_progress": false})
	}))
	s.Add("GET", one+"/commits", "Merge requests", "The commits", "", "Commit[]", s.aMerge(func(c *C, p *Project, m *mergeRequest) error {
		if m.HeadSHA == nil {
			return httpx.Slice(c, []M{})
		}
		list, err := s.Repo(p.Project).Log(c.R.Context(), core.Deref(m.StartSHA)+".."+*m.HeadSHA, gitx.LogOptions{Limit: 1000})
		if err != nil {
			return err
		}
		return httpx.Slice(c, s.commitViews(c.R.Context(), p.Project, list, false))
	}))
	diffs := func(c *C, p *Project, m *mergeRequest) ([]gitx.FileDiff, error) {
		if m.HeadSHA == nil {
			return []gitx.FileDiff{}, nil
		}
		return s.Repo(p.Project).Diff(c.R.Context(), core.Deref(m.BaseSHA), *m.HeadSHA)
	}
	s.Add("GET", one+"/diffs", "Merge requests", "The changed files", "", "Diff[]", s.aMerge(func(c *C, p *Project, m *mergeRequest) error {
		list, err := diffs(c, p, m)
		if err != nil {
			return err
		}
		return httpx.Slice(c, list)
	}))
	s.Add("GET", one+"/changes", "Merge requests", "The merge request with its changed files", "", "MergeRequest", s.aMerge(func(c *C, p *Project, m *mergeRequest) error {
		list, err := diffs(c, p, m)
		if err != nil {
			return err
		}
		v, err := s.mergeView(c, p, m.IID)
		if err != nil {
			return err
		}
		v["changes"], v["overflow"] = list, false
		return c.OK(v)
	}))
	s.Add("GET", one+"/raw_diffs", "Merge requests", "The changes, as a patch", "", "string", s.aMerge(func(c *C, p *Project, m *mergeRequest) error {
		c.W.Header().Set("Content-Type", "text/plain; charset=utf-8")
		cmd := s.Repo(p.Project).Command(c.R.Context(), nil, "diff", "--full-index", core.Deref(m.BaseSHA), core.Deref(m.HeadSHA))
		return gitx.Stream(c.R.Context(), cmd, c.W)
	}))
	s.Add("GET", one+"/versions", "Merge requests", "The versions, one for each push", "", "object[]", s.aMerge(func(c *C, p *Project, m *mergeRequest) error {
		list, err := core.Rows[mergeDiff](c.R.Context(), s.Pool, diffSelect+`WHERE merge_request_id = $1 AND diff_type = 1 ORDER BY id DESC`, m.ID)
		if err != nil {
			return err
		}
		return httpx.Slice(c, views(list, func(d mergeDiff) M { return versionView(m, d) }))
	}))
	s.Add("GET", one+"/versions/:version_id", "Merge requests", "A version, with its commits and its changes", "", "object", s.aMerge(func(c *C, p *Project, m *mergeRequest) error {
		id, err := c.ID("version_id")
		if err != nil {
			return err
		}
		d, err := core.Row[mergeDiff](c.R.Context(), s.Pool, diffSelect+`WHERE merge_request_id = $1 AND id = $2`, m.ID, id)
		if err != nil {
			return err
		}
		if d == nil {
			return httpx.NotFound("")
		}
		repo := s.Repo(p.Project)
		commits, err := repo.Log(c.R.Context(), d.Start+".."+d.Head, gitx.LogOptions{Limit: 1000})
		if err != nil {
			return err
		}
		files, err := repo.Diff(c.R.Context(), d.Base, d.Head)
		if err != nil {
			return err
		}
		v := versionView(m, *d)
		v["commits"], v["diffs"] = s.commitViews(c.R.Context(), p.Project, commits, false), files
		return c.OK(v)
	}))
	s.Add("GET", one+"/closes_issues", "Merge requests", "The issues closed by the merge", "", "Issue[]", s.aMerge(func(c *C, p *Project, m *mergeRequest) error {
		w := &core.Where{}
		w.Add("i.id IN (SELECT issue_id FROM merge_requests_closing_issues WHERE merge_request_id = ?)", m.ID)
		return s.listIssues(c, w)
	}))
	s.Add("GET", one+"/reviewers", "Merge requests", "The reviewers", "", "object[]", s.aMerge(func(c *C, p *Project, m *mergeRequest) error {
		type row struct {
			UserID    int64
			State     int16
			CreatedAt *time.Time
		}
		rows, err := core.Rows[row](c.R.Context(), s.Pool, `SELECT user_id, state, created_at FROM merge_request_reviewers WHERE merge_request_id = $1 ORDER BY id`, m.ID)
		if err != nil {
			return err
		}
		users, err := s.UsersByID(c.R.Context(), views(rows, func(r row) int64 { return r.UserID }))
		if err != nil {
			return err
		}
		return httpx.Slice(c, views(rows, func(r row) M {
			return M{"user": s.person(users, &r.UserID), "state": map[int16]string{0: "unreviewed", 1: "reviewed", 2: "requested_changes", 3: "approved", 4: "unapproved", 5: "review_started"}[r.State], "created_at": httpx.Time(r.CreatedAt)}
		}))
	}))
	approvals := func(c *C, p *Project, m *mergeRequest, status int) error {
		type row struct {
			UserID    int64
			CreatedAt *time.Time
		}
		rows, err := core.Rows[row](c.R.Context(), s.Pool, `SELECT user_id, created_at FROM approvals WHERE merge_request_id = $1 ORDER BY id`, m.ID)
		if err != nil {
			return err
		}
		users, err := s.UsersByID(c.R.Context(), views(rows, func(r row) int64 { return r.UserID }))
		if err != nil {
			return err
		}
		mine := false
		by := views(rows, func(r row) M {
			mine = mine || p.User != nil && p.User.ID == r.UserID
			return M{"user": s.person(users, &r.UserID), "approved_at": httpx.Time(r.CreatedAt)}
		})
		return c.JSON(status, M{"id": m.ID, "iid": m.IID, "project_id": m.ProjectID, "title": m.Title, "state": m.State(), "merge_status": m.MergeStatus, "approved": len(rows) > 0, "approvals_required": 0, "approvals_left": 0, "approved_by": by, "user_has_approved": mine, "user_can_approve": !mine && p.Can(Develop)})
	}
	s.Add("GET", one+"/approvals", "Merge requests", "Who approved", "", "object", s.aMerge(func(c *C, p *Project, m *mergeRequest) error { return approvals(c, p, m, 200) }))
	approve := func(on bool) httpx.Handler {
		return s.aMerge(func(c *C, p *Project, m *mergeRequest) error {
			if !p.Can(Develop) || m.StateID != 1 {
				return httpx.Unauthorized()
			}
			if sha := c.P.Str("sha"); sha != "" && sha != core.Deref(m.HeadSHA) {
				return httpx.Conflict("SHA does not match HEAD of source branch: " + core.Deref(m.HeadSHA))
			}
			ctx := c.R.Context()
			sql, state, text, action := `INSERT INTO approvals (merge_request_id, user_id, project_id, created_at, updated_at) VALUES ($1, $2, $3, now(), now()) ON CONFLICT DO NOTHING`, 3, "approved this merge request", "approved"
			args := []any{m.ID, p.User.ID, p.ID}
			if !on {
				sql, state, text, action, args = `DELETE FROM approvals WHERE merge_request_id = $1 AND user_id = $2`, 4, "unapproved this merge request", "unapproved", args[:2]
			}
			tag, err := s.Pool.Exec(ctx, sql, args...)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				return httpx.Unauthorized()
			}
			// updated_at: since GitLab 19.2
			touch := ""
			if ok, err := db.HasColumn(ctx, s.Pool, "merge_request_reviewers", "updated_at"); err != nil {
				return err
			} else if ok {
				touch = ", updated_at = now()"
			}
			if _, err := s.Pool.Exec(ctx, `UPDATE merge_request_reviewers SET state = $3`+touch+` WHERE merge_request_id = $1 AND user_id = $2`, m.ID, p.User.ID, state); err != nil {
				return err
			}
			if err := s.systemNote(ctx, s.Pool, p.User, p.Project, &m.Issuable, action, text); err != nil {
				return err
			}
			if on {
				if err := s.Event(ctx, s.Pool, core.Event{Project: &p.ID, Author: p.User.ID, Action: core.ActionApproved, TargetType: mrKind, TargetID: m.ID}); err != nil {
					return err
				}
			}
			s.Later(ctx, "merge_hook", core.Task{User: p.User.ID, Project: p.ID, ID: m.ID, Action: action})
			return approvals(c, p, m, 201)
		})
	}
	s.Add("POST", one+"/approve", "Merge requests", "Approve", "sha string Refuse if the source branch has moved", "object", approve(true))
	s.Add("POST", one+"/unapprove", "Merge requests", "Remove my approval", "", "object", approve(false))
	s.issuableRoutes(mrKind, s.mergeView)
}

func versionView(m *mergeRequest, d mergeDiff) M {
	return M{"id": d.ID, "head_commit_sha": d.Head, "base_commit_sha": d.Base, "start_commit_sha": d.Start, "created_at": httpx.Time(d.CreatedAt), "merge_request_id": m.ID, "state": d.State, "real_size": strconv.Itoa(d.FilesCount), "patch_id_sha": nil}
}
