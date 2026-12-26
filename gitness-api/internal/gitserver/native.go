package gitserver

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"gitness-api/internal/core"
	"gitness-api/internal/gitn"
	"gitness-api/internal/gitx"
	"gitness-api/internal/scion"
	"gitness-api/internal/scionserver"
)

// A scion project has no git repository, and git doesn't know it: what follows speaks its protocol, versions 0
// and 2, and package gitn gives the objects git would have.

const agent = "agent=git/gitness"

// native is a call of git: a request of HTTP, or a connection of SSH.
type native struct {
	s    *Server
	t    *target
	user *core.User
	repo gitn.Repo
	in   packets
	out  *answer
	// oneWay: HTTP, the client sends everything before it reads.
	oneWay  bool
	version int
}

func (s *Server) native(t *target, u *core.User, protocol string, in io.Reader, out io.Writer, oneWay bool) *native {
	n := &native{s: s, t: t, user: u, repo: gitn.Repo{DB: t.repo.Native}, out: &answer{w: out}, oneWay: oneWay}
	if in != nil {
		n.in.in = bufio.NewReaderSize(in, 64<<10)
	}
	if slices.Contains(strings.Split(protocol, ":"), "version=2") {
		n.version = 2
	}
	return n
}

func (n *native) run(ctx context.Context, service string) error {
	if service == "receive-pack" {
		return n.receive(ctx)
	}
	return n.upload(ctx)
}

// refs are the ones a client sees.
func (n *native) refs(ctx context.Context, service string) (names []string, refs map[string]string, err error) {
	if refs, err = n.repo.DB.Refs(ctx, "refs/"); err != nil {
		return nil, nil, err
	}
	hidden := []string{"refs/keep-around/", "refs/sync/", "refs/tmp/"}
	if service == "receive-pack" {
		hidden = append(hidden, "refs/merge-requests/", "refs/pipelines/")
	}
	for name := range refs {
		if !slices.ContainsFunc(hidden, func(p string) bool { return strings.HasPrefix(name, p) }) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names, refs, nil
}

// advertise is what a client reads first.
func (n *native) advertise(ctx context.Context, service string) error {
	if service == "upload-pack" && n.version == 2 {
		for _, x := range []string{"version 2", agent, "ls-refs=unborn", "fetch=shallow wait-for-done filter", "server-option", "object-format=sha1"} {
			n.out.line("%s", x)
		}
		n.out.flush()
		return n.out.err
	}
	names, refs, err := n.refs(ctx, service)
	if err != nil {
		return err
	}
	caps := "report-status delete-refs side-band-64k quiet atomic ofs-delta push-options object-format=sha1 " + agent
	first := ""
	peeled := map[string]string{}
	if service == "upload-pack" {
		caps = "multi_ack multi_ack_detailed no-done thin-pack side-band side-band-64k ofs-delta shallow deepen-since deepen-not deepen-relative no-progress include-tag" +
			" allow-tip-sha1-in-want allow-reachable-sha1-in-want filter object-format=sha1 " + agent
		head, sha, err := n.repo.Head(ctx)
		if err != nil && !errors.Is(err, gitn.ErrNotFound) {
			return err
		}
		if sha != "" {
			first, caps = sha, "symref=HEAD:"+head+" "+caps
		}
		if peeled, err = n.repo.Peeled(ctx, tagsOf(names, refs)); err != nil {
			return err
		}
	}
	say := func(sha, name string) {
		if caps != "" {
			name += "\x00" + caps
			caps = ""
		}
		n.out.line("%s %s", sha, name)
	}
	if first != "" {
		say(first, "HEAD")
	}
	for _, name := range names {
		say(refs[name], name)
		if p := peeled[refs[name]]; p != "" {
			n.out.line("%s %s^{}", p, name)
		}
	}
	if caps != "" {
		say(gitx.ZeroSHA, "capabilities^{}")
	}
	n.out.flush()
	return n.out.err
}

func tagsOf(names []string, refs map[string]string) (shas []string) {
	for _, name := range names {
		if strings.HasPrefix(name, "refs/tags/") {
			shas = append(shas, refs[name])
		}
	}
	return shas
}

// refusal is what the client is told.
type refusal string

func (r refusal) Error() string { return string(r) }

// upload sends what a client asks for.
func (n *native) upload(ctx context.Context) (err error) {
	defer func() {
		var known refusal
		if errors.As(err, &known) {
			n.out.line("ERR %s", string(known))
			err = nil
		} else if err != nil && ctx.Err() == nil && n.out.err == nil && n.out.band > 0 {
			n.out.on(3, []byte("gitness: internal error\n"))
		}
		err = errors.Join(err, n.out.err)
	}()
	if n.version == 2 {
		return n.commands(ctx)
	}
	return n.negotiate(ctx)
}

// ask is the request of a client, whatever the version.
type ask struct {
	gitn.Fetch
	thin, quiet, done, wait bool
}

func (a *ask) argument(text string) error {
	key, value, _ := strings.Cut(text, " ")
	bad := refusal("bad line: " + text[:min(len(text), 100)])
	switch key {
	case "want", "have", "shallow":
		if !gitx.IsSHA(value) {
			return bad
		}
		l := map[string]*[]string{"want": &a.Wants, "have": &a.Haves, "shallow": &a.Shallow}[key]
		*l = append(*l, value)
	case "deepen":
		d, err := strconv.Atoi(value)
		if err != nil || d < 0 {
			return bad
		}
		a.Depth = d
	case "deepen-since":
		at, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return bad
		}
		a.Since = time.Unix(at, 0)
	case "deepen-not":
		a.Not = append(a.Not, value)
	case "deepen-relative":
		a.Relative = true
	case "filter":
		return a.filter(value)
	case "thin-pack":
		a.thin = true
	case "no-progress":
		a.quiet = true
	case "include-tag":
		a.Tags = true
	case "done":
		a.done = true
	case "wait-for-done":
		a.wait = true
	}
	return nil
}

