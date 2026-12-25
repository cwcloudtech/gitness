package gitn

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"math/rand/v2"
	"strings"
	"sync"
	"testing"
)

// What git and Gitness have compressed is read back, whatever the level, and a damaged object is an error,
// which doesn't disturb the next ones.
func TestUnzip(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	noise := make([]byte, 300_000)
	for i := range noise {
		noise[i] = byte(r.Uint32())
	}
	text := []byte(strings.Repeat("static int tcp_v4_rcv(struct sk_buff *skb);\n", 9000))
	var g sync.WaitGroup
	for i, want := range [][]byte{nil, []byte("x"), text, noise, append(bytes.Clone(text), noise...)} {
		for _, level := range []int{zlib.NoCompression, zlib.HuffmanOnly, zlib.BestSpeed, zlib.DefaultCompression, zlib.BestCompression} {
			var b bytes.Buffer
			w, err := zlib.NewWriterLevel(&b, level)
			if err == nil {
				_, err = w.Write(want)
			}
			if err == nil {
				err = w.Close()
			}
			if err != nil {
				t.Fatal(err)
			}
			g.Go(func() {
				name, z := fmt.Sprintf("%d at level %d", i, level), b.Bytes()
				for _, size := range []int64{int64(len(want)), 0, -1, 10} {
					if got, err := Unzip(z, size); err != nil || !bytes.Equal(got, want) {
						t.Errorf("%s: %d bytes, %v", name, len(got), err)
					}
				}
				if _, err := Unzip(z[:len(z)-1], int64(len(want))); err == nil {
					t.Errorf("%s: cut, without an error", name)
				}
				bad := bytes.Clone(z)
				bad[len(bad)-1]++
				if _, err := Unzip(bad, int64(len(want))); err == nil {
					t.Errorf("%s: damaged, without an error", name)
				}
			})
		}
	}
	g.Wait()
	if _, err := Unzip(nil, 0); err == nil {
		t.Error("nothing at all was read")
	}
}
