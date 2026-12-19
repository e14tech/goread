package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	// maxProxyBodyBytes caps one proxied response. Scripts and JSON
	// payloads can be larger than an article, but they still need a lid.
	maxProxyBodyBytes = 10 << 20

	proxyHeaderTimeout = 5 * time.Second
)

// ssrfProxy is a loopback HTTP proxy that applies the same public-address
// checks as fetch.go. Chrome is started with --proxy-server pointing here
// so redirects, scripts, and fetch() calls cannot reach the LAN.
type ssrfProxy struct {
	fetcher *fetcher
	ln      net.Listener
	srv     *http.Server
}

func startSSRFProxy(f *fetcher) (*ssrfProxy, error) {
	if f == nil {
		f = newFetcher(nil, nil)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	p := &ssrfProxy{fetcher: f, ln: ln}
	p.srv = &http.Server{
		Handler:           p,
		ReadHeaderTimeout: proxyHeaderTimeout,
		BaseContext: func(net.Listener) context.Context {
			return context.Background()
		},
	}
	go func() {
		_ = p.srv.Serve(ln)
	}()
	return p, nil
}

func (p *ssrfProxy) Addr() string {
	return p.ln.Addr().String()
}

func (p *ssrfProxy) Close() {
	if p == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = p.srv.Shutdown(ctx)
	_ = p.ln.Close()
}

func (p *ssrfProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodConnect {
		p.handleConnect(w, r)
		return
	}
	p.handleHTTP(w, r)
}

// handleConnect tunnels HTTPS after the target address passes the SSRF
// guard. Chrome then speaks TLS to the public server through the tunnel.
func (p *ssrfProxy) handleConnect(w http.ResponseWriter, r *http.Request) {
	hostport := r.Host
	if hostport == "" {
		hostport = r.URL.Host
	}
	target, err := connectURL(hostport)
	if err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	ctx := r.Context()
	if err := p.fetcher.vet(ctx, target); err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	dest, err := p.fetcher.dialContext(ctx, "tcp", hostPort(target))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		dest.Close()
		http.Error(w, "proxy cannot hijack the connection", http.StatusInternalServerError)
		return
	}
	client, _, err := hj.Hijack()
	if err != nil {
		dest.Close()
		return
	}
	defer client.Close()
	defer dest.Close()
	_, _ = io.WriteString(client, "HTTP/1.1 200 Connection Established\r\n\r\n")
	go func() {
		_, _ = io.Copy(dest, client)
		_ = dest.Close()
	}()
	_, _ = io.Copy(client, dest)
}

// handleHTTP forwards a plain HTTP proxy request. Redirects are passed
// back to Chrome, which then asks the proxy for the next hop. That next
// hop is vetted again.
func (p *ssrfProxy) handleHTTP(w http.ResponseWriter, r *http.Request) {
	target, err := proxyRequestURL(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	ctx := r.Context()
	if err := p.fetcher.vet(ctx, target); err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}

	outReq, err := http.NewRequestWithContext(ctx, r.Method, target.String(), r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	copyHeaders(outReq.Header, r.Header)
	outReq.Header.Del("Proxy-Connection")
	outReq.Header.Del("Proxy-Authorization")
	outReq.RequestURI = ""

	resp, err := p.transport().RoundTrip(outReq)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	copyHeaders(w.Header(), resp.Header)
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, io.LimitReader(resp.Body, maxProxyBodyBytes+1))
}

func (p *ssrfProxy) transport() *http.Transport {
	return &http.Transport{
		Proxy: func(*http.Request) (*url.URL, error) {
			return nil, nil
		},
		DialContext:            p.fetcher.dialContext,
		DisableKeepAlives:      true,
		ForceAttemptHTTP2:      false,
		MaxResponseHeaderBytes: 16 << 10,
		TLSHandshakeTimeout:    dialTimeout,
		ResponseHeaderTimeout:  dialTimeout,
		ExpectContinueTimeout:  time.Second,
	}
}

func proxyRequestURL(r *http.Request) (*url.URL, error) {
	if r.URL != nil && r.URL.IsAbs() {
		u := *r.URL
		if err := validateURL(&u); err != nil {
			return nil, err
		}
		return &u, nil
	}
	raw := r.URL.RequestURI()
	if r.Host != "" && (r.URL == nil || r.URL.Host == "") {
		scheme := "http"
		raw = scheme + "://" + r.Host + raw
	}
	return parsePageURL(raw)
}

func connectURL(hostport string) (*url.URL, error) {
	hostport = strings.TrimSpace(hostport)
	if hostport == "" {
		return nil, fmt.Errorf("CONNECT target is empty")
	}
	host, port, err := net.SplitHostPort(hostport)
	if err != nil {
		host = hostport
		port = "443"
	}
	u := &url.URL{Scheme: "https", Host: net.JoinHostPort(host, port)}
	if err := validateURL(u); err != nil {
		return nil, err
	}
	return u, nil
}

func hostPort(u *url.URL) string {
	port := u.Port()
	if port == "" {
		if u.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	return net.JoinHostPort(u.Hostname(), port)
}

func copyHeaders(dst, src http.Header) {
	for k, vs := range src {
		if hopByHopHeader(k) {
			continue
		}
		for _, v := range vs {
			dst.Add(k, v)
		}
	}
}

func hopByHopHeader(k string) bool {
	switch strings.ToLower(k) {
	case "connection", "keep-alive", "proxy-authenticate", "proxy-authorization",
		"proxy-connection", "te", "trailer", "trailers", "transfer-encoding", "upgrade":
		return true
	default:
		return false
	}
}
