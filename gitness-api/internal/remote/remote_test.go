package remote

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

func TestCleanURL(t *testing.T) {
	for raw, want := range map[string]string{
		"https://Git.Example.com/": "https://git.example.com", "git.example.com": "https://git.example.com", " http://a:8080/gitlab/api/v4/ ": "http://a:8080/gitlab",
		"": "", "ftp://a": "", "https://user:secret@a": "", "https://": "",
	} {
		if got, err := CleanURL(raw); got != want || (err != nil) != (want == "") {
			t.Errorf("CleanURL(%q) = %q, %v", raw, got, err)
		}
	}
}

func client(t *testing.T, h http.HandlerFunc) *Client {
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return &Client{URL: s.URL, Token: "tok", HTTP: s.Client(), Pause: time.Millisecond}
}

// A list is read until its last page, whether or not a proxy keeps the headers of GitLab.
func TestPages(t *testing.T) {
	for _, headers := range []bool{true, false} {
		c := client(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("PRIVATE-TOKEN") != "tok" {
				t.Error("no token")
			}
			page, _ := strconv.Atoi(r.URL.Query().Get("page"))
			list := make([]int, map[int]int{1: 100, 2: 100, 3: 5}[page])
			if headers {
				next := ""
				if page < 3 {
					next = strconv.Itoa(page + 1)
				}
				w.Header().Set("X-Next-Page", next)
			}
			_ = json.NewEncoder(w).Encode(list)
		})
		if all, err := All[int](context.Background(), c, "/x", nil); err != nil || len(all) != 205 {
			t.Errorf("headers %t: %d items, %v", headers, len(all), err)
		}
	}
}

func TestRetries(t *testing.T) {
	calls := 0
	c := client(t, func(w http.ResponseWriter, _ *http.Request) {
		if calls++; calls < 3 {
			w.WriteHeader(map[int]int{1: 429, 2: 502}[calls])
			return
		}
		_, _ = w.Write([]byte(`{"ID": 4}`))
	})
	var u User
	if _, err := c.Get(context.Background(), "/user", nil, &u); err != nil || u.ID != 4 || calls != 3 {
		t.Errorf("%+v, %d calls, %v", u, calls, err)
	}
}

// Only what another request wouldn't change ends an import.
func TestUnreachable(t *testing.T) {
	for code, want := range map[int]bool{401: true, 403: false, 404: false, 500: false, 503: true} {
		c := client(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) })
		if _, err := c.Get(context.Background(), "/x", nil, nil); Unreachable(err) != want || err == nil {
			t.Errorf("%d: %v", code, err)
		}
	}
	gone := &Client{URL: "http://a", HTTP: &http.Client{Transport: broken{}}, Pause: time.Millisecond}
	if _, err := gone.Get(context.Background(), "/x", nil, nil); !Unreachable(err) {
		t.Error(err)
	}
}

type broken struct{}

func (broken) RoundTrip(*http.Request) (*http.Response, error) { return nil, errors.New("refused") }

func TestPerson(t *testing.T) {
	for name, want := range map[string]bool{"ann": true, "project_12_bot_ab12": false, "group_3_bot": false, "ghost": false, "support-bot": false, "robot": true, "": false} {
		if (&User{Username: name}).Person() != want {
			t.Error(name)
		}
	}
}
