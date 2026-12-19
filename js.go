package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html"
)

const (
	// jsModeAuto fetches with net/http first and renders only when the
	// HTML looks like a client-side shell. jsModeOn always renders an
	// HTML page. jsModeOff never starts a browser.
	jsModeAuto = "auto"
	jsModeOn   = "on"
	jsModeOff  = "off"

	// defaultJSMode keeps ordinary HTML on the fast HTTP path and still
	// reads a React, Vue, or Next.js shell when a browser is installed.
	defaultJSMode = jsModeAuto

	// jsRenderTimeout bounds one headless dump-dom run, including Chrome
	// startup. The HTTP fetch has its own 15s timeout. Together they can
	// exceed the old 30s door timeout, so the door should allow 45s.
	jsRenderTimeout = 15 * time.Second

	// jsVirtualTimeBudgetMS is Chrome's --virtual-time-budget. It lets
	// timers and short fetches finish without waiting in real time.
	jsVirtualTimeBudgetMS = 8000

	// jsDumpTimeoutMS is Chrome's --timeout. dump-dom then prints the
	// DOM even if the page is still loading.
	jsDumpTimeoutMS = 12000

	// maxRenderedHTMLBytes caps dump-dom stdout. A rendered SPA can be
	// larger than the original 1MB document. A cut-off dump is not parsed.
	maxRenderedHTMLBytes = 2 << 20

	// spaVisibleTextRunes is how much visible body text a page may have
	// and still look like a shell. A short article is usually above this.
	spaVisibleTextRunes = 200

	browserEnvVar = "GOREAD_BROWSER"
)

// browserNames are looked up on PATH, in this order, when -browser and
// GOREAD_BROWSER are unset.
var browserNames = []string{
	"chromium",
	"chromium-browser",
	"google-chrome",
	"google-chrome-stable",
	"chrome",
	"headless_shell",
	"headless-shell",
}

// errBrowserMissing is returned when JS rendering is required and no
// headless browser binary is installed.
var errBrowserMissing = errors.New("headless browser not found on PATH (looked for chromium, chromium-browser, google-chrome, google-chrome-stable, chrome); install Chromium or Google Chrome, or pass -browser /path/to/binary (or set GOREAD_BROWSER)")

// runBrowser dumps the rendered DOM for pageURL. Tests replace it so
// go test does not need Chrome installed.
var runBrowser = runHeadlessDumpDOM

// spaMountIDs are empty roots that client-side apps fill in after load.
var spaMountIDs = map[string]bool{
	"root":                 true,
	"app":                  true,
	"__next":               true,
	"__nuxt":               true,
	"___gatsby":            true,
	"gatsby-focus-wrapper": true,
	"svelte":               true,
	"react-root":           true,
	"q-app":                true,
}

// parseJSMode accepts auto, on, and off. The comparison is case-insensitive
// so -js ON still works.
func parseJSMode(s string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case jsModeAuto:
		return jsModeAuto, nil
	case jsModeOn:
		return jsModeOn, nil
	case jsModeOff:
		return jsModeOff, nil
	default:
		return "", fmt.Errorf("requested -js %q, but -js must be auto, on, or off", s)
	}
}

// maybeRenderJS returns htmlDoc, or a rendered replacement, according
// to mode. PDFs never reach this function. allow and lookup are the
// same SSRF doubles fetchPage uses. A nil allow uses isPublicIP.
func maybeRenderJS(ctx context.Context, mode, htmlDoc, pageURL, browserFlag string, allow allowFunc, lookup lookupFunc) (string, error) {
	if mode == jsModeOff {
		return htmlDoc, nil
	}
	need := mode == jsModeOn || (mode == jsModeAuto && looksLikeSPAShell(htmlDoc))
	if !need {
		return htmlDoc, nil
	}
	rendered, err := renderPage(ctx, pageURL, browserFlag, allow, lookup)
	if err != nil {
		if mode == jsModeAuto {
			// Auto keeps the HTTP HTML when the browser is missing or
			// dump-dom fails. The caller still extracts that HTML.
			return htmlDoc, nil
		}
		return "", err
	}
	if strings.TrimSpace(rendered) == "" {
		if mode == jsModeAuto {
			return htmlDoc, nil
		}
		return "", fmt.Errorf("headless browser returned empty HTML for %s", pageURL)
	}
	return rendered, nil
}

