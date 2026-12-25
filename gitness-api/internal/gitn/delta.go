package gitn

import (
	"encoding/binary"
	"errors"
)

var errDelta = errors.New("damaged delta")

func length(b []byte) (n int, rest []byte) {
	v, used := binary.Uvarint(b) // the same writing as git's
	if used <= 0 || v > 1<<40 {
		return -1, nil
	}
	return int(v), b[used:] // #nosec G115 -- bounded
}

// Patch makes an object from the one it's a delta of.
func Patch(base, delta []byte) ([]byte, error) {
	from, delta := length(delta)
	size, delta := length(delta)
	if from != len(base) || size < 0 {
		return nil, errDelta
	}
	out := make([]byte, 0, min(size, 1<<26))
	for len(delta) > 0 {
		op := delta[0]
		delta = delta[1:]
		if op&0x80 == 0 { // new bytes
			if op == 0 || int(op) > len(delta) {
				return nil, errDelta
			}
			out, delta = append(out, delta[:op]...), delta[op:]
			continue
		}
		at, n := 0, 0
		for i := range 7 {
			if op&(1<<i) == 0 {
				continue
			}
			if len(delta) == 0 {
				return nil, errDelta
			}
			if i < 4 {
				at |= int(delta[0]) << (8 * i)
			} else {
				n |= int(delta[0]) << (8 * (i - 4))
			}
			delta = delta[1:]
		}
		if n == 0 {
			n = 0x10000
		}
		if at+n > len(base) || len(out)+n > size {
			return nil, errDelta
		}
		out = append(out, base[at:at+n]...)
	}
	if len(out) != size {
		return nil, errDelta
	}
	return out, nil
}

const block = 16

// Index finds what an object has in common with others.
type Index struct {
	base   []byte
	blocks map[[block]byte]int
}

// NewIndex prepares an object to be the base of deltas.
func NewIndex(base []byte) *Index {
	x := &Index{base, make(map[[block]byte]int, len(base)/block)}
	for i := (len(base)/block - 1) * block; i >= 0; i -= block { // the first of the same blocks wins
		x.blocks[[block]byte(base[i:])] = i
	}
	return x
}

// Delta writes an object from the base. nil when it takes more than limit.
func (x *Index) Delta(data []byte, limit int) []byte {
	out := binary.AppendUvarint(binary.AppendUvarint(nil, uint64(len(x.base))), uint64(len(data)))
	fresh := 0 // the first byte which isn't written yet
	flush := func(to int) {
		for fresh < to {
			n := min(to-fresh, 127)
			out = append(append(out, byte(n)), data[fresh:fresh+n]...) // #nosec G115 -- 127 at most
			fresh += n
		}
	}
	for i := 0; i+block <= len(data); {
		if len(out)+i-fresh > limit {
			return nil
		}
		at, ok := x.blocks[[block]byte(data[i:])]
		if !ok {
			i++
			continue
		}
		n := block
		for at+n < len(x.base) && i+n < len(data) && x.base[at+n] == data[i+n] {
			n++
		}
		for at > 0 && i > fresh && x.base[at-1] == data[i-1] {
			at, i, n = at-1, i-1, n+1
		}
		flush(i)
		i += n
		fresh = i
		for n > 0 {
			k := min(n, 0xffff)
			head, op := len(out), byte(0x80)
			out = append(out, 0)
			for j := range 4 {
				if b := byte(at >> (8 * j)); b != 0 { // #nosec G115 -- one byte of it
					op, out = op|1<<j, append(out, b)
				}
			}
			for j := range 2 {
				if b := byte(k >> (8 * j)); b != 0 { // #nosec G115 -- one byte of it
					op, out = op|1<<(4+j), append(out, b)
				}
			}
			out[head] = op
			at, n = at+k, n-k
		}
	}
	flush(len(data))
	if len(out) > limit {
		return nil
	}
	return out
}
