package telemetry

import (
	"context"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// The methods made up by the bots are one series, and the bytes which aren't UTF-8 don't leave in the logs.
func TestBots(t *testing.T) {
	ctx := context.Background()
	tel, err := Start(ctx, "", "", "test")
	if err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"GET", "BREW", "BREW2"} {
		tel.Observe(ctx, "other", method, 404, time.Millisecond)
	}
	w := httptest.NewRecorder()
	tel.Metrics.ServeHTTP(w, httptest.NewRequest("GET", "/metrics", nil))
	body := w.Body.String()
	if w.Code != 200 || strings.Contains(body, "BREW") || !strings.Contains(body, `gitness_http_requests_total{method="OTHER",route="other",status="404"} 2`) {
		t.Errorf("%d %s", w.Code, body)
	}
	if v := value(slog.StringValue("/\xc0")).AsString(); !utf8.ValidString(v) {
		t.Errorf("%q", v)
	}
	// a refused series doesn't hide the others
	tel.Observe(ctx, "/\xc0", "GET", 200, time.Millisecond)
	if all, err := tel.Samples(); err != nil || len(all) == 0 {
		t.Errorf("%d samples, %v", len(all), err)
	}
	w = httptest.NewRecorder()
	tel.Metrics.ServeHTTP(w, httptest.NewRequest("GET", "/metrics", nil))
	if w.Code != 200 {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}
