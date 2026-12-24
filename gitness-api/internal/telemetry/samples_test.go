package telemetry

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestSamples(t *testing.T) {
	tel, err := Start(context.Background(), "", "", "test")
	if err != nil {
		t.Fatal(err)
	}
	defer tel.Stop()
	for range 3 {
		tel.Observe(context.Background(), "/v1/a", "GET", 200, 2*time.Second)
	}
	tel.Observe(context.Background(), "/v1/a", "GET", 500, time.Second)
	tel.Observe(context.Background(), "/v1/b", "POST", 201, time.Second)
	all, err := tel.Samples()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := json.Marshal(all); err != nil { // the runtime of Go has NaN
		t.Fatal(err)
	}
	for _, c := range []struct {
		search string
		labels []string
		want   int
	}{
		{"http_requests", nil, 3},
		{"HTTP_requests", []string{"method=GET"}, 2},
		{"http_requests", []string{"status=200", "status=201"}, 2},
		{"http_requests", []string{"status=200", "status=201", "method=GET"}, 1},
		{"", []string{"route=/v1/a", "method=GET"}, 3}, // two counters and the durations
		{"http_requests", []string{"nothing=1"}, 0},
		{"http_requests", []string{"method"}, 0},
	} {
		if got := Match(all, c.search, c.labels); len(got) != c.want {
			t.Errorf("%q %v: %d series, want %d", c.search, c.labels, len(got), c.want)
		}
	}
	one := Match(all, "http_requests", []string{"status=200"})[0]
	if one.Name != "gitness_http_requests_total" || one.Type != "counter" || one.Value == nil || *one.Value != 3 {
		t.Errorf("counter: %+v", one)
	}
	took := Match(all, "duration", []string{"route=/v1/a"})[0]
	if took.Type != "histogram" || took.Value != nil || *took.Count != 4 || *took.Sum != 7 {
		t.Errorf("histogram: %+v", took)
	}
	values := LabelValues(Match(all, "http_requests", nil), "METHOD=")
	if len(values) != 2 || values[0] != (LabelValue{"method", "GET", 2}) || values[1] != (LabelValue{"method", "POST", 1}) {
		t.Errorf("labels: %+v", values)
	}
}
