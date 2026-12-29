package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/notes"
	"github.com/JulianAndrieux/Jarvis/internal/webapp"
)

// Mercredi 23 septembre 2026, 15 h.
var notesNow = time.Date(2026, 9, 23, 15, 0, 0, 0, time.Local)

func newNotesServer(t *testing.T) (*Server, *notes.FakeStore) {
	t.Helper()
	s, jobs := newTestServer(t, &blockingRunner{})
	jobs.Create(context.Background(), webapp.Job{ID: "doc-devis", Filename: "Devis toiture.pdf", Status: webapp.StatusDone, CreatedAt: notesNow})
	store := notes.NewFakeStore()
	s.Notes = &notes.Service{Store: store, Now: func() time.Time { return notesNow }}
	return s, store
}

func do(s *Server, method, target string, form url.Values) *httptest.ResponseRecorder {
	return serve(s, method, target, form)
}

// createNote crée une note comme le bouton de la page : la réponse ouvre
// directement son éditeur, sur la page des notes.
func createNote(t *testing.T, s *Server, form url.Values) string {
	t.Helper()
	rec := do(s, http.MethodPost, "/notes", form)
	loc := rec.Header().Get("Location")
	rest, ok := strings.CutPrefix(loc, "/notes?edit=")
	id, anchor, _ := strings.Cut(rest, "#")
	if rec.Code != http.StatusSeeOther || !ok || id == "" || anchor != "note-"+id {
		t.Fatalf("create note: %d %q", rec.Code, loc)
	}
	return id
}

// saveNote poste le formulaire d'une note comme le fait la page : avec la
// version affichée (sans elle, l'enregistrement est refusé).
func saveNote(t *testing.T, s *Server, store *notes.FakeStore, id, title, text string) *httptest.ResponseRecorder {
	t.Helper()
	n, ok, err := store.GetNote(context.Background(), id)
	if err != nil || !ok {
		t.Fatalf("note %s introuvable : %v", id, err)
	}
	return do(s, http.MethodPost, "/notes/"+id, url.Values{
		"version": {strconv.Itoa(n.Version)}, "title": {title}, "text": {text},
	})
}

// section : le morceau de page entre deux marqueurs (from inclus).
func section(page, from, to string) string {
	i := strings.Index(page, from)
	if i < 0 {
		return ""
	}
	rest := page[i:]
	if j := strings.Index(rest, to); j > 0 {
		return rest[:j]
	}
	return rest
}

