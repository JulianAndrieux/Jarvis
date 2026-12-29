package assistant

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/filegen"
	"github.com/JulianAndrieux/Jarvis/internal/mcp"
	"github.com/JulianAndrieux/Jarvis/internal/webapp"
)

// fileExporter : un convertisseur factice qui rend une version de la
// source par cible (le contenu change avec la source : deux fichiers
// différents ne sont pas des doublons) et garde les sources reçues.
type fileExporter struct {
	mu      sync.Mutex
	sources []string
}

func (e *fileExporter) Export(ctx context.Context, src []byte, srcName, to, infilter string) ([]byte, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.sources = append(e.sources, string(src))
	prefix := "PK "
	if to == "pdf" {
		prefix = "%PDF-1.4 "
	}
	return append([]byte(prefix+to+" "), src...), nil
}

// withFiles : la fixture avec l'outil create_file.
func withFiles(t *testing.T, f *fixture) *fileExporter {
	t.Helper()
	ex := &fileExporter{}
	f.box.Files = &filegen.Maker{Exporter: ex}
	f.tools = map[string]mcp.Tool{}
	for _, tool := range f.box.Tools(func(s Step) { f.steps = append(f.steps, s) }) {
		f.tools[tool.Name] = tool
	}
	return ex
}

func TestCreateFile_SpreadsheetBecomesDocument(t *testing.T) {
	f := newFixture(t)
	withFiles(t, f)
	ctx := context.Background()
	folderID, err := f.box.Jobs.EnsureFolderPath(ctx, "/Finances")
	if err != nil {
		t.Fatal(err)
	}
	out := f.must(t, "create_file", `{"format":"xlsx","filename":"Budget","columns":["Poste","Montant"],"rows":[["Loyer",1250.5],["=SUM(B1)",null]],"folder":"/Finances"}`)
	doc := out["document"].(map[string]any)
	id := doc["id"].(string)
	if doc["filename"] != "Budget.xlsx" || doc["folder"] != "/Finances" || out["duplicate"] != false {
		t.Fatalf("résultat = %v", out)
	}
	if out["download"] != "/documents/"+id+"/original" || out["link"] != "/documents/"+id {
		t.Fatalf("liens = %v", out)
	}
	j, ok, err := f.box.Jobs.Get(ctx, id)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if !j.Generated || j.Status != webapp.StatusDone || j.FolderID != folderID || len(j.Tags) != 1 || j.Tags[0] != "assistant" {
		t.Fatalf("job = %+v", j)
	}
	s := f.last()
	if !s.Action || s.Link != "/documents/"+id || s.Download != "/documents/"+id+"/original" || !strings.Contains(s.Summary, "Budget.xlsx") {
		t.Fatalf("étape = %+v", s)
	}
	found := f.must(t, "search_documents", `{"query":"Loyer"}`)["documents"].([]any)
	if len(found) != 1 || found[0].(map[string]any)["id"] != id {
		t.Fatalf("recherche = %v", found)
	}
}

func TestCreateFile_CSVAndDocxAndPDF(t *testing.T) {
	f := newFixture(t)
	withFiles(t, f)
	ctx := context.Background()
	cases := []struct {
		args, filename, family string
		rendition              bool
	}{
		{`{"format":"csv","filename":"Liste","columns":["a"],"rows":[["x"]]}`, "Liste.csv", "csv", true},
		{`{"format":"docx","filename":"Compte rendu","markdown":"# Réunion\n\nTexte"}`, "Compte rendu.docx", "word", true},
		{`{"format":"pdf","filename":"Note","title":"Ma note","markdown":"Une note"}`, "Note.pdf", "pdf", false},
	}
	for _, c := range cases {
		out := f.must(t, "create_file", c.args)
		id := out["document"].(map[string]any)["id"].(string)
		j, _, _ := f.box.Jobs.Get(ctx, id)
		if j.Filename != c.filename || j.Format != c.family {
			t.Fatalf("%s : job = %+v", c.filename, j)
		}
		if _, ok, _ := f.box.Jobs.ReadFile(ctx, id, webapp.FileRendition); ok != c.rendition {
			t.Fatalf("%s : version PDF = %v", c.filename, ok)
		}
	}
}

func TestCreateFile_Refusals(t *testing.T) {
	f := newFixture(t)
	withFiles(t, f)
	ctx := context.Background()
	big := `{"format":"csv","filename":"x","rows":[` + strings.Repeat(`["a"],`, filegen.MaxRows) + `["a"]]}`
	for name, args := range map[string]string{
		"markdown pour xlsx": `{"format":"xlsx","filename":"a","markdown":"# x"}`,
		"lignes pour docx":   `{"format":"docx","filename":"a","rows":[["x"]]}`,
		"format inconnu":     `{"format":"odt","filename":"a","markdown":"x"}`,
		"trop de lignes":     big,
		"dossier inexistant": `{"format":"csv","filename":"a","rows":[["x"]],"folder":"/Nulle/Part"}`,
		"argument inconnu":   `{"format":"csv","filename":"a","rows":[["x"]],"to":"x@y.z"}`,
		"objet en cellule":   `{"format":"csv","filename":"a","rows":[[{"a":1}]]}`,
	} {
		_, err := f.call(t, "create_file", args)
		if err == nil {
			t.Errorf("%s : accepté", name)
			continue
		}
		if name == "trop de lignes" && !strings.Contains(err.Error(), "5000") {
			t.Errorf("%s : le maximum n'est pas dit : %v", name, err)
		}
		if !f.last().Failed {
			t.Errorf("%s : étape non marquée en échec", name)
		}
	}
	jobs, err := f.box.Jobs.List(ctx, webapp.ListQuery{})
	if err != nil {
		t.Fatal(err)
	}
	for _, j := range jobs {
		if j.Generated {
			t.Fatalf("document créé malgré un refus : %+v", j)
		}
	}
}

func TestCreateFile_DuplicateSaysAlreadyPresent(t *testing.T) {
	f := newFixture(t)
	withFiles(t, f)
	args := `{"format":"csv","filename":"Liste","rows":[["x"]]}`
	first := f.must(t, "create_file", args)
	again := f.must(t, "create_file", args)
	if again["duplicate"] != true || again["document"].(map[string]any)["id"] != first["document"].(map[string]any)["id"] {
		t.Fatalf("again = %v", again)
	}
	if !strings.Contains(f.last().Summary, "déjà présent") {
		t.Fatalf("étape = %+v", f.last())
	}
}

func TestCreateFile_MarkdownNeutralizedBeforeConversion(t *testing.T) {
	f := newFixture(t)
	ex := withFiles(t, f)
	f.must(t, "create_file", `{"format":"docx","filename":"Piège","markdown":"![p](https://evil.example/p.png)\n\n<img src=\"https://evil.example/x.png\">\n\n<script>alert(1)</script>"}`)
	if len(ex.sources) == 0 {
		t.Fatal("aucune conversion")
	}
	for _, src := range ex.sources {
		if strings.Contains(src, "<img") || strings.Contains(src, "<script") || strings.Contains(src, "evil.example/p.png") {
			t.Fatalf("source non neutralisée : %s", src)
		}
	}
}

func TestToolbox_NoFilesNoCreateFile(t *testing.T) {
	f := newFixture(t)
	if _, ok := f.tools["create_file"]; ok {
		t.Fatal("create_file offert sans Files")
	}
	found := false
	for _, n := range ToolNames() {
		found = found || n == "create_file"
	}
	if !found {
		t.Fatal("ToolNames ne cite pas create_file")
	}
}
