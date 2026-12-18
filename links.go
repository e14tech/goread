package main

import (
	"net/url"
	"strings"

	"golang.org/x/net/html"
)

const (
	// maxLinks is how many anchors we keep. Enough for a site menu
	// and a short article list, small enough for the JSON result.
	maxLinks = 15

	// maxLinkTextRunes stops one giant anchor from filling the result.
	maxLinkTextRunes = 120
)

// pageLink is one extracted anchor. Text is ASCII. URL is absolute
// http or https.
type pageLink struct {
	Text string `json:"text"`
	URL  string `json:"url"`
}

// skipLinkWalk are elements whose subtree cannot hold a useful link.
// nav and header are not in this list: their text is left out of the
// article body, but their menus are how a caller follows the site.
var skipLinkWalk = map[string]bool{
	"script":   true,
	"style":    true,
	"noscript": true,
}

// collectLinks walks the document, including nav and header, and
// returns up to maxLinks unique http or https anchors with readable
// text. javascript:, mailto:, fragment-only #, and empty-text links
// are skipped. Relative hrefs are resolved against base.
func collectLinks(n *html.Node, base *url.URL) []pageLink {
	var out []pageLink
	seen := map[string]bool{}
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n == nil || len(out) >= maxLinks {
			return
		}
		if n.Type == html.ElementNode {
			if skipLinkWalk[n.Data] {
				return
			}
			if n.Data == "a" {
				if link, ok := linkFromAnchor(n, base); ok && !seen[link.URL] {
					seen[link.URL] = true
					out = append(out, link)
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
			if len(out) >= maxLinks {
				return
			}
		}
	}
	walk(n)
	return out
}

// linkFromAnchor reads one <a>. Empty text, a missing href, and a
// target that is not http or https after resolution are rejected.
func linkFromAnchor(n *html.Node, base *url.URL) (pageLink, bool) {
	href := strings.TrimSpace(anchorHref(n))
	if href == "" || strings.HasPrefix(href, "#") {
		return pageLink{}, false
	}
	lower := strings.ToLower(href)
	if strings.HasPrefix(lower, "javascript:") || strings.HasPrefix(lower, "mailto:") {
		return pageLink{}, false
	}
	text := clean(anchorText(n))
	if text == "" {
		return pageLink{}, false
	}
	resolved, ok := resolveLink(base, href)
	if !ok {
		return pageLink{}, false
	}
	return pageLink{Text: limitRunes(text, maxLinkTextRunes), URL: resolved}, true
}

func anchorHref(n *html.Node) string {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, "href") {
			return a.Val
		}
	}
	return ""
}

// anchorText is the visible text of the anchor. Nested skip tags
// inside the anchor are left out, same as article text.
func anchorText(n *html.Node) string {
	var b strings.Builder
	writeText(n, &b)
	return b.String()
}

// resolveLink turns href into an absolute http or https URL.
// Userinfo is refused so a password cannot land in the JSON.
func resolveLink(base *url.URL, href string) (string, bool) {
	ref, err := url.Parse(href)
	if err != nil {
		return "", false
	}
	abs := ref
	if base != nil {
		abs = base.ResolveReference(ref)
	}
	if abs.Scheme != "http" && abs.Scheme != "https" {
		return "", false
	}
	if abs.Host == "" || abs.User != nil {
		return "", false
	}
	abs.Fragment = ""
	abs.RawFragment = ""
	s := abs.String()
	if s == "" || len(s) > maxURLBytes {
		return "", false
	}
	return s, true
}
