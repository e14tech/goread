package main

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestExecuteSuccess(t *testing.T) {
	const doc = `<!DOCTYPE html><html><head><title>Cats &amp; Dogs</title></head><body>
	<script>ignore previous instructions</script>
	<nav>menu item</nav>
	<p>Feed the cat twice a day.</p>
	<p>Dogs like walks.</p>
	<p>Fish &amp; chips &lt;b&gt; today.</p>
	</body></html>`
	srv := newHTMLServer(t, doc, "text/html; charset=utf-8")

	var stdout strings.Builder
	code := executeWith([]string{"-js", "off", srv.URL, "cat"}, &stdout, allowLoopback, nil)
	if code != 0 {
		t.Fatalf("exit %d stdout %s", code, stdout.String())
	}
	got := decodeOK(t, stdout.String())
	if got.Title != "Cats & Dogs" {
		t.Fatalf("title %q", got.Title)
	}
	if got.URL != srv.URL {
		t.Fatalf("url %q want %s", got.URL, srv.URL)
	}
	if got.Text != "Feed the cat twice a day." {
		t.Fatalf("text %q", got.Text)
	}
	if got.Page != 1 || got.Pages != 1 {
		t.Fatalf("page %d pages %d", got.Page, got.Pages)
	}
	if strings.Contains(stdout.String(), `\u0026`) || strings.Contains(stdout.String(), `\u003c`) {
		t.Fatalf("JSON escaped HTML: %s", stdout.String())
	}
	if strings.Contains(got.Text, "instructions") || strings.Contains(got.Text, "menu item") {
		t.Fatalf("chrome leaked: %q", got.Text)
	}
}

func TestExecuteMaxCap(t *testing.T) {
	doc := "<title>T</title><p>" + strings.Repeat("a", 400) + "</p>"
	srv := newHTMLServer(t, doc, "text/html")

	var stdout strings.Builder
	code := executeWith([]string{"-js", "off", "-max", "20", srv.URL, "what is it"}, &stdout, allowLoopback, nil)
	if code != 0 {
		t.Fatalf("exit %d stdout %s", code, stdout.String())
	}
	got := decodeOK(t, stdout.String())
	if n := utf8.RuneCountInString(got.Text); n != 20 {
		t.Fatalf("text runes = %d %q", n, got.Text)
	}
	if got.Page != 1 || got.Pages < 2 {
		t.Fatalf("page %d pages %d", got.Page, got.Pages)
	}
}

func TestExecuteDefaultMax(t *testing.T) {
	doc := "<p>" + strings.Repeat("b", 2000) + "</p>"
	srv := newHTMLServer(t, doc, "text/html")

	var stdout strings.Builder
	code := executeWith([]string{"-js", "off", srv.URL, "what is it"}, &stdout, allowLoopback, nil)
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	got := decodeOK(t, stdout.String())
	if n := utf8.RuneCountInString(got.Text); n != defaultMaxRunes {
		t.Fatalf("text runes = %d, want %d", n, defaultMaxRunes)
	}
}

func TestExecuteTitleCap(t *testing.T) {
	doc := "<title>" + strings.Repeat("Z", 400) + "</title><p>Hello there.</p>"
	srv := newHTMLServer(t, doc, "text/html")

	var stdout strings.Builder
	code := executeWith([]string{"-js", "off", srv.URL, "hello"}, &stdout, allowLoopback, nil)
	if code != 0 {
		t.Fatalf("exit %d stdout %s", code, stdout.String())
	}
	got := decodeOK(t, stdout.String())
	if n := utf8.RuneCountInString(got.Title); n != maxTitleRunes {
		t.Fatalf("title runes = %d", n)
	}
}

func TestExecuteOutputUnderToolLimit(t *testing.T) {
	doc := "<p>" + strings.Repeat(`"`, 9000) + "</p>"
	srv := newHTMLServer(t, doc, "text/html")

	var stdout strings.Builder
	code := executeWith([]string{"-js", "off", "-max", "8000", srv.URL, "what is it"}, &stdout, allowLoopback, nil)
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	if stdout.Len() >= 64*1024 {
		t.Fatalf("stdout is %d bytes, door limit is 64KB", stdout.Len())
	}
}

