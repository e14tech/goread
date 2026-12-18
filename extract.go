package main

import (
	"fmt"
	"net/url"
	"strings"

	"golang.org/x/net/html"
)

// skipTags are elements whose whole subtree is dropped. Scripts and
// styles are not article text. Nav, header, footer, aside, and form
// are page chrome. A model does not need them, and a hidden script
// is a common place to hide prompt-injection text.
var skipTags = map[string]bool{
	"script":   true,
	"style":    true,
	"nav":      true,
	"header":   true,
	"footer":   true,
	"aside":    true,
	"form":     true,
	"noscript": true,
}

// blockTags are the elements we keep as paragraphs. h4 and below are
// left out: they are often labels, not article text.
var blockTags = map[string]bool{
	"p":  true,
	"h1": true,
	"h2": true,
	"h3": true,
	"li": true,
}

// containerTags wrap other blocks. A leaf container, one with no
// nested paragraph, heading, list item, or nested container, is kept
// as a paragraph. That picks up pages whose article lives in divs
// without also copying a wrapper that already contains <p> text.
var containerTags = map[string]bool{
	"div":        true,
	"article":    true,
	"section":    true,
	"main":       true,
	"td":         true,
	"th":         true,
	"blockquote": true,
	"pre":        true,
	"dd":         true,
	"dt":         true,
	"figcaption": true,
}

// stopwords are grammar words, not the topic of the question.
// The list is small on purpose. "go" is not here: it is a real topic.
var stopwords = map[string]bool{
	"a": true, "an": true, "the": true, "and": true, "or": true, "but": true,
	"if": true, "then": true, "of": true, "to": true, "in": true, "on": true,
	"at": true, "by": true, "for": true, "with": true, "from": true, "into": true,
	"about": true, "as": true, "is": true, "are": true, "was": true, "were": true,
	"be": true, "been": true, "being": true, "am": true, "do": true, "does": true,
	"did": true, "have": true, "has": true, "had": true, "that": true, "this": true,
	"these": true, "those": true, "it": true, "its": true, "i": true, "you": true,
	"he": true, "she": true, "we": true, "they": true, "them": true, "their": true,
	"my": true, "your": true, "our": true, "not": true, "no": true, "nor": true,
	"so": true, "than": true, "too": true, "very": true, "can": true, "will": true,
	"just": true, "what": true, "which": true, "who": true, "whom": true,
	"when": true, "where": true, "why": true, "how": true, "there": true, "here": true,
}

// pageText is the title and the paragraphs, in document order.
// The title is not repeated in blocks. It has its own JSON field.
type pageText struct {
	title  string
	blocks []string
}

// extracted is one page after keyword selection, paging, and, for
// HTML, link collection. text is already the requested slice.
type extracted struct {
	title string
	text  string
	page  int
	pages int
	links []pageLink
}

// relevantText turns an HTML document into a title and a short ASCII
// text that matches question. maxRunes caps text. It is the page-1
// helper used by older tests.
//
// The returned strings are untrusted page content. A page can hide
// instructions in its text (prompt injection). This function only
// strips markup and shortens the words. It does not decide whether
// those words are orders. The door must treat the JSON as data.
func relevantText(htmlDoc, question string, maxRunes int) (title, text string, err error) {
	got, err := extractHTML(htmlDoc, "", question, maxRunes, 1)
	if err != nil {
		return "", "", err
	}
	return got.title, got.text, nil
}

// extractHTML parses htmlDoc, keeps paragraphs that match question,
// then returns the pageNum slice of that text. Links are collected
// from the whole document, including nav and header. Keyword matching
// runs on the whole page first; paging only slices the selected text.
func extractHTML(htmlDoc, baseURL, question string, maxRunes, pageNum int) (extracted, error) {
	doc, err := html.Parse(strings.NewReader(htmlDoc))
	if err != nil {
		return extracted{}, err
	}
	var page pageText
	walk(doc, &page)
	got, err := paginateSelected(page.blocks, question, maxRunes, pageNum)
	if err != nil {
		return extracted{}, err
	}
	got.title = page.title
	var base *url.URL
	if baseURL != "" {
		base, _ = url.Parse(baseURL)
	}
	got.links = collectLinks(doc, base)
	return got, nil
}

