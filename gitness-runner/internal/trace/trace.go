// Package trace keeps the log of a job and sends it to the server.
package trace

import (
	"context"
	"fmt"
	"hash/crc32"
	"log/slog"
	"sync"
	"time"

	"gitness-runner/internal/client"
)

const (
	maxPart   = 1 << 20
	keepAlive = 20 * time.Second // without output, to know that the job was cancelled
)

// Colors of the messages of the runner in the log.
const (
	Reset, Red, Green, Yellow, Cyan = "\033[0;m", "\033[31;1m", "\033[32;1m", "\033[0;33m", "\033[36;1m"
)

// Trace is the log of a job.
type Trace struct {
	// OnStatus is called with the status of the job on the server, "forbidden" when it doesn't know it any more.
	OnStatus func(status string)

	c     *client.Client
	job   int64
	token string
	debug bool
	limit int

	mu       sync.Mutex
	mask     *Masker
	log      []byte
	full     bool
	sent     int
	lastSent time.Time
	interval time.Duration

	stop chan struct{}
	done chan struct{}
}

// New starts a log, sent in the background until Finish.
func New(c *client.Client, job *client.Job, mask *Masker, limit int, debug bool, onStatus func(string)) *Trace {
	t := &Trace{OnStatus: onStatus, c: c, job: job.ID, token: job.Token, debug: debug, limit: limit, mask: mask,
		interval: 3 * time.Second, lastSent: time.Now(), stop: make(chan struct{}), done: make(chan struct{})}
	go t.loop()
	return t
}

// Write adds text to the log.
func (t *Trace) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.add(t.mask.Write(p))
	return len(p), nil
}

func (t *Trace) add(text []byte) {
	if t.full {
		return
	}
	if len(t.log)+len(text) > t.limit {
		t.full = true
		text = fmt.Appendf(text[:max(0, t.limit-len(t.log))], "\n%sJob's log exceeded limit of %d bytes.\nJob execution will continue but no more output will be collected.%s\n", Yellow, t.limit, Reset)
	}
	t.log = append(t.log, text...)
}

// Printf writes a line in a color.
func (t *Trace) Printf(color, format string, args ...any) {
	fmt.Fprintf(t, "%s%s%s\n", color, fmt.Sprintf(format, args...), Reset)
}

// Section runs f in a section of the log that can be collapsed.
func (t *Trace) Section(name, title string, f func() error) error {
	fmt.Fprintf(t, "section_start:%d:%s\r\033[0K\033[0K%s%s%s%s\n", time.Now().Unix(), name, Cyan, title, Reset, Reset)
	err := f()
	fmt.Fprintf(t, "section_end:%d:%s\r\033[0K", time.Now().Unix(), name)
	return err
}

func (t *Trace) loop() {
	defer close(t.done)
	for {
		t.mu.Lock()
		wait := t.interval
		t.mu.Unlock()
		select {
		case <-t.stop:
			return
		case <-time.After(wait):
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		if _, err := t.send(ctx); err != nil {
			slog.Warn("the log isn't sent", "job", t.job, "error", err)
		}
		if time.Since(t.lastSent) > keepAlive {
			st, err := t.c.UpdateJob(ctx, t.job, client.Update{Token: t.token, State: "running"})
			t.seen(st, err)
		}
		cancel()
	}
}

func (t *Trace) seen(st client.Status, err error) {
	if err == nil {
		t.lastSent = time.Now()
	}
	if st.Interval > 0 {
		t.mu.Lock()
		t.interval = min(st.Interval, keepAlive)
		t.mu.Unlock()
	}
	job := st.Job
	if code := client.Code(err); job == "" && (code == 403 || code == 404) {
		job = "forbidden"
	}
	if job != "" && t.OnStatus != nil {
		t.OnStatus(job)
	}
}

// send sends what the server doesn't have, and tells if everything is sent.
func (t *Trace) send(ctx context.Context) (bool, error) {
	for {
		t.mu.Lock()
		size := len(t.log)
		part := t.log[min(t.sent, size):min(t.sent+maxPart, size)]
		t.mu.Unlock()
		if len(part) == 0 {
			return true, nil
		}
		n, st, err := t.c.PatchTrace(ctx, t.job, t.token, t.sent, part, t.debug)
		t.seen(st, err)
		if err != nil {
			return false, err
		}
		if n == t.sent || n > size {
			return false, fmt.Errorf("the server has %d bytes of the log, %d were sent", n, t.sent+len(part))
		}
		t.sent = n
	}
}

// Finish sends the end of the log, then the final state of the job, again until the server has both.
func (t *Trace) Finish(ctx context.Context, u client.Update) error {
	close(t.stop)
	<-t.done
	t.mu.Lock()
	t.add(t.mask.Flush())
	sum := fmt.Sprintf("crc32:%08x", crc32.ChecksumIEEE(t.log))
	u.Token, u.Checksum, u.Output = t.token, sum, &client.Output{Checksum: sum, Bytesize: len(t.log)}
	t.mu.Unlock()

	sentAll := false
	for wait := time.Second; ; wait = min(2*wait, 30*time.Second) {
		var err error
		if !sentAll {
			sentAll, err = t.send(ctx)
		}
		if gone(err) {
			sentAll, err = true, nil // the log is closed, the state may still be accepted
		}
		if err == nil {
			var st client.Status
			if st, err = t.c.UpdateJob(ctx, t.job, u); err == nil && !st.Accepted || gone(err) {
				return err
			}
			if st.Interval > 0 {
				wait = st.Interval
			}
		}
		if err != nil {
			slog.Warn("the end of the job isn't sent, trying again", "job", t.job, "error", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
}

func gone(err error) bool {
	code := client.Code(err)
	return code == 400 || code == 403 || code == 404
}
