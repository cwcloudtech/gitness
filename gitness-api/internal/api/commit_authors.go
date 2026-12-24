package api

import (
	"context"
	"log/slog"
	"regexp"
	"strconv"
	"strings"

	"gitness-api/internal/core"
	"gitness-api/internal/gitx"
)

// noReply is the private address of an account in its commits: 12-alice@users.noreply.example.com.
var noReply = regexp.MustCompile(`^(\d+)-(.+)@users\.noreply\.`)

// commitViews shows commits with the accounts of their authors.
func (s *API) commitViews(ctx context.Context, p *core.Project, list []gitx.Commit, stats bool) []M {
	out := views(list, func(x gitx.Commit) M { return s.commitView(p, x, stats) })
	s.addAuthors(ctx, out)
	if p.Scion {
		s.addChangesets(ctx, p, out)
	}
	return out
}

// addAuthors gives each commit the account of its author, whichever confirmed address they used: null without any.
func (s *API) addAuthors(ctx context.Context, commits []M) {
	mails, ids := []string{}, []int64{}
	seen := map[string]bool{}
	for _, m := range commits {
		m["author"] = nil
		mail := strings.ToLower(strings.TrimSpace(m["author_email"].(string)))
		if mail == "" || seen[mail] {
			continue
		}
		seen[mail] = true
		mails = append(mails, mail)
		if x := noReply.FindStringSubmatch(mail); x != nil {
			if id, err := strconv.ParseInt(x[1], 10, 64); err == nil {
				ids = append(ids, id)
			}
		}
	}
	if len(mails) == 0 {
		return
	}
	type owner struct {
		Email    string
		ID       int64
		Username string
	}
	// GitLab keeps the addresses in lower case: their indexes are used.
	owners, err := core.Rows[owner](ctx, s.Pool, `SELECT u.email, u.id, u.username FROM users u WHERE u.email = ANY($1) AND u.confirmed_at IS NOT NULL
		UNION ALL SELECT e.email, u.id, u.username FROM emails e JOIN users u ON u.id = e.user_id WHERE e.email = ANY($1) AND e.confirmed_at IS NOT NULL
		UNION ALL SELECT '', u.id, u.username FROM users u WHERE u.id = ANY($2)`, mails, ids)
	if err != nil { // the commits are shown without their accounts
		slog.Error("the authors of the commits aren't read", "error", err)
		return
	}
	of, private, accounts := map[string]int64{}, map[string]int64{}, []int64{}
	for _, o := range owners {
		accounts = append(accounts, o.ID)
		if o.Email == "" {
			private[strconv.FormatInt(o.ID, 10)+"-"+strings.ToLower(o.Username)] = o.ID
		} else {
			of[strings.ToLower(o.Email)] = o.ID
		}
	}
	users, err := s.UsersByID(ctx, accounts)
	if err != nil {
		slog.Error("the authors of the commits aren't read", "error", err)
		return
	}
	for _, m := range commits {
		mail := strings.ToLower(strings.TrimSpace(m["author_email"].(string)))
		id, ok := of[mail]
		if x := noReply.FindStringSubmatch(mail); !ok && x != nil {
			id, ok = private[x[1]+"-"+x[2]]
		}
		if ok && users[id] != nil {
			m["author"] = s.UserView(users[id])
		}
	}
}
