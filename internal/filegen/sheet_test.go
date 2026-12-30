package filegen

import (
	"bytes"
	"encoding/csv"
	"encoding/xml"
	"errors"
	"strings"
	"testing"
)

func TestParseCells_Types(t *testing.T) {
	s, err := ParseCells([]string{"Poste", "Montant", "Payé", "Note"}, [][]any{
		{"Loyer", 1250.5, true, nil},
		{"=SUM(B1)", -3.0, false, "ok"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Columns) != 4 || len(s.Rows) != 2 {
		t.Fatalf("sheet = %+v", s)
	}
	r := s.Rows[0]
	if r[0].Text != "Loyer" || r[0].IsNumber {
		t.Fatalf("texte = %+v", r[0])
	}
	if !r[1].IsNumber || r[1].Number != 1250.5 {
		t.Fatalf("nombre = %+v", r[1])
	}
	if r[2].Text != "vrai" || s.Rows[1][2].Text != "faux" {
		t.Fatalf("booléens = %+v %+v", r[2], s.Rows[1][2])
	}
	if r[3].Text != "" || r[3].IsNumber {
		t.Fatalf("null = %+v", r[3])
	}
	if s.Rows[1][0].Text != "=SUM(B1)" || s.Rows[1][0].IsNumber {
		t.Fatalf("formule = %+v", s.Rows[1][0])
	}
}

func TestParseCells_RefusesObjectCell(t *testing.T) {
	_, err := ParseCells(nil, [][]any{{"a", map[string]any{"x": 1}}})
	if err == nil || !strings.Contains(err.Error(), "ligne 1 colonne 2") {
		t.Fatalf("err = %v", err)
	}
	if _, err := ParseCells(nil, [][]any{{[]any{1}}}); err == nil {
		t.Fatal("tableau accepté")
	}
}

func TestParseCells_Limits(t *testing.T) {
	row := func(n int) []any {
		r := make([]any, n)
		for i := range r {
			r[i] = 1.0
		}
		return r
	}
	rows := func(n, cols int) [][]any {
		out := make([][]any, n)
		for i := range out {
			out[i] = row(cols)
		}
		return out
	}
	cols := func(n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = "c"
		}
		return out
	}
	cases := []struct {
		name    string
		columns []string
		rows    [][]any
		want    error
	}{
		{"lignes", nil, rows(MaxRows+1, 1), ErrTooLarge},
		{"colonnes", cols(MaxColumns + 1), nil, ErrTooLarge},
		{"cellules d'une ligne", nil, [][]any{row(MaxColumns + 1)}, ErrTooLarge},
		{"caractères", nil, [][]any{{strings.Repeat("x", MaxChars+1)}}, ErrTooLarge},
		{"vide", nil, nil, ErrEmpty},
		// 5000 × 50 cellules d'un caractère dépasseraient 200 000 caractères :
		// chaque limite exacte est vérifiée à part.
		{"lignes exactes", cols(MaxColumns), rows(MaxRows, 10), nil},
		{"colonnes exactes", cols(MaxColumns), rows(10, MaxColumns), nil},
		{"caractères exacts", nil, [][]any{{strings.Repeat("x", MaxChars)}}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := ParseCells(c.columns, c.rows)
			if c.want == nil {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if !errors.Is(err, c.want) {
				t.Fatalf("err = %v, veut %v", err, c.want)
			}
			if c.want == ErrTooLarge && !strings.Contains(err.Error(), "au plus") {
				t.Fatalf("le message ne dit pas le maximum : %v", err)
			}
		})
	}
}

func TestParseCells_StripsControlCharacters(t *testing.T) {
	s, err := ParseCells([]string{"a\x01b"}, [][]any{{"x\x00y\tz\nw\x1f"}})
	if err != nil {
		t.Fatal(err)
	}
	if s.Columns[0] != "ab" || s.Rows[0][0].Text != "xy\tz\nw" {
		t.Fatalf("sheet = %q %q", s.Columns[0], s.Rows[0][0].Text)
	}
}

// odsCell : une cellule relue du fichier OpenDocument plat.
type odsCell struct {
	Type    string `xml:"value-type,attr"`
	Value   string `xml:"value,attr"`
	Formula string `xml:"formula,attr"`
	Text    string `xml:"p"`
}

func readODS(t *testing.T, data []byte) [][]odsCell {
	t.Helper()
	var doc struct {
		Rows []struct {
			Cells []odsCell `xml:"table-cell"`
		} `xml:"body>spreadsheet>table>table-row"`
	}
	if err := xml.Unmarshal(data, &doc); err != nil {
		t.Fatalf("fods illisible : %v\n%s", err, data)
	}
	var out [][]odsCell
	for _, r := range doc.Rows {
		out = append(out, r.Cells)
	}
	return out
}

func TestFlatODS_ReadsBackTypedCells(t *testing.T) {
	s, err := ParseCells([]string{"Poste", "Montant"}, [][]any{
		{"Loyer <&>\"é", 1250.5},
		{"=SUM(A1:A2)", 3.0},
	})
	if err != nil {
		t.Fatal(err)
	}
	data := FlatODS("Budget", s)
	if bytes.Contains(data, []byte("formula")) {
		t.Fatalf("attribut formula écrit :\n%s", data)
	}
	if !bytes.Contains(data, []byte(`office:mimetype="application/vnd.oasis.opendocument.spreadsheet"`)) {
		t.Fatal("mimetype absent")
	}
	rows := readODS(t, data)
	if len(rows) != 3 {
		t.Fatalf("%d lignes relues", len(rows))
	}
	if rows[0][0].Text != "Poste" || rows[0][0].Type != "string" {
		t.Fatalf("en-tête = %+v", rows[0])
	}
	if rows[1][0].Text != "Loyer <&>\"é" || rows[1][0].Type != "string" {
		t.Fatalf("texte = %+v", rows[1][0])
	}
	if rows[1][1].Type != "float" || rows[1][1].Value != "1250.5" || rows[1][1].Text != "1250.5" {
		t.Fatalf("nombre = %+v", rows[1][1])
	}
	if rows[2][0].Type != "string" || rows[2][0].Text != "=SUM(A1:A2)" || rows[2][0].Formula != "" {
		t.Fatalf("formule = %+v", rows[2][0])
	}
}

func TestCSV_ReadsBack(t *testing.T) {
	s, err := ParseCells([]string{"Poste", "Montant"}, [][]any{
		{"=SUM(A1)", -12.5},
		{"+33 6 00", "a,b \"c\""},
		{"Électricité", "-x"},
	})
	if err != nil {
		t.Fatal(err)
	}
	data := CSV(s)
	if !bytes.HasPrefix(data, []byte("\xef\xbb\xbf")) {
		t.Fatal("BOM absent")
	}
	if !bytes.Contains(data, []byte("\r\n")) {
		t.Fatal("fins de ligne CRLF absentes")
	}
	recs, err := csv.NewReader(bytes.NewReader(data[3:])).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	want := [][]string{
		{"Poste", "Montant"},
		{"'=SUM(A1)", "-12.5"},
		{"'+33 6 00", "a,b \"c\""},
		{"Électricité", "'-x"},
	}
	if len(recs) != len(want) {
		t.Fatalf("recs = %q", recs)
	}
	for i := range want {
		for j := range want[i] {
			if recs[i][j] != want[i][j] {
				t.Fatalf("recs[%d][%d] = %q, veut %q", i, j, recs[i][j], want[i][j])
			}
		}
	}
}

func TestPreviewHTML_Escaped(t *testing.T) {
	s, _ := ParseCells([]string{"<b>"}, [][]any{{"<script>x</script>"}, {2.5}})
	h := previewHTML("<titre>", s)
	if strings.Contains(h, "<script>") || strings.Contains(h, "<b>") || strings.Contains(h, "<titre>") {
		t.Fatalf("non échappé : %s", h)
	}
	for _, bad := range []string{"src=", "href=", "url("} {
		if strings.Contains(h, bad) {
			t.Fatalf("%s présent : %s", bad, h)
		}
	}
	if !strings.Contains(h, "&lt;script&gt;") || !strings.Contains(h, "2.5") {
		t.Fatalf("contenu absent : %s", h)
	}
}

func TestSheetText(t *testing.T) {
	s, _ := ParseCells([]string{"A", "B"}, [][]any{{"x", 1.0}})
	if got := sheetText(s); got != "A\tB\nx\t1" {
		t.Fatalf("%q", got)
	}
}
