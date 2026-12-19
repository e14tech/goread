// Command goread fetches one web page and returns only the parts
// relevant to a question, stripped and capped, so a language model
// can read the page without overflowing its context window.
//
//	goread [-max 1500] [-page 1] [-js auto] URL question
//
// Success prints {"title","url","text","page","pages"} and, when the
// page has links, "links". Exit 0. Any failure prints {"error":"..."}
// on stdout and exits 1. ollama-door reads that stdout as the tool
// result. -h prints usage on stderr and does not print JSON.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
)

const (
	// defaultMaxRunes is the character cap when -max is omitted.
	// Counted in runes so a multi-byte character is one character.
	defaultMaxRunes = 1500

	// maxMaxRunes keeps a single tool result far under ollama-door's
	// 64KB stdout cap, even if JSON has to escape quotes.
	maxMaxRunes = 8000

	// defaultPage is the first slice of the extracted text.
	defaultPage = 1

	// maxTitleRunes stops a huge <title> from crowding out the text.
	maxTitleRunes = 200
)

// result is the success JSON. The field names are what the model reads.
// Empty strings stay "", not null, so the shape does not change.
// links is omitted when the page has none, including every PDF.
type result struct {
	Title string     `json:"title"`
	URL   string     `json:"url"`
	Text  string     `json:"text"`
	Page  int        `json:"page"`
	Pages int        `json:"pages"`
	Links []pageLink `json:"links,omitempty"`
}

// toolError is the failure JSON. Same shape gosearch uses.
type toolError struct {
	Error string `json:"error"`
}

// options is one parsed invocation.
type options struct {
	max      int
	page     int
	js       string
	browser  string
	pageURL  string
	question string
}

func main() {
	os.Exit(execute(os.Args[1:], os.Stdout))
}

// execute runs one fetch and writes a single JSON object to stdout.
// It returns the process exit code. Tests call this instead of main
// so they can pass a buffer and avoid os.Exit.
func execute(args []string, stdout io.Writer) int {
	// nil, nil means the real public-address check and the real DNS
	// resolver. Tests pass substitutes. There is no flag to do that.
	return executeWith(args, stdout, nil, nil)
}

// executeWith is execute with a test double for the address check and
// the DNS lookup. A nil allow uses isPublicIP. A nil lookup uses the
// system resolver.
func executeWith(args []string, stdout io.Writer, allow allowFunc, lookup lookupFunc) int {
	if err := run(args, stdout, allow, lookup); err != nil {
		// -h already printed usage to stderr. It is for a person at
		// the terminal, so it must not become tool JSON.
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		writeError(stdout, err)
		return 1
	}
	return 0
}

// run parses args, fetches the page, and writes the trimmed text.
// On failure it returns the error and writes nothing. executeWith
// turns that error into {"error":"..."} so every failure has the
// same shape.
func run(args []string, stdout io.Writer, allow allowFunc, lookup lookupFunc) error {
	opts, err := parseArgs(args)
	if err != nil {
		return err
	}
	// poppler-utils is required even for HTML. Fail before any network
	// call so a missing pdftotext is obvious.
	if err := requirePDFToText(); err != nil {
		return err
	}
	page, err := fetchPage(context.Background(), opts.pageURL, allow, lookup)
	if err != nil {
		return err
	}
	// The question is only used here, to pick paragraphs. It is not
	// sent to the site.
	var got extracted
	if page.isPDF {
		plain, err := extractPDF(context.Background(), page.pdf)
		if err != nil {
			return err
		}
		got, err = extractPlain(plain, opts.question, opts.max, opts.page)
		if err != nil {
			return err
		}
	} else {
		htmlDoc, err := maybeRenderJS(context.Background(), opts.js, page.html, page.finalURL, opts.browser, allow, lookup)
		if err != nil {
			return err
		}
		got, err = extractHTML(htmlDoc, page.finalURL, opts.question, opts.max, opts.page)
		if err != nil {
			return err
		}
	}
	return writeResult(stdout, result{
		Title: limitRunes(got.title, maxTitleRunes),
		URL:   page.finalURL,
		Text:  got.text,
		Page:  got.page,
		Pages: got.pages,
		Links: got.links,
	})
}

