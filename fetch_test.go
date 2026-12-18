package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestIsPublicIP(t *testing.T) {
	tests := []struct {
		ip   string
		want bool
	}{
		{ip: "1.1.1.1", want: true},
		{ip: "8.8.8.8", want: true},
		{ip: "9.9.9.9", want: true},
		{ip: "100.63.255.255", want: true},
		{ip: "100.128.0.1", want: true},
		{ip: "172.15.5.5", want: true},
		{ip: "172.32.5.5", want: true},
		{ip: "192.169.1.1", want: true},
		{ip: "11.0.0.1", want: true},
		{ip: "2606:4700:4700::1111", want: true},
		{ip: "2001:4860:4860::8888", want: true},
		{ip: "::ffff:1.1.1.1", want: true},

		{ip: "127.0.0.1", want: false},
		{ip: "127.0.0.2", want: false},
		{ip: "::1", want: false},
		{ip: "10.1.2.3", want: false},
		{ip: "172.16.0.1", want: false},
		{ip: "172.31.255.255", want: false},
		{ip: "192.168.1.1", want: false},
		{ip: "169.254.169.254", want: false},
		{ip: "fe80::1", want: false},
		{ip: "100.64.0.1", want: false},
		{ip: "100.127.255.255", want: false},
		{ip: "224.0.0.1", want: false},
		{ip: "ff02::1", want: false},
		{ip: "ff01::1", want: false},
		{ip: "0.0.0.0", want: false},
		{ip: "::", want: false},
		{ip: "255.255.255.255", want: false},
		{ip: "0.1.2.3", want: false},
		{ip: "192.0.2.1", want: false},
		{ip: "198.51.100.1", want: false},
		{ip: "203.0.113.1", want: false},
		{ip: "198.18.0.1", want: false},
		{ip: "240.0.0.1", want: false},
		{ip: "192.0.0.8", want: false},
		{ip: "192.88.99.1", want: false},
		{ip: "2001:db8::1", want: false},
		{ip: "fc00::1", want: false},
		{ip: "fd12::1", want: false},
		{ip: "fec0::1", want: false},
		{ip: "100::1", want: false},
		{ip: "2001:2::1", want: false},
		{ip: "2001::1", want: false},
		{ip: "2002:a00:1::", want: false},
		{ip: "64:ff9b::a00:1", want: false},
		{ip: "::a00:1", want: false},
		{ip: "::ffff:127.0.0.1", want: false},
		{ip: "::ffff:10.0.0.1", want: false},
		{ip: "::ffff:100.64.0.1", want: false},
		{ip: "::ffff:169.254.169.254", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.ip, func(t *testing.T) {
			ip := net.ParseIP(tt.ip)
			if ip == nil {
				t.Fatalf("ParseIP(%q) failed", tt.ip)
			}
			if got := isPublicIP(ip); got != tt.want {
				t.Fatalf("isPublicIP(%s) = %v, want %v", tt.ip, got, tt.want)
			}
		})
	}
	if isPublicIP(nil) {
		t.Fatal("nil IP should be refused")
	}
}

func TestCheckDialAddress(t *testing.T) {
	if err := checkDialAddress("1.1.1.1:443", nil); err != nil {
		t.Fatal(err)
	}
	if err := checkDialAddress("8.8.8.8:80", nil); err != nil {
		t.Fatal(err)
	}
	for _, addr := range []string{"127.0.0.1:80", "10.0.0.1:80", "[::1]:443", "not-a-host:80", "just-a-host"} {
		if err := checkDialAddress(addr, nil); err == nil || !strings.Contains(err.Error(), "refusing") {
			t.Fatalf("%s err = %v", addr, err)
		}
	}
}

