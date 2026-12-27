package api

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/assistant"
	"gitness-api/internal/core"
	"gitness-api/internal/crypt"
	"gitness-api/internal/httpx"
)

// "AI auto dev": the open issues with the label "todo" go to the code harness of the owner who switched it on. The label
// becomes "doing" with the merge request.

const (
	devKind    = "ai_dev"
	devWorkers = 10
	devEvery   = 10 * time.Second
	devBatch   = 1000
	doingLabel = "doing"
)

var todoLabels = []string{"todo", "Todo", "TODO"}

// dueIssues hands over the issues whose label wasn't seen yet. It looks at the labels rather than at the changes: there
// are many ways to put one, and the issues which had it before count too.
func (s *assistantAPI) dueIssues(ctx context.Context) error {
	type due struct {
		LinkID, IssueID, IID, ProjectID int64
		UserID, By                      *int64
		Known                           bool
	}
	// A label without any event comes from an import.
	list, err := core.Rows[due](ctx, s.Pool, `SELECT k.id link_id, i.id issue_id, i.iid::bigint iid, i.project_id, d.user_id, e.user_id "by", e.id IS NOT NULL known
		FROM labels l JOIN label_links k ON k.label_id = l.id AND k.target_type = 'Issue'
		JOIN issues i ON i.id = k.target_id AND i.state_id = 1
		JOIN projects p ON p.id = i.project_id AND NOT p.archived
		JOIN namespaces n ON n.id = p.namespace_id
		JOIN LATERAL (SELECT x.user_id, x.enabled FROM gitness_ai_devs x WHERE x.project_id = p.id OR x.group_id = ANY(n.traversal_ids)
			ORDER BY x.project_id NULLS LAST, array_position(n.traversal_ids::bigint[], x.group_id) DESC LIMIT 1) d ON d.enabled
		LEFT JOIN LATERAL (SELECT v.id, v.user_id FROM resource_label_events v WHERE v.issue_id = i.id AND v.label_id = l.id AND v.action = 1 ORDER BY v.id DESC LIMIT 1) e ON true
		WHERE EXISTS (SELECT 1 FROM gitness_ai_devs WHERE enabled) AND l.title = ANY($1::varchar[]) AND NOT EXISTS (SELECT 1 FROM gitness_ai_dev_links o WHERE o.link_id = k.id)
		ORDER BY k.id LIMIT $2`, todoLabels, devBatch)
	if err != nil {
		return err
	}
	ready := map[int64]*core.Project{} // nil: nobody can do the work now, its issues wait
	for _, x := range list {
		p, seen := ready[x.ProjectID]
		if !seen {
			if p, err = s.ProjectByID(ctx, x.ProjectID); err != nil {
				return err
			}
			if p != nil {
				_, _, problem, err := s.fixerUser(ctx, x.UserID, func(u *core.User) (int, error) { return s.ProjectAccess(ctx, u, p) })
				if err != nil {
					return err
				}
				if problem != "" {
					p = nil
				}
			}
			ready[x.ProjectID] = p
		}
		if p == nil {
			continue
		}
		// Only a developer calls an agent: the label may be older than this rule, or its author not a developer any more.
		trusted := !x.Known
		if x.By != nil {
			if trusted, err = s.mayLabel(ctx, p, *x.By); err != nil {
				return err
			}
		}
		if err := s.Tx(ctx, func(tx pgx.Tx) error {
			tag, err := tx.Exec(ctx, `INSERT INTO gitness_ai_dev_links (link_id, issue_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, x.LinkID, x.IssueID)
			if err != nil || tag.RowsAffected() == 0 || !trusted {
				return err
			}
			return s.Enqueue(ctx, tx, devKind, core.Task{User: *x.UserID, Project: p.ID, ID: x.IID, Text: fmt.Sprint(x.LinkID)}, core.Options{Attempts: 2})
		}); err != nil {
			return err
		}
	}
	return nil
}

func (s *API) mayLabel(ctx context.Context, p *core.Project, id int64) (bool, error) {
	u, err := s.UserByID(ctx, id)
	if err != nil || u == nil || !u.Active() {
		return false, err
	}
	level, err := s.ProjectAccess(ctx, u, p)
	return level >= core.Developer, err
}

func (s *assistantAPI) devJob(ctx context.Context, t core.Task, p *core.Project, _ *core.User) error {
	i, err := s.issuable(ctx, s.Pool, issueKind, p.ID, t.ID)
	if err != nil {
		return err
	}
	still, err := core.Col[int64](ctx, s.Pool, `SELECT id FROM label_links WHERE id::text = $1`, t.Text)
	if err != nil {
		return err
	}
	if i == nil || i.StateID != 1 || len(still) == 0 {
		return nil
	}
	const again = " To begin again, remove the label `todo` and put it back."
	bot, err := s.aiBot(ctx)
	if err != nil {
		return err
	}
	say := func(text string) error {
		_, err := s.createNote(ctx, p, bot, i, newNote{Text: text})
		return err
	}
	if try, _ := core.Try(ctx); try > 1 { // it may have pushed something: only a person knows whether to begin again
		return say("gitness stopped during this work, and lost its answer. Look at what is already there first." + again)
	}
	on, err := s.fixerOf(ctx, autoDev, p.ID, p.TraversalIDs)
	if err != nil {
		return err
	}
	var u *core.User
	var harness int64
	ready := on != nil && on.Enabled
	if ready {
		var problem string
		if u, harness, problem, err = s.fixerUser(ctx, on.UserID, func(u *core.User) (int, error) { return s.ProjectAccess(ctx, u, p) }); err != nil {
			return err
		}
		ready = problem == ""
	}
	if !ready { // changed since: the issue waits for the next owner
		_, err := s.Pool.Exec(ctx, `DELETE FROM gitness_ai_dev_links WHERE link_id = $1`, still[0])
		return err
	}
	if _, err := s.Pool.Exec(ctx, `INSERT INTO award_emoji (name, user_id, awardable_type, awardable_id, created_at, updated_at, namespace_id)
		SELECT 'eyes', $1::bigint, 'Issue', $2::bigint, now(), now(), $3::bigint WHERE NOT EXISTS (SELECT 1 FROM award_emoji WHERE name = 'eyes' AND user_id = $1 AND awardable_type = 'Issue' AND awardable_id = $2)`, bot.ID, i.ID, p.ProjectNamespaceID); err != nil {
		slog.Warn("no reaction to the issue of AI auto dev", "error", err)
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, "/ai-dev", nil)
	if err != nil {
		return core.Final{Err: err}
	}
	c := &C{R: r, P: httpx.Params{}, CID: strings.ToLower(crypt.RandomToken("", 16)), Auth: &core.Auth{User: u}}
	text, err := s.devAnswer(c, p, u, i, harness)
	if err != nil {
		text = s.ticketFailure(c, err) + "." + again
	}
	return say(text)
}

func (s *assistantAPI) devAnswer(c *C, p *core.Project, u *core.User, i *Issuable, harness int64) (string, error) {
	raw, err := s.ticketData(c.R.Context(), i, math.MaxInt64, false)
	if err != nil {
		return "", err
	}
	about := fmt.Sprintf("%s\n\n## The issue\n\nIt's #%d. Write `Closes #%d` in the description of the merge request when it does all what the issue asks for, and write your tests twice: in a comment of the merge request, and in your answer.",
		strings.TrimSpace(assistant.DevSkill), i.IID, i.IID) + doneRule(i, &note{})
	if i.Confidential {
		about += "\n\nThe issue is **confidential**, and the merge request may not be: write nothing in the branch, the commits and the merge request which tells its content, and say it in your answer when you can't avoid it."
	}
	about += "\n\nAs JSON, with its comments:\n\n" + raw
	m, err := s.reply(c, u, chatInput{
		Message: shorten(strings.TrimSpace(i.Title+"\n\n"+core.Deref(i.Description)), maxTicketText), Lng: core.Deref(u.PreferredLanguage), Code: true, ConnectionID: harness,
		Page: fmt.Sprintf("/%s/-/issues/%d", p.FullPath, i.IID), ticket: &ticket{issue: &i.ID, text: about, about: fmt.Sprintf("%s#%d (AI auto dev)", p.FullPath, i.IID)},
	}, p.FullPath, "")
	if err != nil {
		return "", err
	}
	text, _ := m["message"].(string)
	name, _ := m["connection"].(string)
	return signed(text, name), nil
}

// devProposed changes the label of an issue when the code harness which works on it opens a merge request, whether it was
// called by the label or by the answer to its questions.
func (s *API) devProposed(ctx context.Context, x *core.Auth) error {
	if x.Token == nil || !strings.HasPrefix(x.Token.Name, core.CodeTokenPrefix) {
		return nil
	}
	type at struct{ IID, ProjectID int64 }
	of, err := core.Row[at](ctx, s.Pool, `SELECT i.iid::bigint iid, i.project_id FROM gitness_ai_issue_tokens t JOIN issues i ON i.id = t.issue_id WHERE t.token_id = $1 AND i.project_id IS NOT NULL`, x.Token.ID)
	if err != nil || of == nil {
		return err
	}
	p, err := s.ProjectByID(ctx, of.ProjectID)
	if err != nil || p == nil {
		return err
	}
	if on, err := s.fixerOf(ctx, autoDev, p.ID, p.TraversalIDs); err != nil || on == nil || !on.Enabled {
		return err
	}
	i, err := s.issuable(ctx, s.Pool, issueKind, p.ID, of.IID)
	if err != nil || i == nil {
		return err
	}
	var old, now []label
	err = s.Tx(ctx, func(tx pgx.Tx) error {
		have, err := s.labelsOf(ctx, tx, issueKind, []int64{i.ID})
		if err != nil {
			return err
		}
		old = have[i.ID]
		names := slices.DeleteFunc(titles(old), func(n string) bool { return slices.Contains(todoLabels, n) })
		if len(names) == len(old) {
			return nil
		}
		all, err := s.availableLabels(ctx, tx, p)
		if err != nil {
			return err
		}
		doing := doingLabel
		if k := slices.IndexFunc(all, func(l label) bool { return strings.EqualFold(l.Title, doing) }); k >= 0 {
			doing = all[k].Title
		}
		if _, err := s.setLabels(ctx, tx, x.User, p, i, append(names, doing)); err != nil {
			return err
		}
		have, err = s.labelsOf(ctx, tx, issueKind, []int64{i.ID})
		now = have[i.ID]
		return err
	})
	if err == nil && now != nil {
		s.Later(ctx, "issue_hook", core.Task{User: x.User.ID, Project: p.ID, ID: i.ID, Action: "update", Changes: M{"labels": M{"previous": views(old, label.hook), "current": views(now, label.hook)}}})
	}
	return err
}
