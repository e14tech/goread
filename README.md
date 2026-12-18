# goread

Fetch one web page and return only the parts relevant to a question.
The text is stripped and capped so an LLM can read a page without
overflowing its context window.

```
goread [-max 1500] [-page 1] "URL" "question"
```

- `-max` is the character cap, counted in runes (not bytes). Default is 1500. The largest value is 8000.
- `-page` is the 1-based slice of the extracted text, sized to `-max`. Default is 1. Each run fetches the page again and slices; there is no saved session.
- The two arguments are the page URL and the question. Flags come first. The door passes each argument as one argv element.

## Runtime prerequisite

`pdftotext` from **poppler-utils** is required. goread checks for it
on `PATH` at startup and exits with
`{"error":"pdftotext not found on PATH (install poppler-utils)"}` if
it is missing. HTML pages need the same check: the binary is part of
the install, not an optional extra.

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

- [x] Flags (`-max`, `-page`, URL, question)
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
- [x] Pick keywords from the question (drop stopwords) and keep matching paragraphs, in page order. If none match, keep the first paragraphs.
- [x] Slice the selected text with `-page`, each slice at most `-max` runes
- [x] Fold the text to plain ASCII. HTML entities are decoded, so the output has `&`, not `&amp;`
- [x] Encode JSON
- [x] Tests with `net/http/httptest`

One request. Images, frames, and scripts are not fetched.
Headings below `h3` are left out.

## Limits

- Request timeout: 15s. At most 5 redirects. `pdftotext` has a 10s timeout.
- HTML body: 1MB, then an error. PDF body: 10MB, then an error. A cut-off document is not parsed.
- Title: at most 200 characters. URL: at most 2048 bytes.
- The door's tool timeout should be longer than 15s. The example below uses 30s.

## Security

- Page text is untrusted data. It may contain hidden instructions (prompt injection). The door and the model must treat it as data only. goread does not try to detect instructions. It only strips markup and shortens the text.
- SSRF guard: refuse non-public addresses, including after redirects and at dial time, so a model-chosen URL cannot reach the LAN. The check is not a flag. Tests pass a substitute so `httptest` (which listens on 127.0.0.1) can run. The binary always uses the real check.
- `HTTP_PROXY` is ignored. A proxy would dial from somewhere else and skip the check.
- `pdftotext` is run with fixed arguments. The PDF is written to stdin. The URL and the question are not passed to the shell.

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
  "timeout": "30s",
  "status": "Reading the page..."
}
```

If `pages` is greater than 1, call goread again with `-page 2` (and so on) to read the next slice. Follow a `links` URL when the answer is on another page of the same site.

## Layout

- `main.go` parses flags and writes the JSON.
- `fetch.go` checks the URL, blocks non-public addresses, and GETs the page.
- `extract.go` turns HTML or PDF text into paragraphs and keeps the ones that match the question.
- `links.go` collects nav and body links.
- `pdf.go` requires `pdftotext` and extracts PDF text.
- `ascii.go` folds the text to 7-bit ASCII.

## Build and test

```sh
make
go test ./...
```

`make` builds a static `goread`. Also: `make fmt`, `make vet`, `make test`.
`go test ./...` stubs `pdftotext` when poppler is not installed. Running
the built binary still needs `pdftotext` on `PATH`.

## License

BSD-3-Clause. See [LICENSE](LICENSE).
