package main

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
)

func TestMain(m *testing.M) {
	// Keep go test passing when poppler is not installed. The real
	// binary still uses exec.LookPath. Tests that need a missing
	// pdftotext replace lookPath themselves.
	if _, err := exec.LookPath(pdfToTextName); err != nil {
		lookPath = func(file string) (string, error) {
			if file == pdfToTextName {
				return "/stub/pdftotext", nil
			}
			return exec.LookPath(file)
		}
		runPDF = func(ctx context.Context, path string, pdf []byte) (string, error) {
			return "stub pdf text", nil
		}
	}
	os.Exit(m.Run())
}

func TestRequirePDFToTextMissing(t *testing.T) {
	old := lookPath
	lookPath = func(string) (string, error) { return "", exec.ErrNotFound }
	t.Cleanup(func() { lookPath = old })

	if err := requirePDFToText(); err == nil || err.Error() != errPDFToTextMissing.Error() {
		t.Fatalf("err=%v", err)
	}
}

func TestPDFToTextMissingBinary(t *testing.T) {
	old := lookPath
	lookPath = func(string) (string, error) { return "", exec.ErrNotFound }
	t.Cleanup(func() { lookPath = old })

	_, err := pdfToText(context.Background(), []byte("%PDF-1.4"))
	if err == nil || err.Error() != errPDFToTextMissing.Error() {
		t.Fatalf("err=%v", err)
	}
}

func TestPDFToTextUsesInjectedRunner(t *testing.T) {
	oldLook, oldRun := lookPath, runPDF
	lookPath = func(string) (string, error) { return "/stub/pdftotext", nil }
	runPDF = func(ctx context.Context, path string, pdf []byte) (string, error) {
		if path != "/stub/pdftotext" {
			t.Fatalf("path %q", path)
		}
		if !bytes.Contains(pdf, []byte("%PDF")) {
			t.Fatalf("pdf %q", pdf)
		}
		return "Hello PDF cat", nil
	}
	t.Cleanup(func() {
		lookPath = oldLook
		runPDF = oldRun
	})

	text, err := pdfToText(context.Background(), minimalPDF("ignored"))
	if err != nil {
		t.Fatal(err)
	}
	if text != "Hello PDF cat" {
		t.Fatalf("text %q", text)
	}
}

func TestPDFToTextExtractsLayout(t *testing.T) {
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext not installed")
	}
	text, err := pdfToText(context.Background(), minimalPDF("Hello PDF cat"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "Hello PDF cat") {
		t.Fatalf("text %q", text)
	}
}

func TestPDFToTextRejectsGarbage(t *testing.T) {
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext not installed")
	}
	_, err := pdfToText(context.Background(), []byte("this is not a pdf"))
	if err == nil || !strings.Contains(err.Error(), "pdftotext failed") {
		t.Fatalf("err=%v", err)
	}
}

func TestFetchPDFKeepsBytesAndSSRFPath(t *testing.T) {
	pdf := minimalPDF("Hello PDF cat")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/pdf")
		_, _ = w.Write(pdf)
	}))
	t.Cleanup(srv.Close)

	page, err := fetchPage(context.Background(), srv.URL, allowLoopback, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !page.isPDF || !bytes.Equal(page.pdf, pdf) {
		t.Fatalf("isPDF=%v len=%d", page.isPDF, len(page.pdf))
	}
}

func TestPDFLargerThanHTMLCapIsAllowed(t *testing.T) {
	pdf := append(minimalPDF("padded"), bytes.Repeat([]byte("% pad\n"), (2<<20)/6)...)
	if len(pdf) <= maxBodyBytes {
		t.Fatalf("fixture is only %d bytes", len(pdf))
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/pdf")
		_, _ = w.Write(pdf)
	}))
	t.Cleanup(srv.Close)

	page, err := fetchPage(context.Background(), srv.URL, allowLoopback, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.pdf) != len(pdf) {
		t.Fatalf("got %d bytes, want %d", len(page.pdf), len(pdf))
	}
}

func TestPDFTooLarge(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/pdf")
		_, _ = w.Write(bytes.Repeat([]byte("a"), maxPDFBytes+1))
	}))
	t.Cleanup(srv.Close)

	_, err := fetchPage(context.Background(), srv.URL, allowLoopback, nil)
	if err == nil || !strings.Contains(err.Error(), "10 MB fetch cap") {
		t.Fatalf("err=%v", err)
	}
	if err != nil && !strings.Contains(err.Error(), "bytes") {
		t.Fatalf("size error should include the actual size: %v", err)
	}
}

func TestPDFRedirectToPrivateIsBlocked(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Redirect(w, r, "http://10.255.255.1/secret.pdf", http.StatusFound)
	}))
	t.Cleanup(srv.Close)

	_, err := fetchPage(context.Background(), srv.URL, allowLoopback, nil)
	if err == nil || !strings.Contains(err.Error(), "refusing non-public") {
		t.Fatalf("err=%v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("hits=%d", hits.Load())
	}
}