func TestDialerControlRefusesLoopback(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if err := ln.(*net.TCPListener).SetDeadline(time.Now().Add(500 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	var accepted atomic.Bool
	done := make(chan struct{})
	go func() {
		defer close(done)
		c, err := ln.Accept()
		if err == nil {
			c.Close()
			accepted.Store(true)
		}
	}()

	d := &net.Dialer{
		Timeout: time.Second,
		Control: func(network, address string, _ syscall.RawConn) error {
			return checkDialAddress(address, nil)
		},
	}
	conn, err := d.Dial("tcp", ln.Addr().String())
	if err == nil {
		conn.Close()
		t.Fatal("dialed loopback")
	}
	if !strings.Contains(err.Error(), "refusing non-public") {
		t.Fatalf("dial err %v", err)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("accept did not finish")
	}
	if accepted.Load() {
		t.Fatal("loopback connection was accepted")
	}
}

func TestDialUsesCheckedAddress(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_, port, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}

	var connected atomic.Bool
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		connected.Store(true)
		_ = c.SetDeadline(time.Now().Add(2 * time.Second))
		buf := make([]byte, 2048)
		_, _ = c.Read(buf)
		body := "<html><body><p>pinned address</p></body></html>"
		fmt.Fprintf(c, "HTTP/1.1 200 OK\r\nContent-Type: text/html; charset=utf-8\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", len(body), body)
	}()

	lookup := func(ctx context.Context, host string) ([]net.IP, error) {
		if host != "name.test" {
			return nil, fmt.Errorf("unexpected host %s", host)
		}
		return []net.IP{net.ParseIP("127.0.0.1")}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	page, err := fetchPage(ctx, "http://name.test:"+port+"/x", allowLoopback, lookup)
	if err != nil {
		t.Fatal(err)
	}
	if !connected.Load() {
		t.Fatal("did not connect to the looked-up address")
	}
	if !strings.Contains(page.html, "pinned address") {
		t.Fatalf("html %q", page.html)
	}
}

func TestDialRefusesRebind(t *testing.T) {
	var n atomic.Int32
	lookup := func(ctx context.Context, host string) ([]net.IP, error) {
		if host != "rebind.test" {
			return nil, fmt.Errorf("unexpected host %s", host)
		}
		if n.Add(1) == 1 {
			return []net.IP{net.ParseIP("1.1.1.1")}, nil
		}
		return []net.IP{net.ParseIP("10.9.8.7")}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, err := fetchPage(ctx, "http://rebind.test/page", nil, lookup)
	if n.Load() < 2 {
		t.Fatalf("dial path did not look up again (calls=%d err=%v)", n.Load(), err)
	}
	if err == nil || !strings.Contains(err.Error(), "refusing non-public") {
		t.Fatalf("err=%v", err)
	}
}

func TestRedirectToPrivateIsBlocked(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Redirect(w, r, "http://10.255.255.1/secret", http.StatusFound)
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, err := fetchPage(ctx, srv.URL, allowLoopback, nil)
	if err == nil || !strings.Contains(err.Error(), "refusing non-public") {
		t.Fatalf("err=%v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("hits=%d, first hop should run and the private target should not", hits.Load())
	}
}

func TestRedirectToAllowedHost(t *testing.T) {
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, "<title>Landed</title><p>final page text</p>")
	}))
	defer second.Close()
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, second.URL+"/cats", http.StatusFound)
	}))
	defer first.Close()

	page, err := fetchPage(context.Background(), first.URL, allowLoopback, nil)
	if err != nil {
		t.Fatal(err)
	}
	if page.finalURL != second.URL+"/cats" {
		t.Fatalf("final URL %q", page.finalURL)
	}
	title, text, err := relevantText(page.html, "final", 1500)
	if err != nil {
		t.Fatal(err)
	}
	if title != "Landed" || text != "final page text" {
		t.Fatalf("title %q text %q", title, text)
	}
}

func TestTooManyRedirects(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Redirect(w, r, "/", http.StatusFound)
	}))
	defer srv.Close()

	_, err := fetchPage(context.Background(), srv.URL, allowLoopback, nil)
	if err == nil || !strings.Contains(err.Error(), "stopped after 5 redirects") {
		t.Fatalf("err=%v", err)
	}
	if hits.Load() != maxRedirects {
		t.Fatalf("hits=%d, want %d", hits.Load(), maxRedirects)
	}
}

func TestRejectsNonHTML(t *testing.T) {
	tests := []struct {
		name        string
		contentType string
	}{
		{name: "plain", contentType: "text/plain; charset=utf-8"},
		{name: "json", contentType: "application/json"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", tt.contentType)
				_, _ = io.WriteString(w, "not a page")
			}))
			defer srv.Close()

			_, err := fetchPage(context.Background(), srv.URL, allowLoopback, nil)
			if err == nil || !strings.Contains(err.Error(), "not HTML") {
				t.Fatalf("err=%v", err)
			}
		})
	}
}

