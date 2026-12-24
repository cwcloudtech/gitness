package scion

import (
	"bytes"
	"encoding/binary"
	"math"
	"slices"
	"strings"
)

// Mode is the type of an entry.
type Mode byte

// The modes.
const (
	File Mode = iota + 1
	Executable
	Symlink
	Dir
)

// Info is a file or a directory: what an entry points to.
type Info struct {
	Mode Mode
	ID   ID
	Size uint64
}

// Same compares two sides of a path: nil is an absent file.
func Same(a, b *Info) bool {
	return a == nil && b == nil || a != nil && b != nil && a.Mode == b.Mode && a.ID == b.ID
}

// Entry is a line of a tree.
type Entry struct {
	Name string
	Info
}

// Extension is a value the format doesn't know: only the even tags may be.
type Extension struct {
	Tag   uint64
	Value []byte
}

// The extensions of the changesets which come from git.
const (
	ExtGitCommit = 2
	ExtGitlinks  = 4
)

// Tree is a directory, sorted by name.
type Tree struct {
	Entries []Entry
	Ext     []Extension
}

// Time is a date with its time zone, in minutes.
type Time struct{ Seconds, Zone int64 }

// Meta is who made a change, when and why.
type Meta struct {
	Author        []byte
	AuthorTime    Time
	Committer     []byte // nil when absent
	CommitterTime *Time
	Creator       []byte
	Message       []byte
	Ext           []Extension
}

// Change is a line of a delta: File is nil for a deletion.
type Change struct {
	Path string
	File *Info
}

// Changeset is a revision of the repository.
type Changeset struct {
	Parents []ID
	Root    ID
	Meta    ID
	Change  ChangeID
	Delta   []Change
	Ext     []Extension
}

type encoder struct{ bytes.Buffer }

func (e *encoder) uint(v uint64)  { e.Write(binary.AppendUvarint(nil, v)) }
func (e *encoder) int(v int64)    { e.Write(binary.AppendVarint(nil, v)) }
func (e *encoder) bytes(b []byte) { e.uint(uint64(len(b))); e.Write(b) }
func (e *encoder) time(t Time)    { e.int(t.Seconds); e.int(t.Zone) }
func (e *encoder) info(i *Info)   { e.WriteByte(byte(i.Mode)); e.Write(i.ID[:]); e.uint(i.Size) }

func (e *encoder) ext(l []Extension) {
	e.uint(uint64(len(l)))
	for _, x := range l {
		e.uint(x.Tag)
		e.bytes(x.Value)
	}
}

// Encode is the canonical form, which the id is made from.
func (t *Tree) Encode() []byte {
	e := &encoder{}
	e.uint(1)
	e.uint(uint64(len(t.Entries)))
	for i := range t.Entries {
		e.bytes([]byte(t.Entries[i].Name))
		e.info(&t.Entries[i].Info)
	}
	e.ext(t.Ext)
	return e.Bytes()
}

// EmptyTree is the id of a tree without anything.
var EmptyTree = HashID(TreeKind, (&Tree{}).Encode())

// Encode is the canonical form.
func (m *Meta) Encode() []byte {
	e := &encoder{}
	e.uint(1)
	e.bytes(m.Author)
	e.time(m.AuthorTime)
	if m.Committer == nil {
		e.WriteByte(0)
	} else {
		e.WriteByte(1)
		e.bytes(m.Committer)
	}
	if m.CommitterTime == nil {
		e.WriteByte(0)
	} else {
		e.WriteByte(1)
		e.time(*m.CommitterTime)
	}
	e.bytes(m.Creator)
	e.bytes(m.Message)
	e.ext(m.Ext)
	return e.Bytes()
}

// Encode is the canonical form.
func (c *Changeset) Encode() []byte {
	e := &encoder{}
	e.uint(1)
	e.uint(uint64(len(c.Parents)))
	for _, p := range c.Parents {
		e.Write(p[:])
	}
	e.Write(c.Root[:])
	e.Write(c.Meta[:])
	e.Write(c.Change[:])
	e.uint(uint64(len(c.Delta)))
	for _, d := range c.Delta {
		e.bytes([]byte(d.Path))
		if d.File == nil {
			e.WriteByte(2)
			continue
		}
		e.WriteByte(1)
		e.info(d.File)
	}
	e.ext(c.Ext)
	return e.Bytes()
}

// decoder keeps the first error: what follows reads zeros.
type decoder struct {
	b   []byte
	err error
}

