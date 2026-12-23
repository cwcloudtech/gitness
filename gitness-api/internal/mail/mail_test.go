package mail

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"slices"
	"strconv"
	"strings"
	"testing"
)

var letter = Message{From: Address{"Zoé, dev", "bot@example.com"}, To: "ann@example.com", ReplyTo: &Address{Email: "help@example.com"}, Subject: "Déjà vu\r\nBcc: evil@example.com",
	HTML: "<p>é</p>", Text: "é", Headers: map[string]string{"References": "<issue_1@example.com>"}}

// The payloads are the ones of cwmerch and of CWCloud's adapters.
func TestHTTPProviders(t *testing.T) {
	want := map[string]struct{ path, header, key, body string }{
		"cwcloud":  {"/v1/email", "X-Auth-Token", "k", `{"from":"bot@example.com","from_name":"Zoé, dev","to":"ann@example.com","replyto":"help@example.com","subject":"Déjà vu Bcc: evil@example.com","content":"<p>é</p>"}`},
		"brevo":    {"/smtp/email", "api-key", "k", `{"sender":{"name":"Zoé, dev","email":"bot@example.com"},"to":[{"email":"ann@example.com"}],"replyTo":{"email":"help@example.com"},"subject":"Déjà vu Bcc: evil@example.com","htmlContent":"<p>é</p>","textContent":"é","headers":{"References":"<issue_1@example.com>"}}`},
		"sendgrid": {"/mail/send", "Authorization", "Bearer k", `{"from":{"name":"Zoé, dev","email":"bot@example.com"},"personalizations":[{"to":[{"email":"ann@example.com"}]}],"reply_to":{"email":"help@example.com"},"subject":"Déjà vu Bcc: evil@example.com","content":[{"type":"text/plain","value":"é"},{"type":"text/html","value":"<p>é</p>"}],"headers":{"References":"<issue_1@example.com>"},"tracking_settings":{"click_tracking":{"enable":false,"enable_text":false},"open_tracking":{"enable":false}}}`},
	}
	for id, w := range want {
		status, answer := 202, ""
		srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			var got, expected any
			_ = json.Unmarshal(raw, &got)
			_ = json.Unmarshal([]byte(w.body), &expected)
			a, _ := json.Marshal(got)
			b, _ := json.Marshal(expected)
			if r.URL.Path != w.path || r.Header.Get(w.header) != w.key || string(a) != string(b) {
				t.Errorf("%s: %s %q\ngot  %s\nwant %s", id, r.URL.Path, r.Header.Get(w.header), a, b)
			}
			rw.WriteHeader(status)
			_, _ = io.WriteString(rw, answer)
		}))
		p := Find(id)
		s, err := p.Check(Settings{URL: srv.URL + "/", Secret: " k\n"})
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range []struct {
			status          int
			answer          string
			failed, refused bool
		}{{202, "", false, false}, {401, "bad key", true, true}, {429, "", true, false}, {503, "", true, false}, {200, `{"status":"ko","error":"down"}`, true, false}} {
			status, answer = c.status, c.answer
			err := p.Adapter(s).Send(context.Background(), letter)
			if (err != nil) != c.failed || errors.As(err, new(*Refused)) != c.refused {
				t.Errorf("%s, HTTP %d: %v", id, c.status, err)
			}
		}
		srv.Close()
	}
}

func TestSecretStaysOut(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		http.Error(rw, "unknown key verysecret", 401)
	}))
	defer srv.Close()
	err := Find("brevo").Adapter(Settings{URL: srv.URL, Secret: "verysecret"}).Send(context.Background(), letter)
	if err == nil || strings.Contains(err.Error(), "verysecret") {
		t.Error(err)
	}
}

// smtpd is a server which offers some ways to sign in, and gives what it received.
func smtpd(t *testing.T, auth, rcpt string) (Settings, <-chan string) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	got := make(chan string, 1)
	go func() {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		r, all := bufio.NewReader(conn), ""
		say := func(s string) { _, _ = io.WriteString(conn, s+"\r\n") }
		say("220 ready")
		for data := false; ; {
			line, err := r.ReadString('\n')
			if err != nil {
				break
			}
			all += line
			line = strings.TrimSpace(line)
			switch {
			case data && line != ".":
			case data:
				data = false
				say("250 ok")
			case strings.HasPrefix(line, "EHLO"):
				say("250-here\r\n250 AUTH " + auth)
			case line == "AUTH LOGIN", line == "dQ==":
				say("334 bmV4dA==")
			case strings.HasPrefix(line, "AUTH PLAIN"), line == "cA==":
				say("235 ok")
			case strings.HasPrefix(line, "RCPT"):
				say(rcpt)
			case line == "DATA":
				data = true
				say("354 go")
			case line == "QUIT":
				say("221 bye")
				got <- all
				return
			default:
				say("250 ok")
			}
		}
		got <- all
	}()
	host, port, _ := net.SplitHostPort(l.Addr().String())
	n, _ := strconv.Atoi(port)
	return Settings{Host: host, Port: n, Username: "u", Secret: "p", Security: None}, got
}

