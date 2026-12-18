package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"time"
)

const (
	// requestTimeout bounds the whole fetch, including redirects.
	// ollama-door's tool timeout is the backstop. This should fire
	// first. The example door config uses 30s, which leaves room.
	requestTimeout = 15 * time.Second

	// dialTimeout bounds one TCP connection.
	dialTimeout = 10 * time.Second

	// maxRedirects is how many hops we will follow. The count matches
	// net/http's own check: stop when this many requests have already
	// been made and the last one is still a redirect.
	maxRedirects = 5

	// maxBodyBytes is the most HTML we will read. The cap is on the
	// decoded body, so a compressed page cannot expand without limit.
	// 1MB is plenty for an article and small enough to throw away.
	maxBodyBytes = 1 << 20

	// maxPDFBytes is the most PDF we will read. PDFs are larger than
	// HTML articles, and pdftotext needs the whole file. 10MB is the cap.
	maxPDFBytes = 10 << 20

	// maxURLBytes rejects a huge address before we dial it. The URL
	// is also copied into the JSON, and that JSON must stay small.
	maxURLBytes = 2048

	// userAgent identifies this program. It does not pretend to be a browser.
	userAgent = "goread (https://github.com/e14tech/goread)"
)

// allowFunc reports whether ip may be dialed.
// The program passes isPublicIP. Tests pass a different function so an
// httptest server on 127.0.0.1 can be reached. nil means isPublicIP.
// There is no command-line flag for this.
type allowFunc func(net.IP) bool

// lookupFunc resolves a host. Tests pass a fake so they can simulate
// DNS rebinding without the network. nil means the system resolver.
type lookupFunc func(ctx context.Context, host string) ([]net.IP, error)

// fetchedPage is what we kept from the response, and the address we
// ended on after redirects. HTML is decoded to UTF-8. A PDF is the
// raw bytes, still to be passed through pdftotext.
type fetchedPage struct {
	finalURL string
	html     string
	pdf      []byte
	isPDF    bool
}

// fetcher is one page fetch. allow and lookup are fixed for the call.
type fetcher struct {
	allow  allowFunc
	lookup lookupFunc
}

// blockedNets are special-use ranges the net.IP helpers do not already
// reject. IsPrivate covers RFC 1918 and IPv6 unique-local. IsLoopback,
// IsLinkLocalUnicast, and IsMulticast cover the other common cases.
// Anything in this list is still not a public web server.
//
// Several IPv6 prefixes are here because they embed an IPv4 address.
// 2002:a00:1:: is 6to4 for 10.0.0.1. Blocking the prefix is simpler
// than unpacking it, and a normal site is not on those prefixes.
var blockedNets = mustCIDRs([]string{
	"0.0.0.0/8",       // "this" network (0.0.0.0 itself is unspecified)
	"100.64.0.0/10",   // carrier-grade NAT (RFC 6598)
	"192.0.0.0/24",    // IETF protocol assignments
	"192.0.2.0/24",    // TEST-NET-1 documentation
	"192.88.99.0/24",  // 6to4 relay anycast
	"198.18.0.0/15",   // benchmarking
	"198.51.100.0/24", // TEST-NET-2 documentation
	"203.0.113.0/24",  // TEST-NET-3 documentation
	"240.0.0.0/4",     // reserved
	"::/96",           // IPv4-compatible IPv6 (embeds an IPv4 address)
	"100::/64",        // discard-only
	"2001::/32",       // Teredo (embeds an IPv4 address)
	"2001:2::/48",     // benchmarking
	"2001:db8::/32",   // documentation
	"2002::/16",       // 6to4 (embeds an IPv4 address)
	"64:ff9b::/96",    // NAT64 well-known prefix (embeds an IPv4 address)
	"64:ff9b:1::/48",  // NAT64 local-use prefix
	"fec0::/10",       // deprecated site-local
})

// mustCIDRs parses cidrs at startup. A bad entry is a programming
// mistake, so it panics instead of failing open.
func mustCIDRs(cidrs []string) []*net.IPNet {
	nets := make([]*net.IPNet, 0, len(cidrs))
	for _, cidr := range cidrs {
		_, n, err := net.ParseCIDR(cidr)
		if err != nil {
			panic("goread: bad CIDR " + cidr)
		}
		nets = append(nets, n)
	}
	return nets
}