// renderPage checks the URL with the SSRF guard, finds a browser, and
// dumps the rendered DOM. The browser never sees a URL that failed
// those checks.
func renderPage(ctx context.Context, pageURL, browserFlag string, allow allowFunc, lookup lookupFunc) (string, error) {
	u, err := parsePageURL(pageURL)
	if err != nil {
		return "", err
	}
	f := newFetcher(allow, lookup)
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, jsRenderTimeout)
	defer cancel()
	if err := f.vet(ctx, u); err != nil {
		return "", err
	}
	bin, err := findBrowser(browserFlag)
	if err != nil {
		return "", err
	}
	htmlDoc, err := runBrowser(ctx, bin, u.String(), f)
	if err != nil {
		return "", err
	}
	if len(htmlDoc) > maxRenderedHTMLBytes {
		return "", fmt.Errorf("rendered HTML is %s, which exceeds the 2 MB dump-dom cap", formatBytes(len(htmlDoc)))
	}
	return htmlDoc, nil
}

// findBrowser returns the binary to run. flagPath wins, then
// GOREAD_BROWSER, then the names in browserNames.
func findBrowser(flagPath string) (string, error) {
	custom := strings.TrimSpace(flagPath)
	if custom == "" {
		custom = strings.TrimSpace(os.Getenv(browserEnvVar))
	}
	if custom != "" {
		path, err := resolveBrowserPath(custom)
		if err != nil {
			return "", err
		}
		return path, nil
	}
	for _, name := range browserNames {
		path, err := lookPath(name)
		if err == nil && path != "" {
			return path, nil
		}
	}
	return "", errBrowserMissing
}

// resolveBrowserPath accepts a PATH name or a filesystem path.
func resolveBrowserPath(custom string) (string, error) {
	if strings.ContainsRune(custom, os.PathSeparator) || filepath.IsAbs(custom) {
		if err := checkExecutable(custom); err != nil {
			return "", fmt.Errorf("browser binary %s is not usable: %v; pass -browser with a Chromium or Chrome executable", custom, err)
		}
		return custom, nil
	}
	path, err := lookPath(custom)
	if err != nil || path == "" {
		return "", fmt.Errorf("browser binary %q not found on PATH; install Chromium or Google Chrome, or pass -browser /path/to/binary (or set GOREAD_BROWSER)", custom)
	}
	return path, nil
}

func checkExecutable(path string) error {
	st, err := os.Stat(path)
	if err != nil {
		return err
	}
	if st.IsDir() {
		return errors.New("path is a directory")
	}
	if st.Mode()&0o111 == 0 {
		return errors.New("file is not executable")
	}
	return nil
}

// looksLikeSPAShell reports whether htmlDoc looks like a client-side
// app that has not rendered its content yet. The check uses extracted
// article text, not nav chrome, so a short page whose only script fills
// in the body still counts as a shell. A Next.js page that already
// server-rendered the article into #__next stays on the HTTP path.
func looksLikeSPAShell(htmlDoc string) bool {
	doc, err := html.Parse(strings.NewReader(htmlDoc))
	if err != nil {
		return false
	}
	var page pageText
	walk(doc, &page)
	article := utf8.RuneCountInString(joinBlocks(page.blocks))
	if article >= spaVisibleTextRunes {
		return false
	}
	info := scanSPA(doc)
	if !info.hasScript {
		return false
	}
	if info.emptyMount || info.noscriptJS {
		return true
	}
	return article < spaVisibleTextRunes
}

type spaInfo struct {
	hasScript  bool
	emptyMount bool
	noscriptJS bool
}

func scanSPA(n *html.Node) spaInfo {
	var info spaInfo
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			switch n.Data {
			case "script":
				info.hasScript = true
				return
			case "style":
				return
			case "noscript":
				if strings.Contains(strings.ToLower(allText(n)), "javascript") {
					info.noscriptJS = true
				}
				return
			}
			if spaMountIDs[attrValue(n, "id")] || n.Data == "app-root" {
				if utf8.RuneCountInString(strings.TrimSpace(allText(n))) < 40 {
					info.emptyMount = true
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return info
}

func attrValue(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, key) {
			return a.Val
		}
	}
	return ""
}

