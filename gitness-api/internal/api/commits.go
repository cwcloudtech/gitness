package api

import (
	"context"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"gitness-api/internal/core"
	"gitness-api/internal/gitx"
)

const (
	commitSearchProjects = 60 // the most recently active ones
	commitSearchParallel = 6
	commitSearchTime     = 20 * time.Second
)

// The letters which someone may write with or without their accent, in both cases: git only knows bytes.
var accents = map[rune]string{'a': "àáâãäåÀÁÂÃÄÅ", 'c': "çÇ", 'e': "èéêëÈÉÊË", 'i': "ìíîïÌÍÎÏ", 'n': "ñÑ", 'o': "òóôõöøÒÓÔÕÖØ", 'u': "ùúûüÙÚÛÜ", 'y': "ýÿÝŸ"}

var unaccent = func() *strings.Replacer {
	var pairs []string
	for plain, list := range accents {
		for _, r := range list {
			pairs = append(pairs, string(r), string(plain))
		}
	}
	return strings.NewReplacer(pairs...)
}()

func folded(s string) string { return strings.ToLower(unaccent.Replace(s)) }

// authorPattern finds a name whatever its case and its accents, as an extended regular expression of git.
func authorPattern(name string) string {
	var b strings.Builder
	for _, r := range folded(strings.Join(strings.Fields(name), " ")) {
		b.WriteString("(" + regexp.QuoteMeta(string(r)))
		for _, a := range accents[r] {
			b.WriteString("|" + string(a))
		}
		b.WriteString(")")
	}
	return b.String()
}

type foundCommit struct {
	gitx.Commit
	project *Project
}

// searchCommits lists the latest commits of someone, in every project that the caller may read.
func (s *API) searchCommits(c *C) error {
	author, err := need(c, "author")
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(c.R.Context(), commitSearchTime)
	defer cancel()
	limit := c.Page().PerPage
	// The accounts with this name: their addresses find what they signed with another name.
	type account struct {
		ID                          int64
		Name, Username, Email, More string
	}
	from, to := "", ""
	for p, list := range accents {
		from, to = from+list, to+strings.Repeat(string(p), len([]rune(list)))
	}
	people, err := core.Rows[account](ctx, s.Pool, `SELECT u.id, u.name, u.username, u.email, coalesce((SELECT string_agg(e.email, ' ') FROM emails e WHERE e.user_id = u.id AND e.confirmed_at IS NOT NULL), '') more
		FROM users u WHERE u.user_type = 0 AND (lower(u.username) = lower($1) OR lower(translate(u.name, $3, $4)) LIKE $2) ORDER BY u.id LIMIT 20`, strings.TrimPrefix(author, "@"), core.Like(folded(author)), from, to)
	if err != nil {
		return err
	}
	patterns, ids, users := []string{authorPattern(strings.TrimPrefix(author, "@"))}, []int64{}, []M{}
	for _, p := range people {
		ids, users = append(ids, p.ID), append(users, M{"id": p.ID, "username": p.Username, "name": p.Name})
		for _, mail := range append(strings.Fields(p.More), p.Email) {
			if mail != "" {
				patterns = append(patterns, "<"+regexp.QuoteMeta(mail)+">")
			}
		}
	}
	w := &core.Where{}
	core.VisibleProjects(w, core.AuthOf(c).User)
	w.Args = append(w.Args, ids)
	pushed := "(SELECT max(e.id) FROM events e WHERE e.project_id = p.id AND e.action = 5 AND e.author_id = ANY($" + strconv.Itoa(len(w.Args)) + "))"
	list, err := core.Rows[struct{ ID int64 }](ctx, s.Pool, `SELECT p.id FROM projects p JOIN namespaces n ON n.id = p.namespace_id WHERE `+w.SQL()+` ORDER BY `+pushed+` DESC NULLS LAST, p.last_activity_at DESC NULLS LAST, p.id DESC LIMIT `+strconv.Itoa(commitSearchProjects+1), w.Args...)
	if err != nil {
		return err
	}
	more := len(list) > commitSearchProjects
	list = list[:min(len(list), commitSearchProjects)]
	var projects []*Project
	for _, x := range list {
		if p, err := s.load(c, strconv.Itoa(int(x.ID))); err == nil && p.Can(ReadCode) {
			projects = append(projects, p)
		}
	}
	o := gitx.LogOptions{Authors: patterns, Since: c.P.Str("since"), Until: c.P.Str("until"), Limit: limit, All: true, Stats: c.P.Bool("with_stats", false)}
	var (
		mu    sync.Mutex
		wg    sync.WaitGroup
		found []foundCommit
		slots = make(chan struct{}, commitSearchParallel)
		read  int
	)
	for _, p := range projects {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			repo := s.Repo(p.Project)
			if ctx.Err() != nil {
				return
			}
			commits, err := repo.Log(ctx, "", o)
			mu.Lock()
			defer mu.Unlock()
			if err == nil || repo.IsEmpty(ctx) {
				read++
			}
			for _, x := range commits {
				found = append(found, foundCommit{x, p})
			}
		})
	}
	wg.Wait()
	// The same commit is in a project and in its forks: the one of the oldest project stays.
	slices.SortStableFunc(found, func(a, b foundCommit) int {
		if n := b.CommittedDate.Compare(a.CommittedDate); n != 0 {
			return n
		}
		if n := strings.Compare(a.ID, b.ID); n != 0 {
			return n
		}
		return int(a.project.ID - b.project.ID)
	})
	found = slices.CompactFunc(found, func(a, b foundCommit) bool { return a.ID == b.ID })
	found = found[:min(len(found), limit)]
	views := views(found, func(x foundCommit) M {
		m := s.commitView(x.project.Project, x.Commit, o.Stats)
		m["project"] = M{"id": x.project.ID, "path_with_namespace": x.project.FullPath}
		return m
	})
	s.addAuthors(ctx, views)
	return c.OK(M{"commits": views, "users": users, "projects_searched": read, "complete": !more && read == len(projects)})
}

// CommitSearchRoutes adds the search of the commits of someone.
func (s *API) CommitSearchRoutes() {
	s.Add("GET", "/v1/commits", "Repository", "The latest commits of someone, in all the projects I can read", "author* string Name, username or e-mail, whatever the case and the accents\nsince datetime After this date\nuntil datetime Before this date\nwith_stats boolean Added and removed lines\nper_page integer Number of commits (20 by default, 100 at most)", "object", s.signedIn(func(c *C, _ *core.User) error { return s.searchCommits(c) }))
}
