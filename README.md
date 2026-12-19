# goread

Fetch one web page and return only the parts relevant to a question.
The text is stripped and capped so an LLM can read a page without
overflowing its context window.

```
goread [-max 1500] [-page 1] [-js auto] "URL" "question"
```

- `-max` is the character cap, counted in runes (not bytes). Default is 1500. The largest value is 8000.
- `-page` is the 1-based slice of the extracted text, sized to `-max`. Default is 1. Each run fetches the page again and slices; there is no saved session.
- `-js` controls JavaScript rendering: `auto` (default), `on`, or `off`. `auto` keeps the plain HTTP fetch for ordinary HTML and renders only when the page looks like a client-side shell with little extracted text. `on` always renders an HTML page. `off` never starts a browser.
- `-browser` is an optional path to a headless Chrome or Chromium binary. If it is omitted, goread uses `GOREAD_BROWSER` when that is set, otherwise it searches `PATH` for `chromium`, `chromium-browser`, `google-chrome`, `google-chrome-stable`, `chrome`, `headless_shell`, and `headless-shell`.
- The two arguments are the page URL and the question. Flags come first. The door passes each argument as one argv element.

## Runtime prerequisite

`pdftotext` from **poppler-utils** is required. goread checks for it
on `PATH` at startup and exits with a JSON error that names the
missing binary and the package to install if it is absent. HTML pages
need the same check: the binary is part of the install, not an
optional extra.

`tesseract` is optional. It is used only when `pdftotext` finds no
embedded text, which usually means a scanned PDF. OCR also needs
`pdftoppm` from poppler-utils. Without `tesseract`, a scanned PDF
returns an error that says the PDF appears scanned and requires
`tesseract-ocr`.

A headless Chrome or Chromium binary is optional. It is used only
when `-js on`, or when `-js auto` decides the HTML is a JavaScript
shell. Without a browser, `auto` keeps the HTTP HTML, and `on`
returns an error that names the missing binary and how to install it
or pass `-browser`.

```sh
# Debian / Ubuntu
sudo apt-get install poppler-utils

# Gentoo
sudo emerge app-text/poppler

# FreeBSD
sudo pkg install poppler-utils

# macOS
brew install poppler
```

Optional, for scanned PDFs:

```sh
# Debian / Ubuntu
sudo apt-get install tesseract-ocr

# Gentoo
sudo emerge app-text/tesseract

# FreeBSD
sudo pkg install tesseract

# macOS
brew install tesseract
```

Optional, for JavaScript-rendered pages:

```sh
# Debian / Ubuntu
sudo apt-get install chromium

# Gentoo
sudo emerge www-client/chromium

# FreeBSD
sudo pkg install chromium

# macOS
brew install --cask google-chrome
```

## Output

- Success, stdout, exit 0: `{"title":...,"url":...,"text":...,"page":...,"pages":...}`
- When the HTML page has links, the object also includes `"links"`: an array of `{"text":"...","url":"..."}`. The field is omitted when there are none.
- Failure, stdout, non-zero exit: `{"error":"..."}`
- `-h` prints usage on stderr and exits 0. It does not print JSON.

`url` is the final address after redirects. `text` is plain ASCII.
A paragraph is kept when it contains any keyword from the question.
Keyword matching runs on the whole extracted page first. `-page` then
slices that matching text, so page 2 is more of the matches.
`page` is the slice that was returned. `pages` is how many slices
exist at this `-max`. Ask for `-page 2` to read the next slice.
The whole object stays far under ollama-door's 64KB tool output limit.

```json
{"title":"Cat care","url":"https://example.com/cats","text":"Feed an adult cat twice a day.","page":1,"pages":1,"links":[{"text":"About Us","url":"https://example.com/about"}]}
```

## What it does

- [x] Flags (`-max`, `-page`, `-js`, `-browser`, URL, question)
- [x] Require `pdftotext` on `PATH` before fetching
- [x] Validate the URL (http and https only)
- [x] SSRF guard: resolve the host and refuse loopback, private, link-local, CGNAT, multicast, unspecified, and other non-public addresses. The model picks the URL, so a BBS caller could otherwise reach the LAN (for example a firewall admin page). Check again on every redirect and at dial time, so a DNS change cannot sneak in a private address. The same checks apply to PDF URLs.
- [x] GET with a timeout and an `io.LimitReader` size cap
- [x] Accept `text/html`, `application/xhtml+xml`, and `application/pdf`
- [x] Parse HTML with `golang.org/x/net/html`
- [x] Drop `script`, `style`, `nav`, `header`, `footer`, `aside`, `form`, `noscript` from the article text
- [x] Collect text from the title, `p`, `h1`–`h3`, `li`, and leaf containers such as a `div` that does not wrap another block
- [x] Extract up to 15 links, including menus in `nav` and `header`, with absolute http or https URLs
- [x] Pipe PDF bytes through `pdftotext -layout - -` and run the text through the same keyword, paging, and ASCII pipeline
- [x] If `pdftotext` finds no usable text and the PDF is at most 5 MB, OCR the first 4 pages with `pdftoppm` and `tesseract`
- [x] When `-js` asks for it, render HTML with a headless browser (`--dump-dom`) and feed that DOM through the same text, link, and paging pipeline
- [x] Pick keywords from the question (drop stopwords) and keep matching paragraphs, in page order. If none match, keep the first paragraphs.
- [x] Slice the selected text with `-page`, each slice at most `-max` runes
- [x] Fold the text to plain ASCII. HTML entities are decoded, so the output has `&`, not `&amp;`
- [x] Encode JSON
- [x] Tests with `net/http/httptest`

