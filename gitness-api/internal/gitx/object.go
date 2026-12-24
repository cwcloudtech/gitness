package gitx

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"context"
	"crypto/sha1" // #nosec G505 -- the ids of git
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// ObjectID is the id git gives to an object.
func ObjectID(kind string, data []byte) string {
	h := sha1.New() // #nosec G401 -- the ids of git
	_, _ = fmt.Fprintf(h, "%s %d\x00", kind, len(data))
	_, _ = h.Write(data)
	return hex.EncodeToString(h.Sum(nil))
}

// WriteObject adds an object to the repository, without starting git.
func (r Repo) WriteObject(kind string, data []byte) (string, error) {
	sha := ObjectID(kind, data)
	dir := filepath.Join(r.Dir, "objects", sha[:2])
	path := filepath.Join(dir, sha[2:])
	if _, err := os.Stat(path); err == nil {
		return sha, nil
	}
	if err := os.MkdirAll(dir, 0o2770); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, "tmp_obj_")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	z, _ := zlib.NewWriterLevel(f, zlib.BestSpeed)
	_, err = fmt.Fprintf(z, "%s %d\x00", kind, len(data))
	if err == nil {
		_, err = z.Write(data)
	}
	for _, step := range []func() error{z.Close, func() error { return f.Chmod(0o440) }, f.Close} {
		if e := step(); err == nil {
			err = e
		}
	}
	if err != nil {
		return "", err
	}
	return sha, os.Rename(f.Name(), path)
}

// Objects reads many objects with a single git command.
type Objects struct {
	cmd *exec.Cmd
	in  io.WriteCloser
	out *bufio.Reader
	// asked are the objects whose content comes, in this order.
	asked []string
	wrote chan struct{}
	end   context.CancelFunc
}

// Objects opens the reader, to close at the end.
func (r Repo) Objects(ctx context.Context) (*Objects, error) {
	ctx, cancel := context.WithCancel(ctx)
	o := &Objects{cmd: r.Command(ctx, nil, "cat-file", "--batch"), end: cancel}
	out, err := o.cmd.StdoutPipe()
	if err == nil {
		o.in, err = o.cmd.StdinPipe()
	}
	if err == nil {
		err = o.cmd.Start()
	}
	if err != nil {
		cancel()
		return nil, err
	}
	o.out = bufio.NewReaderSize(out, 64<<10)
	return o, nil
}

// Ask asks for objects at once, without waiting for each one: Read then gives them, in this order.
func (o *Objects) Ask(shas ...string) {
	if o.wrote != nil {
		<-o.wrote
	}
	o.asked, o.wrote = shas, make(chan struct{})
	go func(done chan struct{}) {
		defer close(done)
		_, _ = io.WriteString(o.in, strings.Join(shas, "\n")+"\n") // Read sees the error
	}(o.wrote)
}

// Read gives the type and the content of an object.
func (o *Objects) Read(sha string) (kind string, data []byte, err error) {
	if !IsSHA(sha) {
		return "", nil, ErrNotFound
	}
	if len(o.asked) > 0 {
		if o.asked[0] != sha {
			return "", nil, fmt.Errorf("cat-file: %s was asked before %s", o.asked[0], sha)
		}
		o.asked = o.asked[1:]
	} else {
		if o.wrote != nil {
			<-o.wrote
		}
		if _, err := io.WriteString(o.in, sha+"\n"); err != nil {
			return "", nil, err
		}
	}
	line, err := o.out.ReadString('\n')
	if err != nil {
		return "", nil, err
	}
	if strings.HasSuffix(line, " missing\n") {
		return "", nil, ErrNotFound
	}
	var id string
	var size int64
	if _, err := fmt.Sscanf(line, "%s %s %d", &id, &kind, &size); err != nil {
		return "", nil, fmt.Errorf("cat-file: %q: %w", line, err)
	}
	var b bytes.Buffer
	if _, err := io.CopyN(&b, o.out, size+1); err != nil {
		return "", nil, err
	}
	return kind, b.Bytes()[:size:size], nil
}

// Close stops git.
func (o *Objects) Close() {
	_ = o.in.Close()
	o.end()
	_ = o.cmd.Wait()
}
