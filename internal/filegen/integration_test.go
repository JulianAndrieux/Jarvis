//go:build integration

package filegen

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/formats"
)

// Conversion réelle par LibreOffice (soffice) ; pdftotext relit les PDF.
// Nécessite soffice et pdftotext sur le PATH.

func realMaker(t *testing.T) *Maker {
	t.Helper()
	for _, bin := range []string{"soffice", "pdftotext"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Fatalf("%s introuvable : %v", bin, err)
		}
	}
	return &Maker{Exporter: &formats.LocalConverter{ProfileDir: t.TempDir()}}
}

func pdfText(t *testing.T, pdf []byte) string {
	t.Helper()
	cmd := exec.Command("pdftotext", "-", "-")
	cmd.Stdin = bytes.NewReader(pdf)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("pdftotext : %v", err)
	}
	return string(out)
}

func zipFile(t *testing.T, data []byte, name string) string {
	t.Helper()
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("archive illisible : %v", err)
	}
	for _, f := range z.File {
		if f.Name == name {
			rc, err := f.Open()
			if err != nil {
				t.Fatal(err)
			}
			defer rc.Close()
			b, err := io.ReadAll(rc)
			if err != nil {
				t.Fatal(err)
			}
			return string(b)
		}
	}
	t.Fatalf("%s absent de l'archive", name)
	return ""
}

func budget(t *testing.T) Sheet {
	t.Helper()
	s, err := ParseCells([]string{"Poste", "Montant"}, [][]any{{"Loyer", 1250.5}, {"Électricité", 80.0}, {"=SUM(B2:B3)", nil}})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestIntegration_XLSXContentReadBack(t *testing.T) {
	out, err := realMaker(t).Spreadsheet(context.Background(), "Budget", "xlsx", budget(t))
	if err != nil {
		t.Fatal(err)
	}
	strs := zipFile(t, out.Content, "xl/sharedStrings.xml")
	sheet := zipFile(t, out.Content, "xl/worksheets/sheet1.xml")
	for _, want := range []string{"Loyer", "Poste", "Électricité", "=SUM(B2:B3)"} {
		if !strings.Contains(strs, want) {
			t.Errorf("%q absent des chaînes : %s", want, strs)
		}
	}
	if !strings.Contains(sheet, "<v>1250.5</v>") {
		t.Errorf("1250.5 n'est pas un nombre : %s", sheet)
	}
	if strings.Contains(sheet, "<f>") || strings.Contains(sheet, "<f ") {
		t.Errorf("une formule a été écrite : %s", sheet)
	}
	if out.PDF == nil || !strings.Contains(pdfText(t, out.PDF), "Loyer") {
		t.Errorf("version PDF : %q", out.Warning)
	}
}

func TestIntegration_CSVRenditionPDF(t *testing.T) {
	out, err := realMaker(t).Spreadsheet(context.Background(), "Budget", "csv", budget(t))
	if err != nil {
		t.Fatal(err)
	}
	recs, err := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(out.Content, []byte("\xef\xbb\xbf")))).ReadAll()
	if err != nil || len(recs) != 4 || recs[1][0] != "Loyer" || recs[3][0] != "'=SUM(B2:B3)" {
		t.Fatalf("csv = %q (%v)", recs, err)
	}
	if out.PDF == nil || !strings.Contains(pdfText(t, out.PDF), "Loyer") {
		t.Fatalf("version PDF : %q", out.Warning)
	}
}

const reportMD = "# Compte rendu\n\nRéunion du **12 mars**.\n\n- point un\n- point deux\n\n| Poste | Montant |\n|---|---|\n| Toiture | 4200 |\n"

func TestIntegration_DOCXAndPDFContainText(t *testing.T) {
	m := realMaker(t)
	docx, err := m.Document(context.Background(), "Compte rendu", "docx", "", reportMD)
	if err != nil {
		t.Fatal(err)
	}
	body := zipFile(t, docx.Content, "word/document.xml")
	for _, want := range []string{"Compte rendu", "Toiture", "point deux"} {
		if !strings.Contains(body, want) {
			t.Errorf("%q absent du docx", want)
		}
	}
	if rels := zipFile(t, docx.Content, "word/_rels/document.xml.rels"); strings.Contains(rels, `TargetMode="External"`) {
		t.Errorf("ressource externe dans le docx : %s", rels)
	}
	if !strings.Contains(pdfText(t, docx.PDF), "Toiture") {
		t.Error("texte absent de la version PDF du docx")
	}
	pdf, err := m.Document(context.Background(), "Compte rendu", "pdf", "", reportMD)
	if err != nil {
		t.Fatal(err)
	}
	if text := pdfText(t, pdf.Content); !strings.Contains(text, "Compte rendu") || !strings.Contains(text, "Toiture") {
		t.Errorf("pdf = %q", text)
	}
}

// Rien n'est demandé au serveur que référence le Markdown : images et liens
// ne sont jamais repris comme ressources.
func TestIntegration_NoRemoteFetch(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "image/png")
	}))
	defer srv.Close()
	md := fmt.Sprintf("# Piège\n\n![p](%[1]s/pixel.png)\n\n<img src=\"%[1]s/x.png\">\n\n[l](%[1]s/a)\n\n<style>@import url(%[1]s/s.css)</style>\n", srv.URL)
	m := realMaker(t)
	for _, format := range []string{"docx", "pdf"} {
		if _, err := m.Document(context.Background(), "Piège", format, "", md); err != nil {
			t.Fatal(err)
		}
	}
	if n := hits.Load(); n != 0 {
		t.Fatalf("%d requête(s) vers le serveur référencé", n)
	}
}

func TestIntegration_SpreadsheetLimitTakesReasonableTime(t *testing.T) {
	if testing.Short() {
		t.Skip("5 000 lignes : long")
	}
	rows := make([][]any, MaxRows)
	for i := range rows {
		row := make([]any, 10)
		for j := range row {
			row[j] = float64(j) // un caractère : 50 000 au total, sous la limite
		}
		rows[i] = row
	}
	s, err := ParseCells(nil, rows)
	if err != nil {
		t.Fatal(err)
	}
	out, err := realMaker(t).Spreadsheet(context.Background(), "Grand", "xlsx", s)
	if err != nil {
		t.Fatalf("xlsx de 5000 lignes : %v", err)
	}
	if len(out.Content) == 0 {
		t.Fatal("xlsx vide")
	}
}
