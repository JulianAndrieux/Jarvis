// Package filegen fabrique les fichiers que l'assistant crée : un tableur
// (xlsx ou csv) à partir de colonnes et de lignes, ou un document (docx ou
// pdf) à partir de Markdown. Tout se fait localement : le tableur passe par
// un OpenDocument plat aux cellules typées (aucune formule n'est jamais
// écrite), le Markdown par un HTML à liste blanche sans aucun attribut ni
// ressource distante, puis LibreOffice (Exporter) convertit.
package filegen

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

// Limites, vérifiées avant toute conversion.
const (
	MaxRows    = 5000
	MaxColumns = 50
	MaxChars   = 200000
	maxName    = 100
)

// Cibles de conversion LibreOffice (format:filtre d'export) et filtre
// d'import du HTML produit par Jarvis (sans lui, LibreOffice ouvre le
// fichier en Writer/Web, sans export Word ni PDF).
const (
	xlsxTarget = "xlsx:Calc MS Excel 2007 XML"
	docxTarget = "docx:MS Word 2007 XML"
	htmlFilter = "HTML (StarWriter)"
)

var (
	// ErrTooLarge : le contenu dépasse une limite (le message dit laquelle).
	ErrTooLarge = errors.New("contenu trop volumineux")
	// ErrEmpty : rien à mettre dans le fichier.
	ErrEmpty = errors.New("contenu vide")
)

// Exporter convertit src (nommé srcName : LibreOffice choisit son filtre
// d'après l'extension, sauf infilter) vers to. formats.LocalConverter en
// production ; une fake dans les tests.
type Exporter interface {
	Export(ctx context.Context, src []byte, srcName, to, infilter string) ([]byte, error)
}

// Maker fabrique les fichiers.
type Maker struct {
	Exporter Exporter
}

// Output : le fichier produit.
type Output struct {
	Filename string
	Content  []byte
	// PDF : la version PDF (aperçu, miniature) ; nil si Content est déjà un
	// PDF ou si elle n'a pas pu être produite (Warning).
	PDF         []byte
	Preview     []byte
	PreviewMIME string
	// Text : le texte cherchable.
	Text    string
	Warning string
}

func (m *Maker) export(ctx context.Context, src []byte, srcName, to, infilter string) ([]byte, error) {
	if m == nil || m.Exporter == nil {
		return nil, errors.New("conversion de fichiers indisponible")
	}
	return m.Exporter.Export(ctx, src, srcName, to, infilter)
}

// Spreadsheet produit un tableur xlsx ou csv.
func (m *Maker) Spreadsheet(ctx context.Context, name, format string, s Sheet) (Output, error) {
	if format != "xlsx" && format != "csv" {
		return Output{}, fmt.Errorf("format de tableur inconnu : %q (xlsx ou csv)", format)
	}
	if m == nil || m.Exporter == nil {
		return Output{}, errors.New("conversion de fichiers indisponible")
	}
	title := CleanName(name, "Tableau")
	out := Output{Filename: title + "." + format, Text: sheetText(s)}
	fods := FlatODS(title, s)
	if format == "xlsx" {
		x, err := m.export(ctx, fods, "tableau.fods", xlsxTarget, "")
		if err != nil {
			return Output{}, fmt.Errorf("création du xlsx : %w", err)
		}
		out.Content = x
		out.Preview, out.PreviewMIME = []byte(previewHTML(title, s)), "text/html"
	} else {
		out.Content = CSV(s)
	}
	// La version PDF n'est qu'un aperçu : un grand tableau peut la rendre
	// longue, son échec ne prive pas du fichier.
	if pdf, err := m.export(ctx, fods, "tableau.fods", "pdf", ""); err != nil {
		out.Warning = "version PDF indisponible : " + err.Error()
	} else {
		out.PDF = pdf
	}
	return out, nil
}

// Document produit un document docx ou pdf à partir de Markdown.
func (m *Maker) Document(ctx context.Context, name, format, title, markdown string) (Output, error) {
	if format != "docx" && format != "pdf" {
		return Output{}, fmt.Errorf("format de document inconnu : %q (docx ou pdf)", format)
	}
	if n := utf8.RuneCountInString(markdown); n > MaxChars {
		return Output{}, fmt.Errorf("%w : %d caractères, au plus %d", ErrTooLarge, n, MaxChars)
	}
	if strings.TrimSpace(markdown) == "" {
		return Output{}, fmt.Errorf("%w : markdown vide", ErrEmpty)
	}
	if m == nil || m.Exporter == nil {
		return Output{}, errors.New("conversion de fichiers indisponible")
	}
	base := CleanName(name, "Document")
	if strings.TrimSpace(title) == "" {
		title = base
	}
	page := []byte(MarkdownHTML(title, markdown))
	out := Output{Filename: base + "." + format, Text: markdown}
	if format == "pdf" {
		pdf, err := m.export(ctx, page, "document.html", "pdf", htmlFilter)
		if err != nil {
			return Output{}, fmt.Errorf("création du pdf : %w", err)
		}
		out.Content = pdf
		return out, nil
	}
	docx, err := m.export(ctx, page, "document.html", docxTarget, htmlFilter)
	if err != nil {
		return Output{}, fmt.Errorf("création du docx : %w", err)
	}
	pdf, err := m.export(ctx, page, "document.html", "pdf", htmlFilter)
	if err != nil {
		return Output{}, fmt.Errorf("version PDF du docx : %w", err)
	}
	out.Content, out.PDF = docx, pdf
	return out, nil
}

// CleanName : un nom de fichier sûr, sans extension (une extension connue
// ajoutée par le modèle est retirée), 100 caractères au plus ; vide :
// fallback.
func CleanName(name, fallback string) string {
	name = strings.TrimSpace(name)
	lower := strings.ToLower(name)
	for _, ext := range []string{".xlsx", ".csv", ".docx", ".pdf"} {
		if strings.HasSuffix(lower, ext) {
			name = name[:len(name)-len(ext)]
			break
		}
	}
	var b strings.Builder
	for _, r := range name {
		switch {
		case r < 0x20 || r == 0x7f || strings.ContainsRune(`/\:*?"<>|`, r):
			b.WriteRune('-')
		default:
			b.WriteRune(r)
		}
	}
	name = strings.Join(strings.Fields(b.String()), " ")
	if r := []rune(name); len(r) > maxName {
		name = strings.TrimSpace(string(r[:maxName]))
	}
	if name == "" {
		return fallback
	}
	return name
}
