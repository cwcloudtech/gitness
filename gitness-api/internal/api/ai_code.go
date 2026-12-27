package api

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"gitness-api/internal/assistant"
	"gitness-api/internal/core"
	"gitness-api/internal/httpx"
	"gitness-api/internal/scionserver"
	"gitness-api/internal/skills"
)

// The code assistant hands the work to a coding agent, such as the one of an external adapter of
// CWCloud: it tells it the project, its skills and a token which ends with the answer.

const (
	pingEvery      = 15 * time.Second
	maxSkillsText  = 128 << 10
	remoteSkillTTL = 10 * time.Minute
	remoteErrorTTL = time.Minute
)

// refusal is an answer whose whole body is for the client, even for a 5xx.
type refusal struct {
	status int
	body   M
}

func (e refusal) Error() string { return fmt.Sprintf("%d %v", e.status, e.body["message"]) }

func answered(c *C, err error) error {
	var r refusal
	if errors.As(err, &r) {
		return c.JSON(r.status, r.body)
	}
	return err
}

// stream answers with server-sent events. A comment goes out while the work lasts, so that no proxy
// closes the connection.
func (s *assistantAPI) stream(c *C, work func() (M, error)) error {
	h := c.W.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	c.W.WriteHeader(http.StatusOK)
	flush := http.NewResponseController(c.W)
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		for tick := time.NewTicker(pingEvery); ; {
			_, _ = c.W.Write([]byte(": working\n\n"))
			_ = flush.Flush()
			select {
			case <-stop:
				tick.Stop()
				return
			case <-tick.C:
			}
		}
	}()
	out, err := func() (M, error) {
		defer func() { close(stop); <-stopped }() // even after a panic: nothing else writes then
		return work()
	}()
	if err != nil {
		out = s.eventOf(c, err)
	} else {
		out["type"] = "answer"
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return nil // the status is already sent
	}
	_, _ = fmt.Fprintf(c.W, "data: %s\n\n", raw)
	_ = flush.Flush()
	return nil
}

// eventOf is an error as an event, with the body which its status would have had.
func (s *assistantAPI) eventOf(c *C, err error) M {
	var r refusal
	var e *httpx.Error
	switch {
	case errors.As(err, &r):
	case errors.As(err, &e) && e.Status < 500:
		r.status = e.Status
		r.body, _ = e.Body.(M)
	default:
		r = refusal{500, M{"message": "500 Internal Server Error"}}
		if c.R.Context().Err() == nil {
			s.serverError(c, 500, err)
		}
	}
	return merge(merge(M{"cid": c.CID}, r.body), M{"type": "error", "status": r.status})
}

// codeContext tells a code harness what it works on: m is the merge request of the page, if any. The
// token is only known later.
func (s *assistantAPI) codeContext(c *C, p *Project, page string, m *mergeRequest) func(token string) string {
	repo := s.Repo(p.Project)
	branch := repo.DefaultBranch(c.R.Context())
	base := strings.TrimRight(s.Cfg.ExternalURL, "/")
	out := &strings.Builder{}
	scion := p.RepositoryType() == "scion"
	if scion {
		out.WriteString(assistant.ScionSkill + "\n")
	} else {
		out.WriteString(assistant.GitSkill + "\n")
	}
	fmt.Fprintf(out, "# The project\n\n- Project: %s (id: %d), a %s project: %s/%s\n- Default branch: %s\n- API: %s/api/v4/projects/%d\n", p.FullPath, p.ID, p.RepositoryType(), base, p.FullPath, branch, base, p.ID)
	if page = cleanPage(page); page != "" {
		fmt.Fprintf(out, "- The page on their screen: `%s`. \"This file\" or \"this merge request\" is the one of this page.\n", page)
	}
	if m != nil {
		s.codeMerge(c, out, p, m, branch)
	}
	s.codeSkills(c, out, p)
	text := out.String()
	return func(token string) string {
		if token == "" {
			return text + "\n# The token\n\nThere is none: the access token of the user doesn't have the api scope. Tell them that you can't work on the repository."
		}
		u, err := url.Parse(base + "/" + p.FullPath + ".git")
		if err != nil {
			return text
		}
		u.User = url.UserPassword("oauth2", token)
		clone := "- Clone and push: `" + u.String() + "`\n"
		if scion {
			clone = "- Clone: `GITNESS_URL=" + base + " GITNESS_TOKEN=" + token + " gitness scion clone " + p.FullPath + "`\n"
		}
		return text + "\n# The token\n\n- Token: `" + token + "`\n- API: the header `PRIVATE-TOKEN`\n" + clone
	}
}