func (a *ask) filter(text string) error {
	kind, value, _ := strings.Cut(text, ":")
	switch {
	case text == "blob:none":
		a.Filter = gitn.Filter{Blobs: true}
		return nil
	case kind == "blob" && strings.HasPrefix(value, "limit="):
		value = strings.ToLower(strings.TrimPrefix(value, "limit="))
		unit := int64(1)
		for i, u := range []string{"k", "m", "g"} {
			if strings.HasSuffix(value, u) {
				value, unit = strings.TrimSuffix(value, u), 1<<(10*(i+1))
			}
		}
		if size, err := strconv.ParseInt(value, 10, 40); err == nil && size >= 0 {
			a.Filter = gitn.Filter{Blobs: true, BlobLimit: size * unit}
			return nil
		}
	case kind == "tree":
		if depth, err := strconv.Atoi(value); err == nil && depth >= 0 {
			a.Filter = gitn.Filter{Trees: true, TreeDepth: depth}
			return nil
		}
	}
	return refusal("filter " + text[:min(len(text), 100)] + " isn't supported")
}

// commands is the version 2: ls-refs and fetch, as many times as the client wants.
func (n *native) commands(ctx context.Context) error {
	for {
		kind, command, err := n.in.next()
		if errors.Is(err, io.EOF) || err == nil && kind == flush {
			return nil
		}
		if err != nil {
			return err
		}
		var args []string
		for inArgs := false; ; {
			kind, text, err := n.in.next()
			if err != nil {
				return err
			}
			if kind == flush {
				break
			}
			if kind == delimiter {
				inArgs = true
			} else if inArgs {
				args = append(args, text)
			}
			if len(args) > 1_000_000 {
				return refusal("too many lines")
			}
		}
		switch command {
		case "command=ls-refs":
			err = n.list(ctx, args)
		case "command=fetch":
			err = n.fetch(ctx, args)
		default:
			return refusal("unknown command")
		}
		if err != nil || n.oneWay || n.out.err != nil {
			return err
		}
	}
}

