package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/JulianAndrieux/Jarvis/internal/changes"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
	"github.com/JulianAndrieux/Jarvis/internal/webapp"
)

// Ticket « Utilise Claude pour trier les documents ».

func listedIDs(t *testing.T, out map[string]any) []string {
	t.Helper()
	var res []string
	for _, d := range out["documents"].([]any) {
		res = append(res, d.(map[string]any)["id"].(string))
	}
	return res
}

func TestToolbox_ListDocuments(t *testing.T) {
	f, _ := folderFixture(t)
	ctx := context.Background()
	long := strings.Repeat("é", 500)
	if _, err := f.jobs.Create(ctx, webapp.Job{ID: "doc3", Filename: "long.pdf", Status: webapp.StatusIndexed, CreatedAt: testNow.Add(-time.Hour), SearchText: long}); err != nil {
		t.Fatal(err)
	}

	if got := listedIDs(t, f.must(t, "list_documents", `{"folder":"/","direct_only":true}`)); strings.Join(got, ",") != "doc2,doc3" {
		t.Errorf("racine seule = %v", got)
	}
	if got := listedIDs(t, f.must(t, "list_documents", `{"folder":"/Assurances"}`)); strings.Join(got, ",") != "doc1" {
		t.Errorf("/Assurances (sous-dossiers compris) = %v", got)
	}
	if got := listedIDs(t, f.must(t, "list_documents", `{"folder":"/Assurances","direct_only":true}`)); len(got) != 0 {
		t.Errorf("/Assurances seul = %v", got)
	}
	out := f.must(t, "list_documents", `{}`)
	if got := listedIDs(t, out); strings.Join(got, ",") != "doc2,doc3,doc1" {
		t.Errorf("tout = %v", got)
	}
	for _, d := range out["documents"].([]any) {
		m := d.(map[string]any)
		if m["id"] == "doc3" {
			if n := utf8.RuneCountInString(m["excerpt"].(string)); n > 301 {
				t.Errorf("extrait de %d caractères", n)
			}
		}
	}
	if _, ok := out["next_before"]; ok {
		t.Error("next_before sur une page incomplète")
	}
	if s := f.last(); s.Action || s.Link != "/documents" {
		t.Errorf("étape = %+v", s)
	}

	// Pagination par curseur, sans recouvrement.
	page := f.must(t, "list_documents", `{"limit":2}`)
	if got := listedIDs(t, page); strings.Join(got, ",") != "doc2,doc3" {
		t.Fatalf("page 1 = %v", got)
	}
	cursor, _ := page["next_before"].(string)
	if cursor == "" {
		t.Fatal("pas de curseur")
	}
	args, _ := json.Marshal(map[string]any{"limit": 2, "before": cursor})
	if got := listedIDs(t, f.must(t, "list_documents", string(args))); strings.Join(got, ",") != "doc1" {
		t.Errorf("page 2 = %v", got)
	}
	if out := f.must(t, "list_documents", `{"limit":500}`); len(out["documents"].([]any)) != 3 {
		t.Errorf("limite = %v", out)
	}

	if _, err := f.call(t, "list_documents", `{"before":"hier"}`); err == nil {
		t.Error("curseur illisible accepté")
	}
	if _, err := f.call(t, "list_documents", `{"folder":"/Inconnu"}`); err == nil || !strings.Contains(err.Error(), "introuvable") {
		t.Errorf("dossier inconnu : %v", err)
	}
}

func TestToolbox_CreateFolder(t *testing.T) {
	f, _ := folderFixture(t)
	ctx := context.Background()
	out := f.must(t, "create_folder", `{"path":"/Impôts/2025"}`)
	if out["created"] != true || out["path"] != "/Impôts/2025" {
		t.Errorf("création = %v", out)
	}
	tree, _ := f.box.Jobs.FolderTree(ctx)
	id, ok := tree.Resolve("/Impôts/2025")
	if !ok {
		t.Fatal("dossier absent")
	}
	if s := f.last(); !s.Action || s.Link != "/documents?folder="+id {
		t.Errorf("étape = %+v", s)
	}
	if out := f.must(t, "create_folder", `{"path":"/impôts/2025"}`); out["created"] != false {
		t.Errorf("rappel = %v", out)
	}
	if tree, _ := f.box.Jobs.FolderTree(ctx); len(tree.All()) != 4 {
		t.Errorf("dossiers = %d, veut 4", len(tree.All()))
	}
	for _, bad := range []string{`{"path":""}`, `{"path":"/"}`, `{"path":"/a/../b"}`, `{"path":"/a/b/c/d/e/f"}`, `{"path":"/` + strings.Repeat("x", 81) + `"}`} {
		if _, err := f.call(t, "create_folder", bad); err == nil {
			t.Errorf("%s accepté", bad)
		}
	}
	f.must(t, "file_document", `{"id":"doc2","folder":"/Impôts/2025"}`)
	if j, _, _ := f.jobs.Get(ctx, "doc2"); j.FolderID != id {
		t.Errorf("doc2 dans %q", j.FolderID)
	}
}

func TestToolbox_FindDuplicates(t *testing.T) {
	f, _ := folderFixture(t)
	ctx := context.Background()
	for i, id := range []string{"a", "b"} {
		if _, err := f.jobs.Create(ctx, webapp.Job{ID: id, Filename: id + ".pdf", Size: 42, SourceHash: "H", Status: webapp.StatusDone, CreatedAt: testNow.Add(time.Duration(i) * time.Minute)}); err != nil {
			t.Fatal(err)
		}
	}
	out := f.must(t, "find_duplicate_documents", `{}`)
	groups := out["groups"].([]any)
	if len(groups) != 1 || out["more"] != false {
		t.Fatalf("groupes = %v", out)
	}
	g := groups[0].(map[string]any)
	docs := g["documents"].([]any)
	if g["reason"] != "hash" || len(docs) != 2 || docs[0].(map[string]any)["id"] != "a" || docs[0].(map[string]any)["size"] != float64(42) || docs[0].(map[string]any)["folder"] != "/" {
		t.Errorf("groupe = %v", g)
	}
	if s := f.last(); s.Action {
		t.Errorf("étape = %+v", s)
	}
}