// parseArgs reads flags from args. It uses its own FlagSet so tests can
// parse more than once. The global flag set can be parsed only once,
// and its errors would exit the test process.
func parseArgs(args []string) (options, error) {
	fs := flag.NewFlagSet("goread", flag.ContinueOnError)
	// The flag package writes its own text while parsing. Discard that
	// so a bad flag is only the JSON object on stdout. -h prints usage
	// itself, on stderr, and does not write JSON.
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}

	max := fs.Int("max", defaultMaxRunes, "maximum characters of page text to return")
	page := fs.Int("page", defaultPage, "1-based slice of the extracted text, sized to -max")
	js := fs.String("js", defaultJSMode, "JavaScript rendering: auto, on, or off")
	browser := fs.String("browser", "", "headless Chrome or Chromium binary (default: search PATH, or GOREAD_BROWSER)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printUsage(fs)
		}
		return options{}, err
	}
	if *max < 1 || *max > maxMaxRunes {
		return options{}, fmt.Errorf("requested -max %d, but -max must be from 1 to %d runes", *max, maxMaxRunes)
	}
	if *page < 1 {
		return options{}, fmt.Errorf("requested page %d, but pages start at 1", *page)
	}
	jsMode, err := parseJSMode(*js)
	if err != nil {
		return options{}, err
	}
	// Flags come first. Parsing stops at the URL, so a question that
	// looks like a flag (for example "-h") stays a question.
	rest := fs.Args()
	if len(rest) != 2 {
		return options{}, errors.New("usage: goread [-max 1500] [-page 1] [-js auto] URL question (need a URL and a question)")
	}
	pageURL := strings.TrimSpace(rest[0])
	question := strings.TrimSpace(rest[1])
	if pageURL == "" {
		return options{}, errors.New("URL is required: pass an http or https page address")
	}
	if question == "" {
		return options{}, errors.New("question is required: pass the words to keep from the page")
	}
	return options{max: *max, page: *page, js: jsMode, browser: strings.TrimSpace(*browser), pageURL: pageURL, question: question}, nil
}

// printUsage writes the help text to stderr. stdout stays empty so
// help cannot be mistaken for a tool result.
func printUsage(fs *flag.FlagSet) {
	fmt.Fprintf(os.Stderr, "usage: goread [-max %d] [-page %d] [-js %s] URL question\n\n", defaultMaxRunes, defaultPage, defaultJSMode)
	fmt.Fprintf(os.Stderr, "Fetch one http or https page (HTML or PDF) and print the text that matches the question, as JSON.\n")
	fmt.Fprintf(os.Stderr, "pdftotext from poppler-utils must be on PATH.\n")
	fmt.Fprintf(os.Stderr, "-js auto (default) renders a JavaScript shell with headless Chrome or Chromium when one is installed.\n")
	fmt.Fprintf(os.Stderr, "-js on forces that render. -js off keeps the plain HTTP fetch. -browser sets the binary.\n\n")
	fs.SetOutput(os.Stderr)
	fs.PrintDefaults()
}

// writeResult prints the success object and a trailing newline.
// json.Encoder.Encode adds that newline. SetEscapeHTML(false) leaves
// &, <, and > as themselves. The model reads this text, and \u003c is
// harder to see than <.
func writeResult(w io.Writer, res result) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc.Encode(res)
}

// writeError prints {"error":"..."} and a trailing newline.
// The message is the Go error text. It does not include the page body.
func writeError(w io.Writer, err error) {
	msg := "unknown error"
	if err != nil {
		msg = err.Error()
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(toolError{Error: msg})
}
