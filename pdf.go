package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os/exec"
	"time"
)

const (
	// pdfToTextTimeout bounds one pdftotext run. The HTTP fetch already
	// has its own timeout. Together they stay under the door's 30s.
	pdfToTextTimeout = 10 * time.Second

	// maxPDFTextBytes caps pdftotext stdout. A 10MB PDF can unpack to
	// a lot of text, and we only need enough to page through.
	maxPDFTextBytes = 2 << 20

	pdfToTextName = "pdftotext"
)

// errPDFToTextMissing is returned when pdftotext is not on PATH.
// poppler-utils is a required runtime dependency, so this is checked
// before any fetch, including HTML pages.
var errPDFToTextMissing = errors.New("pdftotext not found on PATH; it is required to extract PDF text (install poppler-utils)")

// lookPath finds helper binaries. Tests replace it to simulate a missing tool.
var lookPath = exec.LookPath

// runPDF extracts text from pdf with the binary at path.
// Tests replace it so go test does not need poppler installed.
var runPDF = runPDFToText

// requirePDFToText fails if pdftotext is not on PATH. Called once at
// the start of a real invocation, after flags, so -h still works.
func requirePDFToText() error {
	path, err := lookPath(pdfToTextName)
	if err != nil || path == "" {
		return errPDFToTextMissing
	}
	return nil
}

// pdfToText runs pdftotext -layout on pdf bytes. The caller has
// already checked that the binary is present.
func pdfToText(ctx context.Context, pdf []byte) (string, error) {
	path, err := lookPath(pdfToTextName)
	if err != nil || path == "" {
		return "", errPDFToTextMissing
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return runPDF(ctx, path, pdf)
}

// runPDFToText is the real pdftotext invocation. stdin and stdout,
// so the PDF never has to land on disk. Arguments are fixed. The URL
// and the question are not passed in.
func runPDFToText(ctx context.Context, path string, pdf []byte) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, pdfToTextTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, path, "-layout", "-", "-")
	cmd.Stdin = bytes.NewReader(pdf)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &capWriter{w: &stdout, n: maxPDFTextBytes}
	cmd.Stderr = &capWriter{w: &stderr, n: 2048}
	if err := cmd.Run(); err != nil {
		return "", toolCmdError("pdftotext", pdfToTextTimeout, err, stderr.String(), ctx)
	}
	return stdout.String(), nil
}

// capWriter keeps the first n bytes and then discards the rest.
// Discarding, rather than failing the write, lets the helper finish
// instead of dying on a broken pipe.
type capWriter struct {
	w io.Writer
	n int
}

func (c *capWriter) Write(p []byte) (int, error) {
	if c.n <= 0 {
		return len(p), nil
	}
	if len(p) > c.n {
		if _, err := c.w.Write(p[:c.n]); err != nil {
			return 0, err
		}
		c.n = 0
		return len(p), nil
	}
	n, err := c.w.Write(p)
	c.n -= n
	return n, err
}
