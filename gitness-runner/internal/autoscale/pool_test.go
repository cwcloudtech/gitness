package autoscale

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gitness-runner/internal/config"

	"golang.org/x/crypto/ssh"
)

// sshServer accepts everyone, and answers 0 to each command.
func sshServer(t *testing.T) string {
	_, key, _ := ed25519.GenerateKey(rand.Reader)
	signer, _ := ssh.NewSignerFromKey(key)
	conf := &ssh.ServerConfig{NoClientAuth: true}
	conf.AddHostKey(signer)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				_, channels, requests, err := ssh.NewServerConn(conn, conf)
				if err != nil {
					return
				}
				go ssh.DiscardRequests(requests)
				for c := range channels {
					ch, in, _ := c.Accept()
					go func() {
						for r := range in {
							_ = r.Reply(true, nil)
							_, _ = ch.SendRequest("exit-status", false, []byte{0, 0, 0, 0})
							ch.Close()
						}
					}()
				}
			}()
		}
	}()
	return l.Addr().String()
}

func TestPool(t *testing.T) {
	dir := t.TempDir()
	conf := config.Config{SSH: config.SSH{Insecure: true, Timeout: 5 * time.Second, User: "u"}, Instance: config.Instance{
		Create: "touch " + dir + "/$GITNESS_INSTANCE_NAME; echo creating; echo " + sshServer(t), Remove: "rm " + dir + "/$GITNESS_INSTANCE_NAME", List: "ls " + dir,
		Ready: "true", Max: 2, Capacity: 2, MaxUse: 3, IdleTime: time.Hour, AcquireTimeout: 10 * time.Second, RemoveOnShutdown: true}}
	names := func() string {
		list, _ := filepath.Glob(dir + "/*")
		return strings.Join(list, " ")
	}
	for _, n := range []string{"gitness-s-1-old", "someone-else"} {
		if err := os.WriteFile(filepath.Join(dir, n), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	p, err := New(conf, "s_1")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); p.Run(ctx) }()

	// 12 jobs, 4 at once: 3 for each machine.
	var wg sync.WaitGroup
	var mu sync.Mutex
	used, running, most := map[string]int{}, 0, 0
	for range 12 {
		wg.Go(func() {
			i, err := p.Acquire(ctx)
			if err != nil {
				t.Error(err)
				return
			}
			mu.Lock()
			used[i.Name]++
			running++
			most = max(most, running)
			mu.Unlock()
			time.Sleep(20 * time.Millisecond)
			mu.Lock()
			running--
			mu.Unlock()
			p.Release(i)
		})
	}
	wg.Wait()
	for n, count := range used {
		if count > 3 {
			t.Errorf("%s has done %d jobs", n, count)
		}
	}
	if len(used) < 4 || most > 4 {
		t.Errorf("%v, %d at once", used, most)
	}

	i, err := p.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	p.Broken(i)
	p.Release(i)
	if other, err := p.Acquire(ctx); err != nil || other == i {
		t.Errorf("a broken machine is given again: %v", err)
	} else {
		p.Release(other)
	}
	cancel()
	<-done
	p.Close()
	if got := names(); got != dir+"/someone-else" {
		t.Errorf("machines left: %s", got)
	}
}

func TestPoolFails(t *testing.T) {
	p, err := New(config.Config{Instance: config.Instance{Create: "echo no credit >&2; exit 1", Remove: "true", Max: 1, Capacity: 1, AcquireTimeout: time.Second}}, "s_1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Acquire(context.Background()); err == nil {
		t.Error("a machine is given")
	}
	p.Close()
}
