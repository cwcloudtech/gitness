package files

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	"golang.org/x/sync/errgroup"

	"gitness-api/internal/config"
)

const (
	// blockSize is what ReadAt asks at once: a zip is read by small parts, near each other.
	blockSize = 1 << 20
	s3Retries = 4
	s3Deletes = 8 // at the same time
)

// bucket is a folder in a bucket.
type bucket struct {
	c            *minio.Core
	name, folder string
}

// Remote opens a place, bucket or bucket/folder, for the ones who bring their own. The transport
// decides which addresses may be reached, and the key is never the one of the machine.
func Remote(cfg config.S3, place string, t http.RoundTripper) (Objects, error) {
	if cfg.AccessKey == "" || cfg.SecretKey == "" {
		return nil, errors.New("an object storage needs a key and its secret")
	}
	return newBucket(cfg, place, t)
}

// newBucket opens a place: a bucket, or a folder in it (bucket/folder).
func newBucket(cfg config.S3, place string, t http.RoundTripper) (*bucket, error) {
	u, err := url.Parse(cfg.Endpoint)
	if err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http" {
		return nil, fmt.Errorf("GITNESS_S3_ENDPOINT must be an absolute address, got %q", cfg.Endpoint)
	}
	o := &minio.Options{Secure: u.Scheme == "https", Region: cfg.Region, MaxRetries: s3Retries, Transport: t}
	switch strings.ToLower(cfg.PathStyle) {
	case "auto":
	case "true":
		o.BucketLookup = minio.BucketLookupPath
	case "false":
		o.BucketLookup = minio.BucketLookupDNS
	default:
		return nil, fmt.Errorf("GITNESS_S3_PATH_STYLE must be auto, true or false, got %q", cfg.PathStyle)
	}
	if cfg.AccessKey != "" {
		o.Creds = credentials.NewStaticV4(cfg.AccessKey, cfg.SecretKey, "")
	} else { // the ones of the machine or of the pod
		o.Creds = credentials.NewChainCredentials([]credentials.Provider{&credentials.EnvAWS{}, &credentials.FileAWSCredentials{}, &credentials.IAM{}})
	}
	c, err := minio.NewCore(u.Host, o)
	if err != nil {
		return nil, fmt.Errorf("object storage: %w", err)
	}
	name, folder, _ := strings.Cut(strings.Trim(place, "/"), "/")
	return &bucket{c, name, folder}, nil
}

func (b *bucket) key(key string) string {
	return strings.TrimPrefix(path.Join(b.folder, path.Clean("/"+key)), "/")
}

func (b *bucket) place(key string) string { return "s3://" + path.Join(b.name, b.folder, key) }

// known translates the error of a missing file.
func known(err error) error {
	if err != nil && minio.ToErrorResponse(err).Code == minio.NoSuchKey {
		return fmt.Errorf("%w: %w", fs.ErrNotExist, err)
	}
	return err
}

func (b *bucket) check(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	for o := range b.c.Client.ListObjects(ctx, b.name, minio.ListObjectsOptions{Prefix: b.prefix(""), MaxKeys: 1}) {
		return o.Err
	}
	return ctx.Err()
}

func (b *bucket) prefix(dir string) string {
	if k := b.key(dir); k != "" {
		return k + "/"
	}
	return ""
}

func (b *bucket) Put(ctx context.Context, key, src string) error {
	_, err := b.c.FPutObject(ctx, b.name, b.key(key), src, minio.PutObjectOptions{ContentType: "application/octet-stream"})
	return err
}

