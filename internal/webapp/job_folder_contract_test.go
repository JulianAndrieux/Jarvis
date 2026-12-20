package webapp

import (
	"context"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// jobFolderContract : le champ dossier des documents, commun à FakeStore et
// MongoStore. Le document « racine » est créé sans FolderID : côté Mongo,
// le champ folder_id est alors absent (omitempty) — c'est exactement la
// forme des documents existants, qui doivent rester à la racine sans
// migration.
func jobFolderContract(t *testing.T, root Store, stamp string) {
	t.Helper()
	ctx := context.Background()
	s := root.For(envScope(tenancy.EnvID("J-" + stamp)))
	other := root.For(envScope(tenancy.EnvID("K-" + stamp)))
	now := time.Now().Truncate(time.Millisecond)

	rootDoc := "r-" + stamp
	inF1 := "d-" + stamp
	created := "c-" + stamp
	if _, err := s.Create(ctx, Job{ID: rootDoc, Filename: "racine.pdf", Status: StatusDone, CreatedAt: now, SourceHash: "h-root-" + stamp}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(ctx, Job{ID: inF1, Filename: "rangé.pdf", Status: StatusDone, CreatedAt: now.Add(time.Second), SourceHash: "h-f1-" + stamp}); err != nil {
		t.Fatal(err)
	}
	// Créé directement dans un dossier (import vers un dossier).
	if _, err := s.Create(ctx, Job{ID: created, Filename: "importé.pdf", Status: StatusDone, CreatedAt: now.Add(2 * time.Second), FolderID: "f2"}); err != nil {
		t.Fatal(err)
	}
	if j, _, _ := s.Get(ctx, created); j.FolderID != "f2" {
		t.Errorf("FolderID posé à la création = %q, veut f2", j.FolderID)
	}

	if err := s.SetFolder(ctx, inF1, "f1"); err != nil {
		t.Fatalf("SetFolder : %v", err)
	}
	if j, _, _ := s.Get(ctx, inF1); j.FolderID != "f1" {
		t.Errorf("FolderID = %q, veut f1", j.FolderID)
	}
	// Une copie ancienne passée à Update n'efface pas le dossier.
	if err := s.Update(ctx, Job{ID: inF1, Status: StatusDone, Filename: "rangé.pdf"}); err != nil {
		t.Fatal(err)
	}
	if j, _, _ := s.Get(ctx, inF1); j.FolderID != "f1" {
		t.Errorf("après Update, FolderID = %q : Update ne doit jamais écrire le dossier", j.FolderID)
	}
	if err := s.SetFolder(ctx, "absent-"+stamp, "f1"); err == nil {
		t.Error("SetFolder sur un inconnu doit échouer")
	}

	ids := func(q ListQuery) []string {
		jobs, err := s.List(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, j := range jobs {
			out = append(out, j.ID)
		}
		return out
	}
	if got := ids(ListQuery{FolderFilter: true, Folders: []string{"f1"}}); len(got) != 1 || got[0] != inF1 {
		t.Errorf("liste de f1 = %v", got)
	}
	if got := ids(ListQuery{FolderFilter: true, Folders: []string{""}}); len(got) != 1 || got[0] != rootDoc {
		t.Errorf("liste de la racine = %v, veut le document sans dossier", got)
	}
	if got := ids(ListQuery{FolderFilter: true, Folders: []string{"", "f2"}}); len(got) != 2 {
		t.Errorf("liste racine+f2 = %v", got)
	}
	if n, err := s.Count(ctx, ListQuery{FolderFilter: true, Folders: []string{""}}); err != nil || n != 1 {
		t.Errorf("Count(racine) = %d (err=%v)", n, err)
	}
	if n, _ := s.Count(ctx, ListQuery{FolderFilter: true, Folders: []string{"f1", "f2"}}); n != 2 {
		t.Errorf("Count(f1,f2) = %d", n)
	}

	j, ok, err := s.FindByHash(ctx, "h-f1-"+stamp)
	if err != nil || !ok || j.ID != inF1 || j.FolderID != "f1" {
		t.Errorf("FindByHash = (%+v, %v, %v)", j, ok, err)
	}
	if _, ok, err := s.FindByHash(ctx, "absent"); err != nil || ok {
		t.Errorf("FindByHash(absent) = (%v, %v)", ok, err)
	}
	if _, ok, _ := other.FindByHash(ctx, "h-f1-"+stamp); ok {
		t.Error("FindByHash traverse les environnements")
	}

	counts, err := s.CountByFolder(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if counts[""] != 1 || counts["f1"] != 1 || counts["f2"] != 1 || len(counts) != 3 {
		t.Errorf("CountByFolder = %v", counts)
	}
	if c, _ := other.CountByFolder(ctx); len(c) != 0 {
		t.Errorf("CountByFolder d'un autre environnement = %v", c)
	}
}

func TestFakeStore_JobFolderContract(t *testing.T) {
	jobFolderContract(t, NewFakeStore(), "fake")
}