// Sans origine (hors d'une conversation) ou sans changeset, rien n'est
// supprimé.
func TestToolbox_DeleteDuplicate_Refusals(t *testing.T) {
	f := newFixture(t)
	if _, err := f.call(t, "delete_duplicate_document", `{"id":"doc1","keep_id":"doc1"}`); err == nil || !strings.Contains(err.Error(), "conversation") {
		t.Errorf("hors conversation : %v", err)
	}
	ctx := changes.WithOrigin(context.Background(), changes.Origin{By: changes.ByAssistant, Ref: "c/r"})
	text, err := f.tools["delete_duplicate_document"].Call(ctx, json.RawMessage(`{"id":"doc1","keep_id":"doc1"}`))
	if err == nil || !strings.Contains(err.Error(), "changeset") {
		t.Errorf("sans changeset : %s, %v", text, err)
	}
	if _, ok, _ := f.jobs.Get(context.Background(), "doc1"); !ok {
		t.Error("supprimé")
	}
}

// dupDocs : doc1 et sa copie doc1b (même hash), et doc9 sans rapport, dans
// l'environnement de scope.
func dupDocs(t *testing.T, f *valFixture, scope tenancy.Scope) {
	t.Helper()
	for _, j := range []webapp.Job{
		{ID: "doc1", Filename: "contrat.pdf", Size: 10, SourceHash: "H", Status: webapp.StatusDone, CreatedAt: testNow.Add(-time.Hour)},
		{ID: "doc1b", Filename: "contrat (1).pdf", Size: 10, SourceHash: "H", Status: webapp.StatusDone, CreatedAt: testNow},
		{ID: "doc9", Filename: "autre.pdf", Size: 3, SourceHash: "Z", Status: webapp.StatusDone, CreatedAt: testNow},
	} {
		if _, err := f.jobs.For(scope).Create(context.Background(), j); err != nil {
			t.Fatal(err)
		}
	}
}

// Une suppression de doublon attend toujours la validation, même en mode
// « tout de suite » (le défaut) où les autres actions s'appliquent.
func TestValidation_SuppressionToujoursRetenue(t *testing.T) {
	f := newValidationFixture(t)
	alice := aliceIn("envA")
	scope := userScope("envA", "alice")
	dupDocs(t, f, scope)
	f.setScript(func(ctx context.Context, req Request) (Reply, error) {
		if err := f.call(ctx, req, "tag_document", `{"id":"doc1","tags":["contrat"]}`); err != nil {
			return Reply{}, err
		}
		if err := f.call(ctx, req, "delete_duplicate_document", `{"id":"doc9","keep_id":"doc1"}`); err == nil {
			return Reply{}, errorString("un document sans rapport a été supprimé")
		}
		if err := f.call(ctx, req, "delete_duplicate_document", `{"id":"doc1b","keep_id":"doc1"}`); err != nil {
			return Reply{}, err
		}
		return Reply{Text: "ok"}, nil
	})
	conv := f.ask(t, alice, "trie")

	ctx := context.Background()
	if j, _, _ := f.jobs.For(scope).Get(ctx, "doc1"); len(j.Tags) != 1 {
		t.Errorf("le tag n'est pas appliqué en mode immédiat : %+v", j.Tags)
	}
	if _, ok, _ := f.jobs.For(scope).Get(ctx, "doc1b"); !ok {
		t.Fatal("le doublon a été supprimé sans validation")
	}
	if _, ok, _ := f.svc.Tools.Jobs.Get(alice, "doc1b"); ok {
		t.Error("alice voit encore le doublon qu'elle supprime")
	}
	var held []changes.Op
	for _, op := range f.pending(t, alice) {
		if op.Hold {
			held = append(held, op)
		}
	}
	if len(held) != 1 || held[0].Action != changes.Delete || held[0].Target != "doc1b" || held[0].By != changes.ByAssistant {
		t.Errorf("retenues = %+v", held)
	}
	steps := conv.Messages[1].Steps
	last := steps[len(steps)-1]
	if !last.Pending || last.Link != "/documents/doc1" {
		t.Errorf("étape = %+v", last)
	}
	if !strings.Contains(f.results[len(f.results)-1], `"pending_validation": true`) {
		t.Errorf("résultat = %s", f.results[len(f.results)-1])
	}
	if !strings.Contains(conv.Messages[1].System, DeleteNotice) {
		t.Error("les consignes ne disent pas que la suppression attend la validation")
	}

	// Valider applique la suppression.
	if _, err := f.committer.CommitOps(alice, scope, held[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := f.jobs.For(scope).Get(ctx, "doc1b"); ok {
		t.Error("doublon toujours là après validation")
	}
}

type errorString string

func (e errorString) Error() string { return string(e) }

func TestToolNames_SortTools(t *testing.T) {
	names := strings.Join(ToolNames(), ",")
	for _, want := range []string{"list_documents", "create_folder", "find_duplicate_documents", "delete_duplicate_document"} {
		if !strings.Contains(names, want) {
			t.Errorf("%s absent de %s", want, names)
		}
	}
}