func (n *native) list(ctx context.Context, args []string) error {
	names, refs, err := n.refs(ctx, "upload-pack")
	if err != nil {
		return err
	}
	var prefixes []string
	for _, a := range args {
		if p, ok := strings.CutPrefix(a, "ref-prefix "); ok {
			prefixes = append(prefixes, p)
		}
	}
	wanted := func(name string) bool {
		return len(prefixes) == 0 || slices.ContainsFunc(prefixes, func(p string) bool { return strings.HasPrefix(name, p) })
	}
	names = slices.DeleteFunc(names, func(name string) bool { return !wanted(name) })
	if wanted("HEAD") {
		head, sha, err := n.repo.Head(ctx)
		if err != nil && !errors.Is(err, gitn.ErrNotFound) {
			return err
		}
		target := ""
		if slices.Contains(args, "symrefs") && head != "" {
			target = " symref-target:" + head
		}
		if sha != "" {
			n.out.line("%s HEAD%s", sha, target)
		} else if slices.Contains(args, "unborn") && target != "" {
			n.out.line("unborn HEAD%s", target)
		}
	}
	peeled := map[string]string{}
	if slices.Contains(args, "peel") {
		if peeled, err = n.repo.Peeled(ctx, tagsOf(names, refs)); err != nil {
			return err
		}
	}
	for _, name := range names {
		text := refs[name] + " " + name
		if p := peeled[refs[name]]; p != "" {
			text += " peeled:" + p
		}
		n.out.line("%s", text)
	}
	n.out.flush()
	return nil
}

// common keeps what the client has and is here too. ready: a pack can be made without knowing more.
func (n *native) common(ctx context.Context, a *ask) (ready bool, err error) {
	kinds, err := n.repo.DB.Sizes(ctx, a.Haves)
	if err != nil {
		return false, err
	}
	a.Haves = slices.DeleteFunc(a.Haves, func(sha string) bool { _, ok := kinds[sha]; return !ok })
	if len(a.Haves) == 0 {
		return false, nil
	}
	haves, err := n.repo.CommitsOf(ctx, a.Haves)
	if err != nil {
		return false, err
	}
	wants, err := n.repo.CommitsOf(ctx, a.Wants)
	if err != nil {
		return false, err
	}
	return n.repo.Reach(ctx, wants, haves)
}

func (n *native) fetch(ctx context.Context, args []string) error {
	a := &ask{}
	for _, x := range args {
		if err := a.argument(x); err != nil {
			return err
		}
	}
	if len(a.Wants) == 0 {
		n.out.flush()
		return nil
	}
	asked := len(a.Haves) > 0
	ready, err := n.common(ctx, a)
	if err != nil {
		return err
	}
	if asked && !a.done {
		n.out.line("acknowledgments")
		for _, sha := range a.Haves {
			n.out.line("ACK %s", sha)
		}
		if len(a.Haves) == 0 {
			n.out.line("NAK")
		}
		if !ready || a.wait {
			n.out.flush()
			return nil
		}
		n.out.line("ready")
		n.out.raw("0001")
	}
	p, err := n.plan(ctx, a)
	if err != nil {
		return err
	}
	if a.Depth > 0 || !a.Since.IsZero() || len(a.Not) > 0 || len(a.Shallow) > 0 {
		n.out.line("shallow-info")
		n.ends(p)
		n.out.raw("0001")
	}
	n.out.line("packfile")
	n.out.band = bigPacket
	defer func() { n.out.band = 0 }()
	if err := n.send(ctx, a, p); err != nil {
		return err
	}
	n.out.flush()
	return nil
}

func (n *native) ends(p *gitn.Plan) {
	for _, sha := range p.Shallow {
		n.out.line("shallow %s", sha)
	}
	for _, sha := range p.Unshallow {
		n.out.line("unshallow %s", sha)
	}
}

func (n *native) plan(ctx context.Context, a *ask) (*gitn.Plan, error) {
	p, err := n.repo.Plan(ctx, a.Fetch)
	if errors.Is(err, gitn.ErrNotFound) {
		return nil, refusal("upload-pack: not our ref " + a.Wants[0])
	}
	return p, err
}

