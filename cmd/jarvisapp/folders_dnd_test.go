package main

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/changes"
	"github.com/JulianAndrieux/Jarvis/internal/features"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
	"github.com/JulianAndrieux/Jarvis/internal/webapp"
)

// Glisser-déposer dans Documents (ticket « Drag and drop folder »), derrière
// l'option features.FolderDragDrop.

func turnDragDropOn(t *testing.T, s *Server) {
	t.Helper()
	s.Features = openFeatures("")
	if err := s.Features.Set(features.FolderDragDrop, true); err != nil {
		t.Fatal(err)
	}
}

// dndFixture : /A/B et un document d1 dans /A.
func dndFixture(t *testing.T) (*Server, *webapp.FakeStore, string, string) {
	t.Helper()
	s, store := newTestServer(t, &blockingRunner{})
	b := ensure(t, s, "/A/B")
	tree, _ := s.Jobs.FolderTree(context.Background())
	a, _ := tree.Resolve("/A")
	folderDoc(t, store, "d1", "un.pdf", a, time.Now())
	return s, store, a, b
}

// dndMarkers : les attributs HTML du glisser-déposer (le CSS de la mise en
// page cite les mêmes noms entre crochets, inertes sans ces attributs).
var dndMarkers = []string{"data-folder-dnd=", ` draggable="true"`, "data-drag-folder=", "data-drop-folder=", "data-drag-doc=", `name="then"`, "data-move-then"}

func TestDragDrop_Off_PageUnchanged(t *testing.T) {
	s, _, a, _ := dndFixture(t)
	for _, svc := range []*features.Service{nil, openFeatures("")} {
		s.Features = svc
		body := do(s, http.MethodGet, "/documents?folder="+a, nil).Body.String()
		for _, m := range dndMarkers {
			if strings.Contains(body, m) {
				t.Errorf("option éteinte : la page contient %q", m)
			}
		}
		for _, want := range []string{"folder-tree", `class="subfolder"`, "move-form"} {
			if !strings.Contains(body, want) {
				t.Errorf("option éteinte : la page ne contient plus %q", want)
			}
		}
	}
}

func TestDragDrop_Off_ThenStayIgnored(t *testing.T) {
	s, _, a, b := dndFixture(t)
	rec := do(s, http.MethodPost, "/folders/"+b+"/move", url.Values{"parent": {""}, "then": {"stay"}})
	if got := rec.Header().Get("HX-Redirect"); got != "/documents?folder="+b {
		t.Errorf("HX-Redirect = %q, veut /documents?folder=%s", got, b)
	}
	if got := rec.Header().Get("HX-Refresh"); got != "" {
		t.Errorf("option éteinte : HX-Refresh = %q", got)
	}
	rec = do(s, http.MethodPost, "/documents/move", url.Values{"ids": {"d1"}, "folder": {a}, "then": {"stay"}})
	if got := rec.Header().Get("HX-Redirect"); got != "/documents?folder="+a {
		t.Errorf("documents : HX-Redirect = %q", got)
	}
	if got := rec.Header().Get("HX-Refresh"); got != "" {
		t.Errorf("documents, option éteinte : HX-Refresh = %q", got)
	}
}

