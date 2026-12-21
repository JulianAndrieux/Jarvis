package webapp

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/changes"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// newFolderCS : la fixture du changeset des documents, avec des dossiers —
// câblée comme l'application (Applier avec Folders, FolderApplier).
func newFolderCS(t *testing.T) (*docCS, *FakeFolderStore) {
	t.Helper()
	f := newDocCS(t)
	folders := NewFakeFolderStore()
	f.moi.Folders = folders
	f.commit.Appliers = []changes.Applier{Applier{Base: f.base, Folders: folders}, FolderApplier{Base: folders}}
	return f, folders
}

func seedFolder(t *testing.T, fs *FakeFolderStore, scope tenancy.Scope, id, parent, name string) {
	t.Helper()
	if _, err := fs.For(scope).CreateFolder(context.Background(), Folder{ID: id, ParentID: parent, Name: name, CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
}

func TestDocChangeset_FolderMoveIsStaged(t *testing.T) {
	f, folders := newFolderCS(t)
	seedFolder(t, folders, f.scopeA, "f1", "", "Factures")
	f.seedDoc(t, "d1", "facture.pdf")

	if err := f.moi.SetFolder(f.ctxMoi, "d1", "f1"); err != nil {
		t.Fatalf("SetFolder : %v", err)
	}
	if base, _, _ := f.base.For(f.scopeA).Get(f.ctxAutr, "d1"); base.FolderID != "" {
		t.Errorf("la base a déjà %q avant le commit", base.FolderID)
	}
	if mine, _, _ := f.moi.Get(f.ctxMoi, "d1"); mine.FolderID != "f1" {
		t.Errorf("ma vue : %q, veut f1", mine.FolderID)
	}
	inF1, err := f.moi.List(f.ctxMoi, ListQuery{FolderFilter: true, Folders: []string{"f1"}})
	if err != nil || len(inF1) != 1 {
		t.Errorf("ma liste de f1 = %d (err=%v), veut 1", len(inF1), err)
	}
	pending, _ := f.staged.Pending(f.ctxMoi, tenancy.Local, "moi")
	if len(pending) != 1 || pending[0].Kind != changes.KindDocument || pending[0].Field != "folder_id" {
		t.Fatalf("en attente = %+v", pending)
	}
	res, err := f.commit.Commit(f.ctxMoi, f.scopeM)
	if err != nil || res.Applied != 1 {
		t.Fatalf("commit = %+v (err=%v)", res, err)
	}
	if base, _, _ := f.base.For(f.scopeA).Get(f.ctxAutr, "d1"); base.FolderID != "f1" {
		t.Errorf("après commit, base = %q", base.FolderID)
	}
}

func TestDocChangeset_FolderMoveConflictsWhenFolderDeleted(t *testing.T) {
	f, folders := newFolderCS(t)
	seedFolder(t, folders, f.scopeA, "f1", "", "Factures")
	f.seedDoc(t, "d1", "facture.pdf")
	if err := f.moi.SetFolder(f.ctxMoi, "d1", "f1"); err != nil {
		t.Fatal(err)
	}
	if err := folders.For(f.scopeA).DeleteFolder(f.ctxAutr, "f1"); err != nil {
		t.Fatal(err)
	}
	res, err := f.commit.Commit(f.ctxMoi, f.scopeM)
	if err != nil {
		t.Fatal(err)
	}
	if res.Applied != 0 || len(res.Conflicts) != 1 || !strings.Contains(res.Conflicts[0].Reason, "supprimé") {
		t.Fatalf("commit = %+v, veut un conflit « dossier supprimé »", res)
	}
	if base, _, _ := f.base.For(f.scopeA).Get(f.ctxAutr, "d1"); base.FolderID != "" {
		t.Errorf("un conflit ne doit rien écrire : %q", base.FolderID)
	}
}

func TestDocChangeset_MoveAndTagsDoNotConflict(t *testing.T) {
	f, folders := newFolderCS(t)
	seedFolder(t, folders, f.scopeA, "f1", "", "Factures")
	f.seedDoc(t, "d1", "facture.pdf")
	if err := f.moi.SetFolder(f.ctxMoi, "d1", "f1"); err != nil {
		t.Fatal(err)
	}
	if err := f.base.For(f.scopeA).SetTags(f.ctxAutr, "d1", []string{"urgent"}); err != nil {
		t.Fatal(err)
	}
	res, err := f.commit.Commit(f.ctxMoi, f.scopeM)
	if err != nil || len(res.Conflicts) != 0 {
		t.Fatalf("commit = %+v (err=%v)", res, err)
	}
	got, _, _ := f.base.For(f.scopeA).Get(f.ctxAutr, "d1")
	if got.FolderID != "f1" || len(got.Tags) != 1 {
		t.Errorf("document = %+v : les deux modifications doivent survivre", got)
	}
}

// Avec une seule opération en attente, l'overlay relisait la base sans
// limite explicite — donc au plus 200 documents — avant de filtrer en Go :
// au-delà, un dossier paraissait vide et les comptes étaient faux.
func TestOverlay_ListAndCountBeyondDefaultLimit(t *testing.T) {
	f, folders := newFolderCS(t)
	seedFolder(t, folders, f.scopeA, "f1", "", "Factures")
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 250; i++ {
		if _, err := f.base.For(f.scopeA).Create(context.Background(), Job{ID: fmt.Sprintf("d%03d", i), Filename: "f.pdf", Status: StatusDone, CreatedAt: start.Add(time.Duration(i) * time.Minute)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.moi.SetTags(f.ctxMoi, "d000", []string{"x"}); err != nil {
		t.Fatal(err)
	}
	all, err := f.moi.List(f.ctxMoi, ListQuery{})
	if err != nil || len(all) != DefaultListLimit || all[0].ID != "d249" {
		t.Fatalf("List = %d (premier %v, err=%v)", len(all), all[0].ID, err)
	}
	if n, _ := f.moi.Count(f.ctxMoi, ListQuery{}); n != 250 {
		t.Errorf("Count = %d, veut 250", n)
	}
	if err := f.moi.SetFolder(f.ctxMoi, "d000", "f1"); err != nil {
		t.Fatal(err)
	}
	inF1, err := f.moi.List(f.ctxMoi, ListQuery{FolderFilter: true, Folders: []string{"f1"}})
	if err != nil || len(inF1) != 1 || inF1[0].ID != "d000" {
		t.Errorf("f1 = %v (err=%v), veut d000 seul", inF1, err)
	}
	if n, _ := f.moi.Count(f.ctxMoi, ListQuery{FolderFilter: true, Folders: []string{""}}); n != 249 {
		t.Errorf("Count(racine) = %d, veut 249", n)
	}
	if n, _ := f.moi.Count(f.ctxMoi, ListQuery{Search: "x"}); n != 1 {
		t.Errorf("Count(tag en attente) = %d, veut 1", n)
	}
}

func TestOverlay_CountByFolderAppliesPendingMoves(t *testing.T) {
	f, folders := newFolderCS(t)
	seedFolder(t, folders, f.scopeA, "f1", "", "Factures")
	f.seedDoc(t, "d1", "a.pdf")
	f.seedDoc(t, "d2", "b.pdf")
	if err := f.moi.SetFolder(f.ctxMoi, "d1", "f1"); err != nil {
		t.Fatal(err)
	}
	c, err := f.moi.CountByFolder(f.ctxMoi)
	if err != nil || c[""] != 1 || c["f1"] != 1 {
		t.Errorf("CountByFolder = %v (err=%v)", c, err)
	}
	if err := f.moi.Delete(f.ctxMoi, "d2"); err != nil {
		t.Fatal(err)
	}
	if c, _ := f.moi.CountByFolder(f.ctxMoi); c[""] != 0 {
		t.Errorf("après suppression en attente, racine = %d", c[""])
	}
}

func TestOverlay_FindByHashIgnoresPendingDeleted(t *testing.T) {
	f, _ := newFolderCS(t)
	if _, err := f.base.For(f.scopeA).Create(context.Background(), Job{ID: "d1", Filename: "a.pdf", SourceHash: "h1", CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := f.moi.db(f.ctxMoi).FindByHash(f.ctxMoi, "h1"); !ok {
		t.Fatal("doublon non trouvé")
	}
	if err := f.moi.Delete(f.ctxMoi, "d1"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := f.moi.db(f.ctxMoi).FindByHash(f.ctxMoi, "h1"); ok {
		t.Error("un document que je supprime n'est plus un doublon pour moi")
	}
}

func TestFolderChangeset_RenameIsStagedThenCommitted(t *testing.T) {
	f, folders := newFolderCS(t)
	seedFolder(t, folders, f.scopeA, "a", "", "Ancien")
	seedFolder(t, folders, f.scopeA, "b", "a", "Sous")
	if err := f.moi.RenameFolder(f.ctxMoi, "a", "Nouveau"); err != nil {
		t.Fatalf("RenameFolder : %v", err)
	}
	mine, _ := f.moi.FolderTree(f.ctxMoi)
	if mine.Path("b") != "/Nouveau/Sous" {
		t.Errorf("ma vue = %q", mine.Path("b"))
	}
	if base, _, _ := folders.For(f.scopeA).GetFolder(f.ctxAutr, "a"); base.Name != "Ancien" {
		t.Errorf("la base a %q avant le commit", base.Name)
	}
	pending, _ := f.staged.Pending(f.ctxMoi, tenancy.Local, "moi")
	if len(pending) != 1 || pending[0].Kind != changes.KindFolder || pending[0].Field != "name" {
		t.Fatalf("en attente = %+v", pending)
	}
	res, err := f.commit.Commit(f.ctxMoi, f.scopeM)
	if err != nil || res.Applied != 1 {
		t.Fatalf("commit = %+v (err=%v)", res, err)
	}
	if base, _, _ := folders.For(f.scopeA).GetFolder(f.ctxAutr, "a"); base.Name != "Nouveau" {
		t.Errorf("après commit : %q", base.Name)
	}
}

func TestFolderChangeset_RenameConflicts(t *testing.T) {
	t.Run("nom modifié entre-temps", func(t *testing.T) {
		f, folders := newFolderCS(t)
		seedFolder(t, folders, f.scopeA, "a", "", "Ancien")
		if err := f.moi.RenameFolder(f.ctxMoi, "a", "Nouveau"); err != nil {
			t.Fatal(err)
		}
		if err := folders.For(f.scopeA).SetFolderName(f.ctxAutr, "a", "Autre"); err != nil {
			t.Fatal(err)
		}
		res, _ := f.commit.Commit(f.ctxMoi, f.scopeM)
		if len(res.Conflicts) != 1 || res.Applied != 0 {
			t.Fatalf("commit = %+v", res)
		}
	})
	t.Run("frère du même nom créé entre-temps", func(t *testing.T) {
		f, folders := newFolderCS(t)
		seedFolder(t, folders, f.scopeA, "a", "", "Ancien")
		if err := f.moi.RenameFolder(f.ctxMoi, "a", "Nouveau"); err != nil {
			t.Fatal(err)
		}
		seedFolder(t, folders, f.scopeA, "n", "", "nouveau")
		res, _ := f.commit.Commit(f.ctxMoi, f.scopeM)
		if len(res.Conflicts) != 1 || !strings.Contains(res.Conflicts[0].Reason, "existe déjà") {
			t.Fatalf("commit = %+v", res)
		}
	})
	t.Run("dossier supprimé", func(t *testing.T) {
		f, folders := newFolderCS(t)
		seedFolder(t, folders, f.scopeA, "a", "", "Ancien")
		if err := f.moi.RenameFolder(f.ctxMoi, "a", "Nouveau"); err != nil {
			t.Fatal(err)
		}
		_ = folders.For(f.scopeA).DeleteFolder(f.ctxAutr, "a")
		res, _ := f.commit.Commit(f.ctxMoi, f.scopeM)
		if len(res.Conflicts) != 1 || !strings.Contains(res.Conflicts[0].Reason, "supprimé") {
			t.Fatalf("commit = %+v", res)
		}
	})
}

// Entre ma mise en attente et mon commit, B est passé sous A : mettre A
// sous B créerait une boucle.
func TestFolderChangeset_MoveCycleRejectedAtCommit(t *testing.T) {
	f, folders := newFolderCS(t)
	seedFolder(t, folders, f.scopeA, "a", "", "A")
	seedFolder(t, folders, f.scopeA, "b", "", "B")
	if err := f.moi.MoveFolder(f.ctxMoi, "a", "b"); err != nil {
		t.Fatalf("MoveFolder : %v", err)
	}
	if err := folders.For(f.scopeA).SetFolderParent(f.ctxAutr, "b", "a"); err != nil {
		t.Fatal(err)
	}
	res, err := f.commit.Commit(f.ctxMoi, f.scopeM)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Conflicts) != 1 || !strings.Contains(res.Conflicts[0].Reason, "boucle") {
		t.Fatalf("commit = %+v, veut un conflit de boucle", res)
	}
}

func TestJobManager_AutoCommit_FolderMoveApplied(t *testing.T) {
	f, folders := newFolderCS(t)
	f.moi.Stager.AutoCommit = f.commit
	seedFolder(t, folders, f.scopeA, "f1", "", "Factures")
	f.seedDoc(t, "d1", "facture.pdf")
	if err := f.moi.SetFolder(f.ctxMoi, "d1", "f1"); err != nil {
		t.Fatal(err)
	}
	if base, _, _ := f.base.For(f.scopeA).Get(f.ctxAutr, "d1"); base.FolderID != "f1" {
		t.Errorf("commit automatique : base = %q", base.FolderID)
	}
}
