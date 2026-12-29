package assistant

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/mail"
	"github.com/JulianAndrieux/Jarvis/internal/notes"
)

// projectFixture : sur folderFixture (doc1 dans /Assurances/Habitation,
// doc2 à la racine), un projet « Maison » qui regroupe le dossier
// /Assurances, l'email m2, la note n1 et la tâche t1 — et, hors du projet,
// la note n2, la tâche t2 et le dossier /Autre. La tâche t3 appartient à
// la note n1 : elle fait partie du projet par sa note.
func projectFixture(t *testing.T) (*fixture, ProjectScope) {
	t.Helper()
	f, _ := folderFixture(t)
	ctx := context.Background()
	tree, err := f.box.Jobs.FolderTree(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ass, _ := tree.Resolve("/Assurances")
	if _, err := f.box.Jobs.EnsureFolderPath(ctx, "/Autre"); err != nil {
		t.Fatal(err)
	}
	db := f.box.Notes.DB(ctx)
	for _, n := range []notes.Note{
		{ID: "n1", Title: "Franchise maison", Body: "La franchise est de 150 EUR.", CreatedAt: testNow, UpdatedAt: testNow},
		{ID: "n2", Title: "Franchise auto", Body: "La franchise auto est de 300 EUR.", CreatedAt: testNow, UpdatedAt: testNow},
	} {
		if err := db.CreateNote(ctx, n); err != nil {
			t.Fatal(err)
		}
	}
	for _, task := range []notes.Task{
		{ID: "t1", Title: "Appeler le couvreur", CreatedAt: testNow},
		{ID: "t2", Title: "Vidange de la voiture", CreatedAt: testNow},
		{ID: "t3", Title: "Relire la franchise", NoteID: "n1", CreatedAt: testNow},
	} {
		if err := db.CreateTask(ctx, task); err != nil {
			t.Fatal(err)
		}
	}
	// Un email « franchise » hors projet, un autre dans le projet.
	if _, err := f.mails.Save(ctx, mail.Mail{ID: "m3", Subject: "Franchise auto", From: mail.Address{Email: "assur@example.org"}, Date: testNow.Add(-3 * time.Hour), Text: "franchise"}, nil); err != nil {
		t.Fatal(err)
	}
	return f, ProjectScope{ID: "p1", Name: "Maison", FolderIDs: []string{ass, "dossier-supprime"},
		MailIDs: []string{"m2", "absent"}, NoteIDs: []string{"n1"}, TaskIDs: []string{"t1", "absent"}}
}

// callIn appelle un outil dans un projet et décode son résultat.
func (f *fixture) callIn(t *testing.T, ps ProjectScope, name, argsJSON string) (map[string]any, error) {
	t.Helper()
	text, err := f.tools[name].Call(WithProject(context.Background(), ps), json.RawMessage(argsJSON))
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if jerr := json.Unmarshal([]byte(text), &out); jerr != nil {
		t.Fatalf("%s : résultat illisible : %s", name, text)
	}
	return out, nil
}

func (f *fixture) mustIn(t *testing.T, ps ProjectScope, name, argsJSON string) map[string]any {
	t.Helper()
	out, err := f.callIn(t, ps, name, argsJSON)
	if err != nil {
		t.Fatalf("%s(%s) : %v", name, argsJSON, err)
	}
	return out
}

func ids(t *testing.T, out map[string]any, key string) []string {
	t.Helper()
	list, _ := out[key].([]any)
	var got []string
	for _, x := range list {
		got = append(got, x.(map[string]any)["id"].(string))
	}
	sort.Strings(got)
	return got
}

func TestProject_SearchDocumentsLimitedToProject(t *testing.T) {
	f, ps := projectFixture(t)
	out := f.mustIn(t, ps, "search_documents", `{"query":"franchise"}`)
	if got := ids(t, out, "documents"); strings.Join(got, ",") != "doc1" {
		t.Errorf("dans le projet = %v, veut doc1", got)
	}
	if out["project"] != "Maison" {
		t.Errorf("le résultat ne dit pas le projet : %v", out["project"])
	}
	if !strings.Contains(f.last().Summary, "Maison") {
		t.Errorf("étape = %+v", f.last())
	}
	if got := ids(t, f.mustIn(t, ps, "search_documents", `{"query":"franchise","everywhere":true}`), "documents"); strings.Join(got, ",") != "doc1,doc2" {
		t.Errorf("everywhere = %v", got)
	}
	if got := ids(t, f.mustIn(t, ps, "search_documents", `{"query":"franchise","folder":"/"}`), "documents"); strings.Join(got, ",") != "doc1" {
		t.Errorf("« / » dans un projet = %v (le projet, pas toute la base)", got)
	}
	if got := ids(t, f.mustIn(t, ps, "search_documents", `{"query":"franchise","folder":"/Assurances/Habitation"}`), "documents"); strings.Join(got, ",") != "doc1" {
		t.Errorf("sous-dossier du projet = %v", got)
	}
	if _, err := f.callIn(t, ps, "search_documents", `{"query":"franchise","folder":"/Autre"}`); err == nil || !strings.Contains(err.Error(), "everywhere") {
		t.Errorf("dossier hors projet : %v", err)
	}
	if got := ids(t, f.mustIn(t, ps, "search_documents", `{"folder":"/Autre","everywhere":true}`), "documents"); len(got) != 0 {
		t.Errorf("/Autre partout = %v", got)
	}
	// Un projet sans dossier : aucun document, et une explication.
	noFolder := ps
	noFolder.FolderIDs = nil
	out = f.mustIn(t, noFolder, "search_documents", `{"query":"franchise"}`)
	if got := ids(t, out, "documents"); len(got) != 0 || out["note"] == nil {
		t.Errorf("projet sans dossier = %v, note %v", got, out["note"])
	}
}

func TestProject_SearchEmailsLimitedToProject(t *testing.T) {
	f, ps := projectFixture(t)
	if got := ids(t, f.mustIn(t, ps, "search_emails", `{}`), "emails"); strings.Join(got, ",") != "m2" {
		t.Errorf("dans le projet = %v", got)
	}
	if got := ids(t, f.mustIn(t, ps, "search_emails", `{"filter":"to_pay"}`), "emails"); len(got) != 0 {
		t.Errorf("filtre appliqué dans le projet = %v", got)
	}
	if got := ids(t, f.mustIn(t, ps, "search_emails", `{"filter":"to_reply"}`), "emails"); strings.Join(got, ",") != "m2" {
		t.Errorf("to_reply dans le projet = %v", got)
	}
	if got := ids(t, f.mustIn(t, ps, "search_emails", `{"query":"franchise"}`), "emails"); len(got) != 0 {
		t.Errorf("recherche dans le projet = %v", got)
	}
	if got := ids(t, f.mustIn(t, ps, "search_emails", `{"everywhere":true}`), "emails"); strings.Join(got, ",") != "m1,m2,m3" {
		t.Errorf("everywhere = %v", got)
	}
	// Du plus récent au plus ancien.
	two := ps
	two.MailIDs = []string{"m3", "m1", "m2"}
	out := f.mustIn(t, two, "search_emails", `{}`)
	var order []string
	for _, x := range out["emails"].([]any) {
		order = append(order, x.(map[string]any)["id"].(string))
	}
	if strings.Join(order, ",") != "m2,m1,m3" {
		t.Errorf("ordre = %v", order)
	}
}

func TestProject_SearchNotesLimitedToProject(t *testing.T) {
	f, ps := projectFixture(t)
	if got := ids(t, f.mustIn(t, ps, "search_notes", `{"query":"franchise"}`), "notes"); strings.Join(got, ",") != "n1" {
		t.Errorf("dans le projet = %v", got)
	}
	if got := ids(t, f.mustIn(t, ps, "search_notes", `{"query":"franchise","everywhere":true}`), "notes"); strings.Join(got, ",") != "n1,n2" {
		t.Errorf("everywhere = %v", got)
	}
}

func TestProject_ListTasksLimitedToProject(t *testing.T) {
	f, ps := projectFixture(t)
	if got := ids(t, f.mustIn(t, ps, "list_tasks", `{}`), "tasks"); strings.Join(got, ",") != "t1,t3" {
		t.Errorf("dans le projet = %v (la tâche rattachée et celle de la note rattachée)", got)
	}
	if got := ids(t, f.mustIn(t, ps, "list_tasks", `{"everywhere":true}`), "tasks"); strings.Join(got, ",") != "t1,t2,t3" {
		t.Errorf("everywhere = %v", got)
	}
}

// Sans projet, everywhere est accepté et ne change rien.
func TestProject_EverywhereWithoutProject(t *testing.T) {
	f, _ := projectFixture(t)
	for _, c := range []struct{ tool, key string }{
		{"search_documents", "documents"}, {"search_emails", "emails"}, {"search_notes", "notes"}, {"list_tasks", "tasks"},
	} {
		a := ids(t, f.must(t, c.tool, `{}`), c.key)
		b := ids(t, f.must(t, c.tool, `{"everywhere":true}`), c.key)
		if strings.Join(a, ",") != strings.Join(b, ",") || len(a) == 0 {
			t.Errorf("%s : %v / %v", c.tool, a, b)
		}
	}
}
