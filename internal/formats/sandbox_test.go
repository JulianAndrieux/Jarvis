package formats

import (
	"bytes"
	"context"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/sandbox/sandboxtest"
)

func TestLocalConverter_SofficeRunsInSandboxWithoutNetwork(t *testing.T) {
	bin, _ := fakeSoffice(t)
	fake := sandboxtest.New(t)
	profile := filepath.Join(t.TempDir(), "profil")
	c := &LocalConverter{Soffice: bin, ProfileDir: profile, Sandbox: fake.Sandbox}
	src := filepath.Join(t.TempDir(), "lettre.docx")
	os.WriteFile(src, []byte("contenu"), 0o600)
	r, err := c.Convert(context.Background(), Format{Family: Word}, src)
	if err != nil {
		t.Fatal(err)
	}
	if string(r.PDF) != "contenu" {
		t.Fatalf("PDF = %q", r.PDF)
	}
	calls := fake.Calls()
	if len(calls) != 1 {
		t.Fatalf("appels du bac à sable = %d", len(calls))
	}
	a := calls[0]
	if !sandboxtest.Has(a, "--unshare-net") {
		t.Errorf("réseau non coupé : %q", a)
	}
	if !sandboxtest.Has(a, "--bind", profile, profile) {
		t.Errorf("profil non inscriptible : %q", a)
	}
	if !sandboxtest.Has(a, "--ro-bind", src, src) || sandboxtest.Has(a, "--ro-bind", filepath.Dir(src), filepath.Dir(src)) {
		t.Errorf("dossier source non lisible : %q", a)
	}
	work := ""
	for i, s := range a {
		if s == "--bind" && strings.Contains(a[i+1], "jarvis-convert-") {
			work = a[i+1]
		}
	}
	if work == "" {
		t.Errorf("dossier de travail non inscriptible : %q", a)
	}
	home, _ := os.UserHomeDir()
	if fi, err := os.Stat(filepath.Join(home, ".jarvis")); err == nil && fi.IsDir() && !sandboxtest.Has(a, "--tmpfs", filepath.Join(home, ".jarvis")) {
		t.Errorf("~/.jarvis non masqué : %q", a)
	}
	// Macros verrouillées avant le lancement.
	assertMacrosLocked(t, readXCU(t, profile))
}

func testJPEG(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, marked(40, 30), nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// heicHeader : de quoi être reconnu comme HEIF (boîte ftyp).
func heicHeader() []byte { return []byte("\x00\x00\x00\x18ftypheic\x00\x00\x00\x00heicmif1") }

func TestLocalConverter_HeifConvertRunsInSandbox(t *testing.T) {
	if _, err := exec.LookPath("sips"); err == nil {
		t.Skip("sips présent : le HEIC ne passe pas par heif-convert")
	}
	dir := t.TempDir()
	heif := filepath.Join(dir, "heif-convert")
	// Faux heif-convert : copie un JPEG prêt vers la sortie.
	jpg := filepath.Join(dir, "ready.jpg")
	os.WriteFile(jpg, testJPEG(t), 0o600)
	os.WriteFile(heif, []byte("#!/bin/sh\nfor last; do :; done\ncp '"+jpg+"' \"$last\"\n"), 0o755)
	fake := sandboxtest.New(t)
	c := &LocalConverter{Sips: "", HeifConvert: heif, Sandbox: fake.Sandbox}
	src := filepath.Join(t.TempDir(), "photo.heic")
	os.WriteFile(src, heicHeader(), 0o600)
	if _, err := c.Convert(context.Background(), Format{Family: Image, MIME: "image/heic"}, src); err != nil {
		t.Fatal(err)
	}
	calls := fake.Calls()
	if len(calls) != 1 || !sandboxtest.Has(calls[0], "--unshare-net") {
		t.Fatalf("heif-convert hors du bac à sable : %q", calls)
	}
}

func TestLocalConverter_NoSandboxUnchanged(t *testing.T) {
	bin, argsFile := fakeSoffice(t)
	c := &LocalConverter{Soffice: bin, ProfileDir: t.TempDir()}
	src := filepath.Join(t.TempDir(), "lettre.docx")
	os.WriteFile(src, []byte("contenu"), 0o600)
	if _, err := c.Convert(context.Background(), Format{Family: Word}, src); err != nil {
		t.Fatal(err)
	}
	args, _ := os.ReadFile(argsFile)
	if strings.Contains(string(args), "--unshare") {
		t.Fatalf("arguments de bwrap sans bac à sable : %s", args)
	}
}
