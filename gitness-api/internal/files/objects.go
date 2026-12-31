package files

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
)

const (
	// streamHead is what is read before a file is sent: a smaller one takes a single request.
	streamHead = 1 << 20
	// streamPart is what each file being received takes in memory. S3 has 10,000 parts at most: 160 GB.
	streamPart = 16 << 20
	// maxCopy is what S3 copies at once.
	maxCopy = 5 << 30
)

// ErrRefused is a bucket which refuses its key.
var ErrRefused = errors.New("the bucket refuses the key")

// Objects is a bucket, with what the disk doesn't have.
type Objects interface {
	Store
	// Stat reads what is known of a file.
	Stat(ctx context.Context, key string) (*Object, error)
	// Read reads a small file, up to max.
	Read(ctx context.Context, key string, max int64) ([]byte, *Object, error)
	// Stream writes a file while it's received. Nothing is written when the reader fails before its end.
	Stream(ctx context.Context, key string, r io.Reader, contentType string) error
	// Copy is done by the bucket itself.
	Copy(ctx context.Context, from, to string) error
	// List gives the files of a directory in the order of their names, from the one which follows after.
	List(ctx context.Context, dir, after string, f func(Object) error) error
}

// Object is a file of a bucket. List doesn't know its type.
type Object struct {
	Key, Type, ETag string
	Size            int64
	ModTime         time.Time
}

// refused tells a missing file and a wrong key.
func refused(err error) error {
	if err == nil {
		return nil
	}
	switch minio.ToErrorResponse(err).Code {
	case minio.AccessDenied, minio.InvalidAccessKeyID, minio.SignatureDoesNotMatch:
		return fmt.Errorf("%w: %w", ErrRefused, err)
	}
	return known(err)
}

func (b *bucket) object(o minio.ObjectInfo) Object {
	return Object{Key: strings.TrimPrefix(o.Key, b.prefix("")), Type: o.ContentType, ETag: o.ETag, Size: o.Size, ModTime: o.LastModified}
}

func (b *bucket) Stat(ctx context.Context, key string) (*Object, error) {
	info, err := b.c.Client.StatObject(ctx, b.name, b.key(key), minio.StatObjectOptions{})
	if err != nil {
		return nil, refused(err)
	}
	info.Key = b.key(key)
	o := b.object(info)
	return &o, nil
}

func (b *bucket) Read(ctx context.Context, key string, max int64) ([]byte, *Object, error) {
	body, info, _, err := b.c.GetObject(ctx, b.name, b.key(key), minio.GetObjectOptions{})
	if err != nil {
		return nil, nil, refused(err)
	}
	defer func() { _ = body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(body, max+1))
	if err != nil {
		return nil, nil, err
	}
	if int64(len(raw)) > max {
		return nil, nil, fmt.Errorf("%s is too large", b.place(key))
	}
	info.Key = b.key(key)
	o := b.object(info)
	return raw, &o, nil
}

// whole says that a file was cut. Else its end would look like the one of a file which is only smaller.
type whole struct{ r io.Reader }

func (w whole) Read(p []byte) (int, error) {
	n, err := w.r.Read(p)
	if errors.Is(err, io.ErrUnexpectedEOF) {
		err = ErrCut
	}
	return n, err
}

func (b *bucket) Stream(ctx context.Context, key string, r io.Reader, contentType string) error {
	r = whole{r}
	head := make([]byte, streamHead)
	n, err := io.ReadFull(r, head)
	opts := minio.PutObjectOptions{ContentType: contentType, PartSize: streamPart}
	switch {
	case err == nil:
		_, err = b.c.Client.PutObject(ctx, b.name, b.key(key), io.MultiReader(bytes.NewReader(head), r), -1, opts)
	case errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF):
		_, err = b.c.Client.PutObject(ctx, b.name, b.key(key), bytes.NewReader(head[:n]), int64(n), opts)
	}
	return refused(err)
}

func (b *bucket) Copy(ctx context.Context, from, to string) error {
	o, err := b.Stat(ctx, from)
	if err != nil {
		return err
	}
	src, dst := minio.CopySrcOptions{Bucket: b.name, Object: b.key(from)}, minio.CopyDestOptions{Bucket: b.name, Object: b.key(to)}
	if o.Size > maxCopy {
		_, err = b.c.ComposeObject(ctx, dst, src)
	} else {
		_, err = b.c.Client.CopyObject(ctx, dst, src)
	}
	return refused(err)
}

func (b *bucket) List(ctx context.Context, dir, after string, f func(Object) error) error {
	ctx, cancel := context.WithCancel(ctx) // ends the list when f fails
	defer cancel()
	o := minio.ListObjectsOptions{Prefix: b.prefix(dir), Recursive: true}
	if after != "" {
		o.StartAfter = b.key(after)
	}
	for x := range b.c.Client.ListObjects(ctx, b.name, o) {
		if x.Err != nil {
			return refused(x.Err)
		}
		if strings.HasSuffix(x.Key, "/") { // a folder made by a console
			continue
		}
		if err := f(b.object(x)); err != nil {
			return err
		}
	}
	return ctx.Err()
}