func (d *decoder) fail(subcode, text string) {
	if d.err == nil {
		d.err = Invalid(subcode, "%s", text)
	}
	d.b = nil
}

func (d *decoder) take(n uint64) []byte {
	if d.err != nil || n > uint64(len(d.b)) {
		d.fail("length_overrun", "the object is cut")
		return nil
	}
	out := d.b[:n:n]
	d.b = d.b[n:]
	return out
}

func (d *decoder) byte() byte {
	if b := d.take(1); len(b) == 1 {
		return b[0]
	}
	return 0
}

func (d *decoder) uint() uint64 {
	v, n := binary.Uvarint(d.b)
	switch {
	case d.err != nil:
		return 0
	case n == 0:
		d.fail("length_overrun", "the object is cut")
	case n < 0:
		d.fail("varint_overflow", "a number is too big")
	case n > 1 && d.b[n-1] == 0:
		d.fail("non_minimal_varint", "a number isn't minimally encoded")
	default:
		d.b = d.b[n:]
		return v
	}
	return 0
}

func (d *decoder) int() int64 {
	u := d.uint()
	v := int64(u >> 1) // #nosec G115 -- one bit less than the type
	if u&1 != 0 {
		v = ^v
	}
	return v
}

func (d *decoder) bytes() []byte { return bytes.Clone(append([]byte{}, d.take(d.uint())...)) }

func (d *decoder) count() uint64 {
	n := d.uint()
	if n > uint64(len(d.b)) { // each element has at least one byte
		d.fail("length_overrun", "the object is cut")
		return 0
	}
	return n
}

func (d *decoder) id(want Kind) (id ID) {
	b := d.take(uint64(len(id)))
	if d.err != nil {
		return id
	}
	id, err := ParseID(b)
	if err != nil {
		d.err = err
	} else if want != 0 && id.Kind() != want {
		d.fail("invalid_kind", "an id has the wrong kind")
	}
	return id
}

func (d *decoder) option() bool {
	b := d.byte()
	if b > 1 {
		d.fail("invalid_kind", "an option must be 0 or 1")
	}
	return b == 1
}

func (d *decoder) version() {
	if d.uint() != 1 && d.err == nil {
		d.fail("unknown_format_version", "unknown format version")
	}
}

func (d *decoder) time() Time { return Time{d.int(), d.int()} }

func (d *decoder) info() Info {
	i := Info{Mode: Mode(d.byte())}
	if d.err == nil && (i.Mode < File || i.Mode > Dir) {
		d.fail("invalid_mode", "unknown mode")
	}
	i.ID, i.Size = d.id(0), d.uint()
	if d.err == nil {
		d.err = i.check()
	}
	return i
}

// check returns a plain error: a nil *Error in the interface wouldn't be nil.
func (i Info) check() error {
	want := Blob
	if i.Mode == Dir {
		want = TreeKind
	}
	switch {
	case i.Mode < File || i.Mode > Dir:
		return Invalid("invalid_mode", "unknown mode %d", i.Mode)
	case i.ID.Kind() != want:
		return Invalid("invalid_kind", "an entry has an id of the wrong kind")
	case i.Mode == Dir && i.Size != 0:
		return Invalid("invalid_mode", "a directory has no size")
	}
	return nil
}

func (d *decoder) ext() []Extension {
	var out []Extension
	for n := d.count(); n > 0 && d.err == nil; n-- {
		x := Extension{d.uint(), d.bytes()}
		if d.err == nil && len(out) > 0 && x.Tag <= out[len(out)-1].Tag {
			d.fail("unsorted", "the extensions aren't sorted")
		}
		if d.err == nil && x.Tag%2 == 1 {
			d.fail("unknown_critical_extension", "unknown critical extension")
		}
		out = append(out, x)
	}
	return out
}

func (d *decoder) end() error {
	if d.err == nil && len(d.b) > 0 {
		d.fail("trailing_bytes", "the object has trailing bytes")
	}
	return d.err
}

// DecodeTree reads a canonical tree.
func DecodeTree(b []byte) (*Tree, error) {
	d, t := &decoder{b: b}, &Tree{}
	d.version()
	for n := d.count(); n > 0 && d.err == nil; n-- {
		e := Entry{Name: string(d.bytes())}
		if d.err == nil {
			d.err = checkName(e.Name)
		}
		e.Info = d.info()
		if d.err == nil && len(t.Entries) > 0 && e.Name <= t.Entries[len(t.Entries)-1].Name {
			d.fail("unsorted", "the entries of a tree aren't sorted")
		}
		t.Entries = append(t.Entries, e)
	}
	t.Ext = d.ext()
	return t, d.end()
}