func (b *bucket) Remove(ctx context.Context, key string) error {
	err := known(b.c.Client.RemoveObject(ctx, b.name, b.key(key), minio.RemoveObjectOptions{}))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func (b *bucket) RemoveAll(ctx context.Context, dir string) error {
	var g errgroup.Group
	g.SetLimit(s3Deletes)
	err := b.walk(ctx, dir, func(key string) error {
		g.Go(func() error { return b.Remove(ctx, key) })
		return nil
	})
	return errors.Join(err, g.Wait())
}

func (b *bucket) walk(ctx context.Context, dir string, f func(key string) error) error {
	ctx, cancel := context.WithCancel(ctx) // ends the list when f fails
	defer cancel()
	root := b.prefix("")
	for o := range b.c.Client.ListObjects(ctx, b.name, minio.ListObjectsOptions{Prefix: b.prefix(dir), Recursive: true}) {
		if o.Err != nil {
			return o.Err
		}
		if strings.HasSuffix(o.Key, "/") { // a folder made by a console
			continue
		}
		if err := f(strings.TrimPrefix(o.Key, root)); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func (b *bucket) Range(ctx context.Context, key string, at, length int64) ([]byte, error) {
	var opts minio.GetObjectOptions
	if err := opts.SetRange(at, at+length-1); err != nil {
		return nil, err
	}
	body, _, _, err := b.c.GetObject(ctx, b.name, b.key(key), opts)
	if err != nil {
		return nil, known(err)
	}
	defer body.Close()
	out := make([]byte, length)
	_, err = io.ReadFull(body, out)
	return out, err
}

func (b *bucket) Open(ctx context.Context, key string) (File, error) {
	o := &object{ctx: ctx, b: b, key: b.key(key)}
	body, info, _, err := b.c.GetObject(ctx, b.name, o.key, minio.GetObjectOptions{})
	if err != nil {
		return nil, known(err)
	}
	o.body, o.info = body, info
	return o, nil
}

// object reads a file of a bucket. A position only becomes a request when something is read there.
type object struct {
	ctx  context.Context
	b    *bucket
	key  string
	info minio.ObjectInfo

	at     int64 // the position of Read
	body   io.ReadCloser
	bodyAt int64

	mu    sync.Mutex
	block []byte
	have  int64 // where the block begins
}

func (o *object) Size() int64        { return o.info.Size }
func (o *object) ModTime() time.Time { return o.info.LastModified }

// from asks for a part of the same version of the file.
func (o *object) from(at, end int64) (io.ReadCloser, error) {
	var opts minio.GetObjectOptions
	if err := errors.Join(opts.SetRange(at, end-1), opts.SetMatchETag(o.info.ETag)); err != nil {
		return nil, err
	}
	body, _, _, err := o.b.c.GetObject(o.ctx, o.b.name, o.key, opts)
	return body, known(err)
}

func (o *object) Read(p []byte) (int, error) {
	if o.at >= o.info.Size {
		return 0, io.EOF
	}
	if o.body == nil || o.bodyAt != o.at {
		_ = o.Close()
		body, err := o.from(o.at, o.info.Size)
		if err != nil {
			return 0, err
		}
		o.body, o.bodyAt = body, o.at
	}
	n, err := o.body.Read(p)
	o.at += int64(n)
	o.bodyAt = o.at
	if err == io.EOF && o.at < o.info.Size {
		err = io.ErrUnexpectedEOF
	}
	return n, err
}

func (o *object) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekCurrent:
		offset += o.at
	case io.SeekEnd:
		offset += o.info.Size
	}
	if offset < 0 {
		return 0, errors.New("negative position")
	}
	o.at = offset
	return offset, nil
}

// ReadAt isn't used at the same time as Read.
func (o *object) ReadAt(p []byte, at int64) (n int, err error) {
	if at < 0 {
		return 0, errors.New("negative position")
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	_ = o.Close() // the whole file, which Open asked for and nobody reads
	for n < len(p) {
		if at >= o.info.Size {
			return n, io.EOF
		}
		if start := at - at%blockSize; o.block == nil || o.have != start {
			body, err := o.from(start, min(start+blockSize, o.info.Size))
			if err != nil {
				return n, err
			}
			block := make([]byte, min(blockSize, o.info.Size-start))
			_, err = io.ReadFull(body, block)
			body.Close()
			if err != nil {
				return n, err
			}
			o.block, o.have = block, start
		}
		m := copy(p[n:], o.block[at-o.have:])
		n, at = n+m, at+int64(m)
	}
	return n, nil
}

func (o *object) Close() error {
	if o.body == nil {
		return nil
	}
	err := o.body.Close()
	o.body = nil
	return err
}
