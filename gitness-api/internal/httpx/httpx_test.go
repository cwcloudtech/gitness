package httpx

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestServerErrors(t *testing.T) {
	for name, x := range map[string]struct {
		err    error
		status int
		body   string
		told   bool
	}{
		"refused":         {NotFound("Project"), 404, "404 Project Not Found", false},
		"not implemented": {Fail(501, "Job Router is not available"), 501, "Job Router is not available", false},
		"unavailable":     {Fail(503, "the reason"), 503, "503 Service Unavailable", true},
		"broken":          {errors.New("the reason"), 500, "500 Internal Server Error", true},
	} {
		told := false
		w := httptest.NewRecorder()
		Adapt(func(*C) error { return x.err }, func(*C, int, error) { told = true })(w, httptest.NewRequest(http.MethodGet, "/", nil))
		if w.Code != x.status || told != x.told || !strings.Contains(w.Body.String(), x.body) || strings.Contains(w.Body.String(), "the reason") {
			t.Errorf("%s: %d, told %v, %s", name, w.Code, told, w.Body)
		}
	}
}