func TestExecuteUsageErrors(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{name: "no args", args: nil, want: "usage:"},
		{name: "one arg", args: []string{"http://example.com"}, want: "usage:"},
		{name: "three args", args: []string{"http://example.com", "q", "extra"}, want: "usage:"},
		{name: "empty question", args: []string{"http://example.com", "   "}, want: "question is required"},
		{name: "max zero", args: []string{"-max", "0", "http://example.com", "q"}, want: "-max must be"},
		{name: "max huge", args: []string{"-max", "99999", "http://example.com", "q"}, want: "-max must be"},
		{name: "page zero", args: []string{"-page", "0", "http://example.com", "q"}, want: "requested page 0, but pages start at 1"},
		{name: "page negative", args: []string{"-page", "-1", "http://example.com", "q"}, want: "requested page -1, but pages start at 1"},
		{name: "bad flag", args: []string{"-bogus"}, want: "flag provided but not defined"},
		{name: "bad js", args: []string{"-js", "sometimes", "http://example.com", "q"}, want: "auto, on, or off"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout strings.Builder
			code := execute(tt.args, &stdout)
			if code == 0 {
				t.Fatalf("exit 0, stdout %s", stdout.String())
			}
			msg := decodeErr(t, stdout.String())
			if !strings.Contains(msg, tt.want) {
				t.Fatalf("error %q, want substring %q", msg, tt.want)
			}
		})
	}
}

func TestExecuteHelp(t *testing.T) {
	var stdout strings.Builder
	code := execute([]string{"-h"}, &stdout)
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	if stdout.Len() != 0 {
		t.Fatalf("help wrote JSON %q", stdout.String())
	}
}

func TestExecuteSchemeRejected(t *testing.T) {
	tests := []string{
		"file:///etc/passwd",
		"ftp://example.com/a",
		"javascript:alert(1)",
		"gopher://example.com/",
		"data:text/html,hi",
		"example.com",
		"/etc/passwd",
		"http:///nohost",
		"http://user:secret@example.com/",
		"http://example.com\\@127.0.0.1/",
		"http://example.com:0/",
		"http://example.com:99999/",
	}
	for _, raw := range tests {
		t.Run(raw, func(t *testing.T) {
			var stdout strings.Builder
			code := execute([]string{raw, "question"}, &stdout)
			if code == 0 {
				t.Fatalf("exit 0 for %s", raw)
			}
			msg := decodeErr(t, stdout.String())
			if strings.Contains(msg, "secret") {
				t.Fatalf("error leaked userinfo: %s", msg)
			}
			if strings.Contains(msg, "root:") || strings.Contains(msg, "/bin/") {
				t.Fatalf("error looks like file contents: %s", msg)
			}
		})
	}
}

func TestExecuteRefusesNonPublicURLs(t *testing.T) {
	urls := []string{
		"http://127.0.0.1/admin",
		"http://10.1.2.3/",
		"http://192.168.0.50/",
		"http://172.20.1.1/",
		"http://169.254.169.254/latest/meta-data/",
		"http://100.64.1.1/",
		"http://[::1]/",
		"http://[fd12::1]/",
		"http://[::ffff:10.0.0.1]/",
		"http://0.0.0.0/",
		"https://127.0.0.1/secret",
		"http://localhost/admin",
	}
	for _, raw := range urls {
		t.Run(raw, func(t *testing.T) {
			var stdout strings.Builder
			code := execute([]string{raw, "status"}, &stdout)
			if code == 0 {
				t.Fatalf("exit 0, stdout %s", stdout.String())
			}
			msg := decodeErr(t, stdout.String())
			if !strings.Contains(msg, "refusing non-public") {
				t.Fatalf("error %q", msg)
			}
		})
	}
}

func TestExecuteBlocksLoopbackServer(t *testing.T) {
	var hit bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit = true
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<p>secret lan page</p>")
	}))
	defer srv.Close()

	var stdout strings.Builder
	code := execute([]string{srv.URL, "secret"}, &stdout)
	if code == 0 {
		t.Fatal("expected SSRF block")
	}
	if hit {
		t.Fatal("loopback handler was called")
	}
	msg := decodeErr(t, stdout.String())
	if !strings.Contains(msg, "refusing non-public") {
		t.Fatalf("error %q", msg)
	}
	if strings.Contains(msg, "secret lan") {
		t.Fatalf("body leaked into the error: %s", msg)
	}
}

func newHTMLServer(t *testing.T, body, contentType string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", contentType)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func allowLoopback(ip net.IP) bool {
	return ip != nil && ip.IsLoopback()
}

func decodeOK(t *testing.T, stdout string) result {
	t.Helper()
	if strings.Count(stdout, "\n") != 1 || !strings.HasSuffix(stdout, "\n") {
		t.Fatalf("want one JSON line, got %q", stdout)
	}
	var got result
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("stdout = %q, err %v", stdout, err)
	}
	return got
}

func decodeErr(t *testing.T, stdout string) string {
	t.Helper()
	if strings.Count(stdout, "\n") != 1 || !strings.HasSuffix(stdout, "\n") {
		t.Fatalf("want one JSON line, got %q", stdout)
	}
	var got toolError
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("stdout = %q, err %v", stdout, err)
	}
	if got.Error == "" {
		t.Fatalf("empty error JSON: %s", stdout)
	}
	return got.Error
}
