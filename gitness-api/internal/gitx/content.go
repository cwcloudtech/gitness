package gitx

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Heads gives the first bytes of each blob, in the order of the ids, with a single git command.
func (r Repo) Heads(ctx context.Context, ids []string, limit int64, each func(i int, head []byte)) error {
	if r.Native != nil {
		return r.native().each(ctx, ids, func(i int, data []byte) error { each(i, data[:min(int64(len(data)), limit)]); return nil })
	}
	if len(ids) == 0 {
		return nil
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := r.Command(ctx, nil, "cat-file", "--batch")
	cmd.Stdin = strings.NewReader(strings.Join(ids, "\n") + "\n")
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	err = readHeads(bufio.NewReaderSize(out, 64<<10), len(ids), limit, each)
	if err != nil {
		cancel()
		_ = cmd.Wait()
		return err
	}
	return cmd.Wait()
}

func readHeads(in *bufio.Reader, count int, limit int64, each func(i int, head []byte)) error {
	for i := range count {
		line, err := in.ReadString('\n')
		if err != nil {
			return err
		}
		if strings.HasSuffix(line, " missing\n") {
			continue
		}
		var id, kind string
		var size int64
		if _, err := fmt.Sscanf(line, "%s %s %d", &id, &kind, &size); err != nil {
			return fmt.Errorf("cat-file: %q: %w", line, err)
		}
		head, err := io.ReadAll(io.LimitReader(in, min(size, limit)))
		if err != nil {
			return err
		}
		if _, err := io.CopyN(io.Discard, in, size-int64(len(head))+1); err != nil {
			return err
		}
		each(i, head)
	}
	return nil
}

// Attributes reads the .gitattributes of a commit: path → name → value, without what isn't specified.
func (r Repo) Attributes(ctx context.Context, sha string, paths []string, names ...string) (map[string]map[string]string, error) {
	if r.Native != nil {
		root, err := r.rootOf(ctx, sha)
		if err != nil {
			return nil, err
		}
		out, err := r.native().Attributes(ctx, root, paths, names...)
		return out, nativeError(err)
	}
	// An index of its own: every version of git can read the attributes of an index, and only the
	// recent ones the ones of a commit.
	dir, err := os.MkdirTemp("", "gitness-attr-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	env := []string{"GIT_INDEX_FILE=" + filepath.Join(dir, "index")}
	if _, err := r.run(ctx, nil, env, "read-tree", sha); err != nil {
		return nil, err
	}
	in := strings.NewReader(strings.Join(paths, "\x00") + "\x00")
	raw, err := r.run(ctx, in, env, append([]string{"check-attr", "--cached", "--stdin", "-z"}, names...)...)
	if err != nil {
		return nil, err
	}
	out := map[string]map[string]string{}
	f := bytes.Split(raw, []byte{0})
	for i := 0; i+2 < len(f); i += 3 {
		path, value := string(f[i]), string(f[i+2])
		if value == "unspecified" {
			continue
		}
		if out[path] == nil {
			out[path] = map[string]string{}
		}
		out[path][string(f[i+1])] = value
	}
	return out, nil
}
