package filegen

import (
	"bytes"
	"encoding/csv"
	"encoding/xml"
	"fmt"
	"html"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Cell : une cellule, texte ou nombre — jamais une formule (un « =SUM »
// reste du texte).
type Cell struct {
	Text     string
	Number   float64
	IsNumber bool
}

// Sheet : un tableau vérifié (limites, types).
type Sheet struct {
	Columns []string
	Rows    [][]Cell
}

func (c Cell) String() string {
	if c.IsNumber {
		return formatNumber(c.Number)
	}
	return c.Text
}

func formatNumber(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

// ParseCells vérifie et type les cellules fournies (décodées du JSON) :
// nombre, texte, booléen (« vrai »/« faux ») ou null (vide). Les limites
// sont vérifiées ici, avant toute conversion.
func ParseCells(columns []string, rows [][]any) (Sheet, error) {
	if len(columns) == 0 && len(rows) == 0 {
		return Sheet{}, fmt.Errorf("%w : ni colonne ni ligne", ErrEmpty)
	}
	if len(rows) > MaxRows {
		return Sheet{}, fmt.Errorf("%w : %d lignes, au plus %d", ErrTooLarge, len(rows), MaxRows)
	}
	if len(columns) > MaxColumns {
		return Sheet{}, fmt.Errorf("%w : %d colonnes, au plus %d", ErrTooLarge, len(columns), MaxColumns)
	}
	chars := 0
	s := Sheet{Columns: make([]string, len(columns))}
	for i, c := range columns {
		s.Columns[i] = cleanText(c)
		chars += utf8.RuneCountInString(s.Columns[i])
	}
	s.Rows = make([][]Cell, len(rows))
	for i, row := range rows {
		if len(row) > MaxColumns {
			return Sheet{}, fmt.Errorf("%w : ligne %d de %d cellules, au plus %d", ErrTooLarge, i+1, len(row), MaxColumns)
		}
		cells := make([]Cell, len(row))
		for j, v := range row {
			switch v := v.(type) {
			case nil:
			case string:
				cells[j].Text = cleanText(v)
			case bool:
				cells[j].Text = map[bool]string{true: "vrai", false: "faux"}[v]
			case float64:
				if math.IsNaN(v) || math.IsInf(v, 0) {
					return Sheet{}, fmt.Errorf("cellule ligne %d colonne %d : nombre invalide", i+1, j+1)
				}
				cells[j].Number, cells[j].IsNumber = v, true
			case int:
				cells[j].Number, cells[j].IsNumber = float64(v), true
			default:
				return Sheet{}, fmt.Errorf("cellule ligne %d colonne %d : texte ou nombre attendu", i+1, j+1)
			}
			chars += utf8.RuneCountInString(cells[j].String())
			if chars > MaxChars {
				return Sheet{}, fmt.Errorf("%w : plus de %d caractères, au plus %d", ErrTooLarge, MaxChars, MaxChars)
			}
		}
		s.Rows[i] = cells
	}
	if chars > MaxChars {
		return Sheet{}, fmt.Errorf("%w : %d caractères, au plus %d", ErrTooLarge, chars, MaxChars)
	}
	return s, nil
}

// cleanText retire les caractères interdits en XML 1.0 (contrôles sauf
// tabulation et retour à la ligne, octets invalides).
func cleanText(s string) string {
	s = strings.ToValidUTF8(s, "")
	return strings.Map(func(r rune) rune {
		if r == '\t' || r == '\n' {
			return r
		}
		if r < 0x20 || r == 0xFFFE || r == 0xFFFF {
			return -1
		}
		return r
	}, s)
}

func xmlEscape(b *bytes.Buffer, s string) {
	_ = xml.EscapeText(b, []byte(s))
}

// FlatODS : le tableau en OpenDocument plat (un seul fichier XML). Chaque
// cellule a un type explicite ; aucun attribut table:formula n'est écrit.
func FlatODS(title string, s Sheet) []byte {
	var b bytes.Buffer
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	b.WriteString(`<office:document xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0" xmlns:table="urn:oasis:names:tc:opendocument:xmlns:table:1.0" xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0" office:version="1.2" office:mimetype="application/vnd.oasis.opendocument.spreadsheet">`)
	b.WriteString(`<office:body><office:spreadsheet><table:table table:name="`)
	sheetName := []rune(cleanText(title))
	if len(sheetName) > 31 {
		sheetName = sheetName[:31]
	}
	xmlEscape(&b, strings.Map(func(r rune) rune {
		if strings.ContainsRune(`[]*?:/\'`, r) {
			return '-'
		}
		return r
	}, string(sheetName)))
	b.WriteString(`">`)
	writeRow := func(cells []Cell) {
		b.WriteString("<table:table-row>")
		for _, c := range cells {
			if c.IsNumber {
				v := formatNumber(c.Number)
				b.WriteString(`<table:table-cell office:value-type="float" office:value="` + v + `"><text:p>` + v + `</text:p></table:table-cell>`)
				continue
			}
			b.WriteString(`<table:table-cell office:value-type="string"><text:p>`)
			xmlEscape(&b, c.Text)
			b.WriteString(`</text:p></table:table-cell>`)
		}
		b.WriteString("</table:table-row>")
	}
	if len(s.Columns) > 0 {
		head := make([]Cell, len(s.Columns))
		for i, c := range s.Columns {
			head[i].Text = c
		}
		writeRow(head)
	}
	for _, r := range s.Rows {
		writeRow(r)
	}
	b.WriteString(`</table:table></office:spreadsheet></office:body></office:document>`)
	return b.Bytes()
}

// CSV : UTF-8 avec BOM, virgule, CRLF (RFC 4180). Une cellule texte qui
// commence par un caractère de formule (=, +, -, @, tabulation, retour
// chariot) est préfixée d'une apostrophe : un tableur ne l'interprète pas
// (recommandation OWASP « CSV injection »).
func CSV(s Sheet) []byte {
	var b bytes.Buffer
	b.WriteString("\xef\xbb\xbf")
	w := csv.NewWriter(&b)
	w.UseCRLF = true
	if len(s.Columns) > 0 {
		head := make([]string, len(s.Columns))
		for i, c := range s.Columns {
			head[i] = neutralize(c)
		}
		_ = w.Write(head)
	}
	for _, r := range s.Rows {
		rec := make([]string, len(r))
		for i, c := range r {
			if c.IsNumber {
				rec[i] = formatNumber(c.Number)
			} else {
				rec[i] = neutralize(c.Text)
			}
		}
		_ = w.Write(rec)
	}
	w.Flush()
	return b.Bytes()
}

func neutralize(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

// previewHTML : l'aperçu du tableur (texte échappé, aucune ressource).
func previewHTML(title string, s Sheet) string {
	var b strings.Builder
	b.WriteString(`<!DOCTYPE html><html><head><meta charset="utf-8"><title>`)
	b.WriteString(html.EscapeString(title))
	b.WriteString(`</title><style>body{font-family:sans-serif;font-size:13px}table{border-collapse:collapse}td,th{border:1px solid #ccc;padding:3px 6px}th{background:#f2f2f2}td.n{text-align:right}</style></head><body><table>`)
	if len(s.Columns) > 0 {
		b.WriteString("<tr>")
		for _, c := range s.Columns {
			b.WriteString("<th>" + html.EscapeString(c) + "</th>")
		}
		b.WriteString("</tr>")
	}
	for _, r := range s.Rows {
		b.WriteString("<tr>")
		for _, c := range r {
			if c.IsNumber {
				b.WriteString(`<td class="n">` + formatNumber(c.Number) + "</td>")
			} else {
				b.WriteString("<td>" + html.EscapeString(c.Text) + "</td>")
			}
		}
		b.WriteString("</tr>")
	}
	b.WriteString("</table></body></html>")
	return b.String()
}

// sheetText : le texte cherchable du tableau.
func sheetText(s Sheet) string {
	var lines []string
	if len(s.Columns) > 0 {
		lines = append(lines, strings.Join(s.Columns, "\t"))
	}
	for _, r := range s.Rows {
		cells := make([]string, len(r))
		for i, c := range r {
			cells[i] = c.String()
		}
		lines = append(lines, strings.Join(cells, "\t"))
	}
	return strings.Join(lines, "\n")
}