One HTTP request on the fast path. Images, frames, and scripts are not fetched unless JavaScript rendering runs.
Headings below `h3` are left out.

## Limits

- Request timeout: 15s. At most 5 redirects. `pdftotext` has a 10s timeout. OCR has a 20s timeout and reads at most the first 4 pages. Headless rendering has a 15s timeout.
- HTML body: 1MB, then an error. PDF body: 10MB, then an error. Rendered HTML: 2MB, then an error. A scanned PDF with no text layer is OCRed only when it is at most 5 MB. A cut-off document is not parsed.
- Title: at most 200 characters. URL: at most 2048 bytes.
- The door's tool timeout should be longer than 15s. The example below uses 45s so a fetch plus a JavaScript render can finish.

## Security

- Page text is untrusted data. It may contain hidden instructions (prompt injection). The door and the model must treat it as data only. goread does not try to detect instructions. It only strips markup and shortens the text.
- SSRF guard: refuse non-public addresses, including after redirects and at dial time, so a model-chosen URL cannot reach the LAN. The check is not a flag. Tests pass a substitute so `httptest` (which listens on 127.0.0.1) can run. The binary always uses the real check.
- JavaScript rendering repeats that URL check before the browser starts. Chrome is then forced through a local proxy that applies the same public-address check to every request, redirect, and `CONNECT` tunnel, including DNS rebinding at dial time. `--proxy-bypass-list=<-loopback>` stops Chrome from skipping the proxy for localhost and link-local addresses.
- `HTTP_PROXY` is ignored. A proxy would dial from somewhere else and skip the check. The headless browser environment also drops proxy variables.
- `pdftotext`, `pdftoppm`, `tesseract`, and the headless browser are run with fixed arguments. The URL and the question are not passed to the shell. OCR writes a temporary PDF and page images, then deletes them. The browser uses a temporary profile directory, which is deleted afterwards. On timeout or exit, goread kills the browser process group so Chrome helpers do not stay behind.

## ollama-door tool

Example entry for the door's JSON config. Field names match
[ollama-door](https://github.com/e14tech/ollama-door): `name`,
`description`, `params`, `command`, `timeout`, `status`.
A string in `params` is a required string argument. `{url}` and
`{question}` are replaced in `command`. The door runs `command` with
`exec`, not a shell.

```json
{
  "name": "read_page",
  "description": "Read the full text of a web page. Use this right after web_search whenever the snippets are short, vague, or disagree, before you answer.",
  "params": {
    "url": "http or https URL of the page",
    "question": "what to keep from the page"
  },
  "command": ["/usr/local/bin/goread", "-max", "1500", "{url}", "{question}"],
  "timeout": "45s",
  "status": "Reading the page..."
}
```

If `pages` is greater than 1, call goread again with `-page 2` (and so on) to read the next slice. Follow a `links` URL when the answer is on another page of the same site.

## Layout

- `main.go` parses flags and writes the JSON.
- `fetch.go` checks the URL, blocks non-public addresses, and GETs the page.
- `js.go` detects a JavaScript shell, finds a headless browser, and dumps the rendered DOM.
- `jsproxy.go` is the local SSRF proxy the browser must use.
- `extract.go` turns HTML or PDF text into paragraphs and keeps the ones that match the question.
- `links.go` collects nav and body links.
- `pdf.go` requires `pdftotext` and extracts PDF text.
- `ocr.go` falls back to `pdftoppm` and `tesseract` for a scanned PDF.
- `ascii.go` folds the text to 7-bit ASCII.

## Build and test

```sh
make
go test ./...
```

`make` builds a static `goread`. Also: `make fmt`, `make vet`, `make test`.
`go test ./...` stubs `pdftotext` when poppler is not installed. Running
the built binary still needs `pdftotext` on `PATH`. Browser tests use a
mock binary; a real Chrome or Chromium run is skipped when none is installed.

## License

BSD-3-Clause. See [LICENSE](LICENSE).
