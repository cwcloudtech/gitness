package gitx

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"
)

// slowly is a client which takes its time.
type slowly struct {
	got  bytes.Buffer
	wait time.Duration
	err  error
}

func (s *slowly) Write(b []byte) (int, error) {
	time.Sleep(s.wait)
	if s.err != nil {
		return 0, s.err
	}
	return s.got.Write(b)
}

// A slow client gets everything, even long after the end of git.
func TestStream(t *testing.T) {
	ctx, r := context.Background(), Repo{Dir: "."}
	want, err := r.Git(ctx, "help", "-a")
	if err != nil || len(want) < 1000 {
		t.Fatal(len(want), err)
	}
	cmd, slow := r.Command(ctx, nil, "help", "-a"), &slowly{wait: 300 * time.Millisecond}
	cmd.WaitDelay = 20 * time.Millisecond
	if err := Stream(ctx, cmd, slow); err != nil || slow.got.Len() < len(want) {
		t.Errorf("%d bytes of %d, %v", slow.got.Len(), len(want), err)
	}
	gone := errors.New("gone")
	if err := Stream(ctx, r.Command(ctx, nil, "help", "-a"), &slowly{err: gone}); !errors.Is(err, gone) {
		t.Errorf("a client which leaves: %v", err)
	}
	if err := Stream(ctx, r.Command(ctx, nil, "cat-file", "blob", ZeroSHA), &slowly{}); err == nil {
		t.Error("the failure of git isn't told")
	}
	ctx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	cmd = r.Command(ctx, nil, "hash-object", "--stdin") // waits for its input
	in, _ := cmd.StdinPipe()
	defer in.Close()
	if start := time.Now(); Stream(ctx, cmd, &slowly{}) == nil || time.Since(start) > 3*time.Second {
		t.Error("the end of the request doesn't stop git")
	}
}