// isPublicIP reports whether ip is a normal public unicast address.
// The model picks the URL. Refusing everything else stops a caller
// from pointing goread at the LAN, cloud metadata, or a loopback service.
func isPublicIP(ip net.IP) bool {
	if len(ip) != net.IPv4len && len(ip) != net.IPv6len {
		return false
	}
	// Each case is one reason to refuse. Some overlap with
	// IsGlobalUnicast. The names are here so the check is easy to read.
	switch {
	case ip.IsLoopback():
		return false
	case ip.IsPrivate():
		return false
	case ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast():
		return false
	case ip.IsMulticast() || ip.IsInterfaceLocalMulticast():
		return false
	case ip.IsUnspecified():
		return false
	case !ip.IsGlobalUnicast():
		// Broadcast, and anything else that is not ordinary unicast.
		return false
	}
	if v4 := ip.To4(); v4 != nil {
		// ::ffff:10.0.0.1 is an IPv4 address written as IPv6.
		// Check the IPv4 form against the ranges below.
		ip = v4
	}
	for _, n := range blockedNets {
		if n.Contains(ip) {
			return false
		}
	}
	return true
}

// fetchPage GETs rawURL and returns HTML as UTF-8 or a PDF as bytes.
// allow and lookup may be nil. See allowFunc and lookupFunc.
// The SSRF checks are the same for HTML and PDF: DNS, every redirect,
// and dial time.
func fetchPage(ctx context.Context, rawURL string, allow allowFunc, lookup lookupFunc) (fetchedPage, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	u, err := parsePageURL(rawURL)
	if err != nil {
		return fetchedPage{}, err
	}
	f := newFetcher(allow, lookup)
	// Two limits, on purpose. The parent context can cancel the call,
	// and a test can pass a shorter one. requestTimeout is the backstop.
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	if err := f.vet(ctx, u); err != nil {
		return fetchedPage{}, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return fetchedPage{}, err
	}
	req.Header.Set("User-Agent", userAgent)
	// HTML is preferred. PDF is accepted when that is what the server sends.
	req.Header.Set("Accept", "text/html, application/xhtml+xml;q=0.9, application/pdf;q=0.8")

	resp, err := f.client().Do(req)
	if err != nil {
		if resp != nil && resp.Body != nil {
			resp.Body.Close()
		}
		if ctx.Err() != nil {
			return fetchedPage{}, fmt.Errorf("fetch timed out after %s for %s: %w", requestTimeout, u.String(), err)
		}
		return fetchedPage{}, fmt.Errorf("fetch failed for %s: %w", u.String(), err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fetchedPage{}, fmt.Errorf("fetch failed: HTTP %d %s for %s", resp.StatusCode, http.StatusText(resp.StatusCode), requestURLString(resp, u))
	}
	final := resp.Request.URL
	if final == nil {
		final = u
	}
	if err := validateURL(final); err != nil {
		return fetchedPage{}, err
	}
	body, charset, isPDF, err := readLimitedBody(resp)
	if err != nil {
		return fetchedPage{}, err
	}
	if isPDF {
		return fetchedPage{finalURL: final.String(), pdf: body, isPDF: true}, nil
	}
	decoded, err := decodeBody(body, charset)
	if err != nil {
		return fetchedPage{}, err
	}
	return fetchedPage{finalURL: final.String(), html: decoded}, nil
}

func newFetcher(allow allowFunc, lookup lookupFunc) *fetcher {
	if allow == nil {
		allow = isPublicIP
	}
	if lookup == nil {
		lookup = defaultLookup
	}
	return &fetcher{allow: allow, lookup: lookup}
}

// client builds the HTTP client for this fetch.
// The default client is not used. It would follow redirects, honor
// HTTP_PROXY, and dial whatever DNS returns. A proxy would connect
// from another machine and skip the dial check.
func (f *fetcher) client() *http.Client {
	return &http.Client{
		Timeout:       requestTimeout,
		CheckRedirect: f.checkRedirect,
		Transport: &http.Transport{
			Proxy: func(*http.Request) (*url.URL, error) {
				return nil, nil
			},
			DialContext:            f.dialContext,
			DisableKeepAlives:      true,
			ForceAttemptHTTP2:      false,
			MaxResponseHeaderBytes: 16 << 10,
			TLSHandshakeTimeout:    dialTimeout,
			ResponseHeaderTimeout:  dialTimeout,
			ExpectContinueTimeout:  time.Second,
		},
	}
}

// checkRedirect runs before each hop. len(via) is how many requests
// have already been made. We also drop Referer so the previous address
// is not sent to the next host.
func (f *fetcher) checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= maxRedirects {
		return fmt.Errorf("stopped after %d redirects; last hop was %s", maxRedirects, req.URL)
	}
	req.Header.Del("Referer")
	return f.vet(req.Context(), req.URL)
}

