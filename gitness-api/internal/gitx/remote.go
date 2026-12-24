package gitx

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Shared is a repository whose directory is only a copy: the reference is elsewhere.
type Shared interface {
	// Ready brings the copy up to date.
	Ready(ctx context.Context) error
	// Change makes a change of the references for everyone. apply does it on the copy, and may refuse it.
	Change(ctx context.Context, list []RefUpdate, apply func(copied Repo) error) error
	// Receive is Change for a push which git is receiving: env gives access to its objects, and
	// done must be called once git has ended.
	Receive(ctx context.Context, list []RefUpdate, env []string) (done func(), err error)
}

// Copied is the directory alone, for the ones who keep it up to date.
func (r Repo) Copied() Repo {
	r.Shared = nil
	return r
}

// Ready prepares the directory for the ones who read it without a git command.
func (r Repo) Ready(ctx context.Context) error {
	if r.Shared == nil {
		return nil
	}
	return r.Shared.Ready(ctx)
}

// FetchFrom copies a commit of another repository of the server, with what it needs.
func (r Repo) FetchFrom(ctx context.Context, other Repo, sha string) error {
	if err := errors.Join(r.Ready(ctx), other.Ready(ctx)); err != nil {
		return err
	}
	_, err := r.Git(ctx, "fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "--no-auto-maintenance", other.Dir, sha)
	return err
}

// tag writes an annotated tag, without its reference.
func (r Repo) tag(ctx context.Context, name, sha, message string, by Signature) (string, error) {
	kind, err := r.Git(ctx, "cat-file", "-t", sha)
	if err != nil {
		return "", err
	}
	env := by.env(by)
	text := fmt.Sprintf("object %s\ntype %s\ntag %s\ntagger %s <%s> %d +0000\n\n%s\n", sha, kind, name,
		strings.TrimPrefix(env[2], "GIT_COMMITTER_NAME="), strings.TrimPrefix(env[3], "GIT_COMMITTER_EMAIL="), time.Now().Unix(), strings.TrimSpace(message))
	return r.WriteObject("tag", []byte(text))
}

// Create makes the directory of a repository which has none yet. It stays shared if it was.
func (r Repo) Create(ctx context.Context, branch string) (Repo, error) {
	_, err := Init(ctx, r.Dir, branch)
	return r, err
}
