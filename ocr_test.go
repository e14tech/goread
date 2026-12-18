package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
)

func TestExtractPDFUsesTextLayerWithoutOCR(t *testing.T) {
	oldRun, oldOCR := runPDF, runOCR
	ocrCalled := false
	runPDF = func(ctx context.Context, path string, pdf []byte) (string, error) {
		return "Feed the cat twice a day.", nil
	}
	runOCR = func(ctx context.Context, pdf []byte) (string, error) {
		ocrCalled = true
		return "ocr text", nil
	}
	t.Cleanup(func() {
		runPDF = oldRun
		runOCR = oldOCR
	})

	got, err := extractPDF(context.Background(), minimalPDF("ignored"))
	if err != nil {
		t.Fatal(err)
	}
	if got != "Feed the cat twice a day." {
		t.Fatalf("text %q", got)
	}
	if ocrCalled {
		t.Fatal("OCR ran even though pdftotext returned text")
	}
}

func TestExtractPDFFallsBackToOCR(t *testing.T) {
	oldRun, oldOCR := runPDF, runOCR
	runPDF = func(ctx context.Context, path string, pdf []byte) (string, error) {
		return "\f\n  \n", nil
	}
	runOCR = func(ctx context.Context, pdf []byte) (string, error) {
		return "Scanned cat notes.", nil
	}
	t.Cleanup(func() {
		runPDF = oldRun
		runOCR = oldOCR
	})

	got, err := extractPDF(context.Background(), minimalPDF("ignored"))
	if err != nil {
		t.Fatal(err)
	}
	if got != "Scanned cat notes." {
		t.Fatalf("text %q", got)
	}
}

func TestExtractPDFScannedOverOCRCap(t *testing.T) {
	oldRun, oldOCR := runPDF, runOCR
	ocrCalled := false
	runPDF = func(ctx context.Context, path string, pdf []byte) (string, error) {
		return "   ", nil
	}
	runOCR = func(ctx context.Context, pdf []byte) (string, error) {
		ocrCalled = true
		return "should not run", nil
	}
	t.Cleanup(func() {
		runPDF = oldRun
		runOCR = oldOCR
	})

	pdf := make([]byte, maxOCRBytes+1)
	copy(pdf, []byte("%PDF-1.4"))
	_, err := extractPDF(context.Background(), pdf)
	if err == nil {
		t.Fatal("expected OCR cap error")
	}
	if ocrCalled {
		t.Fatal("OCR ran for a PDF over the 5 MB cap")
	}
	msg := err.Error()
	if !strings.Contains(msg, "scanned") || !strings.Contains(msg, "5 MB OCR fallback cap") {
		t.Fatalf("err=%v", err)
	}
	if !strings.Contains(msg, "bytes") {
		t.Fatalf("error should include the actual size: %v", err)
	}
}

func TestExtractPDFMissingTesseract(t *testing.T) {
	oldLook, oldRun, oldOCR := lookPath, runPDF, runOCR
	lookPath = func(file string) (string, error) {
		switch file {
		case pdfToTextName, pdfToPPMName:
			return "/stub/" + file, nil
		default:
			return "", exec.ErrNotFound
		}
	}
	runPDF = func(ctx context.Context, path string, pdf []byte) (string, error) {
		return "", nil
	}
	runOCR = runPDFOCR
	t.Cleanup(func() {
		lookPath = oldLook
		runPDF = oldRun
		runOCR = oldOCR
	})

	_, err := extractPDF(context.Background(), minimalPDF("ignored"))
	if err == nil || err.Error() != errTesseractMissing.Error() {
		t.Fatalf("err=%v", err)
	}
	if !strings.Contains(err.Error(), "tesseract") || !strings.Contains(err.Error(), "tesseract-ocr") {
		t.Fatalf("error should name tesseract and the package: %v", err)
	}
}

