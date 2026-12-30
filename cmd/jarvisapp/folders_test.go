package main

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/changes"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
	"github.com/JulianAndrieux/Jarvis/internal/webapp"
)

// folderDoc crée un document terminé dans le dossier folderID.
func folderDoc(t *testing.T, store *webapp.FakeStore, id, filename, folderID string, at time.Time) {
	t.Helper()
	if _, err := store.Create(context.Background(), webapp.Job{ID: id, Filename: filename, Status: webapp.StatusDone, CreatedAt: at, FolderID: folderID}); err != nil {
		t.Fatal(err)
	}
}

func ensure(t *testing.T, s *Server, path string) string {
	t.Helper()
	id, err := s.Jobs.EnsureFolderPath(context.Background(), path)
	if err != nil {
		t.Fatalf("EnsureFolderPath(%s) : %v", path, err)
	}
	return id
}

func TestDocuments_RootShowsTreeAndRootDocsOnly(t *testing.T) {
	s, store := newTestServer(t, &blockingRunner{})
	a := ensure(t, s, "/Archives")
	folderDoc(t, store, "racine", "a-la-racine.pdf", "", time.Now())
	folderDoc(t, store, "dansA", "dans-archives.pdf", a, time.Now())

	rec := do(s, http.MethodGet, "/documents", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{"folder-tree", "Archives", "a-la-racine.pdf", "Racine", `href="/documents?folder=` + a + `"`} {
		if !strings.Contains(body, want) {
			t.Errorf("la page ne contient pas %q", want)
		}
	}
	if strings.Contains(body, "dans-archives.pdf") {
		t.Error("un document de /Archives ne doit pas apparaître à la racine")
	}
}

func TestDocuments_FolderView(t *testing.T) {
	s, store := newTestServer(t, &blockingRunner{})
	b := ensure(t, s, "/Archives/Banque")
	tree, _ := s.Jobs.FolderTree(context.Background())
	a, _ := tree.Resolve("/Archives")
	folderDoc(t, store, "racine", "a-la-racine.pdf", "", time.Now())
	folderDoc(t, store, "dansA", "dans-archives.pdf", a, time.Now())
	folderDoc(t, store, "dansB", "dans-banque.pdf", b, time.Now())

	rec := do(s, http.MethodGet, "/documents?folder="+a, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "dans-archives.pdf") || strings.Contains(body, "a-la-racine.pdf") || strings.Contains(body, "dans-banque.pdf") {
		t.Errorf("la grille de /Archives doit ne contenir que son document")
	}
	if !strings.Contains(body, `class="breadcrumb"`) || !strings.Contains(body, "Banque") {
		t.Error("fil d'Ariane ou sous-dossier absent")
	}
	if rec := do(s, http.MethodGet, "/documents?folder=inconnu", nil); rec.Code != http.StatusNotFound {
		t.Errorf("dossier inconnu : %d, veut 404", rec.Code)
	}
}

func TestDocuments_SearchScope(t *testing.T) {
	s, store := newTestServer(t, &blockingRunner{})
	b := ensure(t, s, "/Archives/Banque")
	tree, _ := s.Jobs.FolderTree(context.Background())
	a, _ := tree.Resolve("/Archives")
	folderDoc(t, store, "r", "releve-racine.pdf", "", time.Now())
	folderDoc(t, store, "b", "releve-banque.pdf", b, time.Now())

	body := do(s, http.MethodGet, "/documents?folder="+a+"&q=releve", nil).Body.String()
	if !strings.Contains(body, "releve-banque.pdf") || strings.Contains(body, "releve-racine.pdf") {
		t.Error("une recherche dans un dossier porte sur son sous-arbre seulement")
	}
	body = do(s, http.MethodGet, "/documents?folder="+a+"&q=releve&scope=all", nil).Body.String()
	if !strings.Contains(body, "releve-banque.pdf") || !strings.Contains(body, "releve-racine.pdf") {
		t.Error("scope=all : la recherche porte sur tout")
	}
	if !strings.Contains(body, "/Archives/Banque") {
		t.Error("en recherche, la carte montre le dossier du document")
	}
}

func TestFolders_CreateRenameMoveDelete(t *testing.T) {
	s, store := newTestServer(t, &blockingRunner{})

	rec := do(s, http.MethodPost, "/folders", url.Values{"parent": {""}, "name": {"Factures"}})
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("HX-Redirect"), "/documents?folder=") {
		t.Fatalf("création : %d, HX-Redirect=%q, %s", rec.Code, rec.Header().Get("HX-Redirect"), rec.Body.String())
	}
	tree, _ := s.Jobs.FolderTree(context.Background())
	f, ok := tree.Resolve("/Factures")
	if !ok {
		t.Fatal("dossier non créé")
	}
	rec = do(s, http.MethodPost, "/folders", url.Values{"parent": {""}, "name": {"factures"}})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "existe déjà") || rec.Header().Get("HX-Redirect") != "" {
		t.Errorf("doublon : %d %q", rec.Code, rec.Body.String())
	}

	rec = do(s, http.MethodPost, "/folders/"+f+"/rename", url.Values{"name": {"Factures 2025"}})
	if rec.Code != http.StatusOK || rec.Header().Get("HX-Redirect") == "" {
		t.Errorf("renommage : %d %s", rec.Code, rec.Body.String())
	}
	tree, _ = s.Jobs.FolderTree(context.Background())
	if tree.Path(f) != "/Factures 2025" {
		t.Errorf("chemin = %q", tree.Path(f))
	}

	sub := ensure(t, s, "/Factures 2025/Sous")
	rec = do(s, http.MethodPost, "/folders/"+f+"/move", url.Values{"parent": {sub}})
	if !strings.Contains(rec.Body.String(), "lui-même") {
		t.Errorf("déplacement sous un descendant : %q", rec.Body.String())
	}

	folderDoc(t, store, "d", "d.pdf", sub, time.Now())
	rec = do(s, http.MethodDelete, "/folders/"+sub, nil)
	if !strings.Contains(rec.Body.String(), "n&#39;est pas vide") && !strings.Contains(rec.Body.String(), "n'est pas vide") {
		t.Errorf("suppression d'un dossier non vide : %q", rec.Body.String())
	}
	if err := store.Delete(context.Background(), "d"); err != nil {
		t.Fatal(err)
	}
	rec = do(s, http.MethodDelete, "/folders/"+sub, nil)
	if rec.Header().Get("HX-Redirect") != "/documents?folder="+f {
		t.Errorf("suppression d'un dossier vide : HX-Redirect=%q (%s)", rec.Header().Get("HX-Redirect"), rec.Body.String())
	}
	if rec := do(s, http.MethodDelete, "/folders/inconnu", nil); rec.Code != http.StatusNotFound {
		t.Errorf("inconnu : %d", rec.Code)
	}
}

