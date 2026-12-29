package webapp

import (
	"context"
	"errors"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/changes"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

func generatedXLSX() GeneratedFile {
	return GeneratedFile{
		Filename: "Budget.xlsx", Content: []byte("PK xlsx budget"), PDF: []byte("%PDF budget"),
		Preview: []byte("<table>Loyer</table>"), PreviewMIME: "text/html",
		Text: "Poste\tMontant\nLoyer\t1250.5", Tags: []string{"assistant"},
	}
}

func TestCreateGenerated_StoresDoneDocumentWithFiles(t *testing.T) {
	f := newFolderFixture(t)
	res, err := f.m.CreateGenerated(f.ctx, generatedXLSX())
	if err != nil {
		t.Fatal(err)
	}
	if res.Duplicate || res.Path != "/" {
		t.Fatalf("res = %+v", res)
	}
	got, ok, err := f.m.Get(f.ctx, res.Job.ID)
	if err != nil || !ok {
		t.Fatalf("Get : %v %v", ok, err)
	}
	if got.Status != StatusDone || !got.Generated || got.Format != "sheet" || got.Size != int64(len("PK xlsx budget")) || got.SourceHash == "" {
		t.Fatalf("job = %+v", got)
	}
	if got.MIME != "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet" {
		t.Fatalf("MIME = %q", got.MIME)
	}
	if len(got.Tags) != 1 || got.Tags[0] != "assistant" || got.SearchText != "Poste\tMontant\nLoyer\t1250.5" {
		t.Fatalf("tags/texte = %+v", got)
	}
	if got.StartedAt.IsZero() || got.FinishedAt.IsZero() {
		t.Fatalf("dates = %+v", got)
	}
	for name, want := range map[FileName]string{FileOriginal: "PK xlsx budget", FileRendition: "%PDF budget", FilePreview: "<table>Loyer</table>"} {
		data, ok, err := f.m.ReadFile(f.ctx, got.ID, name)
		if err != nil || !ok || string(data) != want {
			t.Fatalf("%s = %q (%v %v)", name, data, ok, err)
		}
	}
	if f.runner.count() != 0 {
		t.Fatal("le pipeline a tourné")
	}
	found, err := f.m.List(f.ctx, ListQuery{Search: "Loyer"})
	if err != nil || len(found) != 1 {
		t.Fatalf("recherche : %d %v", len(found), err)
	}
}

func TestCreateGenerated_PDFWithoutSeparateRendition(t *testing.T) {
	f := newFolderFixture(t)
	res, err := f.m.CreateGenerated(f.ctx, GeneratedFile{Filename: "Note.pdf", Content: []byte("%PDF-1.4 note"), Text: "note"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Job.Format != "pdf" {
		t.Fatalf("format = %q", res.Job.Format)
	}
	if _, ok, _ := f.m.ReadFile(f.ctx, res.Job.ID, FileRendition); ok {
		t.Fatal("version PDF séparée écrite")
	}
}

func TestCreateGenerated_InFolder(t *testing.T) {
	f := newFolderFixture(t)
	folder, err := f.m.CreateFolder(f.ctx, "", "Finances")
	if err != nil {
		t.Fatal(err)
	}
	g := generatedXLSX()
	g.FolderID = folder.ID
	res, err := f.m.CreateGenerated(f.ctx, g)
	if err != nil {
		t.Fatal(err)
	}
	if res.Path != "/Finances" || res.Job.FolderID != folder.ID {
		t.Fatalf("res = %+v", res)
	}

	g = generatedXLSX()
	g.Content = []byte("autre contenu")
	g.FolderID = "inconnu"
	if _, err := f.m.CreateGenerated(f.ctx, g); err == nil {
		t.Fatal("dossier inconnu accepté")
	}
	if n, _ := f.m.Count(f.ctx, ListQuery{}); n != 1 {
		t.Fatalf("%d documents", n)
	}
}

func TestCreateGenerated_DuplicateReturnsExisting(t *testing.T) {
	f := newFolderFixture(t)
	first, err := f.m.CreateGenerated(f.ctx, generatedXLSX())
	if err != nil {
		t.Fatal(err)
	}
	again, err := f.m.CreateGenerated(f.ctx, generatedXLSX())
	if err != nil {
		t.Fatal(err)
	}
	if !again.Duplicate || again.Job.ID != first.Job.ID {
		t.Fatalf("again = %+v", again)
	}
	if n, _ := f.m.Count(f.ctx, ListQuery{}); n != 1 {
		t.Fatalf("%d documents", n)
	}
}

func TestCreateGenerated_RecordsCreateInJournal(t *testing.T) {
	f := newFolderFixture(t)
	res, err := f.m.CreateGenerated(f.ctx, generatedXLSX())
	if err != nil {
		t.Fatal(err)
	}
	for _, op := range f.ops(t) {
		if op.Kind == changes.KindDocument && op.Target == res.Job.ID && op.Action == changes.Create {
			return
		}
	}
	t.Fatalf("création non journalisée : %+v", f.ops(t))
}

// failingRendition : un store dont l'écriture de la version PDF échoue.
type failingRendition struct{ Store }

func (s failingRendition) For(scope tenancy.Scope) Store {
	return failingRendition{Store: s.Store.For(scope)}
}

func (s failingRendition) WriteFile(ctx context.Context, id string, name FileName, data []byte) error {
	if name == FileRendition {
		return errors.New("gridfs en panne")
	}
	return s.Store.WriteFile(ctx, id, name, data)
}

func TestCreateGenerated_RenditionWriteFailureRollsBack(t *testing.T) {
	f := newFolderFixture(t)
	f.m.store = failingRendition{Store: f.store}
	if _, err := f.m.CreateGenerated(f.ctx, generatedXLSX()); err == nil {
		t.Fatal("pas d'erreur")
	}
	if n, _ := f.store.For(f.m.DefaultScope).Count(context.Background(), ListQuery{}); n != 0 {
		t.Fatalf("%d documents restés", n)
	}
}

func TestCreateGenerated_RejectsEmpty(t *testing.T) {
	f := newFolderFixture(t)
	if _, err := f.m.CreateGenerated(f.ctx, GeneratedFile{Filename: "", Content: []byte("x")}); err == nil {
		t.Fatal("nom vide accepté")
	}
	if _, err := f.m.CreateGenerated(f.ctx, GeneratedFile{Filename: "a.csv"}); err == nil {
		t.Fatal("contenu vide accepté")
	}
}

func TestFakeStore_Update_PreservesGenerated(t *testing.T) {
	s := NewFakeStore().For(tenancy.Scope{Env: tenancy.Local, Role: tenancy.RoleOwner})
	ctx := context.Background()
	if _, err := s.Create(ctx, Job{ID: "g", Filename: "a.csv", Status: StatusDone, Generated: true}); err != nil {
		t.Fatal(err)
	}
	if err := s.Update(ctx, Job{ID: "g", Status: StatusDone}); err != nil {
		t.Fatal(err)
	}
	got, _, _ := s.Get(ctx, "g")
	if !got.Generated {
		t.Fatal("Generated effacé par Update")
	}
}
