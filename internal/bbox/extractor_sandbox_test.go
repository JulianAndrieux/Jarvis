package bbox

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/sandbox/sandboxtest"
)

// SEC-13 : pdftotext -bbox enfermé, sans réseau, le dossier du PDF en lecture.
func TestPdftotextBBoxExtractor_RunsInSandbox(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "pdftotext")
	xml := `<html><body><doc><page width="10" height="10"><word xMin="1" yMin="1" xMax="2" yMax="2">Total</word></page></doc></body></html>`
	os.WriteFile(bin, []byte("#!/bin/sh\nprintf '%s' '"+xml+"'\n"), 0o755)
	pdf := filepath.Join(t.TempDir(), "doc.pdf")
	os.WriteFile(pdf, []byte("%PDF"), 0o600)
	fake := sandboxtest.New(t)
	pages, err := (PdftotextBBoxExtractor{BinPath: bin, Sandbox: fake.Sandbox}).ExtractWords(context.Background(), pdf)
	if err != nil || len(pages) != 1 || len(pages[0].Words) != 1 {
		t.Fatalf("pages = %+v, %v", pages, err)
	}
	calls := fake.Calls()
	if len(calls) != 1 || !sandboxtest.Has(calls[0], "--unshare-net") ||
		!sandboxtest.Has(calls[0], "--ro-bind", filepath.Dir(pdf), filepath.Dir(pdf)) {
		t.Fatalf("appels = %q", calls)
	}
}