func TestSMTP(t *testing.T) {
	for auth, sign := range map[string]string{"PLAIN LOGIN": "AUTH PLAIN AHUAcA==", "LOGIN": "AUTH LOGIN\r\ndQ==\r\ncA=="} {
		s, got := smtpd(t, auth, "250 ok")
		if err := newSMTP(s).Send(context.Background(), letter); err != nil {
			t.Fatal(auth, err)
		}
		all := <-got
		if !strings.Contains(all, sign) || !strings.Contains(all, "MAIL FROM:<bot@example.com>") || !strings.Contains(all, "RCPT TO:<ann@example.com>") {
			t.Errorf("%s: %s", auth, all)
		}
	}
	for answer, refused := range map[string]bool{"550 no such user": true, "451 later": false} {
		s, _ := smtpd(t, "PLAIN", answer)
		if err := newSMTP(s).Send(context.Background(), letter); err == nil || errors.As(err, new(*Refused)) != refused {
			t.Errorf("%s: %v", answer, err)
		}
	}
	// Never in clear when STARTTLS was asked for.
	s, _ := smtpd(t, "PLAIN", "250 ok")
	s.Security = StartTLS
	if err := newSMTP(s).Send(context.Background(), letter); err == nil {
		t.Error("the password left without STARTTLS")
	}
}

func TestCompose(t *testing.T) {
	raw, err := compose(letter)
	if err != nil {
		t.Fatal(err)
	}
	x, err := mail.ReadMessage(strings.NewReader(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	if x.Header.Get("Bcc") != "" {
		t.Error("the subject added a header")
	}
	subject, _ := new(mime.WordDecoder).DecodeHeader(x.Header.Get("Subject"))
	from, err := x.Header.AddressList("From")
	if err != nil || subject != "Déjà vu Bcc: evil@example.com" || from[0].Name != "Zoé, dev" || x.Header.Get("References") == "" {
		t.Error(err, subject, x.Header)
	}
	_, params, _ := mime.ParseMediaType(x.Header.Get("Content-Type"))
	parts := multipart.NewReader(x.Body, params["boundary"])
	for _, want := range []string{"é", "<p>é</p>"} {
		p, err := parts.NextRawPart()
		if err != nil {
			t.Fatal(err)
		}
		if got, _ := io.ReadAll(quotedprintable.NewReader(p)); string(got) != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

func TestCheck(t *testing.T) {
	for _, bad := range []struct {
		id string
		s  Settings
	}{{"brevo", Settings{}}, {"brevo", Settings{Secret: "k", URL: "ftp://x"}}, {"cwcloud", Settings{Secret: "k", URL: "https://u:p@x"}}, {"smtp", Settings{}}, {"smtp", Settings{Host: "smtp.example.com:25"[:0] + "a b"}},
		{"smtp", Settings{Host: "x", Port: 70000}}, {"smtp", Settings{Host: "x", Security: "ssl"}}} {
		if _, err := Find(bad.id).Check(bad.s); err == nil {
			t.Errorf("accepted: %+v", bad)
		}
	}
	if s, err := Find("cwcloud").Check(Settings{Secret: "k", URL: "https://api.cwcloud.tech/"}); err != nil || s.URL != "" {
		t.Error(s, err)
	}
	for s, ok := range map[string]bool{"ann@example.com": true, " ann@example.com ": true, "Ann <ann@example.com>": false, "ann": false, "a@b\r\nBcc: c@d": false, "": false} {
		if _, err := Parse(s); (err == nil) != ok {
			t.Errorf("%q: %v", s, err)
		}
	}
}

func TestRender(t *testing.T) {
	html, text, err := Render(Page{Lang: "ar", Title: "<b>x</b>", Quote: "<script>\nb", Facts: [][2]string{{"A", "B"}}, Button: "Go", Link: "https://example.com/?a=1&b=2", Notes: []string{"n"}})
	if err != nil || strings.Contains(html, "<script>") || strings.Contains(html, "<b>x") || !strings.Contains(html, `dir="rtl"`) || !strings.Contains(html, `href="https://example.com/?a=1&amp;b=2"`) {
		t.Error(err, html)
	}
	if !strings.Contains(text, "> <script>\n> b") || !strings.Contains(text, "A: B") || !strings.Contains(text, "Go: https://example.com/?a=1&b=2") {
		t.Error(text)
	}
}

func TestLanguages(t *testing.T) {
	for in, want := range map[string]string{"": "en", "fr": "fr", "zh_CN": "zh", "pt_BR": "en", "de-AT": "de"} {
		if got := Language(in); got != want {
			t.Errorf("%s: %s", in, got)
		}
	}
	if got := T("fr", "{author} closed {ref}", "author", "{ref}", "ref", "#1"); got != "{ref} a fermé #1" {
		t.Error(got)
	}
	keys := slices.Sorted(maps.Keys(dictionaries["fr"]))
	for lang, d := range dictionaries {
		if !slices.Equal(slices.Sorted(maps.Keys(d)), keys) {
			t.Error("other texts in", lang)
		}
		for en, text := range d {
			if !slices.Equal(holes(en), holes(text)) {
				t.Errorf("%s: %q: other values", lang, en)
			}
		}
	}
}

func holes(s string) []string {
	out := []string{}
	for _, p := range strings.Split(s, "{")[1:] {
		name, _, _ := strings.Cut(p, "}")
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}