// vet checks the scheme and resolves the host. Every returned address
// must be allowed. A host that answers with both a public and a private
// address is refused: one of them could be the LAN.
func (f *fetcher) vet(ctx context.Context, u *url.URL) error {
	if err := validateURL(u); err != nil {
		return err
	}
	if len(u.String()) > maxURLBytes {
		return fmt.Errorf("URL is %d bytes, which exceeds the %d byte limit", len(u.String()), maxURLBytes)
	}
	ips, err := f.lookup(ctx, u.Hostname())
	if err != nil {
		return fmt.Errorf("DNS lookup failed for %s: %w", u.Hostname(), err)
	}
	if len(ips) == 0 {
		return fmt.Errorf("DNS lookup for %s returned no addresses", u.Hostname())
	}
	for _, ip := range ips {
		if !f.allow(ip) {
			return fmt.Errorf("refusing non-public address %s for %s: goread only fetches public internet addresses (SSRF guard)", ip, u.Hostname())
		}
	}
	return nil
}

// dialContext looks the host up again and dials only if every address
// is still allowed. The earlier check is not enough by itself: DNS can
// answer with a public address first and a private one when we connect
// (DNS rebinding). We dial the IP from this second lookup, not the
// hostname, so the connect cannot use a third answer.
//
// Control checks the socket address immediately before the kernel
// connects. That is the same rule, applied to the address we are
// about to use.
func (f *fetcher) dialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	if network != "tcp" && network != "tcp4" && network != "tcp6" {
		return nil, fmt.Errorf("refusing dial network %s: only TCP is allowed", network)
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("dial %s: %w", addr, err)
	}
	ips, err := f.lookup(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("DNS lookup failed for %s at dial time: %w", host, err)
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("DNS lookup for %s at dial time returned no addresses", host)
	}
	for _, ip := range ips {
		if err := checkDialAddress(net.JoinHostPort(ip.String(), port), f.allow); err != nil {
			return nil, err
		}
	}
	dialer := &net.Dialer{
		Timeout:   dialTimeout,
		KeepAlive: -1, // one page, then we are done
		Control: func(network, address string, _ syscall.RawConn) error {
			return checkDialAddress(address, f.allow)
		},
	}
	var last error
	for _, ip := range ips {
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return conn, nil
		}
		last = err
	}
	if last == nil {
		last = errors.New("no address to dial")
	}
	return nil, last
}

// checkDialAddress applies allow to the IP inside address, which is
// host:port. A non-IP host is refused. Control is supposed to see the
// address we are about to connect to, and that address is an IP.
func checkDialAddress(address string, allow allowFunc) error {
	if allow == nil {
		allow = isPublicIP
	}
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("refusing dial address %q: expected host:port with an IP", address)
	}
	ip := net.ParseIP(host)
	if ip == nil || !allow(ip) {
		return fmt.Errorf("refusing non-public address %s: goread only dials public internet addresses (SSRF guard)", host)
	}
	return nil
}

// defaultLookup resolves host. An IP literal is returned as itself,
// with no DNS query.
func defaultLookup(ctx context.Context, host string) ([]net.IP, error) {
	if ip := net.ParseIP(host); ip != nil {
		return []net.IP{ip}, nil
	}
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	ips := make([]net.IP, 0, len(addrs))
	for _, a := range addrs {
		if a.IP != nil {
			ips = append(ips, a.IP)
		}
	}
	return ips, nil
}

// parsePageURL checks raw before any network call.
func parsePageURL(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, errors.New("URL is required: pass an http or https page address")
	}
	if len(raw) > maxURLBytes {
		return nil, fmt.Errorf("URL is %d bytes, which exceeds the %d byte limit", len(raw), maxURLBytes)
	}
	// A space, backslash, or control character can hide the real host
	// from a looser parser. Reject it instead of guessing.
	if strings.ContainsAny(raw, " \t\r\n\\") || strings.ContainsRune(raw, 0) {
		return nil, errors.New("URL contains a space, backslash, or control character, which can hide the real host")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid URL %q: %v", raw, err)
	}
	if err := validateURL(u); err != nil {
		return nil, err
	}
	return u, nil
}

// validateURL allows only absolute http and https URLs with a host
// and no username or password. The password would otherwise show up
// in errors and in the result URL.
func validateURL(u *url.URL) error {
	if u == nil {
		return errors.New("missing URL")
	}
	switch u.Scheme {
	case "http", "https":
	case "":
		return errors.New("only http and https URLs are allowed; the address has no scheme")
	default:
		return fmt.Errorf("only http and https URLs are allowed, not %s", u.Scheme)
	}
	if u.User != nil {
		return errors.New("URL userinfo is not allowed: remove the username and password from the address")
	}
	if u.Hostname() == "" {
		return errors.New("URL host is empty")
	}
	if p := u.Port(); p != "" {
		n, err := parsePort(p)
		if err != nil || n < 1 || n > 65535 {
			return fmt.Errorf("URL port %q is invalid; use a port from 1 to 65535", p)
		}
	}
	return nil
}

