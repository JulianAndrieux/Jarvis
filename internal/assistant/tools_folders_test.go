package assistant

import (
	"context"
	"strings"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/webapp"
)

// folderFixture : doc1 rangé dans /Assurances/Habitation, doc2 à la
// racine, tous deux trouvés par « franchise ».
func folderFixture(t *testing.T) (*fixture, string) {
	t.Helper()
	f := newFixture(t)
	ctx := context.Background()
	hab, err := f.box.Jobs.EnsureFolderPath(ctx, "/Assurances/Habitation")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.box.Jobs.SetFolder(ctx, "doc1", hab); err != nil {
		t.Fatal(err)
	}
	if _, err := f.jobs.Create(ctx, webapp.Job{ID: "doc2", Filename: "auto.pdf", Status: webapp.StatusDone, CreatedAt: testNow, SearchText: "Franchise auto : 300 EUR."}); err != nil {
		t.Fatal(err)
	}
	return f, hab
}

func TestToolbox_ListFolders(t *testing.T) {
	f, _ := folderFixture(t)
	out := f.must(t, "list_folders", `{}`)
	folders := out["folders"].([]any)
	counts := map[string]float64{}
	for _, x := range folders {
		m := x.(map[string]any)
		counts[m["path"].(string)] = m["documents"].(float64)
	}
	if counts["/Assurances"] != 1 || counts["/Assurances/Habitation"] != 1 || len(counts) != 2 {
		t.Errorf("dossiers = %v (le compte d'un dossier inclut ses sous-dossiers)", counts)
	}
	if out["root_documents"] != float64(1) {
		t.Errorf("racine = %v", out["root_documents"])
	}
	if s := f.last(); s.Action || s.Link != "/documents" {
		t.Errorf("étape = %+v", s)
	}
}

func TestToolbox_SearchAndReadDocumentByFolder(t *testing.T) {
	f, _ := folderFixture(t)
	out := f.must(t, "search_documents", `{"query":"franchise","folder":"/assurances"}`)
	docs := out["documents"].([]any)
	if len(docs) != 1 || docs[0].(map[string]any)["id"] != "doc1" {
		t.Fatalf("recherche dans /Assurances (sous-dossiers compris) = %v", docs)
	}
	if docs[0].(map[string]any)["folder"] != "/Assurances/Habitation" {
		t.Errorf("dossier du résultat = %v", docs[0])
	}
	if out := f.must(t, "search_documents", `{"query":"franchise"}`); len(out["documents"].([]any)) != 2 {
		t.Errorf("sans dossier : partout = %v", out["documents"])
	}
	if out := f.must(t, "search_documents", `{"query":"franchise","folder":"/"}`); len(out["documents"].([]any)) != 2 {
		t.Errorf("« / » : partout = %v", out["documents"])
	}
	if _, err := f.call(t, "search_documents", `{"query":"franchise","folder":"/Inconnu"}`); err == nil || !strings.Contains(err.Error(), "introuvable") {
		t.Errorf("dossier inconnu : %v", err)
	}
	out = f.must(t, "read_document", `{"id":"doc1"}`)
	if out["document"].(map[string]any)["folder"] != "/Assurances/Habitation" {
		t.Errorf("lecture = %v", out["document"])
	}
}

func TestToolbox_FileDocument(t *testing.T) {
	f, _ := folderFixture(t)
	ctx := context.Background()
	f.must(t, "file_document", `{"id":"doc2","folder":"/Assurances"}`)
	tree, _ := f.box.Jobs.FolderTree(ctx)
	ass, _ := tree.Resolve("/Assurances")
	if j, _, _ := f.jobs.Get(ctx, "doc2"); j.FolderID != ass {
		t.Errorf("doc2 dans %q, veut %q", j.FolderID, ass)
	}
	if s := f.last(); !s.Action || s.Link != "/documents/doc2" || !strings.Contains(s.Summary, "/Assurances") {
		t.Errorf("étape = %+v", s)
	}
	// file_document range dans un dossier existant ; il n'en crée pas
	// (create_folder le fait, explicitement).
	if _, err := f.call(t, "file_document", `{"id":"doc2","folder":"/Nouveau"}`); err == nil || !strings.Contains(err.Error(), "introuvable") {
		t.Errorf("dossier inexistant : %v", err)
	}
	if tree, _ := f.box.Jobs.FolderTree(ctx); len(tree.All()) != 2 {
		t.Error("un dossier a été créé")
	}
	f.must(t, "file_document", `{"id":"doc2","folder":"/"}`)
	if j, _, _ := f.jobs.Get(ctx, "doc2"); j.FolderID != "" {
		t.Errorf("« / » : racine attendue, %q", j.FolderID)
	}
	if _, err := f.call(t, "file_document", `{"id":"absent","folder":"/"}`); err == nil {
		t.Error("document absent accepté")
	}
}
