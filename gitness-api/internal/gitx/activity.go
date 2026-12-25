package gitx

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"strings"
)

// Contributor is an address which made commits, with their number for each day.
type Contributor struct {
	Name, Email string
	Commits     int
	Days        map[string]int
}

// Contributors counts the commits of a revision by author and by day, without the merges. The
// addresses are the ones of the .mailmap, and the name is the last one used.
func (r Repo) Contributors(ctx context.Context, sha string) ([]*Contributor, error) {
	if r.Native != nil {
		return r.native().contributors(ctx, sha)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := r.Command(ctx, nil, "log", "--no-merges", "--format=%cs%x1f%aE%x1f%aN", "--end-of-options", sha, "--")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	var list []*Contributor
	of := map[string]*Contributor{}
	in := bufio.NewScanner(out)
	in.Buffer(nil, 1<<20)
	for in.Scan() {
		f := strings.SplitN(in.Text(), "\x1f", 3)
		if len(f) < 3 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(f[1]))
		c := of[key]
		if c == nil {
			c = &Contributor{Name: f[2], Email: f[1], Days: map[string]int{}}
			of[key], list = c, append(list, c)
		}
		c.Commits++
		c.Days[f[0]]++
	}
	if err := in.Err(); err != nil {
		cancel()
		_ = cmd.Wait()
		return nil, err
	}
	if err := cmd.Wait(); err != nil {
		return nil, fmt.Errorf("git log: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return list, nil
}

// RefName is the name of a branch or of a tag.
type RefName struct {
	Type string `json:"type"` // branch or tag, as in GitLab's references of a commit
	Name string `json:"name"`
}

// RefNames gives the branches and the tags by commit.
func (r Repo) RefNames(ctx context.Context) (map[string][]RefName, error) {
	if r.Native != nil {
		return r.native().refNames(ctx)
	}
	out, err := r.Git(ctx, "for-each-ref", "--format=%(refname) %(objectname) %(*objectname)", "refs/heads", "refs/tags")
	if err != nil {
		return nil, err
	}
	names := map[string][]RefName{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		sha, n := f[len(f)-1], RefName{Type: "branch"} // the commit of an annotated tag is the last one
		var ok bool
		if n.Name, ok = strings.CutPrefix(f[0], "refs/heads/"); !ok {
			n.Type, n.Name = "tag", strings.TrimPrefix(f[0], "refs/tags/")
		}
		names[sha] = append(names[sha], n)
	}
	return names, nil
}