func (n *native) send(ctx context.Context, a *ask, p *gitn.Plan) error {
	defer n.out.alive()()
	if !a.quiet {
		n.out.say(fmt.Sprintf("Sending %d objects\n", len(p.Objects)))
	}
	w := bufio.NewWriterSize(content{n.out}, bigPacket-5)
	return errors.Join(n.repo.Send(ctx, w, p.Objects), w.Flush())
}

// negotiate is the version 0.
func (n *native) negotiate(ctx context.Context) error {
	a, caps := &ask{}, []string(nil)
	for {
		kind, text, err := n.in.next()
		if errors.Is(err, io.EOF) && len(a.Wants) == 0 {
			return nil
		}
		if err != nil {
			return err
		}
		if kind != line {
			break
		}
		if caps == nil && strings.HasPrefix(text, "want ") {
			sha, rest, _ := strings.Cut(strings.TrimPrefix(text, "want "), " ")
			text, caps = "want "+sha, append(strings.Fields(rest), "")
		}
		if err := a.argument(text); err != nil {
			return err
		}
	}
	if len(a.Wants) == 0 {
		return nil
	}
	has := func(c string) bool { return slices.Contains(caps, c) }
	a.thin, a.quiet, a.Tags, a.Relative = has("thin-pack"), has("no-progress"), has("include-tag"), has("deepen-relative")
	cut := a.Depth > 0 || !a.Since.IsZero() || len(a.Not) > 0
	if cut { // before the client says what it has
		p, err := n.plan(ctx, a)
		if err != nil {
			return err
		}
		n.ends(p)
		n.out.flush()
	}
	if ok, err := n.haves(ctx, a, has); err != nil || !ok {
		return err
	}
	p, err := n.plan(ctx, a)
	if err != nil {
		return err
	}
	if has("side-band-64k") {
		n.out.band = bigPacket
	} else if has("side-band") {
		n.out.band = oldPacket
	}
	if err := n.send(ctx, a, p); err != nil {
		return err
	}
	if n.out.band > 0 {
		n.out.flush()
	}
	return nil
}

// haves reads what the client has, and answers as git does. false: the client will ask again.
func (n *native) haves(ctx context.Context, a *ask, has func(string) bool) (bool, error) {
	detailed := has("multi_ack_detailed")
	many := detailed || has("multi_ack")
	var known, group []string
	last, sentReady := "", false
	settle := func() (ready bool, err error) { // answers a group of lines
		if len(group) == 0 {
			return false, nil
		}
		kinds, err := n.repo.DB.Sizes(ctx, group)
		if err != nil {
			return false, err
		}
		x := &ask{Fetch: gitn.Fetch{Wants: a.Wants, Haves: slices.Concat(known, group)}}
		if ready, err = n.common(ctx, x); err != nil {
			return false, err
		}
		for _, sha := range group {
			_, common := kinds[sha]
			if common {
				known, last = append(known, sha), sha
			}
			switch {
			case common && detailed:
				n.out.line("ACK %s common", sha)
			case common && many:
				n.out.line("ACK %s continue", sha)
			case common && len(known) == 1:
				n.out.line("ACK %s", sha)
			case !common && ready && detailed:
				sentReady = true
				n.out.line("ACK %s ready", sha)
			case !common && ready && many:
				n.out.line("ACK %s continue", sha)
			}
		}
		group = group[:0]
		return ready, nil
	}
	for {
		kind, text, err := n.in.next()
		if errors.Is(err, io.EOF) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		switch {
		case kind != line:
			ready, err := settle()
			if err != nil {
				return false, err
			}
			if detailed && ready && !sentReady {
				sentReady = true
				n.out.line("ACK %s ready", last)
			}
			if len(known) == 0 || many {
				n.out.line("NAK")
			}
			if has("no-done") && sentReady {
				n.out.line("ACK %s", last)
				a.Haves = known
				return true, nil
			}
			if n.oneWay {
				return false, nil
			}
		case text == "done":
			if _, err := settle(); err != nil {
				return false, err
			}
			if len(known) == 0 {
				n.out.line("NAK")
			} else if many {
				n.out.line("ACK %s", last)
			}
			a.Haves = known
			return true, nil
		default:
			sha, ok := strings.CutPrefix(text, "have ")
			if !ok || !gitx.IsSHA(sha) {
				return false, refusal("bad line")
			}
			group = append(group, sha)
		}
	}
}