func TestExtractPDFMissingPDFToPPM(t *testing.T) {
	oldLook, oldRun, oldOCR := lookPath, runPDF, runOCR
	lookPath = func(file string) (string, error) {
		if file == pdfToTextName {
			return "/stub/pdftotext", nil
		}
		return "", exec.ErrNotFound
	}
	runPDF = func(ctx context.Context, path string, pdf []byte) (string, error) {
		return "", nil
	}
	runOCR = runPDFOCR
	t.Cleanup(func() {
		lookPath = oldLook
		runPDF = oldRun
		runOCR = oldOCR
	})

	_, err := extractPDF(context.Background(), minimalPDF("ignored"))
	if err == nil || err.Error() != errPDFToPPMMissing.Error() {
		t.Fatalf("err=%v", err)
	}
	if !strings.Contains(err.Error(), "pdftoppm") || !strings.Contains(err.Error(), "poppler-utils") {
		t.Fatalf("error should name pdftoppm and poppler-utils: %v", err)
	}
}

func TestExtractPDFDoesNotOCRWhenPDFToTextFails(t *testing.T) {
	oldRun, oldOCR := runPDF, runOCR
	ocrCalled := false
	runPDF = func(ctx context.Context, path string, pdf []byte) (string, error) {
		return "", errString("pdftotext failed: exit status 1; stderr: not a PDF")
	}
	runOCR = func(ctx context.Context, pdf []byte) (string, error) {
		ocrCalled = true
		return "ocr", nil
	}
	t.Cleanup(func() {
		runPDF = oldRun
		runOCR = oldOCR
	})

	_, err := extractPDF(context.Background(), []byte("nope"))
	if err == nil || !strings.Contains(err.Error(), "pdftotext failed") {
		t.Fatalf("err=%v", err)
	}
	if ocrCalled {
		t.Fatal("OCR ran after pdftotext failed")
	}
}

func TestExecuteScannedPDFUsesOCR(t *testing.T) {
	oldLook, oldRun, oldOCR := lookPath, runPDF, runOCR
	lookPath = func(string) (string, error) { return "/stub/pdftotext", nil }
	runPDF = func(ctx context.Context, path string, pdf []byte) (string, error) {
		return "\f", nil
	}
	runOCR = func(ctx context.Context, pdf []byte) (string, error) {
		return "OCR found the cat sitting on the mat.", nil
	}
	t.Cleanup(func() {
		lookPath = oldLook
		runPDF = oldRun
		runOCR = oldOCR
	})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/pdf")
		_, _ = w.Write(minimalPDF("ignored"))
	}))
	t.Cleanup(srv.Close)
	var stdout strings.Builder
	code := executeWith([]string{srv.URL, "cat"}, &stdout, allowLoopback, nil)
	if code != 0 {
		t.Fatalf("exit %d stdout %s", code, stdout.String())
	}
	got := decodeOK(t, stdout.String())
	if !strings.Contains(got.Text, "cat") {
		t.Fatalf("text %q", got.Text)
	}
}

func TestRunPDFOCRRealPipeline(t *testing.T) {
	if _, err := exec.LookPath(pdfToPPMName); err != nil {
		t.Skip("pdftoppm not installed")
	}
	if _, err := exec.LookPath(tesseractName); err != nil {
		t.Skip("tesseract not installed")
	}
	text, err := runPDFOCR(context.Background(), minimalPDF("Hello OCR cat"))
	if err != nil {
		t.Fatal(err)
	}
	if !usablePDFText(text) {
		t.Fatalf("OCR text %q", text)
	}
}

func TestToolCmdErrorIncludesStepAndStderr(t *testing.T) {
	err := toolCmdError("tesseract", ocrTimeout, errString("exit status 1"), "failed to load image\n", context.Background())
	msg := err.Error()
	if !strings.Contains(msg, "tesseract failed") || !strings.Contains(msg, "exit status 1") || !strings.Contains(msg, "failed to load image") {
		t.Fatalf("err=%v", err)
	}
}

type errString string

func (e errString) Error() string { return string(e) }