// extractPlain runs the same keyword and paging pipeline on PDF text.
// PDFs have no HTML links, so links stays empty.
func extractPlain(plain, question string, maxRunes, pageNum int) (extracted, error) {
	return paginateSelected(plainBlocks(plain), question, maxRunes, pageNum)
}

// paginateSelected keeps matching blocks, joins them, and returns one
// page. Matching is on the full selected text, not on one page of the
// raw document, so -page 2 still sees later matches.
func paginateSelected(blocks []string, question string, maxRunes, pageNum int) (extracted, error) {
	chosen := selectBlocks(blocks, keywords(question))
	full := joinBlocks(chosen)
	slice, pages, err := paginate(full, maxRunes, pageNum)
	if err != nil {
		return extracted{}, err
	}
	return extracted{text: slice, page: pageNum, pages: pages}, nil
}

// walk visits every element. Skipped tags are not entered. A block
// becomes one paragraph, including the text of anything nested inside
// it, and we do not also emit those nested blocks. That keeps a list
// item from showing up twice. The rule is simple: the outer block wins.
// A leaf div, or another leaf container, is kept the same way.
func walk(n *html.Node, page *pageText) {
	if n.Type == html.ElementNode {
		switch {
		case skipTags[n.Data]:
			return
		case n.Data == "title":
			if page.title == "" {
				if t := clean(allText(n)); t != "" {
					page.title = t
				}
			}
			return
		case blockTags[n.Data]:
			if t := clean(allText(n)); t != "" {
				page.blocks = append(page.blocks, t)
			}
			return
		case containerTags[n.Data] && isLeafContainer(n):
			if t := clean(allText(n)); t != "" {
				page.blocks = append(page.blocks, t)
			}
			return
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		walk(c, page)
	}
}

// isLeafContainer reports whether n holds text of its own and does
// not wrap another block or container. A wrapper around <p> is not a
// leaf, so the paragraph is collected once, from the <p>.
func isLeafContainer(n *html.Node) bool {
	var nested bool
	var scan func(*html.Node)
	scan = func(cur *html.Node) {
		if nested {
			return
		}
		for c := cur.FirstChild; c != nil; c = c.NextSibling {
			if c.Type != html.ElementNode {
				continue
			}
			if skipTags[c.Data] {
				continue
			}
			if blockTags[c.Data] || containerTags[c.Data] {
				nested = true
				return
			}
			scan(c)
		}
	}
	scan(n)
	return !nested
}

// allText is the text inside n. Text inside a skipped tag is left
// out, so a <script> inside a <p> does not leak into the paragraph.
func allText(n *html.Node) string {
	var b strings.Builder
	writeText(n, &b)
	return b.String()
}

func writeText(n *html.Node, b *strings.Builder) {
	if n.Type == html.TextNode {
		b.WriteString(n.Data)
		b.WriteByte(' ')
		return
	}
	if n.Type == html.ElementNode && skipTags[n.Data] {
		return
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		writeText(c, b)
	}
}

// clean folds s to ASCII and collapses whitespace to single spaces.
// Fields runs after toASCII so a dropped emoji does not leave a
// double space, and so a non-breaking space becomes a normal break.
func clean(s string) string {
	return strings.Join(strings.Fields(toASCII(s)), " ")
}

// keywords returns the topic words of question, in first-seen order.
// Stopwords and one-letter words are dropped. "go" stays. An empty
// result means the question had no topic words, and the caller keeps
// the start of the page instead.
func keywords(question string) []string {
	seen := map[string]bool{}
	var out []string
	for _, w := range splitWords(clean(question)) {
		if len(w) < 2 || stopwords[w] || seen[w] {
			continue
		}
		seen[w] = true
		out = append(out, w)
	}
	return out
}

// selectBlocks keeps blocks that contain any keyword, in page order.
// One keyword is enough. Requiring every keyword drops too much of a
// long page. If nothing matches, the original blocks are returned so
// the caller can still show the start of the page.
func selectBlocks(blocks, keys []string) []string {
	if len(keys) == 0 {
		return blocks
	}
	var hit []string
	for _, block := range blocks {
		if blockMatches(block, keys) {
			hit = append(hit, block)
		}
	}
	if len(hit) == 0 {
		return blocks
	}
	return hit
}

// blockMatches reports whether block contains any key as a whole word.
// "cat" matches "The cat sleeps" and does not match "catalog".
func blockMatches(block string, keys []string) bool {
	words := map[string]bool{}
	for _, w := range splitWords(block) {
		words[w] = true
	}
	for _, k := range keys {
		if words[k] {
			return true
		}
	}
	return false
}

// splitWords lowercases s and splits on anything that is not a letter,
// digit, or apostrophe. The apostrophe keeps "don't" as one word.
// Apostrophes at the ends are trimmed so "'Cats'" still matches cats.
func splitWords(s string) []string {
	raw := strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		if r >= 'a' && r <= 'z' {
			return false
		}
		if r >= '0' && r <= '9' {
			return false
		}
		return r != '\''
	})
	out := make([]string, 0, len(raw))
	for _, w := range raw {
		w = strings.Trim(w, "'")
		if w != "" {
			out = append(out, w)
		}
	}
	return out
}