func TestExecutePDFAndKeywordPaging(t *testing.T) {
	oldLook, oldRun := lookPath, runPDF
	lookPath = func(string) (string, error) { return "/stub/pdftotext", nil }
	runPDF = func(ctx context.Context, path string, pdf []byte) (string, error) {
		return "Feed the cat twice a day.\n\nDogs like walks.\n", nil
	}
	t.Cleanup(func() {
		lookPath = oldLook
		runPDF = oldRun
	})

	pdf := minimalPDF("Feed the cat twice a day. Dogs like walks.")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/pdf")
		_, _ = w.Write(pdf)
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
	if strings.Contains(got.Text, "Dogs like walks") {
		t.Fatalf("unmatched PDF paragraph kept: %q", got.Text)
	}
	if got.Page != 1 || got.Pages < 1 {
		t.Fatalf("page %d pages %d", got.Page, got.Pages)
	}
	if len(got.Links) != 0 {
		t.Fatalf("PDF links %#v", got.Links)
	}
	if strings.Contains(stdout.String(), `"links"`) {
		t.Fatalf("empty links should be omitted: %s", stdout.String())
	}
}

func TestExecuteFailsFastWithoutPDFToText(t *testing.T) {
	old := lookPath
	lookPath = func(string) (string, error) { return "", exec.ErrNotFound }
	t.Cleanup(func() { lookPath = old })

	var hit bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit = true
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<p>should not fetch</p>"))
	}))
	t.Cleanup(srv.Close)

	var stdout strings.Builder
	code := executeWith([]string{srv.URL, "hello"}, &stdout, allowLoopback, nil)
	if code == 0 {
		t.Fatalf("exit 0 stdout %s", stdout.String())
	}
	if hit {
		t.Fatal("fetched the page before checking pdftotext")
	}
	msg := decodeErr(t, stdout.String())
	if msg != errPDFToTextMissing.Error() {
		t.Fatalf("error %q", msg)
	}
}

func TestExecutePDFLoopbackIsRefused(t *testing.T) {
	var hit bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit = true
		w.Header().Set("Content-Type", "application/pdf")
		_, _ = w.Write(minimalPDF("secret lan pdf"))
	}))
	t.Cleanup(srv.Close)

	var stdout strings.Builder
	code := execute([]string{srv.URL, "secret"}, &stdout)
	if code == 0 {
		t.Fatal("expected SSRF block")
	}
	if hit {
		t.Fatal("loopback PDF handler was called")
	}
	msg := decodeErr(t, stdout.String())
	if !strings.Contains(msg, "refusing non-public") {
		t.Fatalf("error %q", msg)
	}
}

func TestExecutePagingAndLinks(t *testing.T) {
	doc := `<html><head><title>Menu</title></head><body>
	<nav><a href="/about">About Us</a></nav>
	<p>` + strings.Repeat("word ", 80) + `</p>
	<p>Later cats paragraph.</p>
	</body></html>`
	srv := newHTMLServer(t, doc, "text/html")

	var stdout strings.Builder
	code := executeWith([]string{"-js", "off", "-max", "40", srv.URL, "cats"}, &stdout, allowLoopback, nil)
	if code != 0 {
		t.Fatalf("exit %d stdout %s", code, stdout.String())
	}
	got := decodeOK(t, stdout.String())
	if got.Text != "Later cats paragraph." {
		t.Fatalf("keyword page text %q", got.Text)
	}
	if got.Page != 1 || got.Pages != 1 {
		t.Fatalf("page %d pages %d", got.Page, got.Pages)
	}
	if len(got.Links) != 1 || got.Links[0].Text != "About Us" {
		t.Fatalf("links %#v", got.Links)
	}
	if !strings.HasSuffix(got.Links[0].URL, "/about") {
		t.Fatalf("link url %q", got.Links[0].URL)
	}

	stdout.Reset()
	code = executeWith([]string{"-js", "off", "-max", "40", "-page", "2", srv.URL, "what is it"}, &stdout, allowLoopback, nil)
	if code != 0 {
		t.Fatalf("page 2 exit %d stdout %s", code, stdout.String())
	}
	got = decodeOK(t, stdout.String())
	if got.Page != 2 || got.Pages < 2 {
		t.Fatalf("page %d pages %d text %q", got.Page, got.Pages, got.Text)
	}

	stdout.Reset()
	code = executeWith([]string{"-js", "off", "-page", "99", srv.URL, "what is it"}, &stdout, allowLoopback, nil)
	if code == 0 {
		t.Fatalf("expected out of range, stdout %s", stdout.String())
	}
	msg := decodeErr(t, stdout.String())
	if !strings.Contains(msg, "requested page 99, but document only has") {
		t.Fatalf("error %q", msg)
	}
}

// minimalPDF builds a one-page PDF with one line of Helvetica text.
// Offsets in the xref table are counted from the bytes we emit.
func minimalPDF(text string) []byte {
	text = strings.ReplaceAll(text, `\`, `\\`)
	text = strings.ReplaceAll(text, "(", `\(`)
	text = strings.ReplaceAll(text, ")", `\)`)
	content := fmt.Sprintf("BT /F1 12 Tf 50 700 Td (%s) Tj ET\n", text)
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", len(content), content),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
	}
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objs)+1)
	for i, obj := range objs {
		offsets[i+1] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", i+1, obj)
	}
	xref := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n", len(objs)+1)
	buf.WriteString("0000000000 65535 f \n")
	for i := 1; i <= len(objs); i++ {
		fmt.Fprintf(&buf, "%010d 00000 n \n", offsets[i])
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return buf.Bytes()
}

func TestMinimalPDFIsAcceptedByPDFToText(t *testing.T) {
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext not installed")
	}
	cmd := exec.Command("pdftotext", "-layout", "-", "-")
	cmd.Stdin = bytes.NewReader(minimalPDF("Probe text"))
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("pdftotext: %v", err)
	}
	if !strings.Contains(string(out), "Probe text") {
		t.Fatalf("output %q", out)
	}
}