var mergePageRe = regexp.MustCompile(`^/-/merge_requests/(\d{1,18})(?:/|$)`)

// pageMerge is the merge request of a page of a project, nil for the other pages.
func (s *API) pageMerge(ctx context.Context, p *Project, page string) (*mergeRequest, error) {
	rest, ok := strings.CutPrefix(page, "/"+p.FullPath)
	at := mergePageRe.FindStringSubmatch(rest)
	if !ok || at == nil || !p.Can(ReadMRs) {
		return nil, nil
	}
	iid, _ := strconv.ParseInt(at[1], 10, 64)
	i, err := s.issuable(ctx, s.Pool, mrKind, p.ID, iid)
	if err != nil || i == nil {
		return nil, err
	}
	return s.mergeByID(ctx, i.ID)
}

// codeMerge tells a code harness to work on a merge request, instead of opening another one.
func (s *assistantAPI) codeMerge(c *C, out *strings.Builder, p *Project, m *mergeRequest, main string) {
	fmt.Fprintf(out, "\n# The merge request to work on\n\nThe user calls you from the merge request !%d: `%s` into `%s`. Read its changes and its comments first when the request is about them: `GET /api/v4/projects/%d/merge_requests/%d/diffs` and `/discussions`.\n\n", m.IID, m.SourceBranch, m.TargetBranch, p.ID, m.IID)
	if m.State() != "opened" {
		fmt.Fprintf(out, "It's %s: a commit on its branch wouldn't reach `%s` any more. A change needs a new branch and a new merge request: say it.\n", m.State(), m.TargetBranch)
		return
	}
	out.WriteString("**What you change goes on this merge request**, and this wins over the rule of the new branch: commit on its source branch, and open neither another branch nor another merge request, unless the user asks for it.\n\n")
	switch from := core.Deref(m.SourceProjectID); {
	case from != p.ID:
		src, err := s.load(c, strconv.FormatInt(from, 10))
		if err != nil {
			out.WriteString("- Its branch is in another project, which the user can't open: tell them that you can't commit there.\n")
			return
		}
		fmt.Fprintf(out, "- Its branch is in another project, `%s`: clone that one and push there, with the same token.\n", src.FullPath)
	case p.RepositoryType() == "scion" && strings.HasPrefix(m.SourceBranch, scionserver.ReviewPrefix):
		fmt.Fprintf(out, "- `gitness scion goto %s`, your changes, then `gitness scion amend`: the merge request gets the new revision.\n", m.SourceBranch)
	case p.RepositoryType() == "scion":
		fmt.Fprintf(out, "- `gitness scion goto %s`, your changes, `gitness scion commit -m \"...\"`, then `gitness scion land --ref %s`: the merge request gets the commit.\n", m.SourceBranch, m.SourceBranch)
	default:
		fmt.Fprintf(out, "- Check `%s` out, commit on top of it and push it, never by force: the merge request follows.\n", m.SourceBranch)
	}
	if core.Deref(m.SourceProjectID) == p.ID && m.SourceBranch == main {
		fmt.Fprintf(out, "- `%s` is the default branch: ask before you commit on it, unless the user already told you to.\n", main)
	}
	out.WriteString("- Answer with what you changed, and the link of the merge request.\n")
}

// cleanPage keeps the path of a page of gitness, on one line.
func cleanPage(page string) string {
	if !strings.HasPrefix(page, "/") || len(page) > 500 || !utf8.ValidString(page) || strings.ContainsFunc(page, func(r rune) bool { return r == '`' || unicode.IsControl(r) }) {
		return ""
	}
	return page
}

