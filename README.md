# goread

Fetch one web page and return only the parts relevant to a question.
The text is stripped and capped so an LLM can read a page without
overflowing its context window.

Scaffold only. The steps below are not written yet.
`golang.org/x/net/html` is the planned parser. It is not a dependency
until that code lands.

## Planned usage

```
goread [-max 1500] "URL" "question"
```

- `-max` is the character cap.
- Default is 1500.

## Planned output

- Success, stdout, exit 0: `{"title":...,"url":...,"text":...}`
- Failure, stdout, non-zero exit: `{"error":"..."}`

## Planned steps

- [ ] Flags (`-max`, URL, question)
- [ ] Validate the URL (http and https only)
- [ ] SSRF guard: resolve the host and refuse loopback, private, link-local, and other non-public addresses. The model picks the URL, so a BBS caller could otherwise reach the LAN (for example a firewall admin page). Check again after redirects.
- [ ] GET with a timeout and an `io.LimitReader` size cap
- [ ] Accept only `text/html`
- [ ] Parse with `golang.org/x/net/html`
- [ ] Drop `script`, `style`, `nav`, `header`, `footer`, `aside`, `form`, `noscript`
- [ ] Collect text from `p`, `h1`–`h3`, `li`
- [ ] Pick keywords from the question (drop stopwords) and keep matching paragraphs. If none match, keep the first paragraphs.
- [ ] Cap the text at `-max`
- [ ] Encode JSON
- [ ] Tests with `net/http/httptest`

## Security

- Page text is untrusted data. It may contain hidden instructions (prompt injection). The door and the model must treat it as data only.
- SSRF guard: refuse non-public addresses, including after redirects, so a model-chosen URL cannot reach the LAN.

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

## Build and test

```sh
make
go test ./...
```

`make` builds a static `goread`. Also: `make fmt`, `make vet`, `make test`.

## License

BSD-3-Clause. See [LICENSE](LICENSE).