// Une seule page : toutes les notes actives, en entier, modifiables sur
// place ; le texte d'une note est échappé.
func TestNotes_OnePageWithAllNotes(t *testing.T) {
	s, store := newNotesServer(t)
	a := createNote(t, s, url.Values{})
	if page := do(s, http.MethodGet, "/notes?edit="+a, nil).Body.String(); !strings.Contains(page, `<textarea name="text"`) || !strings.Contains(page, `id="note-`+a+`"`) {
		t.Fatal("la note créée ne s'ouvre pas dans l'éditeur")
	}
	rec := saveNote(t, s, store, a, "Courses", "## Liste\n- **pain**\n- <script>x</script>")
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/notes#note-"+a {
		t.Fatalf("save: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	b := createNote(t, s, url.Values{})
	saveNote(t, s, store, b, "Idées", "Voyage au Japon")

	page := do(s, http.MethodGet, "/notes", nil).Body.String()
	for _, want := range []string{"Courses", "<strong>pain</strong>", "&lt;script&gt;", "Idées", "Voyage au Japon", `id="a-faire"`, `href="/notes" class="active"`} {
		if !strings.Contains(page, want) {
			t.Errorf("page des notes sans %q", want)
		}
	}
	if strings.Contains(page, "<script>x") {
		t.Error("texte d'une note non échappé")
	}
	// Hors édition, pas d'éditeur ouvert.
	if strings.Contains(page, "<textarea") {
		t.Error("un éditeur est ouvert sans qu'on l'ait demandé")
	}
	// Recherche.
	found := do(s, http.MethodGet, "/notes?q=japon", nil).Body.String()
	if !strings.Contains(found, "Voyage au Japon") || strings.Contains(found, "<strong>pain</strong>") {
		t.Error("la recherche ne filtre pas les notes")
	}
	// Suppression.
	if rec := do(s, http.MethodPost, "/notes/"+a+"/delete", url.Values{}); rec.Code != http.StatusSeeOther {
		t.Fatalf("delete: %d", rec.Code)
	}
	if page := do(s, http.MethodGet, "/notes", nil).Body.String(); strings.Contains(page, "<strong>pain</strong>") {
		t.Error("note supprimée encore affichée")
	}
}

// Archiver retire la note de la page ; les archives la gardent, et elle
// se désarchive.
func TestNotes_ArchiveAndUnarchive(t *testing.T) {
	s, store := newNotesServer(t)
	id := createNote(t, s, url.Values{})
	saveNote(t, s, store, id, "Vieille idée", "chevrotine")
	rec := do(s, http.MethodPost, "/notes/"+id+"/archive", url.Values{})
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/notes" {
		t.Fatalf("archive: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	page := do(s, http.MethodGet, "/notes", nil).Body.String()
	if strings.Contains(page, "chevrotine") {
		t.Error("une note archivée reste sur la page")
	}
	if !strings.Contains(page, "Archives (1)") || !strings.Contains(page, `href="/notes?archived=1"`) {
		t.Error("lien vers les archives absent")
	}
	archives := do(s, http.MethodGet, "/notes?archived=1", nil).Body.String()
	for _, want := range []string{"chevrotine", `action="/notes/` + id + `/unarchive"`, `action="/notes/` + id + `/delete"`} {
		if !strings.Contains(archives, want) {
			t.Errorf("archives sans %q", want)
		}
	}
	if got := do(s, http.MethodGet, "/notes/"+id, nil).Header().Get("Location"); got != "/notes?archived=1#note-"+id {
		t.Errorf("adresse d'une note archivée → %q", got)
	}
	if rec := do(s, http.MethodPost, "/notes/"+id+"/unarchive", url.Values{}); rec.Code != http.StatusSeeOther {
		t.Fatalf("unarchive: %d", rec.Code)
	}
	if !strings.Contains(do(s, http.MethodGet, "/notes", nil).Body.String(), "chevrotine") {
		t.Error("une note désarchivée n'est pas revenue")
	}
	if rec := do(s, http.MethodPost, "/notes/absente/archive", url.Values{}); rec.Code != http.StatusNotFound {
		t.Errorf("archive d'une note inconnue = %d, veut 404", rec.Code)
	}
}

// « ^ » en début de ligne crée une tâche, qu'on retrouve dans « À faire »
// en tête de la page ; dans la note, la ligne devient une case.
func TestNotes_CaretCreatesATodo(t *testing.T) {
	s, store := newNotesServer(t)
	id := createNote(t, s, url.Values{})
	saveNote(t, s, store, id, "Maison", "Intro\n^ Payer EDF demain !\nx^2")
	tasks, _ := store.ListTasks(context.Background(), notes.TaskQuery{NoteID: id})
	if len(tasks) != 1 || tasks[0].Title != "Payer EDF" || tasks[0].Due != "2026-09-24" || tasks[0].Priority != notes.High {
		t.Fatalf("tâches = %+v", tasks)
	}
	page := do(s, http.MethodGet, "/notes", nil).Body.String()
	todo := section(page, `id="a-faire"`, `class="note-list"`)
	for _, want := range []string{"Payer EDF", "demain", `href="/notes#note-` + id + `"`, `action="/tasks/` + tasks[0].ID + `/toggle"`, `action="/tasks/` + tasks[0].ID + `/delete"`} {
		if !strings.Contains(todo, want) {
			t.Errorf("« À faire » sans %q", want)
		}
	}
	if !strings.Contains(page, "☐ Payer EDF demain !") {
		t.Error("la ligne ^ n'est pas rendue comme une case")
	}
	// Cochée : repliée dans les terminées, et cochée dans la note.
	if rec := do(s, http.MethodPost, "/tasks/"+tasks[0].ID+"/toggle", url.Values{}); rec.Header().Get("Location") != "/notes#a-faire" {
		t.Errorf("toggle → %q", rec.Header().Get("Location"))
	}
	page = do(s, http.MethodGet, "/notes", nil).Body.String()
	if !strings.Contains(section(page, `id="a-faire"`, `class="note-list"`), "<details") || !strings.Contains(page, "✅ <del>Payer EDF demain !</del>") {
		t.Error("une tâche faite n'est ni repliée ni cochée dans la note")
	}
	// Supprimée depuis « À faire ».
	if rec := do(s, http.MethodPost, "/tasks/"+tasks[0].ID+"/delete", url.Values{}); rec.Header().Get("Location") != "/notes#a-faire" {
		t.Errorf("delete → %q", rec.Header().Get("Location"))
	}
	if tasks, _ := store.ListTasks(context.Background(), notes.TaskQuery{}); len(tasks) != 0 {
		t.Errorf("tâche non supprimée : %+v", tasks)
	}
}

// Les tâches nées d'un email ou ajoutées ailleurs sont aussi dans
// « À faire », avec leur lien.
func TestNotes_TodoListsEveryTask(t *testing.T) {
	s, store := newNotesServer(t)
	// La saisie rapide ne crée pas de tâche en retard (une date passée
	// part l'an prochain) : celle-ci est posée directement.
	store.CreateTask(context.Background(), notes.Task{ID: "edf", Title: "Payer EDF", Due: "2026-09-20", CreatedAt: notesNow})
	for _, text := range []string{"Courses aujourd'hui", "Réunion lundi", "Lire le rapport"} {
		do(s, http.MethodPost, "/tasks", url.Values{"text": {text}})
	}
	do(s, http.MethodPost, "/tasks", url.Values{"text": {"Appeler le couvreur"}, "doc": {"doc-devis"}})
	todo := section(do(s, http.MethodGet, "/notes", nil).Body.String(), `id="a-faire"`, `class="note-list"`)
	order := []string{"En retard", "Payer EDF", "Aujourd&#39;hui", "Courses", "À venir", "Réunion", "Sans échéance", "Lire le rapport"}
	last := -1
	for _, want := range order {
		i := strings.Index(todo, want)
		if i <= last {
			t.Fatalf("« À faire » : %q absent ou mal placé", want)
		}
		last = i
	}
	if !strings.Contains(todo, `href="/documents/doc-devis"`) {
		t.Error("lien vers le document absent")
	}
}

// Un enregistrement sur une version périmée : 409, saisie réaffichée,
// rien d'écrit.
func TestHandleNoteSave_Conflit(t *testing.T) {
	s, store := newNotesServer(t)
	ctx := context.Background()
	n, err := s.Notes.NewNote(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	n, _, _ = store.GetNote(ctx, n.ID)
	// Quelqu'un d'autre enregistre d'abord.
	if _, err := s.Notes.SaveNoteText(ctx, n.ID, n.Version, "Titre de Marie", "corps <b>de Marie</b>"); err != nil {
		t.Fatal(err)
	}
	rec := do(s, http.MethodPost, "/notes/"+n.ID, url.Values{
		"version": {strconv.Itoa(n.Version)}, "title": {"Mon titre"}, "text": {"mon texte ^ à moi"},
	})
	if rec.Code != http.StatusConflict {
		t.Fatalf("code = %d, veut 409", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{"Mon titre", "mon texte ^ à moi", "Titre de Marie", "&lt;b&gt;de Marie", "modifié cette note"} {
		if !strings.Contains(body, want) {
			t.Errorf("la page de conflit doit contenir %q", want)
		}
	}
	if strings.Contains(body, "<b>de Marie</b>") {
		t.Error("le texte de l'autre version doit être échappé")
	}
	if got, _, _ := store.GetNote(ctx, n.ID); got.Title != "Titre de Marie" {
		t.Errorf("titre enregistré = %q : un conflit ne doit rien écrire", got.Title)
	}
}

// Sans champ « text » (ancien formulaire), le texte n'est pas effacé.
func TestHandleNoteSave_WithoutTextKeepsText(t *testing.T) {
	s, store := newNotesServer(t)
	id := createNote(t, s, url.Values{})
	saveNote(t, s, store, id, "Courses", "à garder")
	n, _, _ := store.GetNote(context.Background(), id)
	do(s, http.MethodPost, "/notes/"+id, url.Values{"version": {strconv.Itoa(n.Version)}, "title": {"Courses du samedi"}})
	if got, _, _ := store.GetNote(context.Background(), id); got.Title != "Courses du samedi" || notes.ActiveText(got) != "à garder" {
		t.Errorf("note = %q / %q", got.Title, notes.ActiveText(got))
	}
}

// Les anciennes adresses mènent à la page des notes ; les pages des
// boîtes et des tâches n'existent plus.
func TestNotes_OldAddresses(t *testing.T) {
	s, store := newNotesServer(t)
	id := createNote(t, s, url.Values{})
	saveNote(t, s, store, id, "x", "y")
	if got := do(s, http.MethodGet, "/notes/"+id, nil); got.Code != http.StatusSeeOther || got.Header().Get("Location") != "/notes#note-"+id {
		t.Errorf("/notes/{id} = %d %q", got.Code, got.Header().Get("Location"))
	}
	if got := do(s, http.MethodGet, "/notes/absente", nil); got.Code != http.StatusNotFound {
		t.Errorf("/notes/absente = %d", got.Code)
	}
	for _, path := range []string{"/tasks", "/tasks/t1"} {
		if got := do(s, http.MethodGet, path, nil); got.Code != http.StatusMovedPermanently || got.Header().Get("Location") != "/notes#a-faire" {
			t.Errorf("%s = %d %q", path, got.Code, got.Header().Get("Location"))
		}
	}
	for _, path := range []string{"/notes/" + id + "/blocks", "/notes/blocks/preview", "/notes/" + id + "/docs"} {
		if got := do(s, http.MethodPost, path, url.Values{}); got.Code != http.StatusNotFound && got.Code != http.StatusMethodNotAllowed {
			t.Errorf("POST %s = %d, veut 404/405", path, got.Code)
		}
	}
}

// Le retour après une action reste dans l'application.
func TestTasks_BackRedirectStaysLocal(t *testing.T) {
	s, _ := newNotesServer(t)
	for _, back := range []string{"//evil.example", "https://evil.example", `/\evil.example`} {
		rec := do(s, http.MethodPost, "/tasks", url.Values{"text": {"x"}, "back": {back}})
		if loc := rec.Header().Get("Location"); loc != "/notes#a-faire" {
			t.Errorf("back %q → %q, want /notes#a-faire", back, loc)
		}
	}
}

// La fiche d'un document garde ses notes et tâches liées.
func TestNotes_DocumentLinks(t *testing.T) {
	s, store := newNotesServer(t)
	id := createNote(t, s, url.Values{"doc": {"doc-devis"}})
	saveNote(t, s, store, id, "Questions sur le devis", "x")
	do(s, http.MethodPost, "/tasks", url.Values{"text": {"Appeler le couvreur"}, "doc": {"doc-devis"}, "back": {"/documents/doc-devis"}})
	links := do(s, http.MethodGet, "/documents/doc-devis/links", nil).Body.String()
	for _, want := range []string{"Questions sur le devis", "Appeler le couvreur", `name="doc" value="doc-devis"`, `href="/notes#note-` + id + `"`} {
		if !strings.Contains(links, want) {
			t.Errorf("document links lack %q", want)
		}
	}
	if strings.Contains(links, `href="/documents/doc-devis"`) {
		t.Error("task on its own document page links back to the document")
	}
	// Sur la page des notes, la note dit à quel document elle est liée.
	if page := do(s, http.MethodGet, "/notes", nil).Body.String(); !strings.Contains(page, "Devis toiture.pdf") {
		t.Error("la note ne montre pas son document lié")
	}
}

// setBody : le texte d'une note s'écrit dans sa première boîte (le texte
// vit dans les boîtes, Body en est dérivé).
func setBody(t *testing.T, svc *notes.Service, ctx context.Context, noteID, text string) {
	t.Helper()
	n, ok, err := svc.DB(ctx).GetNote(ctx, noteID)
	if err != nil || !ok {
		t.Fatalf("note %s introuvable : %v", noteID, err)
	}
	blocks := notes.BlocksOf(n)
	if _, err := svc.SaveBlock(ctx, noteID, blocks[0].ID, text, ""); err != nil {
		t.Fatalf("SaveBlock: %v", err)
	}
}