func TestAcceptsXHTML(t *testing.T) {
	srv := newHTMLServer(t, "<html><head><title>X</title></head><body><p>xhtml body</p></body></html>", "application/xhtml+xml; charset=utf-8")
	page, err := fetchPage(context.Background(), srv.URL, allowLoopback, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, text, err := relevantText(page.html, "xhtml", 1500)
	if err != nil {
		t.Fatal(err)
	}
	if text != "xhtml body" {
		t.Fatalf("text %q", text)
	}
}

func TestBodyTooLarge(t *testing.T) {
	payload := strings.Repeat("a", maxBodyBytes+1)
	srv := newHTMLServer(t, "<p>"+payload+"</p>", "text/html")
	_, err := fetchPage(context.Background(), srv.URL, allowLoopback, nil)
	if err == nil || !strings.Contains(err.Error(), "larger than 1MB") {
		t.Fatalf("err=%v", err)
	}
}

func TestLatin1Charset(t *testing.T) {
	body := "<html><body><p>caf\xe9</p></body></html>"
	srv := newHTMLServer(t, body, "text/html; charset=iso-8859-1")
	page, err := fetchPage(context.Background(), srv.URL, allowLoopback, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, text, err := relevantText(page.html, "cafe", 1500)
	if err != nil {
		t.Fatal(err)
	}
	if text != "cafe" {
		t.Fatalf("text %q", text)
	}
}

func TestUnsupportedCharset(t *testing.T) {
	srv := newHTMLServer(t, "<p>hi</p>", "text/html; charset=utf-16")
	_, err := fetchPage(context.Background(), srv.URL, allowLoopback, nil)
	if err == nil || !strings.Contains(err.Error(), "charset") {
		t.Fatalf("err=%v", err)
	}
}

func TestIgnoresProxyEnv(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	t.Setenv("http_proxy", "http://127.0.0.1:1")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	t.Setenv("https_proxy", "http://127.0.0.1:1")
	t.Setenv("ALL_PROXY", "http://127.0.0.1:1")

	srv := newHTMLServer(t, "<p>direct connection</p>", "text/html")
	page, err := fetchPage(context.Background(), srv.URL, allowLoopback, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(page.html, "direct connection") {
		t.Fatalf("html %q", page.html)
	}
}

func TestAllowIsUsedAtDial(t *testing.T) {
	var calls atomic.Int32
	allow := func(ip net.IP) bool {
		calls.Add(1)
		return allowLoopback(ip)
	}
	srv := newHTMLServer(t, "<p>counted</p>", "text/html")
	if _, err := fetchPage(context.Background(), srv.URL, allow, nil); err != nil {
		t.Fatal(err)
	}
	// Once while resolving, once before dial, and once in Dialer.Control.
	if calls.Load() < 3 {
		t.Fatalf("allow calls = %d, want at least 3", calls.Load())
	}
}

func TestHTTPErrorAndEmptyHTML(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "missing", http.StatusNotFound)
	}))
	defer srv.Close()
	_, err := fetchPage(context.Background(), srv.URL, allowLoopback, nil)
	if err == nil || !strings.Contains(err.Error(), "HTTP 404") {
		t.Fatalf("err=%v", err)
	}

	empty := newHTMLServer(t, "", "text/html")
	page, err := fetchPage(context.Background(), empty.URL, allowLoopback, nil)
	if err != nil {
		t.Fatal(err)
	}
	title, text, err := relevantText(page.html, "anything", 1500)
	if err != nil {
		t.Fatal(err)
	}
	if title != "" || text != "" {
		t.Fatalf("title %q text %q", title, text)
	}
}

func TestUserAgentAndAccept(t *testing.T) {
	got := make(chan [2]string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got <- [2]string{r.Header.Get("User-Agent"), r.Header.Get("Accept")}
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<p>hello</p>")
	}))
	defer srv.Close()
	if _, err := fetchPage(context.Background(), srv.URL, allowLoopback, nil); err != nil {
		t.Fatal(err)
	}
	hdr := <-got
	if hdr[0] != userAgent {
		t.Fatalf("User-Agent %q", hdr[0])
	}
	if !strings.Contains(hdr[1], "text/html") || !strings.Contains(hdr[1], "application/pdf") {
		t.Fatalf("Accept %q", hdr[1])
	}
}

func TestMixedPublicAndPrivateIsRefused(t *testing.T) {
	lookup := func(ctx context.Context, host string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("1.1.1.1"), net.ParseIP("10.1.2.3")}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, err := fetchPage(ctx, "http://mixed.test/", nil, lookup)
	if err == nil || !strings.Contains(err.Error(), "refusing non-public") {
		t.Fatalf("err=%v", err)
	}
}

func TestWindows1252Quote(t *testing.T) {
	body := "<p>say \x93hi\x94</p>"
	srv := newHTMLServer(t, body, "text/html; charset=windows-1252")
	page, err := fetchPage(context.Background(), srv.URL, allowLoopback, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, text, err := relevantText(page.html, "say", 1500)
	if err != nil {
		t.Fatal(err)
	}
	if text != `say "hi"` {
		t.Fatalf("text %q", text)
	}
}

func TestHTTPSURLIsAllowed(t *testing.T) {
	u, err := parsePageURL("https://example.com/cats")
	if err != nil {
		t.Fatal(err)
	}
	if u.Scheme != "https" || u.Hostname() != "example.com" {
		t.Fatalf("url = %s", u)
	}
}

func TestUserinfoRejectedBeforeLookup(t *testing.T) {
	_, err := parsePageURL("http://user:secret@example.com/")
	if err == nil || !strings.Contains(err.Error(), "userinfo") {
		t.Fatalf("err=%v", err)
	}
	if err != nil && strings.Contains(err.Error(), "secret") {
		t.Fatalf("leaked secret: %v", err)
	}
}
