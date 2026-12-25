package gitserver

import (
	"bufio"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The lines of the protocol of git begin with their length. Some have only a special one.
const (
	line = iota
	flush
	delimiter
	theEnd
)

const (
	bigPacket  = 65520
	oldPacket  = 1000 // of the clients which don't know side-band-64k
	aliveAfter = 5 * time.Second
)

type packets struct{ in *bufio.Reader }

// next reads a packet, without the end of its line.
func (p packets) next() (kind int, text string, err error) {
	var head [4]byte
	if _, err := io.ReadFull(p.in, head[:]); err != nil {
		return 0, "", err
	}
	n, err := strconv.ParseUint(string(head[:]), 16, 16)
	if err != nil || n == 3 {
		return 0, "", fmt.Errorf("bad packet %q", head)
	}
	switch n {
	case 0:
		return flush, "", nil
	case 1:
		return delimiter, "", nil
	case 2:
		return theEnd, "", nil
	}
	b := make([]byte, n-4)
	if _, err := io.ReadFull(p.in, b); err != nil {
		return 0, "", err
	}
	return line, strings.TrimSuffix(string(b), "\n"), nil
}

// answer writes packets, and the content of a pack beside the messages.
type answer struct {
	mu   sync.Mutex
	w    io.Writer
	err  error
	last time.Time
	// size of the packets of the bands, 0 when the client has none
	band int
}

func (a *answer) write(b []byte) {
	if a.err == nil {
		_, a.err = a.w.Write(b)
		a.last = time.Now()
	}
}

func (a *answer) raw(text string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.write([]byte(text))
}

func packet(text string) string { return fmt.Sprintf("%04x%s", len(text)+4, text) }

func (a *answer) line(format string, args ...any) { a.raw(packet(fmt.Sprintf(format, args...) + "\n")) }
func (a *answer) flush()                          { a.raw("0000") }

// on writes in a band: 1 for the content, 2 for the messages.
func (a *answer) on(band byte, b []byte) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.band == 0 {
		if band == 1 {
			a.write(b)
		}
		return
	}
	for len(b) > 0 {
		n := min(len(b), a.band-5)
		a.write(append([]byte(fmt.Sprintf("%04x%c", n+5, band)), b[:n]...))
		b = b[n:]
	}
}

// content is the first band.
type content struct{ a *answer }

func (c content) Write(b []byte) (int, error) {
	c.a.on(1, b)
	return len(b), c.a.err
}

func (a *answer) say(text string) { a.on(2, []byte(text)) }

// alive writes something when nothing was for some seconds: the proxies and the clients wait longer.
func (a *answer) alive() (stop func()) {
	if a.band == 0 {
		return func() {}
	}
	done := make(chan struct{})
	var end sync.WaitGroup
	end.Go(func() {
		t := time.NewTicker(aliveAfter)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				a.mu.Lock()
				if time.Since(a.last) >= aliveAfter {
					a.write([]byte("0005\x01"))
				}
				a.mu.Unlock()
			}
		}
	})
	return func() { close(done); end.Wait() }
}

// copyPack copies a pack, and stops at its end: someone who pushes with SSH doesn't close the connection.
func copyPack(w io.Writer, in *bufio.Reader) error {
	r := &tee{in: in, w: bufio.NewWriterSize(w, 64<<10)}
	var head [12]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return err
	}
	if string(head[:4]) != "PACK" {
		return errors.New("not a pack")
	}
	var z io.ReadCloser
	for range binary.BigEndian.Uint32(head[8:]) {
		b, err := r.ReadByte()
		if err != nil {
			return err
		}
		kind := b >> 4 & 7
		for b&0x80 != 0 {
			if b, err = r.ReadByte(); err != nil {
				return err
			}
		}
		switch kind {
		case 6:
			for b = 0x80; b&0x80 != 0; {
				if b, err = r.ReadByte(); err != nil {
					return err
				}
			}
		case 7:
			var base [20]byte
			if _, err := io.ReadFull(r, base[:]); err != nil {
				return err
			}
		}
		if z == nil {
			z, err = zlib.NewReader(r)
		} else {
			err = z.(zlib.Resetter).Reset(r, nil)
		}
		if err != nil {
			return err
		}
		if _, err := io.Copy(io.Discard, z); err != nil { // #nosec G110 -- nothing is kept
			return err
		}
	}
	var sum [20]byte
	if _, err := io.ReadFull(r, sum[:]); err != nil {
		return err
	}
	return errors.Join(r.err, r.w.Flush())
}

// tee copies what is read. It reads byte after byte when it's asked to, so that nothing after the pack is.
type tee struct {
	in  *bufio.Reader
	w   *bufio.Writer
	err error
}

func (t *tee) Read(b []byte) (int, error) {
	n, err := t.in.Read(b)
	if _, e := t.w.Write(b[:n]); e != nil {
		return n, e
	}
	return n, err
}

func (t *tee) ReadByte() (byte, error) {
	b, err := t.in.ReadByte()
	if err == nil {
		err = t.w.WriteByte(b)
	}
	return b, err
}
