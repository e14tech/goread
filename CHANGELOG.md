# Changelog

## Unreleased

- goread fetches one http or https page and prints `{"title","url","text","page","pages"}` for ollama-door. Failures print `{"error":"..."}` on stdout and exit 1. HTML pages may also include `links`.
- An SSRF guard refuses loopback, private, link-local, CGNAT, multicast, unspecified, and other special-use addresses. It checks the resolved addresses before the request, on every redirect, and again at dial time, so DNS rebinding cannot reach the LAN. PDF fetches use the same checks.
- HTML is parsed with golang.org/x/net/html. script, style, nav, header, footer, aside, form, and noscript are dropped from the article text. Text is taken from the title, p, h1–h3, li, and leaf containers such as a div that does not wrap another block.
- Up to 15 links are returned, including nav and header menus. Link text is ASCII-folded. Relative hrefs are resolved. javascript:, mailto:, fragment-only, and empty-text links are skipped.
- `application/pdf` is accepted, up to 10MB. Text is extracted with `pdftotext -layout - -`. poppler-utils is a required runtime dependency: goread checks for `pdftotext` on PATH at startup.
- If `pdftotext` finds no usable text, goread treats the PDF as scanned. A scanned PDF of at most 5 MB is OCRed with `pdftoppm` and `tesseract` (first 4 pages, 20s timeout). `tesseract` is optional until that fallback runs. A larger scanned PDF, or a missing `tesseract`, returns a clear error.
- Error messages name the missing tool and package, the actual PDF size and cap, the failed step and timeout or stderr, and the requested `-page` plus the valid range.
- Keywords from the question, minus a small stopword list, select matching paragraphs in page order. A paragraph matches if it contains any keyword. If none match, the first paragraphs are kept. Matching runs on the whole page, then `-page` (default 1) returns one slice sized to `-max` (default 1500, at most 8000).
- HTML is limited to 1MB. The request times out after 15s and follows at most 5 redirects. `pdftotext` times out after 10s.
- Page text is folded to 7-bit ASCII. HTML entities are decoded, so the model sees `&` rather than `&amp;`.
