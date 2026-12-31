package parsing

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/sandbox/sandboxtest"
)

// SEC-13 : pdftoppm enfermé, sans réseau, le PDF en lecture et seul son
// dossier de sortie en écriture.
func TestPdftoppmRenderer_RunsInSandbox(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "pdftoppm")
	// Dernier argument : le préfixe de sortie.
	os.WriteFile(bin, []byte("#!/bin/sh\nfor last; do :; done\nprintf 'PNG' > \"$last.png\"\n"), 0o755)
	pdf := filepath.Join(t.TempDir(), "doc.pdf")
	os.WriteFile(pdf, []byte("%PDF"), 0o600)
	fake := sandboxtest.New(t)
	png, err := (PdftoppmRenderer{BinPath: bin, Sandbox: fake.Sandbox}).RenderPage(context.Background(), pdf, 1, 72)
	if err != nil || string(png) != "PNG" {
		t.Fatalf("png = %q, %v", png, err)
	}
	calls := fake.Calls()
	if len(calls) != 1 {
		t.Fatalf("appels = %q", calls)
	}
	a := calls[0]
	if !sandboxtest.Has(a, "--unshare-net") || !sandboxtest.Has(a, "--ro-bind", filepath.Dir(pdf), filepath.Dir(pdf)) {
		t.Fatalf("politique = %q", a)
	}
	out := ""
	for i, s := range a {
		if s == "--bind" && strings.Contains(a[i+1], "jarvis-render-") {
			out = a[i+1]
		}
	}
	if out == "" {
		t.Fatalf("dossier de sortie non inscriptible : %q", a)
	}
}
