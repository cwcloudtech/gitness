package gitx

import (
	"bytes"
	"compress/zlib"
	"context"
	"crypto/sha1" // #nosec G505 -- the checksum of the packs of git
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

// CopyPrefix begins the names of the files gitness adds to a repository which is a copy.
const CopyPrefix = "gitness-copy"

// packMemory is what a pack takes in memory before it goes to a file.
const packMemory = 4 << 20

var packKinds = map[string]byte{"commit": 1, "tree": 2, "blob": 3, "tag": 4}

// Pack is a finished pack: in memory, or in a file when it's big.
type Pack struct {
	Data []byte
	File string
	Size int64
}

// Discard removes its file.
func (p *Pack) Discard() {
	if p.File != "" {
		_ = os.Remove(p.File)
	}
}

// PackWriter makes a pack from objects, without starting git. They are compressed, but not compared.
type PackWriter struct {
	dir   string
	seen  map[string]bool
	mem   bytes.Buffer
	file  *os.File
	size  int64
	count uint32
}

// NewPackWriter makes a pack, whose file is in dir when there's one.
func NewPackWriter(dir string) *PackWriter { return &PackWriter{dir: dir, seen: map[string]bool{}} }

func (w *PackWriter) Write(b []byte) (int, error) {
	w.size += int64(len(b))
	if w.file != nil {
		return w.file.Write(b)
	}
	if w.mem.Len()+len(b) <= packMemory {
		return w.mem.Write(b)
	}
	f, err := os.CreateTemp(w.dir, CopyPrefix+"-pack-*")
	if err != nil {
		return 0, err
	}
	w.file = f
	if _, err := f.Write(w.mem.Bytes()); err != nil {
		return 0, err
	}
	w.mem = bytes.Buffer{}
	return f.Write(b)
}

func packHeader(count uint32) []byte {
	return binary.BigEndian.AppendUint32([]byte("PACK\x00\x00\x00\x02"), count)
}

// Empty reports that nothing was added.
func (w *PackWriter) Empty() bool { return w == nil || w.count == 0 }

// Add adds an object.
func (w *PackWriter) Add(kind, sha string, data []byte) error {
	if w.seen[sha] {
		return nil
	}
	w.seen[sha] = true
	if w.count == 0 {
		if _, err := w.Write(packHeader(0)); err != nil {
			return err
		}
	}
	w.count++
	n := len(data)
	head := []byte{packKinds[kind]<<4 | byte(n&15)}
	for n >>= 4; n > 0; n >>= 7 {
		head[len(head)-1] |= 0x80
		head = append(head, byte(n&0x7f))
	}
	if _, err := w.Write(head); err != nil {
		return err
	}
	z, _ := zlib.NewWriterLevel(w, zlib.BestSpeed)
	_, err := z.Write(data)
	return errors.Join(err, z.Close())
}

// Finish gives the pack.
func (w *PackWriter) Finish() (*Pack, error) {
	h := sha1.New() // #nosec G401 -- the checksum of the packs of git
	if w.file == nil {
		data := w.mem.Bytes()
		copy(data, packHeader(w.count))
		_, _ = h.Write(data)
		data = h.Sum(data)
		return &Pack{Data: data, Size: int64(len(data))}, nil
	}
	p := &Pack{File: w.file.Name(), Size: w.size + sha1.Size}
	_, err := w.file.WriteAt(packHeader(w.count), 0)
	if err == nil {
		_, err = w.file.Seek(0, io.SeekStart)
	}
	if err == nil {
		_, err = io.Copy(h, w.file)
	}
	if err == nil {
		_, err = w.file.Write(h.Sum(nil))
	}
	if err = errors.Join(err, w.file.Close()); err != nil {
		p.Discard()
		return nil, err
	}
	return p, nil
}

// Abandon forgets what was added.
func (w *PackWriter) Abandon() {
	if w != nil && w.file != nil {
		_ = w.file.Close()
		_ = os.Remove(w.file.Name())
	}
}

// errDelta is a pack git has to read.
var errDelta = errors.New("the pack has deltas")

// AddPack adds the objects of a small pack.
func (r Repo) AddPack(ctx context.Context, data []byte) error {
	err := r.unpack(data)
	if errors.Is(err, errDelta) {
		_, err = r.run(ctx, bytes.NewReader(data), nil, "unpack-objects", "-q")
	}
	return err
}

func (r Repo) unpack(data []byte) error {
	const head = 12
	if len(data) < head+sha1.Size || !bytes.HasPrefix(data, []byte("PACK\x00\x00\x00\x02")) {
		return errors.New("damaged pack")
	}
	body := data[:len(data)-sha1.Size]
	if sum := sha1.Sum(body); !bytes.Equal(sum[:], data[len(body):]) { // #nosec G401 -- the checksum of the packs of git
		return errors.New("damaged pack: wrong checksum")
	}
	type object struct {
		kind string
		data []byte
	}
	var list []object
	in := bytes.NewReader(body[head:])
	for range binary.BigEndian.Uint32(data[8:head]) {
		b, err := in.ReadByte()
		if err != nil {
			return err
		}
		code, size := b>>4&7, int64(b&15)
		for shift := 4; b&0x80 != 0 && shift < 60; shift += 7 {
			if b, err = in.ReadByte(); err != nil {
				return err
			}
			size |= int64(b&0x7f) << shift
		}
		kind := ""
		for k, c := range packKinds {
			if c == code {
				kind = k
			}
		}
		if kind == "" {
			return errDelta
		}
		z, err := zlib.NewReader(in) // reads byte after byte: it stops at the end of the object
		if err != nil {
			return err
		}
		content, err := io.ReadAll(io.LimitReader(z, size+1))
		if err != nil {
			return err
		}
		if int64(len(content)) != size {
			return errors.New("damaged pack: wrong size")
		}
		list = append(list, object{kind, content})
	}
	for _, o := range list {
		if _, err := r.WriteObject(o.kind, o.data); err != nil {
			return err
		}
	}
	return nil
}

// IndexPack adds a pack as it is.
func (r Repo) IndexPack(ctx context.Context, in io.Reader) error {
	_, err := r.run(ctx, in, nil, "index-pack", "--stdin")
	return err
}

// PackObjects makes a pack of these objects, which needs no other one. env may give access to the ones of a push.
func (r Repo) PackObjects(ctx context.Context, env, shas []string) (*Pack, error) {
	if err := r.Ready(ctx); err != nil {
		return nil, err
	}
	w := NewPackWriter(r.Dir)
	cmd := r.Copied().Command(ctx, env, "pack-objects", "--stdout", "-q", "--delta-base-offset", "--threads=2")
	var stderr bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader(strings.Join(shas, "\n")+"\n"), w, &stderr
	if err := cmd.Run(); err != nil {
		w.Abandon()
		return nil, &Error{Args: []string{"pack-objects"}, Stderr: stderr.String(), Err: err}
	}
	if w.file == nil {
		return &Pack{Data: w.mem.Bytes(), Size: w.size}, nil
	}
	return &Pack{File: w.file.Name(), Size: w.size}, w.file.Close()
}

// NewObjects are the objects of commits or tags which no reference has yet.
func (r Repo) NewObjects(ctx context.Context, env, shas []string) ([]string, error) {
	args := append(append([]string{"rev-list", "--objects", "--no-object-names"}, shas...), "--not", "--all")
	out, err := r.run(ctx, nil, env, args...)
	return strings.Fields(string(out)), err
}

// AllObjects are the ids of everything, even what no reference has.
func (r Repo) AllObjects(ctx context.Context) ([]string, error) {
	out, err := r.Git(ctx, "cat-file", "--batch-all-objects", "--unordered", "--batch-check=%(objectname)")
	return strings.Fields(out), err
}

// State is all the references, and HEAD, as SetRefs takes them.
func (r Repo) State(ctx context.Context) (map[string]*string, error) {
	l, err := r.RefMap(ctx, "refs/")
	if err != nil {
		return nil, err
	}
	out := map[string]*string{}
	for name, sha := range l {
		out["refs/"+name] = &sha
	}
	if head := r.DefaultBranch(ctx); head != "" {
		head = headPrefix + head
		out["HEAD"] = &head
	}
	return out, nil
}

const headPrefix = "ref: refs/heads/"

// SetRefs gives their values to references, whatever they are: nil deletes one. complete deletes
// all the others too.
func (r Repo) SetRefs(ctx context.Context, refs map[string]*string, complete bool) error {
	if !complete && len(refs) <= 100 && r.files() {
		var err error
		if refs, err = r.setFiles(ctx, refs); err != nil || len(refs) == 0 {
			return err
		}
	}
	list := complete || len(refs) > 100
	for name, sha := range refs {
		list = list || sha == nil || name == "HEAD"
	}
	now := map[string]*string{}
	if list {
		var err error
		if now, err = r.State(ctx); err != nil {
			return err
		}
	}
	var gone, moved bytes.Buffer
	for name := range now {
		to, ok := refs[name]
		if name != "HEAD" && (ok && to == nil || !ok && complete) {
			gone.WriteString("delete " + name + "\x00\x00")
		}
	}
	names := []string{}
	for name, sha := range refs {
		if sha != nil && (now[name] == nil || *now[name] != *sha) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	for _, name := range names {
		if head, ok := strings.CutPrefix(*refs[name], headPrefix); ok {
			if err := r.SetDefaultBranch(ctx, head); err != nil {
				return err
			}
			continue
		}
		moved.WriteString("update " + name + "\x00" + *refs[name] + "\x00\x00")
	}
	// Two steps: a branch may take the name of a directory of the ones which go.
	for _, in := range []*bytes.Buffer{&gone, &moved} {
		if in.Len() == 0 {
			continue
		}
		if _, err := r.run(ctx, in, nil, "update-ref", "-z", "--stdin"); err != nil {
			return err
		}
	}
	return nil
}

// setFiles is SetRefs for the ones which are files: listing them all, for the few which move, would
// be slow in a large repository. It gives back the others.
func (r Repo) setFiles(ctx context.Context, refs map[string]*string) (left map[string]*string, err error) {
	left = map[string]*string{}
	var packed []byte
	for name, sha := range refs {
		if sha != nil {
			continue
		}
		if packed == nil {
			if packed, err = os.ReadFile(filepath.Join(r.Dir, "packed-refs")); err != nil && !os.IsNotExist(err) { // #nosec G304 -- a fixed name in the repository
				return nil, err
			}
			packed = append(packed, '\n')
		}
		if !strings.HasPrefix(name, "refs/") || !filepath.IsLocal(name) || bytes.Contains(packed, []byte(" "+name+"\n")) {
			left[name] = nil
		} else if err := os.Remove(filepath.Join(r.Dir, filepath.FromSlash(name))); err != nil && !os.IsNotExist(err) && !errors.Is(err, syscall.ENOTDIR) {
			left[name] = nil
		}
	}
	for name, sha := range refs {
		switch {
		case sha == nil:
		case strings.HasPrefix(name, keepPrefix):
			if err := r.Keep(ctx, *sha); err != nil {
				return nil, err
			}
		case IsSHA(*sha) && strings.HasPrefix(name, "refs/heads/"):
			if done, err := r.putRef(name, *sha, true); err != nil {
				return nil, err
			} else if !done {
				left[name] = sha
			}
		default:
			left[name] = sha
		}
	}
	return left, nil
}
