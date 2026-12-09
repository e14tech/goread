# Changelog

## Unreleased

- goread fetches one http or https page and prints `{"title","url","text"}` for ollama-door. Failures print `{"error":"..."}` on stdout and exit 1.
- An SSRF guard refuses loopback, private, link-local, CGNAT, multicast, unspecified, and other special-use addresses. It checks the resolved addresses before the request, on every redirect, and again at dial time, so DNS rebinding cannot reach the LAN.
- HTML is parsed with golang.org/x/net/html. script, style, nav, header, footer, aside, form, and noscript are dropped. Text is taken from the title, p, h1–h3, and li.
- Keywords from the question, minus a small stopword list, select matching paragraphs in page order. A paragraph matches if it contains any keyword. If none match, the first paragraphs are kept. `-max` (default 1500, at most 8000) caps the text in runes.
- The body is limited to 1MB. Only text/html and application/xhtml+xml are accepted. The request times out after 15s and follows at most 5 redirects.
- Page text is folded to 7-bit ASCII. HTML entities are decoded, so the model sees `&` rather than `&amp;`.
