package filegen

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
)

type exportCall struct {
	src                   string
	srcName, to, infilter string
}

// fakeExporter : enregistre les conversions demandées ; rend "OUT:<to>" ou
// l'erreur prévue pour cette cible.
type fakeExporter struct {
	mu    sync.Mutex
	calls []exportCall
	fail  map[string]error
}

func (f *fakeExporter) Export(ctx context.Context, src []byte, srcName, to, infilter string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, exportCall{string(src), srcName, to, infilter})
	if err := f.fail[to]; err != nil {
		return nil, err
	}
	return []byte("OUT:" + to), nil
}

func sheet(t *testing.T) Sheet {
	t.Helper()
	s, err := ParseCells([]string{"Poste", "Montant"}, [][]any{{"Loyer", 1250.5}})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestMaker_SpreadsheetXLSX(t *testing.T) {
	ex := &fakeExporter{}
	out, err := (&Maker{Exporter: ex}).Spreadsheet(context.Background(), "Budget 2027", "xlsx", sheet(t))
	if err != nil {
		t.Fatal(err)
	}
	if out.Filename != "Budget 2027.xlsx" || string(out.Content) != "OUT:"+xlsxTarget || string(out.PDF) != "OUT:pdf" {
		t.Fatalf("out = %+v", out)
	}
	if out.PreviewMIME != "text/html" || !strings.Contains(string(out.Preview), "Loyer") {
		t.Fatalf("aperçu = %q", out.Preview)
	}
	if !strings.Contains(out.Text, "Loyer") || out.Warning != "" {
		t.Fatalf("texte = %q, warning = %q", out.Text, out.Warning)
	}
	if len(ex.calls) != 2 || ex.calls[0].to != xlsxTarget || ex.calls[1].to != "pdf" || ex.calls[0].srcName != "tableau.fods" {
		t.Fatalf("appels = %+v", ex.calls)
	}
	if !strings.Contains(ex.calls[0].src, "<office:document") {
		t.Fatal("la source n'est pas le fods")
	}
}

func TestMaker_SpreadsheetCSV_PDFFailureIsAWarning(t *testing.T) {
	ex := &fakeExporter{fail: map[string]error{"pdf": errors.New("boom")}}
	out, err := (&Maker{Exporter: ex}).Spreadsheet(context.Background(), "Budget", "csv", sheet(t))
	if err != nil {
		t.Fatal(err)
	}
	if out.Filename != "Budget.csv" || !strings.Contains(string(out.Content), "Loyer") || out.PDF != nil {
		t.Fatalf("out = %+v", out)
	}
	if !strings.Contains(out.Warning, "boom") || out.Preview != nil {
		t.Fatalf("warning = %q", out.Warning)
	}
}

func TestMaker_SpreadsheetXLSXFailureIsAnError(t *testing.T) {
	ex := &fakeExporter{fail: map[string]error{xlsxTarget: errors.New("boom")}}
	if _, err := (&Maker{Exporter: ex}).Spreadsheet(context.Background(), "B", "xlsx", sheet(t)); err == nil {
		t.Fatal("pas d'erreur")
	}
}

func TestMaker_DocumentDOCX(t *testing.T) {
	ex := &fakeExporter{}
	out, err := (&Maker{Exporter: ex}).Document(context.Background(), "Compte rendu", "docx", "", "# Réunion\n\n![p](https://evil.example/p.png)")
	if err != nil {
		t.Fatal(err)
	}
	if out.Filename != "Compte rendu.docx" || string(out.Content) != "OUT:"+docxTarget || string(out.PDF) != "OUT:pdf" {
		t.Fatalf("out = %+v", out)
	}
	if len(ex.calls) != 2 {
		t.Fatalf("appels = %+v", ex.calls)
	}
	for _, c := range ex.calls {
		if c.infilter != htmlFilter || c.srcName != "document.html" {
			t.Fatalf("appel = %+v", c)
		}
		if strings.Contains(c.src, "<img") || strings.Contains(c.src, "evil.example") {
			t.Fatalf("source non neutralisée : %s", c.src)
		}
		if !strings.Contains(c.src, "<h1>Réunion</h1>") || !strings.Contains(c.src, "<title>Compte rendu</title>") {
			t.Fatalf("source = %s", c.src)
		}
	}
	if !strings.Contains(out.Text, "Réunion") {
		t.Fatalf("texte = %q", out.Text)
	}
}

func TestMaker_DocumentPDF(t *testing.T) {
	ex := &fakeExporter{}
	out, err := (&Maker{Exporter: ex}).Document(context.Background(), "Note", "pdf", "Titre", "texte")
	if err != nil {
		t.Fatal(err)
	}
	if out.Filename != "Note.pdf" || string(out.Content) != "OUT:pdf" || out.PDF != nil {
		t.Fatalf("out = %+v", out)
	}
	if len(ex.calls) != 1 || !strings.Contains(ex.calls[0].src, "<title>Titre</title>") {
		t.Fatalf("appels = %+v", ex.calls)
	}
}

func TestMaker_DocumentDOCXFailureIsAnError(t *testing.T) {
	for _, to := range []string{docxTarget, "pdf"} {
		ex := &fakeExporter{fail: map[string]error{to: errors.New("boom")}}
		if _, err := (&Maker{Exporter: ex}).Document(context.Background(), "N", "docx", "", "x"); err == nil {
			t.Fatalf("échec de %s non rendu", to)
		}
	}
}

func TestMaker_LimitsCheckedBeforeAnyConversion(t *testing.T) {
	ex := &fakeExporter{}
	m := &Maker{Exporter: ex}
	if _, err := m.Document(context.Background(), "N", "docx", "", strings.Repeat("x", MaxChars+1)); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err = %v", err)
	}
	if _, err := m.Document(context.Background(), "N", "pdf", "", "  \n "); !errors.Is(err, ErrEmpty) {
		t.Fatalf("err = %v", err)
	}
	if len(ex.calls) != 0 {
		t.Fatalf("convertisseur appelé : %+v", ex.calls)
	}
}

func TestMaker_UnknownFormat(t *testing.T) {
	m := &Maker{Exporter: &fakeExporter{}}
	if _, err := m.Spreadsheet(context.Background(), "a", "docx", sheet(t)); err == nil {
		t.Fatal("docx accepté pour un tableur")
	}
	if _, err := m.Document(context.Background(), "a", "xlsx", "", "x"); err == nil {
		t.Fatal("xlsx accepté pour un document")
	}
	if _, err := (&Maker{}).Document(context.Background(), "a", "pdf", "", "x"); err == nil {
		t.Fatal("sans convertisseur : pas d'erreur")
	}
}

func TestCleanName(t *testing.T) {
	cases := map[string]string{
		"Budget.xlsx":            "Budget",
		"  a/b\\c:d*e?f\"g  ":    "a-b-c-d-e-f-g",
		"x<y>z|w\x01":            "x-y-z-w-",
		"   ":                    "Défaut",
		"rapport.PDF":            "rapport",
		"a    b":                 "a b",
		strings.Repeat("é", 150): strings.Repeat("é", 100),
	}
	for in, want := range cases {
		if got := CleanName(in, "Défaut"); got != want {
			t.Errorf("CleanName(%q) = %q, veut %q", in, got, want)
		}
	}
}