// receive is a push: its commits become changesets.
func (n *native) receive(ctx context.Context) error {
	var list []core.RefChange
	caps := []string(nil)
	for {
		kind, text, err := n.in.next()
		if errors.Is(err, io.EOF) && len(list) == 0 {
			return nil
		}
		if err != nil {
			return err
		}
		if kind != line {
			break
		}
		if strings.HasPrefix(text, "shallow ") { // what is missing here is found later
			continue
		}
		text, more, first := strings.Cut(text, "\x00")
		if first {
			caps = strings.Fields(more)
		}
		f := strings.SplitN(strings.TrimSuffix(text, "\n"), " ", 3)
		if len(f) != 3 || !gitx.IsSHA(f[0]) || !gitx.IsSHA(f[1]) || len(list) >= 10_000 {
			return errors.New("bad command of a push")
		}
		list = append(list, core.RefChange{Old: f[0], New: f[1], Ref: f[2]})
	}
	if len(list) == 0 { // git only checks that it may push
		return nil
	}
	if slices.Contains(caps, "push-options") {
		var options []string
		for {
			kind, text, err := n.in.next()
			if err != nil {
				return err
			}
			if kind != line {
				break
			}
			options = append(options, text)
		}
		for i := range list {
			list[i].Options = options
		}
	}
	if slices.Contains(caps, "side-band-64k") {
		n.out.band = bigPacket
	}
	stop := n.out.alive()
	results, unpacked := n.push(ctx, list, slices.Contains(caps, "atomic"))
	stop()
	if slices.Contains(caps, "report-status") {
		var report strings.Builder
		report.WriteString(packet("unpack " + unpacked + "\n"))
		for i, c := range list {
			if results[i] == "" {
				report.WriteString(packet("ok " + c.Ref + "\n"))
			} else {
				report.WriteString(packet("ng " + c.Ref + " " + strings.Join(strings.Fields(results[i]), " ") + "\n"))
			}
		}
		report.WriteString("0000")
		n.out.on(1, []byte(report.String()))
	}
	if n.out.band > 0 {
		n.out.flush()
	}
	return n.out.err
}

const declined = "pre-receive hook declined"

// push makes the changes, and says why some weren't made.
func (n *native) push(ctx context.Context, list []core.RefChange, atomic bool) (results []string, unpacked string) {
	results = make([]string, len(list))
	all := func(why, unpack string) ([]string, string) {
		for i := range results {
			results[i] = why
		}
		return results, unpack
	}
	adds := slices.ContainsFunc(list, func(c core.RefChange) bool { return !c.Deleted() })
	file := ""
	if adds { // it must be read, whatever the answer is
		f, err := os.CreateTemp("", "gitness-pack-*")
		if err != nil {
			slog.Error("push", "error", err)
			return all("unpacker error", "internal error")
		}
		file = f.Name()
		defer func() { _ = os.Remove(file) }()
		if err := errors.Join(copyPack(f, n.in.in), f.Close()); err != nil {
			slog.Warn("a push was cut, or isn't a pack", "error", err)
			return all("unpacker error", "the pack can't be read")
		}
	}
	// What is refused in any case, before anything is kept.
	if why := n.refused(ctx, list, func(core.RefChange) bool { return false }); why != "" {
		n.out.say("GitLab: " + why + "\n")
		return all(declined, "ok")
	}
	if adds {
		if _, err := n.repo.DB.Ingest(ctx, file); err != nil {
			slog.Error("the pack of a push wasn't kept", "project", n.t.project.ID, "error", err)
			return all("unpacker error", "the objects can't be kept")
		}
		var tips []string
		for _, c := range list {
			if !c.Deleted() {
				tips = append(tips, c.New)
			}
		}
		ok, err := n.complete(ctx, tips)
		if err != nil {
			slog.Error("push check failed", "project", n.t.project.ID, "error", err)
			return all("internal error", "ok")
		}
		if !ok {
			return all("missing necessary objects", "ok")
		}
	}
	if why := n.refused(ctx, list, func(c core.RefChange) bool {
		ok, err := n.repo.IsAncestor(ctx, c.Old, c.New)
		if err == nil && !ok {
			// The empty root of a new project: a first import replaces it.
			l, err := n.repo.Commits(ctx, []string{c.Old})
			return err != nil || len(l[0].Parents) > 0 || l[0].Tree != gitn.EmptyTree
		}
		return err != nil
	}); why != "" {
		n.out.say("GitLab: " + why + "\n")
		return all(declined, "ok")
	}
	if atomic && len(list) > 1 {
		if err := n.moveAll(ctx, list); err != nil {
			return all(n.reason(err, list[0]), "ok")
		}
		return results, "ok"
	}
	for i, c := range list {
		if err := n.move(ctx, c); err != nil {
			results[i] = n.reason(err, c)
		}
	}
	return results, "ok"
}

