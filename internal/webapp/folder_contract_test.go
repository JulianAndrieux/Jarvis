package webapp

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// folderStoreContract : ce que tout FolderStore doit garantir, passé à la
// fake et à MongoFolderStore (Atlas) — la fake ne peut pas diverger du
// vrai store sans qu'un test le voie.
func folderStoreContract(t *testing.T, root FolderStore, stamp string) {
	t.Helper()
	ctx := context.Background()
	s := root.For(envScope(tenancy.EnvID("C-" + stamp)))
	now := time.Now().Truncate(time.Millisecond)

	a, err := s.CreateFolder(ctx, Folder{ID: "fa-" + stamp, Name: "Factures", CreatedAt: now})
	if err != nil {
		t.Fatalf("CreateFolder : %v", err)
	}
	got, ok, err := s.GetFolder(ctx, a.ID)
	if err != nil || !ok || got.Name != "Factures" || got.ParentID != "" || got.Version < 1 {
		t.Fatalf("GetFolder = (%+v, %v, %v)", got, ok, err)
	}
	if _, ok, err := s.GetFolder(ctx, "absent-"+stamp); err != nil || ok {
		t.Errorf("GetFolder(absent) = (%v, %v)", ok, err)
	}

	// Un frère de même nom, à la casse près : refusé.
	if _, err := s.CreateFolder(ctx, Folder{ID: "fa2-" + stamp, Name: "FACTURES", CreatedAt: now}); !errors.Is(err, ErrFolderExists) {
		t.Errorf("frère de même nom : err = %v, veut ErrFolderExists", err)
	}
	// Le même nom sous un autre parent : accepté.
	b, err := s.CreateFolder(ctx, Folder{ID: "fb-" + stamp, ParentID: a.ID, Name: "Factures", CreatedAt: now})
	if err != nil {
		t.Fatalf("même nom sous un autre parent : %v", err)
	}
	c, err := s.CreateFolder(ctx, Folder{ID: "fc-" + stamp, Name: "Courrier", CreatedAt: now})
	if err != nil {
		t.Fatal(err)
	}

	all, err := s.ListFolders(ctx)
	if err != nil || len(all) != 3 {
		t.Fatalf("ListFolders = %d dossiers (err=%v), veut 3", len(all), err)
	}

	// Renommer.
	if err := s.SetFolderName(ctx, c.ID, "Correspondance"); err != nil {
		t.Fatalf("SetFolderName : %v", err)
	}
	got, _, _ = s.GetFolder(ctx, c.ID)
	if got.Name != "Correspondance" || got.Version <= 1 {
		t.Errorf("après renommage : %+v", got)
	}
	if err := s.SetFolderName(ctx, c.ID, "factures"); !errors.Is(err, ErrFolderExists) {
		t.Errorf("renommage en collision : err = %v", err)
	}
	if err := s.SetFolderName(ctx, "absent-"+stamp, "X"); !errors.Is(err, ErrFolderNotFound) {
		t.Errorf("renommage d'un inconnu : err = %v", err)
	}

	// Déplacer.
	if err := s.SetFolderParent(ctx, c.ID, a.ID); err != nil {
		t.Fatalf("SetFolderParent : %v", err)
	}
	got, _, _ = s.GetFolder(ctx, c.ID)
	if got.ParentID != a.ID {
		t.Errorf("parent = %q, veut %q", got.ParentID, a.ID)
	}
	// b (« Factures ») sous a : déplacer a... non, déplacer b à la racine
	// collisionne avec a (« Factures »).
	if err := s.SetFolderParent(ctx, b.ID, ""); !errors.Is(err, ErrFolderExists) {
		t.Errorf("déplacement en collision : err = %v", err)
	}
	if err := s.SetFolderParent(ctx, "absent-"+stamp, ""); !errors.Is(err, ErrFolderNotFound) {
		t.Errorf("déplacement d'un inconnu : err = %v", err)
	}

	// Supprimer.
	if err := s.DeleteFolder(ctx, c.ID); err != nil {
		t.Fatalf("DeleteFolder : %v", err)
	}
	if _, ok, _ := s.GetFolder(ctx, c.ID); ok {
		t.Error("dossier supprimé encore lisible")
	}
	if err := s.DeleteFolder(ctx, c.ID); !errors.Is(err, ErrFolderNotFound) {
		t.Errorf("suppression d'un inconnu : err = %v", err)
	}
	// Le nom libéré se réutilise.
	if _, err := s.CreateFolder(ctx, Folder{ID: "fc2-" + stamp, ParentID: a.ID, Name: "Correspondance", CreatedAt: now}); err != nil {
		t.Errorf("nom libéré : %v", err)
	}
}

// folderIsolationContract : un dossier d'un environnement est invisible et
// intouchable depuis un autre.
func folderIsolationContract(t *testing.T, root FolderStore, stamp string) {
	t.Helper()
	ctx := context.Background()
	a := root.For(envScope(tenancy.EnvID("FA-" + stamp)))
	b := root.For(envScope(tenancy.EnvID("FB-" + stamp)))
	id := "fold-" + stamp
	if _, err := a.CreateFolder(ctx, Folder{ID: id, Name: "Secret", CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := b.GetFolder(ctx, id); err != nil || ok {
		t.Errorf("B.GetFolder = (%v, %v), veut introuvable", ok, err)
	}
	if all, err := b.ListFolders(ctx); err != nil || len(all) != 0 {
		t.Errorf("B.ListFolders = %d (err=%v)", len(all), err)
	}
	for name, call := range map[string]func() error{
		"SetFolderName":   func() error { return b.SetFolderName(ctx, id, "Pirate") },
		"SetFolderParent": func() error { return b.SetFolderParent(ctx, id, "x") },
		"DeleteFolder":    func() error { return b.DeleteFolder(ctx, id) },
	} {
		if err := call(); err == nil {
			t.Errorf("B.%s a réussi sur un dossier de A", name)
		}
	}
	got, ok, _ := a.GetFolder(ctx, id)
	if !ok || got.Name != "Secret" || got.ParentID != "" {
		t.Errorf("A voit %+v (ok=%v) : B l'a modifié", got, ok)
	}
	// Même identifiant et même nom dans B : aucune collision.
	if _, err := b.CreateFolder(ctx, Folder{ID: id, Name: "Secret", CreatedAt: time.Now()}); err != nil {
		t.Errorf("B.CreateFolder du même identifiant : %v", err)
	}
}

func TestFakeFolderStore_Contract(t *testing.T) {
	folderStoreContract(t, NewFakeFolderStore(), "fake")
}

func TestFakeFolderStore_IsolationContract(t *testing.T) {
	folderIsolationContract(t, NewFakeFolderStore(), "fake")
}

func TestFolderStore_RefusesEveryMethodWithoutScope(t *testing.T) {
	assertEveryMethodRefusesWithoutScope(t, NewFakeFolderStore().For(tenancy.Scope{}))
}