// DecodeMeta reads a canonical meta.
func DecodeMeta(b []byte) (*Meta, error) {
	d, m := &decoder{b: b}, &Meta{}
	d.version()
	m.Author, m.AuthorTime = d.bytes(), d.time()
	if d.option() {
		m.Committer = d.bytes()
	}
	if d.option() {
		t := d.time()
		m.CommitterTime = &t
	}
	m.Creator, m.Message, m.Ext = d.bytes(), d.bytes(), d.ext()
	return m, d.end()
}

// DecodeChangeset reads a canonical changeset.
func DecodeChangeset(b []byte) (*Changeset, error) {
	d, c := &decoder{b: b}, &Changeset{}
	d.version()
	for n := d.count(); n > 0 && d.err == nil; n-- {
		p := d.id(ChangesetKind)
		if d.err == nil && slices.Contains(c.Parents, p) {
			d.fail("duplicate", "duplicate parent")
		}
		c.Parents = append(c.Parents, p)
	}
	c.Root, c.Meta = d.id(TreeKind), d.id(MetaKind)
	copy(c.Change[:], d.take(uint64(len(c.Change))))
	for n := d.count(); n > 0 && d.err == nil; n-- {
		x := Change{Path: string(d.bytes())}
		switch op := d.byte(); {
		case d.err != nil:
		case op == 1:
			i := d.info()
			x.File = &i
		case op != 2:
			d.fail("invalid_mode", "invalid delta operation")
		}
		if d.err == nil {
			d.err = x.check()
		}
		if d.err == nil && len(c.Delta) > 0 && x.Path <= c.Delta[len(c.Delta)-1].Path {
			d.fail("unsorted", "the paths of a delta aren't sorted")
		}
		c.Delta = append(c.Delta, x)
	}
	c.Ext = d.ext()
	return c, d.end()
}

// Find is the value of an extension.
func Find(l []Extension, tag uint64) []byte {
	for _, x := range l {
		if x.Tag == tag {
			return x.Value
		}
	}
	return nil
}

func checkName(s string) error {
	switch {
	case s == "" || len(s) > 255 || s == "." || s == "..":
		return Invalid("invalid_path", "a name is empty, too long, or a dot")
	case strings.ContainsAny(s, "\x00/"):
		return Invalid("invalid_path", "a name has a forbidden character")
	case strings.EqualFold(s, ".scion"):
		return Invalid("invalid_path", ".scion is reserved")
	}
	return nil
}

// CheckPath checks the path of a file or a directory: empty is the root.
func CheckPath(p string) error {
	if p == "" {
		return nil
	}
	if len(p) > 4096 {
		return Invalid("invalid_path", "a path is too long")
	}
	for name := range strings.SplitSeq(p, "/") {
		if err := checkName(name); err != nil {
			return err
		}
	}
	return nil
}

func (c Change) check() error {
	if c.Path == "" {
		return Invalid("invalid_path", "the path of a change is empty")
	}
	if err := CheckPath(c.Path); err != nil {
		return err
	}
	if c.File == nil {
		return nil
	}
	if c.File.Mode == Dir {
		return Invalid("invalid_mode", "a change is on a file")
	}
	return c.File.check()
}

// CheckDelta checks the shape of a delta.
func CheckDelta(delta []Change) error {
	if len(delta) > MaxDelta {
		return TooBig("max_delta_entries", MaxDelta, len(delta))
	}
	for i, c := range delta {
		if i > 0 && c.Path == delta[i-1].Path {
			return Invalid("delta_duplicate", "delta entry %d repeats the previous path", i)
		}
		if i > 0 && c.Path < delta[i-1].Path {
			return Invalid("delta_unsorted", "delta entry %d sorts before the previous path", i)
		}
		if err := c.check(); err != nil {
			return err
		}
	}
	return nil
}

// Get finds an entry by name.
func (t *Tree) Get(name string) *Info {
	i, ok := slices.BinarySearchFunc(t.Entries, name, func(e Entry, n string) int { return strings.Compare(e.Name, n) })
	if !ok {
		return nil
	}
	return &t.Entries[i].Info
}

func u32(n int) uint32 { return uint32(min(uint64(max(n, 0)), math.MaxUint32)) } // #nosec G115 -- bounded

// AppendUvarint adds a length to a value made by hand.
func AppendUvarint(b []byte, n int) []byte {
	return binary.AppendUvarint(b, uint64(max(n, 0))) // #nosec G115 -- a length
}