func TestDocuments_MoveSelection(t *testing.T) {
	s, store := newTestServer(t, &blockingRunner{})
	a := ensure(t, s, "/A")
	folderDoc(t, store, "d1", "un.pdf", "", time.Now())
	folderDoc(t, store, "d2", "deux.pdf", "", time.Now())
	rec := do(s, http.MethodPost, "/documents/move", url.Values{"ids": {"d1", "d2"}, "folder": {a}})
	if rec.Header().Get("HX-Redirect") != "/documents?folder="+a {
		t.Fatalf("déplacement : %d %q %s", rec.Code, rec.Header().Get("HX-Redirect"), rec.Body.String())
	}
	for _, id := range []string{"d1", "d2"} {
		if j, _, _ := store.Get(context.Background(), id); j.FolderID != a {
			t.Errorf("%s : dossier %q", id, j.FolderID)
		}
	}
	if rec := do(s, http.MethodPost, "/documents/move", url.Values{"folder": {a}}); rec.Code != http.StatusBadRequest {
		t.Errorf("aucune sélection : %d", rec.Code)
	}
}

func TestDocumentDetail_ShowsFolderAndMoves(t *testing.T) {
	s, store := newTestServer(t, &blockingRunner{})
	b := ensure(t, s, "/A/B")
	folderDoc(t, store, "d1", "un.pdf", b, time.Now())
	body := do(s, http.MethodGet, "/documents/d1", nil).Body.String()
	if !strings.Contains(body, "/A/B") || !strings.Contains(body, `href="/documents?folder=`+b+`"`) {
		t.Error("la fiche doit montrer le dossier du document, avec un lien")
	}
	rec := do(s, http.MethodPost, "/documents/d1/folder", url.Values{"folder": {""}})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "folder-form") {
		t.Fatalf("déplacement : %d %s", rec.Code, rec.Body.String())
	}
	if j, _, _ := store.Get(context.Background(), "d1"); j.FolderID != "" {
		t.Errorf("dossier = %q, veut la racine", j.FolderID)
	}
}

// Déplacer un document passe par le changeset et apparaît dans l'onglet
// Activité, en chemins lisibles.
func TestDocuments_FolderMoveGoesThroughChangesetAndActivity(t *testing.T) {
	s, _, _ := newChangesetServer(t)
	journal := changes.NewFakeJournal()
	s.Journal = journal
	s.Jobs.Changes = &changes.Recorder{Journal: journal}
	ctx := tenancy.WithScope(context.Background(), tenancy.LocalScope())
	a, err := s.Jobs.EnsureFolderPath(ctx, "/A")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Jobs.Submit(ctx, "facture.pdf", []byte("%PDF-1.4")); err != nil {
		t.Fatal(err)
	}
	docs, _ := s.Jobs.List(ctx, webapp.ListQuery{})
	id := docs[0].ID

	if rec := do(s, http.MethodPost, "/documents/"+id+"/folder", url.Values{"folder": {a}}); rec.Code != http.StatusOK {
		t.Fatalf("déplacement : %d %s", rec.Code, rec.Body.String())
	}
	// La base n'a pas bougé ; mon changeset l'a.
	bg := tenancy.WithScope(context.Background(), tenancy.System(tenancy.Local))
	if j, _, _ := s.Jobs.Get(bg, id); j.FolderID != "" {
		t.Errorf("base = %q avant le commit", j.FolderID)
	}
	changesBody := do(s, http.MethodGet, "/changes", nil).Body.String()
	if !strings.Contains(changesBody, "dossier") || !strings.Contains(changesBody, "/A") {
		t.Errorf("la page des changements doit montrer le déplacement en chemins lisibles")
	}
	if strings.Contains(changesBody, a) {
		t.Errorf("la page des changements montre l'identifiant brut %q", a)
	}
	activity := do(s, http.MethodGet, "/admin/activity", nil).Body.String()
	if !strings.Contains(activity, "dossier") || !strings.Contains(activity, "/A") {
		t.Errorf("l'onglet Activité doit montrer « dossier : / → /A »")
	}
}

func TestActivity_FolderLink(t *testing.T) {
	op := changes.Op{Kind: changes.KindFolder, Target: "f1", Action: changes.Set, Field: "name"}
	if got := entityHref(op); got != "/documents?folder=f1" {
		t.Errorf("entityHref = %q", got)
	}
}