// joinBlocks joins paragraphs with a blank line. Paging slices the
// joined text, so a long paragraph can span more than one page.
func joinBlocks(blocks []string) string {
	if len(blocks) == 0 {
		return ""
	}
	return strings.Join(blocks, "\n\n")
}

// paginate returns one max-rune slice of text. Page numbers start at
// 1. Empty text is one empty page, so -page 1 still succeeds. A page
// past the end is an error that names the last page.
func paginate(text string, max, page int) (string, int, error) {
	if page < 1 {
		return "", 0, fmt.Errorf("requested page %d, but pages start at 1", page)
	}
	runes := []rune(text)
	n := len(runes)
	pages := 1
	if n > 0 && max > 0 {
		pages = (n + max - 1) / max
	}
	if page > pages {
		return "", 0, fmt.Errorf("requested page %d, but document only has %d pages", page, pages)
	}
	if max <= 0 || n == 0 {
		return "", pages, nil
	}
	start := (page - 1) * max
	end := start + max
	if end > n {
		end = n
	}
	return string(runes[start:end]), pages, nil
}

// plainBlocks turns pdftotext output into paragraphs. Blank lines
// separate paragraphs. A form feed starts a new page of the PDF and
// is treated as a paragraph break. If the file is one blob of lines,
// each non-empty line is a block so keywords can still pick a match.
func plainBlocks(plain string) []string {
	plain = strings.ReplaceAll(plain, "\r\n", "\n")
	plain = strings.ReplaceAll(plain, "\r", "\n")
	plain = strings.ReplaceAll(plain, "\f", "\n\n")
	chunks := splitParagraphs(plain)
	if len(chunks) <= 1 {
		chunks = strings.Split(plain, "\n")
	}
	var blocks []string
	for _, chunk := range chunks {
		if t := clean(chunk); t != "" {
			blocks = append(blocks, t)
		}
	}
	return blocks
}

// splitParagraphs splits on blank lines and keeps document order.
func splitParagraphs(s string) []string {
	raw := strings.Split(s, "\n")
	var chunks []string
	var cur []string
	flush := func() {
		if len(cur) == 0 {
			return
		}
		chunks = append(chunks, strings.Join(cur, " "))
		cur = nil
	}
	for _, line := range raw {
		if strings.TrimSpace(line) == "" {
			flush()
			continue
		}
		cur = append(cur, line)
	}
	flush()
	return chunks
}

// limitRunes cuts s to at most max runes.
// A cut ends with "..." when there is room, and the result is still
// at most max runes. Slicing runes, not bytes, so a character like
// "é" is never split in half.
func limitRunes(s string, max int) string {
	if max <= 0 || s == "" {
		return ""
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	if max < 3 {
		return string(r[:max])
	}
	return string(r[:max-3]) + "..."
}
