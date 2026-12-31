package ocibucket

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"path"
	"slices"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"

	"gitness-api/internal/files"
)

// grace is how long a layer may wait for its manifest: a push sends the layers first.
const grace = 24 * time.Hour

type read[T any] struct {
	files.Object
	value T
}

// gather reads all the small files of a directory. The ones which known already has, unchanged, aren't read again.
func gather[T any](ctx context.Context, r *Registry, dir string, parse func([]byte) (T, error), known map[string]read[T]) (map[string]read[T], error) {
	out := map[string]read[T]{}
	var mu sync.Mutex
	g, inside := errgroup.WithContext(ctx)
	g.SetLimit(together)
	err := r.files.List(inside, dir, "", func(o files.Object) error {
		if k, ok := known[o.Key]; ok && o.ETag != "" && k.ETag == o.ETag {
			mu.Lock()
			defer mu.Unlock()
			out[o.Key] = k
			return nil
		}
		g.Go(func() error {
			raw, _, err := r.files.Read(inside, o.Key, maxManifest)
			if errors.Is(err, fs.ErrNotExist) { // deleted meanwhile
				return nil
			}
			if err != nil {
				return err
			}
			v, err := parse(raw)
			if err != nil {
				return err
			}
			mu.Lock()
			defer mu.Unlock()
			out[o.Key] = read[T]{o, v}
			return nil
		})
		return nil
	})
	return out, errors.Join(g.Wait(), err)
}

func text(raw []byte) (string, error) { return string(raw), nil }

// drop deletes a manifest, and what says that it's about another one.
func (r *Registry) drop(ctx context.Context, image, digest string) error {
	raw, _, err := r.files.Read(ctx, manifestAt(image, digest), maxManifest)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var m manifest
	if json.Unmarshal(raw, &m) == nil && m.Subject != nil {
		if err := r.files.Remove(ctx, at(image, "referrers", hexOf(m.Subject.Digest), hexOf(digest))); err != nil {
			return err
		}
	}
	return r.files.Remove(ctx, manifestAt(image, digest))
}

// Erase deletes an image with all its content.
func (r *Registry) Erase(ctx context.Context, image string) error {
	return r.files.RemoveAll(ctx, at(image))
}

// Sweep deletes what an image doesn't need anymore: the manifests whose tag was deleted, when no other tag and no other
// manifest has them, then the layers which no manifest has, and the uploads which nobody finished. A manifest which lost
// its tag to a newer one stays: it may be used by its digest.
//
// alone keeps the pushes of a manifest away while it deletes: a layer must not go between its check and its use. The long
// readings are done before.
func (r *Registry) Sweep(ctx context.Context, image string, alone func(func(context.Context) error) error) error {
	parse := func(raw []byte) (m manifest, err error) { return m, json.Unmarshal(raw, &m) }
	tags, err := gather(ctx, r, at(image, "tags"), text, nil)
	if err != nil {
		return err
	}
	manifests, err := gather(ctx, r, at(image, "manifests"), parse, nil)
	if err != nil {
		return err
	}
	return alone(func(ctx context.Context) error {
		if tags, err = gather(ctx, r, at(image, "tags"), text, tags); err != nil {
			return err
		}
		if manifests, err = gather(ctx, r, at(image, "manifests"), parse, manifests); err != nil {
			return err
		}
		marks, err := gather(ctx, r, at(image, "deleted"), text, nil)
		if err != nil {
			return err
		}
		left := map[string]manifest{}
		for _, m := range manifests {
			left["sha256:"+path.Base(m.Key)] = m.value
		}
		tagged := map[string]bool{}
		for _, t := range tags {
			tagged[t.value] = true
		}
		var gone []string
		for _, m := range marks {
			gone = append(gone, m.value)
		}
		for ; len(gone) > 0; gone = gone[1:] {
			digest := gone[0]
			m, ok := left[digest]
			if !ok || tagged[digest] || slices.ContainsFunc(slices.Collect(maps.Values(left)), func(x manifest) bool {
				return slices.ContainsFunc(x.Manifests, func(d descriptor) bool { return d.Digest == digest })
			}) {
				continue
			}
			if err := r.drop(ctx, image, digest); err != nil {
				return err
			}
			delete(left, digest)
			for _, d := range m.Manifests { // its platforms
				gone = append(gone, d.Digest)
			}
			for other, x := range left { // its signatures
				if x.Subject != nil && x.Subject.Digest == digest {
					gone = append(gone, other)
				}
			}
		}
		for key := range marks {
			if err := r.files.Remove(ctx, key); err != nil {
				return err
			}
		}
		used := map[string]bool{}
		for _, m := range left {
			_, all := m.blobs()
			for _, d := range all {
				used[blobAt(image, d)] = true
			}
		}
		old := time.Now().Add(-grace)
		for _, dir := range []string{"blobs", "uploads"} {
			g, inside := errgroup.WithContext(ctx)
			g.SetLimit(together)
			err := r.files.List(ctx, at(image, dir), "", func(o files.Object) error {
				if !used[o.Key] && o.ModTime.Before(old) {
					g.Go(func() error { return r.files.Remove(inside, o.Key) })
				}
				return nil
			})
			if err := errors.Join(g.Wait(), err); err != nil {
				return err
			}
		}
		return nil
	})
}