// reason is what the client is told of a change which failed.
func (n *native) reason(err error, c core.RefChange) string {
	var known core.InputError
	var busy *scion.Error
	switch {
	case errors.As(err, &known):
		return string(known)
	case errors.Is(err, gitx.ErrConflict):
		return "failed to update ref: it has just changed"
	case errors.As(err, &busy) && busy.Code == scion.Unavailable:
		return busy.Message
	}
	slog.Error("a branch wasn't moved", "project", n.t.project.ID, "ref", c.Ref, "error", err)
	return "internal error"
}

func (n *native) moveAll(ctx context.Context, list []core.RefChange) error {
	if n.t.wiki {
		var moves []gitx.RefUpdate
		for _, c := range list {
			moves = append(moves, gitx.RefUpdate{Ref: c.Ref, New: c.New, Old: c.Old})
		}
		return n.t.repo.UpdateRefs(ctx, moves...)
	}
	if err := n.s.App.Writable(ctx, n.t.project.ID); err != nil {
		return err
	}
	if err := n.s.App.Scion.MoveRefs(ctx, n.t.project, n.user, list); err != nil {
		return scionserver.Refusal(err)
	}
	for _, c := range list {
		n.s.pushed(context.WithoutCancel(ctx), &writer{n.out}, n.t.project, n.user, n.t.repo, c)
	}
	return nil
}

func (n *native) complete(ctx context.Context, tips []string) (bool, error) {
	refs, err := n.repo.DB.Refs(ctx, "refs/")
	if err != nil {
		return false, err
	}
	known, err := n.repo.CommitsOf(ctx, slices.Compact(slices.Sorted(maps.Values(refs))))
	if err != nil {
		return false, err
	}
	return n.repo.Complete(ctx, tips, known)
}

func (n *native) refused(ctx context.Context, list []core.RefChange, force func(core.RefChange) bool) string {
	for _, c := range list {
		if !strings.HasPrefix(c.Ref, "refs/") || !n.t.repo.ValidRefName(ctx, c.Ref) {
			return "The name of a reference isn't valid."
		}
		if n.t.wiki {
			continue
		}
		if err := n.s.App.CanUpdateRef(ctx, n.t.project, n.user, n.t.level, c, false, func() bool { return force(c) }); err != nil {
			var known core.InputError
			if errors.As(err, &known) {
				return string(known)
			}
			slog.Error("push check failed", "error", err)
			return "The push can't be checked."
		}
	}
	return ""
}

func (n *native) move(ctx context.Context, c core.RefChange) error {
	if n.t.wiki {
		return n.t.repo.UpdateRefs(ctx, gitx.RefUpdate{Ref: c.Ref, New: c.New, Old: c.Old})
	}
	if err := n.s.App.MoveRef(ctx, n.t.project, n.user, c); err != nil {
		return scionserver.Refusal(err)
	}
	n.s.pushed(context.WithoutCancel(ctx), &writer{n.out}, n.t.project, n.user, n.t.repo, c)
	return nil
}

// writer sends messages to the terminal of the client.
type writer struct{ a *answer }

func (w *writer) Write(b []byte) (int, error) {
	w.a.on(2, b)
	return len(b), nil
}