func parsePort(p string) (int, error) {
	n := 0
	if p == "" {
		return 0, errors.New("empty port")
	}
	for _, c := range p {
		if c < '0' || c > '9' {
			return 0, errors.New("bad port")
		}
		n = n*10 + int(c-'0')
		if n > 65535 {
			return 0, errors.New("bad port")
		}
	}
	return n, nil
}

// readLimitedBody checks the content type, then reads at most cap+1.
// The extra byte tells "exactly the cap" apart from "bigger than the
// cap". A bigger page is an error. We do not parse a cut-off document.
// HTML stays at 1MB. PDF may be up to 10MB.
func readLimitedBody(resp *http.Response) ([]byte, string, bool, error) {
	media, params, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || (!htmlMedia(media) && !pdfMedia(media)) {
		raw := strings.TrimSpace(resp.Header.Get("Content-Type"))
		if raw == "" {
			return nil, "", false, errors.New("unsupported Content-Type: response has no Content-Type; goread accepts text/html, application/xhtml+xml, and application/pdf")
		}
		if media == "" {
			media = raw
		}
		return nil, "", false, fmt.Errorf("unsupported Content-Type %q; goread accepts text/html, application/xhtml+xml, and application/pdf (not HTML or PDF)", media)
	}
	if pdfMedia(media) {
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxPDFBytes+1))
		if err != nil {
			return nil, "", false, fmt.Errorf("reading PDF body failed: %w", err)
		}
		if int64(len(body)) > maxPDFBytes {
			return nil, "", false, fmt.Errorf("PDF is %s, which exceeds the 10 MB fetch cap", formatBytes(len(body)))
		}
		return body, "", true, nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes+1))
	if err != nil {
		return nil, "", false, fmt.Errorf("reading HTML body failed: %w", err)
	}
	if int64(len(body)) > maxBodyBytes {
		return nil, "", false, fmt.Errorf("HTML page is %s, which exceeds the 1 MB fetch cap", formatBytes(len(body)))
	}
	return body, params["charset"], false, nil
}

func htmlMedia(media string) bool {
	switch strings.ToLower(media) {
	case "text/html", "application/xhtml+xml":
		return true
	default:
		return false
	}
}

func pdfMedia(media string) bool {
	return strings.ToLower(media) == "application/pdf"
}

// requestURLString is the address of this response, or the original
// URL if the client did not record one.
func requestURLString(resp *http.Response, fallback *url.URL) string {
	if resp != nil && resp.Request != nil && resp.Request.URL != nil {
		return resp.Request.URL.String()
	}
	if fallback != nil {
		return fallback.String()
	}
	return ""
}

// cp1252 is the Windows-1252 mapping for bytes 0x80-0x9F.
// Latin-1 leaves those bytes as control characters. A 0 means the
// byte is undefined in Windows-1252 and is skipped.
var cp1252 = [32]rune{
	0x20AC, 0, 0x201A, 0x0192, 0x201E, 0x2026, 0x2020, 0x2021,
	0x02C6, 0x2030, 0x0160, 0x2039, 0x0152, 0, 0x017D, 0,
	0, 0x2018, 0x2019, 0x201C, 0x201D, 0x2022, 0x2013, 0x2014,
	0x02DC, 0x2122, 0x0161, 0x203A, 0x0153, 0, 0x017E, 0x0178,
}

// decodeBody converts body to UTF-8 using the charset from the
// Content-Type header. A missing charset is UTF-8, which is the
// HTML default. A <meta charset> tag is not consulted: the header
// wins when it names one, and we do not sniff the body.
func decodeBody(body []byte, charset string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(charset)) {
	case "", "utf-8", "utf8", "us-ascii":
		s := strings.ToValidUTF8(string(body), "")
		return strings.TrimPrefix(s, "\uFEFF"), nil
	case "iso-8859-1", "latin1", "latin-1", "iso8859-1":
		return decodeBytes(body, false), nil
	case "windows-1252", "cp1252":
		return decodeBytes(body, true), nil
	default:
		return "", fmt.Errorf("unsupported charset %q; goread accepts utf-8, iso-8859-1, and windows-1252", charset)
	}
}

// decodeBytes maps each byte to a rune. win selects the Windows-1252
// punctuation range. Other bytes are the same as Latin-1, which is
// "the byte value is the code point".
func decodeBytes(body []byte, win bool) string {
	r := make([]rune, 0, len(body))
	for _, c := range body {
		if win && c >= 0x80 && c <= 0x9F {
			if repl := cp1252[c-0x80]; repl != 0 {
				r = append(r, repl)
			}
			continue
		}
		r = append(r, rune(c))
	}
	return strings.TrimPrefix(string(r), "\uFEFF")
}
