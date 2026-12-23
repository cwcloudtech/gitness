// Package autoscale creates and removes the machines of the jobs, with the commands of the operator.
package autoscale

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"gitness-runner/internal/config"
	"gitness-runner/internal/remote"
)

// Instance is a machine.
type Instance struct {
	Name, Address string

	ready, broken bool
	running, uses int
	since         time.Time // when its last job ended
}

// Pool is the machines of a runner.
type Pool struct {
	conf   config.Instance
	ssh    config.SSH
	prefix string

	mu      sync.Mutex
	list    []*Instance
	waiting int
	failure error         // of the last creation
	changed chan struct{} // closed when a machine is ready, free or gone
	closed  bool
	work    sync.WaitGroup
}

// New makes a pool. The names of its machines start with the one of the runner, which only removes these.
func New(conf config.Config, systemID string) (*Pool, error) {
	if conf.Instance.Create == "" || conf.Instance.Remove == "" {
		return nil, errors.New("GITNESS_RUNNER_INSTANCE_CREATE_COMMAND and GITNESS_RUNNER_INSTANCE_REMOVE_COMMAND are needed")
	}
	return &Pool{conf: conf.Instance, ssh: conf.SSH, prefix: "gitness-" + strings.ReplaceAll(systemID, "_", "-") + "-", changed: make(chan struct{})}, nil
}

// Run removes the machines of a previous run, then keeps the idle ones until ctx is done.
func (p *Pool) Run(ctx context.Context) {
	if p.conf.List != "" {
		out, err := p.command(ctx, p.conf.List, &Instance{})
		if err != nil {
			slog.Warn("the instances can't be listed", "error", err)
		}
		for line := range strings.Lines(out) {
			if f := strings.Fields(line); len(f) > 0 && strings.HasPrefix(f[0], p.prefix) {
				i := &Instance{Name: f[0]}
				if len(f) > 1 {
					i.Address = f[1]
				}
				slog.Info("removing an instance of a previous run", "instance", i.Name)
				p.remove(i)
			}
		}
	}
	for ctx.Err() == nil {
		p.mu.Lock()
		p.scale()
		p.mu.Unlock()
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
		}
	}
}

// Close waits for the running commands, and removes the machines if it has to. No job runs any more.
func (p *Pool) Close() {
	p.mu.Lock()
	p.closed = true
	p.mu.Unlock()
	p.work.Wait()
	if p.conf.RemoveOnShutdown {
		for _, i := range p.list {
			p.work.Go(func() { p.remove(i) })
		}
		p.work.Wait()
	}
}

// scale creates and removes what has to be. The pool is locked.
func (p *Pool) scale() {
	if p.closed {
		return
	}
	free, idle := 0, 0
	for _, i := range slices.Clone(p.list) {
		used := p.conf.MaxUse > 0 && i.uses >= p.conf.MaxUse
		switch {
		case i.running == 0 && (i.broken || i.ready && used):
			p.drop(i)
		case i.broken || used:
		case i.running == 0 && i.ready && idle >= p.conf.Idle && p.waiting == 0 && time.Since(i.since) >= p.conf.IdleTime:
			p.drop(i)
		default:
			room := p.conf.Capacity - i.running
			if p.conf.MaxUse > 0 {
				room = min(room, p.conf.MaxUse-i.uses)
			}
			free += max(0, room)
			if i.running == 0 {
				idle++
			}
		}
	}
	for len(p.list) < p.conf.Max && (free < p.waiting || idle < p.conf.Idle) {
		p.create()
		free += p.conf.Capacity
		idle++
	}
}

// drop removes a machine that no job uses. The pool is locked.
func (p *Pool) drop(i *Instance) {
	i.ready, i.broken = false, true
	i.running = 1 // it isn't dropped twice, and counts until it's gone
	p.work.Go(func() {
		p.remove(i)
		p.mu.Lock()
		defer p.mu.Unlock()
		p.list = slices.DeleteFunc(p.list, func(o *Instance) bool { return o == i })
		p.tell()
	})
}

// tell wakes those who wait up. The pool is locked.
func (p *Pool) tell() {
	close(p.changed)
	p.changed = make(chan struct{})
	p.scale()
}

