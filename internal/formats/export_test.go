package formats

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeSoffice écrit un script qui imite LibreOffice : il copie la source
// dans --outdir sous <base>.<ext>, ext étant la partie de --convert-to
// avant « : », et note ses arguments.
func fakeSoffice(t *testing.T) (bin, argsFile string) {
	t.Helper()
	dir := t.TempDir()
	argsFile = filepath.Join(dir, "args")
	bin = filepath.Join(dir, "soffice")
	script := `#!/bin/sh
printf '%s\n' "$@" > "` + argsFile + `"
to=""; out=""; src=""
while [ $# -gt 0 ]; do
  case "$1" in
    --convert-to) to="$2"; shift ;;
    --outdir) out="$2"; shift ;;
    -*) ;;
    *) src="$1" ;;
  esac
  shift
done
ext="${to%%:*}"
base=$(basename "$src"); base="${base%.*}"
cp "$src" "$out/$base.$ext"
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, argsFile
}

func TestLocalConverter_Export_TargetWithFilter(t *testing.T) {
	bin, argsFile := fakeSoffice(t)
	c := &LocalConverter{Soffice: bin, ProfileDir: t.TempDir()}
	got, err := c.Export(context.Background(), []byte("<fods/>"), "../dir/tableau.fods", "xlsx:Calc MS Excel 2007 XML", "")
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "<fods/>" {
		t.Fatalf("got %q", got)
	}
	args, _ := os.ReadFile(argsFile)
	if !strings.Contains(string(args), "xlsx:Calc MS Excel 2007 XML\n") || strings.Contains(string(args), "--infilter") {
		t.Fatalf("args = %s", args)
	}
	if !strings.Contains(string(args), "/tableau.fods\n") || strings.Contains(string(args), "../dir") {
		t.Fatalf("source = %s", args)
	}
}

func TestLocalConverter_Export_InFilter(t *testing.T) {
	bin, argsFile := fakeSoffice(t)
	c := &LocalConverter{Soffice: bin, ProfileDir: t.TempDir()}
	if _, err := c.Export(context.Background(), []byte("<html>"), "document.html", "pdf", "HTML (StarWriter)"); err != nil {
		t.Fatal(err)
	}
	args, _ := os.ReadFile(argsFile)
	if !strings.Contains(string(args), "--infilter=HTML (StarWriter)\n") {
		t.Fatalf("args = %s", args)
	}
}

func TestLocalConverter_Export_NoOutputIsAnError(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "soffice")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho 'Error: source file could not be loaded'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	c := &LocalConverter{Soffice: bin, ProfileDir: t.TempDir()}
	_, err := c.Export(context.Background(), []byte("x"), "a.fods", "xlsx:Calc MS Excel 2007 XML", "")
	if err == nil || !strings.Contains(err.Error(), "no xlsx") {
		t.Fatalf("err = %v", err)
	}
}
