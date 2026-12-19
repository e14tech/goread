package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

const spaShellHTML = `<!DOCTYPE html><html><head><title>Cat App</title></head>
<body>
<div id="root"></div>
<noscript>You need to enable JavaScript to run this app.</noscript>
<script src="/static/app.js"></script>
</body></html>`

const renderedCatHTML = `<!DOCTYPE html><html><head><title>Cat App</title></head>
<body>
<nav><a href="/about">About Us</a></nav>
<div id="root"><p>Feed the cat twice a day.</p><p>Dogs like walks.</p></div>
</body></html>`

func TestLooksLikeSPAShell(t *testing.T) {
	tests := []struct {
		name string
		html string
		want bool
	}{
		{name: "react root", html: spaShellHTML, want: true},
		{name: "vue app mount", html: `<html><body><div id="app"></div><script src="/app.js"></script></body></html>`, want: true},
		{name: "next empty", html: `<html><body><div id="__next"></div><script src="/_next/static/chunks/main.js"></script></body></html>`, want: true},
		{name: "angular app-root", html: `<html><body><app-root></app-root><script src="/main.js"></script></body></html>`, want: true},
		{name: "tiny body with script", html: `<html><body><script>window.boot=1</script></body></html>`, want: true},
		{name: "short page with script", html: `<html><body><p>This domain is for use in documentation examples without needing permission. This is not a service; avoid relying on it for testing and monitoring purposes.</p><script src="/s.js"></script></body></html>`, want: true},
		{name: "article", html: `<html><body><p>Feed the cat twice a day and keep fresh water in the bowl at all times, including overnight when the house is quiet.</p><p>Dogs like long walks in the park after breakfast and a shorter walk again before the evening meal.</p><p>Brush the coat once a week and keep the water bowl clean and full so the animals stay healthy through the winter.</p><script src="/analytics.js"></script></body></html>`, want: false},
		{name: "ssr next", html: `<html><body><div id="__next"><p>Feed the cat twice a day and keep fresh water in the bowl at all times, including overnight when the house is quiet.</p><p>Use fresh water and a quiet place to sleep every night after the last meal of the day.</p><p>Brush the coat once a week and trim the claws so the cat stays comfortable indoors.</p></div><script src="/_next/static/chunks/main.js"></script></body></html>`, want: false},
		{name: "short page no script", html: `<html><body><p>Hello.</p></body></html>`, want: false},
		{name: "example style", html: `<html><body><h1>Example Domain</h1><p>This domain is for use in illustrative examples in documents.</p></body></html>`, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := looksLikeSPAShell(tt.html); got != tt.want {
				t.Fatalf("looksLikeSPAShell = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestParseJSMode(t *testing.T) {
	for _, in := range []string{"auto", "ON", " off "} {
		got, err := parseJSMode(in)
		if err != nil {
			t.Fatalf("%q: %v", in, err)
		}
		if got != strings.ToLower(strings.TrimSpace(in)) {
			t.Fatalf("%q -> %q", in, got)
		}
	}
	if _, err := parseJSMode("maybe"); err == nil || !strings.Contains(err.Error(), "auto, on, or off") {
		t.Fatalf("err=%v", err)
	}
}

func TestFindBrowserDiscoversPATHName(t *testing.T) {
	old := lookPath
	lookPath = func(file string) (string, error) {
		if file == "chromium-browser" {
			return "/usr/bin/chromium-browser", nil
		}
		return "", exec.ErrNotFound
	}
	t.Cleanup(func() { lookPath = old })
	t.Setenv(browserEnvVar, "")

	got, err := findBrowser("")
	if err != nil {
		t.Fatal(err)
	}
	if got != "/usr/bin/chromium-browser" {
		t.Fatalf("path %q", got)
	}
}

func TestFindBrowserPrefersFlagThenEnv(t *testing.T) {
	dir := t.TempDir()
	flagBin := writeMockBrowser(t, dir, "flag-browser", "#!/bin/sh\necho flag\n")
	envBin := writeMockBrowser(t, dir, "env-browser", "#!/bin/sh\necho env\n")
	t.Setenv(browserEnvVar, envBin)

	got, err := findBrowser(flagBin)
	if err != nil {
		t.Fatal(err)
	}
	if got != flagBin {
		t.Fatalf("flag path %q", got)
	}
	got, err = findBrowser("")
	if err != nil {
		t.Fatal(err)
	}
	if got != envBin {
		t.Fatalf("env path %q", got)
	}
}

func TestFindBrowserMissing(t *testing.T) {
	old := lookPath
	lookPath = func(string) (string, error) { return "", exec.ErrNotFound }
	t.Cleanup(func() { lookPath = old })
	t.Setenv(browserEnvVar, "")

	_, err := findBrowser("")
	if err == nil || err.Error() != errBrowserMissing.Error() {
		t.Fatalf("err=%v", err)
	}
	if !strings.Contains(err.Error(), "chromium") || !strings.Contains(err.Error(), "GOREAD_BROWSER") {
		t.Fatalf("error should name the browsers and GOREAD_BROWSER: %v", err)
	}
}

func TestFindBrowserRejectsMissingCustomPath(t *testing.T) {
	_, err := findBrowser(filepath.Join(t.TempDir(), "no-such-chrome"))
	if err == nil || !strings.Contains(err.Error(), "not usable") {
		t.Fatalf("err=%v", err)
	}
}

func TestExecuteJSOnMissingBrowser(t *testing.T) {
	old := lookPath
	lookPath = func(file string) (string, error) {
		if file == pdfToTextName {
			return "/stub/pdftotext", nil
		}
		return "", exec.ErrNotFound
	}
	t.Cleanup(func() { lookPath = old })
	t.Setenv(browserEnvVar, "")

	srv := newHTMLServer(t, spaShellHTML, "text/html")
	var stdout strings.Builder
	code := executeWith([]string{"-js", "on", srv.URL, "cat"}, &stdout, allowLoopback, nil)
	if code == 0 {
		t.Fatalf("exit 0 stdout %s", stdout.String())
	}
	msg := decodeErr(t, stdout.String())
	if msg != errBrowserMissing.Error() {
		t.Fatalf("error %q", msg)
	}
}

func TestExecuteJSAutoFallsBackWithoutBrowser(t *testing.T) {
	old := lookPath
	lookPath = func(file string) (string, error) {
		if file == pdfToTextName {
			return "/stub/pdftotext", nil
		}
		return "", exec.ErrNotFound
	}
	t.Cleanup(func() { lookPath = old })
	t.Setenv(browserEnvVar, "")

	srv := newHTMLServer(t, spaShellHTML+"<p>Static fallback sentence about cats.</p>", "text/html")
	var stdout strings.Builder
	code := executeWith([]string{"-js", "auto", srv.URL, "cats"}, &stdout, allowLoopback, nil)
	if code != 0 {
		t.Fatalf("exit %d stdout %s", code, stdout.String())
	}
	got := decodeOK(t, stdout.String())
	if !strings.Contains(got.Text, "Static fallback") {
		t.Fatalf("text %q", got.Text)
	}
}

func TestExecuteJSOffKeepsHTTPHTML(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "launched")
	bin := writeMockBrowser(t, dir, "chrome", "#!/bin/sh\necho launched > "+marker+"\necho '"+renderedCatHTML+"'\n")

	srv := newHTMLServer(t, spaShellHTML+"<p>HTTP only cat text.</p>", "text/html")
	var stdout strings.Builder
	code := executeWith([]string{"-js", "off", "-browser", bin, srv.URL, "cat"}, &stdout, allowLoopback, nil)
	if code != 0 {
		t.Fatalf("exit %d stdout %s", code, stdout.String())
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("browser launched even though -js off")
	}
	got := decodeOK(t, stdout.String())
	if !strings.Contains(got.Text, "HTTP only cat text") {
		t.Fatalf("text %q", got.Text)
	}
}

func TestExecuteJSAutoRendersSPAThroughPipeline(t *testing.T) {
	dir := t.TempDir()
	bin := writeMockBrowser(t, dir, "chrome", "#!/bin/sh\ncat <<'EOF'\n"+renderedCatHTML+"EOF\n")

	srv := newHTMLServer(t, spaShellHTML, "text/html")
	var stdout strings.Builder
	code := executeWith([]string{"-js", "auto", "-browser", bin, "-max", "20", srv.URL, "cat"}, &stdout, allowLoopback, nil)
	if code != 0 {
		t.Fatalf("exit %d stdout %s", code, stdout.String())
	}
	got := decodeOK(t, stdout.String())
	if got.Title != "Cat App" {
		t.Fatalf("title %q", got.Title)
	}
	if got.Text != "Feed the cat twice a" {
		t.Fatalf("page 1 text %q", got.Text)
	}
	if got.Page != 1 || got.Pages < 2 {
		t.Fatalf("page %d pages %d", got.Page, got.Pages)
	}
	if len(got.Links) != 1 || got.Links[0].Text != "About Us" {
		t.Fatalf("links %#v", got.Links)
	}
	if !strings.HasSuffix(got.Links[0].URL, "/about") {
		t.Fatalf("link url %q", got.Links[0].URL)
	}

	stdout.Reset()
	code = executeWith([]string{"-js", "auto", "-browser", bin, "-max", "20", "-page", "2", srv.URL, "cat"}, &stdout, allowLoopback, nil)
	if code != 0 {
		t.Fatalf("page 2 exit %d stdout %s", code, stdout.String())
	}
	got = decodeOK(t, stdout.String())
	if got.Page != 2 || !strings.Contains(got.Text, "day.") {
		t.Fatalf("page 2 got %+v", got)
	}
}

func TestExecuteJSOnForcesRender(t *testing.T) {
	dir := t.TempDir()
	bin := writeMockBrowser(t, dir, "chrome", "#!/bin/sh\ncat <<'EOF'\n"+renderedCatHTML+"EOF\n")

	article := `<html><head><title>Plain</title></head><body><p>Dogs like walks in the park after breakfast every morning.</p></body></html>`
	srv := newHTMLServer(t, article, "text/html")
	var stdout strings.Builder
	code := executeWith([]string{"-js", "on", "-browser", bin, srv.URL, "cat"}, &stdout, allowLoopback, nil)
	if code != 0 {
		t.Fatalf("exit %d stdout %s", code, stdout.String())
	}
	got := decodeOK(t, stdout.String())
	if !strings.Contains(got.Text, "Feed the cat") {
		t.Fatalf("forced render text %q", got.Text)
	}
}

func TestExecuteJSONSSRFBlocksBrowserLaunch(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "launched")
	bin := writeMockBrowser(t, dir, "chrome", "#!/bin/sh\necho launched > "+marker+"\necho '<p>should not render</p>'\n")

	var hit bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit = true
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, spaShellHTML)
	}))
	t.Cleanup(srv.Close)

	var stdout strings.Builder
	code := execute([]string{"-js", "on", "-browser", bin, srv.URL, "secret"}, &stdout)
	if code == 0 {
		t.Fatal("expected SSRF block")
	}
	if hit {
		t.Fatal("loopback handler was called")
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("browser launched for a non-public URL")
	}
	msg := decodeErr(t, stdout.String())
	if !strings.Contains(msg, "refusing non-public") {
		t.Fatalf("error %q", msg)
	}
}

