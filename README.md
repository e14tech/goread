# goread

Fetch one web page and return only the parts relevant to a question.
The text is stripped and capped so an LLM can read a page without
overflowing its context window.

```
goread [-max 1500] "URL" "question"
```

- `-max` is the character cap, counted in runes (not bytes). Default is 1500. The largest value is 8000.
- The two arguments are the page URL and the question. Flags come first. The door passes each argument as one argv element.

## Output

- Success, stdout, exit 0: `{"title":...,"url":...,"text":...}`
- Failure, stdout, non-zero exit: `{"error":"..."}`
- `-h` prints usage on stderr and exits 0. It does not print JSON.

`url` is the final address after redirects. `text` is plain ASCII.
A paragraph is kept when it contains any keyword from the question.
The whole object stays far under ollama-door's 64KB tool output limit.

```json
{"title":"Cat care","url":"https://example.com/cats","text":"Feed an adult cat twice a day."}
```

## What it does

- [x] Flags (`-max`, URL, question)
- [x] Validate the URL (http and https only)
- [x] SSRF guard: resolve the host and refuse loopback, private, link-local, CGNAT, multicast, unspecified, and other non-public addresses. The model picks the URL, so a BBS caller could otherwise reach the LAN (for example a firewall admin page). Check again on every redirect and at dial time, so a DNS change cannot sneak in a private address.
- [x] GET with a timeout and an `io.LimitReader` size cap
- [x] Accept only `text/html` and `application/xhtml+xml`
- [x] Parse with `golang.org/x/net/html`
- [x] Drop `script`, `style`, `nav`, `header`, `footer`, `aside`, `form`, `noscript`
- [x] Collect text from the title, `p`, `h1`–`h3`, and `li`
- [x] Pick keywords from the question (drop stopwords) and keep matching paragraphs, in page order. If none match, keep the first paragraphs.
- [x] Cap the text at `-max` (runes, so a multi-byte character is not split). A cut ends with `...` when there is room.
- [x] Fold the text to plain ASCII. HTML entities are decoded, so the output has `&`, not `&amp;`
- [x] Encode JSON
- [x] Tests with `net/http/httptest`

One request. Images, frames, and scripts are not fetched.
Text that lives only in a `div`, and headings below `h3`, is left out.
A page that is all divs will come back thin.

## Limits

- Request timeout: 15s. At most 5 redirects.
- Body: 1MB, then an error. A cut-off page is not parsed.
- Title: at most 200 characters. URL: at most 2048 bytes.
- The door's tool timeout should be longer than 15s. The example below uses 30s.

## Security

- Page text is untrusted data. It may contain hidden instructions (prompt injection). The door and the model must treat it as data only. goread does not try to detect instructions. It only strips markup and shortens the text.
- SSRF guard: refuse non-public addresses, including after redirects and at dial time, so a model-chosen URL cannot reach the LAN. The check is not a flag. Tests pass a substitute so `httptest` (which listens on 127.0.0.1) can run. The binary always uses the real check.
- `HTTP_PROXY` is ignored. A proxy would dial from somewhere else and skip the check.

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
  "description": "Fetch one web page and return only the text relevant to a question, stripped and capped",
  "params": {
    "url": "http or https URL of the page",
    "question": "what to keep from the page"
  },
  "command": ["/usr/local/bin/goread", "-max", "1500", "{url}", "{question}"],
  "timeout": "30s",
  "status": "Reading the page..."
}
```

## Layout

- `main.go` parses flags and writes the JSON.
- `fetch.go` checks the URL, blocks non-public addresses, and GETs the page.
- `extract.go` turns HTML into paragraphs and keeps the ones that match the question.
- `ascii.go` folds the text to 7-bit ASCII.

## Build and test

```sh
make
go test ./...
```

`make` builds a static `goread`. Also: `make fmt`, `make vet`, `make test`.

## License

BSD-3-Clause. See [LICENSE](LICENSE).