// runHeadlessDumpDOM starts the SSRF proxy, runs the browser with
// --dump-dom, and kills the process group on timeout or exit.
func runHeadlessDumpDOM(ctx context.Context, bin, pageURL string, f *fetcher) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, jsRenderTimeout)
		defer cancel()
	}

	proxy, err := startSSRFProxy(f)
	if err != nil {
		return "", fmt.Errorf("JS render failed: could not start the SSRF proxy: %w", err)
	}
	defer proxy.Close()

	dir, err := os.MkdirTemp("", "goread-js-*")
	if err != nil {
		return "", fmt.Errorf("JS render failed: could not create a temporary directory: %w", err)
	}
	defer os.RemoveAll(dir)

	args := browserArgs(dir, proxy.Addr(), pageURL)
	cmd := exec.Command(bin, args...)
	setProcessGroup(cmd)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &capWriter{w: &stdout, n: maxRenderedHTMLBytes + 1}
	cmd.Stderr = &capWriter{w: &stderr, n: 2048}
	cmd.Env = browserEnv()

	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("headless browser failed to start (%s): %v", bin, err)
	}

	waitErr := waitBrowser(ctx, cmd)
	// Always kill the group. Chrome leaves zygotes and crashpad helpers
	// behind if only the parent is signaled.
	killProcessGroup(cmd)
	if waitErr != nil {
		return "", toolCmdError("headless browser", jsRenderTimeout, waitErr, stderr.String(), ctx)
	}
	out := stdout.Bytes()
	if len(out) > maxRenderedHTMLBytes {
		return "", fmt.Errorf("rendered HTML is %s, which exceeds the 2 MB dump-dom cap", formatBytes(len(out)))
	}
	htmlDoc := strings.TrimSpace(string(out))
	if htmlDoc == "" {
		return "", fmt.Errorf("headless browser returned empty HTML for %s; stderr: %s", pageURL, clipStderr(stderr.String()))
	}
	return htmlDoc, nil
}

// browserArgs are fixed. The page URL is the last argument and is not
// passed through a shell. The proxy is the browser's only way out.
func browserArgs(userDataDir, proxyAddr, pageURL string) []string {
	args := []string{
		"--headless=new",
		"--disable-gpu",
		"--disable-dev-shm-usage",
		"--disable-extensions",
		"--disable-background-networking",
		"--disable-sync",
		"--disable-translate",
		"--disable-default-apps",
		"--disable-component-update",
		"--disable-hang-monitor",
		"--disable-popup-blocking",
		"--disable-prompt-on-repost",
		"--metrics-recording-only",
		"--no-first-run",
		"--mute-audio",
		"--hide-scrollbars",
		"--user-data-dir=" + userDataDir,
		"--proxy-server=http://" + proxyAddr,
		// Chrome otherwise skips the proxy for localhost and link-local
		// addresses, which would bypass the SSRF check.
		"--proxy-bypass-list=<-loopback>",
		"--force-webrtc-ip-handling-policy=disable_non_proxied_udp",
		"--dump-dom",
		fmt.Sprintf("--virtual-time-budget=%d", jsVirtualTimeBudgetMS),
		fmt.Sprintf("--timeout=%d", jsDumpTimeoutMS),
	}
	if os.Geteuid() == 0 {
		// Containers often cannot use the Chrome sandbox.
		args = append(args, "--no-sandbox")
	}
	args = append(args, pageURL)
	return args
}

// browserEnv drops HTTP_PROXY and friends so Chrome cannot skip the
// SSRF proxy by honoring the process environment.
func browserEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		key, _, _ := strings.Cut(kv, "=")
		switch strings.ToUpper(key) {
		case "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY",
			"http_proxy", "https_proxy", "all_proxy", "no_proxy":
			continue
		}
		env = append(env, kv)
	}
	return env
}

func waitBrowser(ctx context.Context, cmd *exec.Cmd) error {
	done := make(chan error, 1)
	go func() {
		done <- cmd.Wait()
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		killProcessGroup(cmd)
		<-done
		return ctx.Err()
	}
}

func setProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func killProcessGroup(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	pid := cmd.Process.Pid
	_ = syscall.Kill(-pid, syscall.SIGKILL)
	_ = cmd.Process.Kill()
}
