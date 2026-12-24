package api

import (
	"cmp"
	"maps"
	"slices"
	"strconv"

	"gitness-api/internal/gitx"
	"gitness-api/internal/httpx"
)

// The contributors shown one by one. The others only count in the total, as in GitLab.
const maxContributors = 100

type dayCount struct {
	Day     string
	Commits int
}

func dayCounts(days map[string]int) []dayCount {
	out := make([]dayCount, 0, len(days))
	for _, d := range slices.Sorted(maps.Keys(days)) {
		out = append(out, dayCount{d, days[d]})
	}
	return out
}

// mergeContributors puts the addresses of the same account together. accounts has the
// identifier of the account of each one, 0 without any.
func mergeContributors(list []*gitx.Contributor, accounts []int64) (people []*gitx.Contributor, first []int) {
	of := map[int64]*gitx.Contributor{}
	for i, c := range list {
		if p := of[accounts[i]]; p != nil && accounts[i] != 0 {
			p.Commits += c.Commits
			for d, n := range c.Days {
				p.Days[d] += n
			}
			continue
		}
		of[accounts[i]] = c
		people, first = append(people, c), append(first, i)
	}
	return people, first
}

// GraphRoutes registers what the contributors page and the graph of the repository draw.
func (s *API) GraphRoutes() {
	view := func(days []dayCount) []M {
		return views(days, func(d dayCount) M { return M{"date": d.Day, "commits": d.Commits} })
	}
	s.Add("GET", "/v1/projects/:id/contributors", "Repository", "The commits of each contributor by day, without the merges, the biggest contributor first", "ref string Branch, tag or commit, the default branch without it", "ContributorGraph", s.project(ReadCode, func(c *C, p *Project) error {
		ctx, repo, ref := c.R.Context(), s.Repo(p.Project), s.ref(c, p, "ref")
		if repo.IsEmpty(ctx) {
			return c.OK(M{"ref": ref, "commits": 0, "days": []M{}, "contributors_count": 0, "contributors": []M{}})
		}
		sha, err := repo.Resolve(ctx, ref)
		if err != nil {
			return httpx.NotFound("Ref")
		}
		list, err := repo.Contributors(ctx, sha)
		if err != nil {
			return err
		}
		authors := views(list, func(x *gitx.Contributor) M { return M{"author_email": x.Email} })
		s.addAuthors(ctx, authors)
		accounts := make([]int64, len(list))
		for i, a := range authors {
			if u, ok := a["author"].(M); ok {
				accounts[i], _ = u["id"].(int64)
			}
		}
		type person struct {
			*gitx.Contributor
			account any
		}
		merged, first := mergeContributors(list, accounts)
		people, days, total := make([]person, len(merged)), map[string]int{}, 0
		for i, x := range merged {
			people[i] = person{x, authors[first[i]]["author"]}
			total += x.Commits
			for d, n := range x.Days {
				days[d] += n
			}
		}
		slices.SortStableFunc(people, func(a, b person) int { return cmp.Compare(b.Commits, a.Commits) })
		count := len(people)
		return c.OK(M{"ref": ref, "commits": total, "days": view(dayCounts(days)), "contributors_count": count,
			"contributors": views(people[:min(count, maxContributors)], func(x person) M {
				return M{"name": x.Name, "email": x.Email, "author": x.account, "commits": x.Commits, "days": view(dayCounts(x.Days))}
			})})
	}))
	s.Add("GET", "/v1/projects/:id/network", "Repository", "The commits of all the branches and tags, the latest first, with their parents and their references: enough to draw the graph of the repository", "ref string Only the history of this branch, tag or commit", "NetworkCommit[]", s.project(ReadCode, func(c *C, p *Project) error {
		ctx, repo, page := c.R.Context(), s.Repo(p.Project), c.Page()
		o, rev := gitx.LogOptions{Heads: true, DateOrder: true, Skip: page.Offset(), Limit: page.PerPage + 1}, ""
		if ref := c.P.Str("ref"); ref != "" {
			sha, err := repo.Resolve(ctx, ref)
			if err != nil {
				return httpx.NotFound("Ref")
			}
			o.Heads, rev = false, sha
		}
		list, err := repo.Log(ctx, rev, o)
		if err != nil {
			return err
		}
		names, err := repo.RefNames(ctx)
		if err != nil {
			return err
		}
		next := ""
		if len(list) > page.PerPage {
			list, next = list[:page.PerPage], strconv.Itoa(page.Page+1)
		}
		h := c.W.Header()
		h.Set("X-Page", strconv.Itoa(page.Page))
		h.Set("X-Per-Page", strconv.Itoa(page.PerPage))
		h.Set("X-Next-Page", next)
		commits := s.commitViews(ctx, p.Project, list, false)
		for i, m := range commits {
			m["refs"] = append([]gitx.RefName{}, names[list[i].ID]...)
		}
		return c.OK(commits)
	}))
}