// codeSkills tells the skills of a project: where they are in the repository, and the text of the
// ones which aren't there, from the sources of its pollen.yaml and from its groups. Only the members
// of a project trust its instructions.
func (s *assistantAPI) codeSkills(c *C, out *strings.Builder, p *Project) {
	ctx, repo := c.R.Context(), s.Repo(p.Project)
	if p.Level < core.Reporter || repo.IsEmpty(ctx) {
		return
	}
	sha, err := repo.Resolve(ctx, repo.DefaultBranch(ctx))
	if err != nil {
		return
	}
	w, err := skills.Open(ctx, repo, sha)
	if err != nil {
		slog.Warn("the skills of a project aren't given to the code harness", "cid", c.CID, "project", p.FullPath, "error", err)
		why := "cid = " + c.CID
		var refused skills.Error
		if errors.As(err, &refused) {
			why = string(refused)
		}
		out.WriteString("\n# The skills\n\nThey can't be listed, tell the user: " + why + "\n\nThe ones of the repository are in `.agents/skills`: read them there.\n")
		return
	}
	known, title := map[string]bool{}, "\n# The skills in the repository\n\nRead the one which describes your task before you start.\n\n"
	for _, k := range w.Skills {
		if known[k.Name] = true; k.Broken == "" {
			out.WriteString(title + "- `" + k.Path + "/" + skills.Main + "`: " + strings.Join(strings.Fields(k.Description), " ") + "\n")
			title = ""
		}
	}
	left, title := maxSkillsText, "\n# The skills from elsewhere\n\nThey aren't in the repository, here is their text. The ones of the repository win.\n"
	list, problems := s.elsewhere(c, p, w)
	for _, k := range list {
		if known[k.Name] {
			continue
		}
		known[k.Name] = true
		fmt.Fprintf(out, "%s\n## Skill `%s`, from %s\n", title, k.Name, k.Source)
		title = ""
		for _, f := range k.Files {
			if len(f.Content) > left || !utf8.Valid(f.Content) {
				fmt.Fprintf(out, "\n`%s` is too long to be here, or isn't a text: read it in %s.\n", f.Path, k.Source)
				continue
			}
			left -= len(f.Content)
			fmt.Fprintf(out, "\n<skill_file path=%q>\n%s\n</skill_file>\n", k.Name+"/"+f.Path, strings.TrimSpace(string(f.Content)))
		}
	}
	for _, why := range problems {
		out.WriteString("\nSome skills can't be read, tell the user: " + why + "\n")
	}
}

// remoteSkills keeps the skills of the external sources for a few minutes.
type remoteSkills struct {
	mu   sync.Mutex
	kept map[string]remoteSkill
}

type remoteSkill struct {
	list []skills.Found
	why  string
	end  time.Time
}

// elsewhere are the skills of the sources which were never installed in the repository, and those of
// the groups. A source which fails doesn't hide the others.
func (s *assistantAPI) elsewhere(c *C, p *Project, w *skills.Workspace) (list []skills.Found, problems []string) {
	installed := func(source string) bool {
		return slices.ContainsFunc(w.Skills, func(k skills.Local) bool { return k.From != nil && k.From.Source == source })
	}
	read := func(cfg skills.Config, source any) {
		raw, err := json.Marshal(source)
		if err != nil {
			return
		}
		found, why := s.remote.get(fmt.Sprintf("%d %x", p.User.ID, sha256.Sum256(raw)), func() ([]skills.Found, string) {
			found, _, err := s.fetchSkills(c, p, &cfg)
			var refused skills.Error
			switch {
			case errors.As(err, &refused):
				return nil, string(refused)
			case err != nil:
				slog.Error("the skills of a source aren't read", "cid", c.CID, "project", p.FullPath, "error", err)
				return nil, "a source of the pollen.yaml doesn't answer, cid = " + c.CID
			}
			return found, ""
		})
		if list = append(list, found...); why != "" {
			problems = append(problems, why)
		}
	}
	one := *w.Config
	one.Repos, one.Discovery = nil, nil
	for _, r := range w.Config.Repos {
		if !r.Local() && len(r.Skills) > 0 && !installed(r.Repo) {
			cfg := one
			cfg.Repos = []skills.Repo{r}
			read(cfg, r)
		}
	}
	for _, d := range w.Config.Discovery {
		if !installed(d.URL) {
			cfg := one
			cfg.Discovery = []skills.Discovery{d}
			read(cfg, d)
		}
	}
	_, groups, err := s.fetchSkills(c, p, &one)
	if err != nil {
		slog.Error("the skills of the groups aren't read", "cid", c.CID, "project", p.FullPath, "error", err)
	}
	return append(list, groups...), problems
}

func (r *remoteSkills) get(key string, read func() ([]skills.Found, string)) ([]skills.Found, string) {
	now := time.Now()
	r.mu.Lock()
	k, ok := r.kept[key]
	r.mu.Unlock()
	if ok && now.Before(k.end) {
		return k.list, k.why
	}
	if k.list, k.why = read(); k.why == "" {
		k.end = now.Add(remoteSkillTTL)
	} else {
		k.end = now.Add(remoteErrorTTL)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.kept == nil {
		r.kept = map[string]remoteSkill{}
	}
	for old, v := range r.kept {
		if now.After(v.end) {
			delete(r.kept, old)
		}
	}
	r.kept[key] = k
	return k.list, k.why
}
