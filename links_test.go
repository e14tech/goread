package main

import (
	"strconv"
	"strings"
	"testing"

	"golang.org/x/net/html"
)

func TestCollectLinksIncludesNavAndResolvesRelative(t *testing.T) {
	const doc = `<html><body>
	<header><a href="/about">About Us</a></header>
	<nav>
	  <a href="proposals.html">Proposals</a>
	  <a href="https://example.com/articles">Articles</a>
	  <a href="#top">Skip to top</a>
	  <a href="javascript:void(0)">Open menu</a>
	  <a href="mailto:desk@example.com">Email us</a>
	  <a href="/empty"></a>
	  <a href="/about">About Us again</a>
	</nav>
	<p>Read the <a href="/cats">cat guide</a> today.</p>
	<p><a href="https://other.example/x">Café notes</a></p>
	</body></html>`

	got, err := extractHTML(doc, "https://example.com/news/index.html", "cat", 1500, 1)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got.text, "About Us") || strings.Contains(got.text, "Proposals") {
		t.Fatalf("nav text leaked into body: %q", got.text)
	}
	if !strings.Contains(got.text, "cat guide") {
		t.Fatalf("body text %q", got.text)
	}

	want := []pageLink{
		{Text: "About Us", URL: "https://example.com/about"},
		{Text: "Proposals", URL: "https://example.com/news/proposals.html"},
		{Text: "Articles", URL: "https://example.com/articles"},
		{Text: "cat guide", URL: "https://example.com/cats"},
		{Text: "Cafe notes", URL: "https://other.example/x"},
	}
	if len(got.links) != len(want) {
		t.Fatalf("links = %#v", got.links)
	}
	for i := range want {
		if got.links[i] != want[i] {
			t.Fatalf("link %d = %#v, want %#v", i, got.links[i], want[i])
		}
	}
}

func TestCollectLinksCapsAndSkipsBadSchemes(t *testing.T) {
	var b strings.Builder
	b.WriteString("<html><body>")
	for i := 0; i < 20; i++ {
		b.WriteString(`<a href="/n`)
		b.WriteString(strconv.Itoa(i))
		b.WriteString(`">Link `)
		b.WriteString(strconv.Itoa(i))
		b.WriteString(`</a>`)
	}
	b.WriteString(`<a href="ftp://example.com/file">FTP</a>`)
	b.WriteString(`<a href="data:text/html,hi">Data</a>`)
	b.WriteString("</body></html>")

	doc, err := html.Parse(strings.NewReader(b.String()))
	if err != nil {
		t.Fatal(err)
	}
	base, err := parsePageURL("https://example.com/dir/page")
	if err != nil {
		t.Fatal(err)
	}
	links := collectLinks(doc, base)
	if len(links) != maxLinks {
		t.Fatalf("got %d links, want %d", len(links), maxLinks)
	}
	for _, link := range links {
		if strings.HasPrefix(link.URL, "ftp:") || strings.HasPrefix(link.URL, "data:") {
			t.Fatalf("kept bad scheme %#v", link)
		}
		if !strings.HasPrefix(link.URL, "https://example.com/n") {
			t.Fatalf("url %q", link.URL)
		}
	}
}

func TestResolveLinkRejectsUserinfo(t *testing.T) {
	base, err := parsePageURL("https://example.com/")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := resolveLink(base, "https://user:secret@example.com/x"); ok {
		t.Fatal("userinfo link was kept")
	}
}