func TestRenderPageSSRFBeforeBrowser(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "launched")
	bin := writeMockBrowser(t, dir, "chrome", "#!/bin/sh\necho launched > "+marker+"\necho '<p>nope</p>'\n")

	_, err := renderPage(context.Background(), "http://127.0.0.1/admin", bin, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "refusing non-public") {
		t.Fatalf("err=%v", err)
	}
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Fatal("browser launched before the SSRF check")
	}

	_, err = renderPage(context.Background(), "file:///etc/passwd", bin, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "http and https") {
		t.Fatalf("file URL err=%v", err)
	}
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Fatal("browser launched for a file URL")
	}
}

func TestSSRFProxyBlocksPrivateTargets(t *testing.T) {
	p, err := startSSRFProxy(newFetcher(nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()

	proxyURL, err := url.Parse("http://" + p.Addr())
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{
		Timeout: 2 * time.Second,
		Transport: &http.Transport{
			Proxy: http.ProxyURL(proxyURL),
		},
	}
	resp, err := client.Get("http://127.0.0.1/admin")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("loopback status %d body %q", resp.StatusCode, body)
	}
	if !strings.Contains(string(body), "refusing non-public") {
		t.Fatalf("loopback body %q", body)
	}

	conn, err := net.DialTimeout("tcp", p.Addr(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_, _ = io.WriteString(conn, "CONNECT 169.254.169.254:80 HTTP/1.1\r\nHost: 169.254.169.254:80\r\n\r\n")
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 512)
	n, _ := conn.Read(buf)
	got := string(buf[:n])
	if !strings.Contains(got, "403") && !strings.Contains(got, "refusing non-public") {
		t.Fatalf("CONNECT response %q", got)
	}
}

func TestSSRFProxyAllowsCheckedLoopbackInTests(t *testing.T) {
	srv := newHTMLServer(t, "<p>proxied cat</p>", "text/html")
	p, err := startSSRFProxy(newFetcher(allowLoopback, nil))
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()

	proxyURL, err := url.Parse("http://" + p.Addr())
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{
		Timeout: 2 * time.Second,
		Transport: &http.Transport{
			Proxy: http.ProxyURL(proxyURL),
		},
	}
	resp, err := client.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(body), "proxied cat") {
		t.Fatalf("body %q", body)
	}
}

func TestHeadlessTimeoutKillsProcessGroup(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "child.pid")
	script := fmt.Sprintf("#!/bin/sh\nsleep 30 &\necho $! > %s\nwait\n", pidFile)
	bin := writeMockBrowser(t, dir, "hang-browser", script)

	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := runHeadlessDumpDOM(ctx, bin, "http://example.com/", newFetcher(allowLoopback, nil))
	if err == nil {
		t.Fatal("expected timeout")
	}
	if time.Since(start) > 5*time.Second {
		t.Fatalf("timeout took too long: %s", time.Since(start))
	}
	if !strings.Contains(err.Error(), "timed out") && !strings.Contains(err.Error(), "deadline") && !strings.Contains(err.Error(), "signal") {
		t.Fatalf("err=%v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		raw, readErr := os.ReadFile(pidFile)
		if readErr != nil {
			time.Sleep(20 * time.Millisecond)
			continue
		}
		pid := strings.TrimSpace(string(raw))
		if pid == "" {
			time.Sleep(20 * time.Millisecond)
			continue
		}
		if !processAlive(pid) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	raw, _ := os.ReadFile(pidFile)
	t.Fatalf("child process still alive after timeout: pid %s", strings.TrimSpace(string(raw)))
}

func TestHeadlessDumpDOMReadsMockOutput(t *testing.T) {
	dir := t.TempDir()
	bin := writeMockBrowser(t, dir, "chrome", "#!/bin/sh\ncat <<'EOF'\n"+renderedCatHTML+"EOF\n")
	htmlDoc, err := runHeadlessDumpDOM(context.Background(), bin, "http://example.com/", newFetcher(allowLoopback, nil))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(htmlDoc, "Feed the cat twice a day.") {
		t.Fatalf("html %q", htmlDoc)
	}
}

func TestRealBrowserRendersSPA(t *testing.T) {
	bin := realBrowserForTest()
	if bin == "" {
		t.Skip("no headless Chrome or Chromium binary")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.URL.Path == "/static/app.js" {
			_, _ = io.WriteString(w, `document.getElementById("root").innerHTML = "<p>Feed the cat twice a day.</p><a href='/about'>About Us</a>";`)
			return
		}
		_, _ = io.WriteString(w, `<!DOCTYPE html><html><head><title>Live SPA</title></head><body><div id="root"></div><script src="/static/app.js"></script></body></html>`)
	}))
	t.Cleanup(srv.Close)

	htmlDoc, err := renderPage(context.Background(), srv.URL, bin, allowLoopback, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := extractHTML(htmlDoc, srv.URL, "cat", 1500, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.text, "Feed the cat twice a day.") {
		t.Fatalf("rendered text %q html %q", got.text, htmlDoc)
	}
	if len(got.links) == 0 || got.links[0].Text != "About Us" {
		t.Fatalf("links %#v", got.links)
	}
}

func TestExecutePDFIgnoresJSOn(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "launched")
	bin := writeMockBrowser(t, dir, "chrome", "#!/bin/sh\necho launched > "+marker+"\necho '<p>should not render pdf</p>'\n")

	oldLook, oldRun := lookPath, runPDF
	lookPath = func(string) (string, error) { return "/stub/pdftotext", nil }
	runPDF = func(ctx context.Context, path string, pdf []byte) (string, error) {
		return "Feed the cat twice a day.", nil
	}
	t.Cleanup(func() {
		lookPath = oldLook
		runPDF = oldRun
	})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/pdf")
		_, _ = w.Write(minimalPDF("Feed the cat twice a day."))
	}))
	t.Cleanup(srv.Close)

	var stdout strings.Builder
	code := executeWith([]string{"-js", "on", "-browser", bin, srv.URL, "cat"}, &stdout, allowLoopback, nil)
	if code != 0 {
		t.Fatalf("exit %d stdout %s", code, stdout.String())
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("browser launched for a PDF")
	}
	got := decodeOK(t, stdout.String())
	if !strings.Contains(got.Text, "cat") {
		t.Fatalf("text %q", got.Text)
	}
}

func TestExecuteBadJSFlag(t *testing.T) {
	var stdout strings.Builder
	code := execute([]string{"-js", "sometimes", "http://example.com", "q"}, &stdout)
	if code == 0 {
		t.Fatalf("exit 0 stdout %s", stdout.String())
	}
	msg := decodeErr(t, stdout.String())
	if !strings.Contains(msg, "auto, on, or off") {
		t.Fatalf("error %q", msg)
	}
}

func writeMockBrowser(t *testing.T, dir, name, script string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func processAlive(pid string) bool {
	var n int
	for _, c := range pid {
		if c < '0' || c > '9' {
			return false
		}
		n = n*10 + int(c-'0')
	}
	if n <= 0 {
		return false
	}
	err := syscall.Kill(n, 0)
	return err == nil
}

func realBrowserForTest() string {
	for _, path := range []string{
		"/usr/bin/google-chrome-stable",
		"/usr/bin/chromium",
		"/usr/bin/chromium-browser",
		"/opt/google/chrome/chrome",
	} {
		if checkExecutable(path) == nil {
			return path
		}
	}
	path, err := findBrowser("")
	if err != nil {
		return ""
	}
	return path
}