func TestDragDrop_On_PageMarksFoldersAndDocs(t *testing.T) {
	s, _, a, b := dndFixture(t)
	turnDragDropOn(t, s)
	body := do(s, http.MethodGet, "/documents?folder="+a, nil).Body.String()
	for _, want := range []string{
		`data-folder-dnd="1"`,
		`data-drop-folder=""`,
		`data-drag-folder="` + b + `"`,
		`data-folder-parent="` + a + `"`,
		`data-drop-folder="` + a + `"`,
		`data-drag-doc="d1"`,
		`data-doc-folder="` + a + `"`,
		`name="then"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("option allumée : la page ne contient pas %q", want)
		}
	}
	if !strings.Contains(body, `data-drag-folder="`+a+`"`) || !strings.Contains(body, `data-folder-parent=""`) {
		t.Errorf("le dossier racine A doit porter data-folder-parent=\"\"")
	}

	s.Jobs.Folders = nil
	body = do(s, http.MethodGet, "/documents", nil).Body.String()
	if strings.Contains(body, "data-folder-dnd=") {
		t.Error("dossiers non configurés : pas de glisser-déposer")
	}
}

func TestDragDrop_On_FolderMoveStays(t *testing.T) {
	s, _, a, b := dndFixture(t)
	turnDragDropOn(t, s)
	rec := do(s, http.MethodPost, "/folders/"+b+"/move", url.Values{"parent": {""}, "then": {"stay"}})
	if rec.Code != http.StatusOK || rec.Header().Get("HX-Refresh") != "true" || rec.Header().Get("HX-Redirect") != "" {
		t.Fatalf("déposé : %d HX-Refresh=%q HX-Redirect=%q %s", rec.Code, rec.Header().Get("HX-Refresh"), rec.Header().Get("HX-Redirect"), rec.Body.String())
	}
	tree, _ := s.Jobs.FolderTree(context.Background())
	if tree.Path(b) != "/B" {
		t.Errorf("chemin = %q, veut /B", tree.Path(b))
	}
	// Le menu « ↪ Déplacer » (sans then) ouvre toujours le dossier.
	rec = do(s, http.MethodPost, "/folders/"+b+"/move", url.Values{"parent": {a}})
	if rec.Header().Get("HX-Redirect") != "/documents?folder="+b || rec.Header().Get("HX-Refresh") != "" {
		t.Errorf("menu : HX-Redirect=%q HX-Refresh=%q", rec.Header().Get("HX-Redirect"), rec.Header().Get("HX-Refresh"))
	}
}

func TestDragDrop_On_DocumentsMoveStays(t *testing.T) {
	s, store := newTestServer(t, &blockingRunner{})
	turnDragDropOn(t, s)
	a := ensure(t, s, "/A")
	folderDoc(t, store, "d1", "un.pdf", "", time.Now())
	folderDoc(t, store, "d2", "deux.pdf", "", time.Now())
	rec := do(s, http.MethodPost, "/documents/move", url.Values{"ids": {"d1", "d2"}, "folder": {a}, "then": {"stay"}})
	if rec.Header().Get("HX-Refresh") != "true" || rec.Header().Get("HX-Redirect") != "" {
		t.Fatalf("déposé : %d HX-Refresh=%q HX-Redirect=%q %s", rec.Code, rec.Header().Get("HX-Refresh"), rec.Header().Get("HX-Redirect"), rec.Body.String())
	}
	for _, id := range []string{"d1", "d2"} {
		if j, _, _ := store.Get(context.Background(), id); j.FolderID != a {
			t.Errorf("%s : dossier %q, veut %q", id, j.FolderID, a)
		}
	}
}

func TestDragDrop_On_RefusalShownInPlace(t *testing.T) {
	s, _, a, b := dndFixture(t)
	turnDragDropOn(t, s)
	rec := do(s, http.MethodPost, "/folders/"+a+"/move", url.Values{"parent": {b}, "then": {"stay"}})
	if !strings.Contains(rec.Body.String(), "lui-même") || rec.Header().Get("HX-Refresh") != "" || rec.Header().Get("HX-Redirect") != "" {
		t.Errorf("sous un descendant : %q HX-Refresh=%q HX-Redirect=%q", rec.Body.String(), rec.Header().Get("HX-Refresh"), rec.Header().Get("HX-Redirect"))
	}
	cb := ensure(t, s, "/C/B")
	rec = do(s, http.MethodPost, "/folders/"+cb+"/move", url.Values{"parent": {a}, "then": {"stay"}})
	if !strings.Contains(rec.Body.String(), "existe déjà") || rec.Header().Get("HX-Refresh") != "" {
		t.Errorf("nom déjà pris : %q HX-Refresh=%q", rec.Body.String(), rec.Header().Get("HX-Refresh"))
	}
}

func TestDragDrop_MoveIsJournaled(t *testing.T) {
	s, _, _, b := dndFixture(t)
	turnDragDropOn(t, s)
	journal := changes.NewFakeJournal()
	s.Jobs.Changes = &changes.Recorder{Journal: journal}
	if rec := do(s, http.MethodPost, "/folders/"+b+"/move", url.Values{"parent": {""}, "then": {"stay"}}); rec.Header().Get("HX-Refresh") != "true" {
		t.Fatalf("déposé : %d %s", rec.Code, rec.Body.String())
	}
	ops, err := journal.List(context.Background(), changes.Query{Env: tenancy.Local, Kind: changes.KindFolder, Target: b})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, o := range ops {
		if o.Field == "parent" || o.Field == "parent_id" {
			found = true
		}
	}
	if !found {
		t.Errorf("le déplacement par glisser-déposer doit être journalisé : %+v", ops)
	}
}

func TestDragDrop_AppJSWiring(t *testing.T) {
	b, err := staticFS.ReadFile("static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(b)
	for _, want := range []string{"data-folder-dnd", "data-drag-folder", "data-drop-folder", "data-drag-doc", `"dragstart"`, `"drop"`, `then: "stay"`, "data-move-then"} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js ne contient pas %q", want)
		}
	}
}
