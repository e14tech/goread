package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	// maxOCRBytes is the largest scanned PDF we will OCR. Bigger files
	// with no text layer are rejected instead of rasterizing them.
	maxOCRBytes = 5 << 20

	// maxOCRPages caps how many pages pdftoppm rasterizes. A few pages
	// is enough for a tool result and keeps OCR inside the door timeout.
	maxOCRPages = 4

	// ocrTimeout bounds pdftoppm plus tesseract together.
	ocrTimeout = 20 * time.Second

	// ocrDPI is enough for tesseract without huge page images.
	ocrDPI = 150

	pdfToPPMName  = "pdftoppm"
	tesseractName = "tesseract"
)

// errPDFToPPMMissing is returned when OCR is needed and pdftoppm is absent.
var errPDFToPPMMissing = errors.New("pdftoppm not found on PATH; it is needed to rasterize a scanned PDF for OCR (install poppler-utils)")

// errTesseractMissing is returned when OCR is needed and tesseract is absent.
var errTesseractMissing = errors.New("PDF appears to be scanned (pdftotext found no embedded text) and requires tesseract for OCR, but tesseract was not found on PATH (install tesseract-ocr)")

// runOCR turns a scanned PDF into text. Tests replace it so go test
// does not need pdftoppm or tesseract installed.
var runOCR = runPDFOCR

// usablePDFText reports whether s has any non-space text. pdftotext
// on a scanned PDF often returns only form feeds and blank lines.
func usablePDFText(s string) bool {
	s = strings.ReplaceAll(s, "\f", " ")
	return strings.TrimSpace(s) != ""
}

// extractPDF uses pdftotext first. If that succeeds with no usable
// text, the PDF looks scanned and OCR is tried when the file is small
// enough. A pdftotext failure is returned as-is; OCR is not a fallback
// for a broken extract.
func extractPDF(ctx context.Context, pdf []byte) (string, error) {
	text, err := pdfToText(ctx, pdf)
	if err != nil {
		return "", err
	}
	if usablePDFText(text) {
		return text, nil
	}
	if len(pdf) > maxOCRBytes {
		return "", fmt.Errorf("PDF appears to be scanned (pdftotext found no embedded text) and is %s, which exceeds the 5 MB OCR fallback cap", formatBytes(len(pdf)))
	}
	ocrText, err := runOCR(ctx, pdf)
	if err != nil {
		return "", err
	}
	if !usablePDFText(ocrText) {
		return "", fmt.Errorf("PDF appears to be scanned; pdftotext found no embedded text and OCR of the first %d pages produced no usable text", maxOCRPages)
	}
	return ocrText, nil
}

// runPDFOCR rasterizes the first pages with pdftoppm and reads them
// with tesseract. Both binaries are optional until this fallback runs.
func runPDFOCR(ctx context.Context, pdf []byte) (string, error) {
	ppmPath, err := lookPath(pdfToPPMName)
	if err != nil || ppmPath == "" {
		return "", errPDFToPPMMissing
	}
	tessPath, err := lookPath(tesseractName)
	if err != nil || tessPath == "" {
		return "", errTesseractMissing
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, ocrTimeout)
	defer cancel()

	dir, err := os.MkdirTemp("", "goread-ocr-*")
	if err != nil {
		return "", fmt.Errorf("OCR failed: could not create a temporary directory: %w", err)
	}
	defer os.RemoveAll(dir)

	pdfPath := filepath.Join(dir, "in.pdf")
	if err := os.WriteFile(pdfPath, pdf, 0o600); err != nil {
		return "", fmt.Errorf("OCR failed: could not write the PDF for pdftoppm: %w", err)
	}
	prefix := filepath.Join(dir, "page")
	if err := runTool(ctx, "pdftoppm", ppmPath, ocrTimeout,
		"-f", "1", "-l", fmt.Sprintf("%d", maxOCRPages),
		"-png", "-r", fmt.Sprintf("%d", ocrDPI),
		pdfPath, prefix,
	); err != nil {
		return "", err
	}

	pages, err := filepath.Glob(filepath.Join(dir, "page*.png"))
	if err != nil {
		return "", fmt.Errorf("OCR failed: could not list pdftoppm page images: %w", err)
	}
	sort.Strings(pages)
	if len(pages) == 0 {
		return "", errors.New("pdftoppm produced no page images from the scanned PDF")
	}

	var out strings.Builder
	for _, page := range pages {
		text, err := runToolOutput(ctx, "tesseract", tessPath, ocrTimeout, page, "stdout")
		if err != nil {
			return "", err
		}
		if usablePDFText(text) {
			if out.Len() > 0 {
				out.WriteString("\n\n")
			}
			out.WriteString(strings.TrimSpace(text))
		}
	}
	return out.String(), nil
}

// runTool runs a helper with fixed arguments and turns a failure into
// a verbose error that names the step, timeout, and stderr.
func runTool(ctx context.Context, step, path string, timeout time.Duration, args ...string) error {
	_, err := runToolOutput(ctx, step, path, timeout, args...)
	return err
}

func runToolOutput(ctx context.Context, step, path string, timeout time.Duration, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, path, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &capWriter{w: &stdout, n: maxPDFTextBytes}
	cmd.Stderr = &capWriter{w: &stderr, n: 2048}
	err := cmd.Run()
	if err == nil {
		return stdout.String(), nil
	}
	return "", toolCmdError(step, timeout, err, stderr.String(), ctx)
}

// toolCmdError names the failed step and includes a timeout or exit
// error plus a short stderr snippet.
func toolCmdError(step string, timeout time.Duration, err error, stderr string, ctx context.Context) error {
	snippet := clipStderr(stderr)
	if ctx != nil && ctx.Err() != nil {
		if snippet != "" {
			return fmt.Errorf("%s timed out after %s: %v; stderr: %s", step, timeout, ctx.Err(), snippet)
		}
		return fmt.Errorf("%s timed out after %s: %v", step, timeout, ctx.Err())
	}
	if snippet != "" {
		return fmt.Errorf("%s failed: %v; stderr: %s", step, err, snippet)
	}
	return fmt.Errorf("%s failed: %v", step, err)
}

func clipStderr(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if s == "" {
		return ""
	}
	const max = 200
	if len(s) > max {
		return s[:max] + "..."
	}
	return s
}

func formatBytes(n int) string {
	return fmt.Sprintf("%d bytes (%.2f MB)", n, float64(n)/(1<<20))
}
