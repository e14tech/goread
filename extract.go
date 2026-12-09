package main

import (
	"io"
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

// blockTags are the elements we keep as paragraphs. A plain div is
// not in this list: a lot of chrome lives in divs, and the spec asks
// for paragraphs, headings, and list items. h4 and below are left out
// for the same reason.
var blockTags = map[string]bool{
	"p":  true,
	"h1": true,
	"h2": true,
	"h3": true,
	"li": true,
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

// relevantText turns an HTML document into a title and a short ASCII
// text that matches question. maxRunes caps text.
//
// The returned strings are untrusted page content. A page can hide
// instructions in its text (prompt injection). This function only
// strips markup and shortens the words. It does not decide whether
// those words are orders. The door must treat the JSON as data.
func relevantText(htmlDoc, question string, maxRunes int) (title, text string, err error) {
	page, err := parseHTML(strings.NewReader(htmlDoc))
	if err != nil {
		return "", "", err
	}
	chosen := selectBlocks(page.blocks, keywords(question))
	return page.title, joinLimited(chosen, maxRunes), nil
}

// parseHTML walks the document and collects the title and blocks.
func parseHTML(r io.Reader) (pageText, error) {
	doc, err := html.Parse(r)
	if err != nil {
		return pageText{}, err
	}
	var page pageText
	walk(doc, &page)
	return page, nil
}

// walk visits every element. Skipped tags are not entered. A block
// becomes one paragraph, including the text of anything nested inside
// it, and we do not also emit those nested blocks. That keeps a list
// item from showing up twice. The rule is simple: the outer block wins.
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
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		walk(c, page)
	}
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

// joinLimited joins blocks with a blank line and stops at max runes.
// The blank line counts toward the cap. A block that does not fit
// is cut with limitRunes. Later blocks are left out.
func joinLimited(blocks []string, max int) string {
	if max <= 0 || len(blocks) == 0 {
		return ""
	}
	var parts []string
	used := 0
	for _, block := range blocks {
		sep := 0
		if len(parts) > 0 {
			sep = 2 // the "\n\n" between paragraphs
		}
		runes := len([]rune(block))
		if used+sep+runes <= max {
			parts = append(parts, block)
			used += sep + runes
			continue
		}
		remain := max - used - sep
		if remain <= 0 {
			break
		}
		parts = append(parts, limitRunes(block, remain))
		break
	}
	return strings.Join(parts, "\n\n")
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
