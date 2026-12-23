// Package telemetry has the metrics of the runner (Prometheus) and its traces (OTLP over HTTP, in JSON).
package telemetry

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"
)

// Metrics counts the jobs and the calls to the server.
type Metrics struct {
	mu       sync.Mutex
	version  string
	limit    int
	running  int
	jobs     map[string]int // by labels
	requests map[string]int
	seconds  float64
	finished int
}

// NewMetrics starts the counters.
func NewMetrics(version string, limit int) *Metrics {
	return &Metrics{version: version, limit: limit, jobs: map[string]int{}, requests: map[string]int{}}
}

// Request counts a request for a job.
func (m *Metrics) Request(result string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.requests[fmt.Sprintf("result=%q", result)]++
}

// JobStarted counts a running job.
func (m *Metrics) JobStarted() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.running++
}

// JobFinished counts a finished job.
func (m *Metrics) JobFinished(state, reason string, d time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.running--
	m.finished++
	m.seconds += d.Seconds()
	m.jobs[fmt.Sprintf("state=%q,failure_reason=%q", state, reason)]++
}

// ServeHTTP writes the metrics in the format of Prometheus.
func (m *Metrics) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	w.Header().Set("Content-Type", "text/plain; version=0.0.4")
	one := func(name, kind, help string, value any) {
		fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s %s\n%s %v\n", name, help, name, kind, name, value)
	}
	many := func(name, help string, values map[string]int) {
		fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s counter\n", name, help, name)
		for _, labels := range slices.Sorted(maps.Keys(values)) {
			fmt.Fprintf(w, "%s{%s} %d\n", name, labels, values[labels])
		}
	}
	fmt.Fprintf(w, "# HELP gitness_runner_info The version of the runner.\n# TYPE gitness_runner_info gauge\ngitness_runner_info{version=%q} 1\n", m.version)
	one("gitness_runner_concurrency", "gauge", "How many jobs can run at once.", m.limit)
	one("gitness_runner_jobs", "gauge", "The jobs running now.", m.running)
	many("gitness_runner_jobs_total", "The finished jobs.", m.jobs)
	many("gitness_runner_requests_total", "The requests for a job.", m.requests)
	fmt.Fprintf(w, "# HELP gitness_runner_job_duration_seconds The duration of the jobs.\n# TYPE gitness_runner_job_duration_seconds summary\n"+
		"gitness_runner_job_duration_seconds_sum %g\ngitness_runner_job_duration_seconds_count %d\n", m.seconds, m.finished)
}

// Tracer sends a trace for each job. It does nothing without an endpoint.
type Tracer struct{ Endpoint, Version string }

// Span is a stage of a job.
type Span struct {
	Name       string
	Start, End time.Time
	Err        error
	Attributes map[string]string
}

func id(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Send sends root and its children.
func (t Tracer) Send(root Span, children []Span) {
	if t.Endpoint == "" {
		return
	}
	trace, parent := id(16), id(8)
	encode := func(s Span, spanID, parentID string) map[string]any {
		attributes := []any{}
		for _, k := range slices.Sorted(maps.Keys(s.Attributes)) {
			attributes = append(attributes, attribute(k, s.Attributes[k]))
		}
		status := map[string]any{}
		if s.Err != nil {
			status = map[string]any{"code": 2, "message": s.Err.Error()}
		}
		return map[string]any{"traceId": trace, "spanId": spanID, "parentSpanId": parentID, "name": s.Name, "kind": 1, "status": status,
			"startTimeUnixNano": strconv.FormatInt(s.Start.UnixNano(), 10), "endTimeUnixNano": strconv.FormatInt(s.End.UnixNano(), 10), "attributes": attributes}
	}
	spans := []any{encode(root, parent, "")}
	for _, s := range children {
		spans = append(spans, encode(s, id(8), parent))
	}
	body, _ := json.Marshal(map[string]any{"resourceSpans": []any{map[string]any{
		"resource":   map[string]any{"attributes": []any{attribute("service.name", "gitness-runner"), attribute("service.version", t.Version)}},
		"scopeSpans": []any{map[string]any{"scope": map[string]any{"name": "gitness-runner"}, "spans": spans}},
	}}})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", t.Endpoint+"/v1/traces", bytes.NewReader(body))
	if err == nil {
		req.Header.Set("Content-Type", "application/json")
		var res *http.Response
		if res, err = http.DefaultClient.Do(req); err == nil {
			res.Body.Close()
			if res.StatusCode >= 300 {
				err = fmt.Errorf("the collector answered %d", res.StatusCode)
			}
		}
	}
	if err != nil {
		slog.Warn("the trace isn't sent", "error", err)
	}
}

func attribute(k, v string) map[string]any {
	return map[string]any{"key": k, "value": map[string]any{"stringValue": v}}
}