func (p *Pool) create() {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	i := &Instance{Name: p.prefix + hex.EncodeToString(b)}
	p.list = append(p.list, i)
	p.work.Go(func() {
		start := time.Now()
		err := p.start(i)
		if err != nil {
			slog.Error("the instance isn't created", "instance", i.Name, "error", err)
			p.remove(i)
			time.Sleep(min(5*time.Second, p.conf.AcquireTimeout)) // the next one may fail too
		} else {
			slog.Info("instance created", "instance", i.Name, "address", i.Address, "duration", time.Since(start).Round(time.Second).String())
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		p.failure = err
		if err != nil {
			p.list = slices.DeleteFunc(p.list, func(o *Instance) bool { return o == i })
		}
		i.ready, i.since = err == nil, time.Now()
		p.tell()
	})
}

// start creates a machine and waits for it.
func (p *Pool) start(i *Instance) error {
	ctx, cancel := context.WithTimeout(context.Background(), p.conf.AcquireTimeout)
	defer cancel()
	out, err := p.command(ctx, p.conf.Create, i)
	if err != nil {
		return err
	}
	if f := strings.Fields(out); len(f) > 0 {
		i.Address = f[len(f)-1]
	}
	if i.Address == "" {
		return errors.New("the command that creates an instance has to print its address")
	}
	c, err := remote.Dial(ctx, p.ssh, i.Address, p.ssh.Port, true)
	if err != nil || p.conf.Ready == "" {
		if err == nil {
			c.Close()
		}
		return err
	}
	defer c.Close()
	for {
		if _, err = c.Output(ctx, p.conf.Ready); err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("the instance isn't ready: %w", err)
		case <-time.After(2 * time.Second):
		}
	}
}

func (p *Pool) remove(i *Instance) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	if _, err := p.command(ctx, p.conf.Remove, i); err != nil {
		slog.Error("the instance isn't removed", "instance", i.Name, "error", err)
		return
	}
	slog.Info("instance removed", "instance", i.Name)
}

// command runs a command of the operator, and gives what it prints.
func (p *Pool) command(ctx context.Context, line string, i *Instance) (string, error) {
	cmd := exec.CommandContext(ctx, "sh", "-c", line)
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GITNESS_RUNNER_TOKEN=") && !strings.HasPrefix(kv, "GITNESS_RUNNER_REGISTRATION_TOKEN=") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, "GITNESS_INSTANCE_NAME="+i.Name, "GITNESS_INSTANCE_ADDRESS="+i.Address)
	cmd.WaitDelay = 5 * time.Second
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		text := strings.TrimSpace(stderr.String())
		return "", fmt.Errorf("%w: %s", err, text[max(0, len(text)-1000):])
	}
	return string(out), nil
}

// Acquire gives a machine to a job, and waits for one if it has to.
func (p *Pool) Acquire(ctx context.Context) (*Instance, error) {
	ctx, cancel := context.WithTimeoutCause(ctx, p.conf.AcquireTimeout, fmt.Errorf("no instance after %s", p.conf.AcquireTimeout))
	defer cancel()
	p.mu.Lock()
	defer p.mu.Unlock()
	p.waiting++
	defer func() { p.waiting-- }()
	for {
		for _, i := range p.list {
			if i.ready && !i.broken && i.running < p.conf.Capacity && (p.conf.MaxUse <= 0 || i.uses < p.conf.MaxUse) {
				i.running++
				i.uses++
				return i, nil
			}
		}
		p.scale()
		changed := p.changed
		p.mu.Unlock()
		var err error
		select {
		case <-ctx.Done():
			err = context.Cause(ctx)
		case <-changed:
		}
		p.mu.Lock()
		if err != nil {
			return nil, errors.Join(err, p.failure)
		}
	}
}

// Release takes a machine back.
func (p *Pool) Release(i *Instance) {
	p.mu.Lock()
	defer p.mu.Unlock()
	i.running--
	i.since = time.Now()
	p.tell()
}

// Broken tells that a machine doesn't work: it's removed when it's released.
func (p *Pool) Broken(i *Instance) {
	p.mu.Lock()
	defer p.mu.Unlock()
	i.broken = true
}
