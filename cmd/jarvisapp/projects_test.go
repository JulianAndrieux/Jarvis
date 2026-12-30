package main

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/assistant"
	"github.com/JulianAndrieux/Jarvis/internal/changes"
	"github.com/JulianAndrieux/Jarvis/internal/notes"
	"github.com/JulianAndrieux/Jarvis/internal/projects"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// projectsFixture : l'application avec notes, emails, documents et
// projets ; withChangeset : les rattachements passent par le changeset
// (sans commit automatique).
type projectsFixture struct {
	s       *Server
	base    *projects.FakeStore
	notes   *notes.FakeStore
	staged  *changes.FakeChangesetStore
	ctx     context.Context
	project projects.Project
}

func newProjectsServer(t *testing.T, withChangeset bool) *projectsFixture {
	t.Helper()
	s, _, noteStore := newMailServer(t)
	f := &projectsFixture{s: s, base: projects.NewFakeStore(), notes: noteStore,
		ctx: tenancy.WithScope(context.Background(), tenancy.LocalScope())}
	clock := func() time.Time { return notesNow }
	s.Projects = &projects.Service{Store: f.base, Now: clock, DefaultScope: tenancy.LocalScope()}
	if withChangeset {
		f.staged = changes.NewFakeChangesetStore()
		s.Projects.Staged, s.Projects.Stager = f.staged, &changes.Stager{Store: f.staged, Now: clock}
		s.Changeset = f.staged
		s.Committer = &changes.Committer{Staged: f.staged, Appliers: []changes.Applier{projects.Applier{Base: f.base}}}
	}
	p, err := s.Projects.Create(f.ctx, "Maison", "Travaux de la toiture", "Cite toujours l'artisan.")
	if err != nil {
		t.Fatal(err)
	}
	f.project = p
	db := s.Notes.DB(f.ctx)
	if err := db.CreateNote(f.ctx, notes.Note{ID: "n1", Title: "Couvreur Dubois", CreatedAt: notesNow, UpdatedAt: notesNow}); err != nil {
		t.Fatal(err)
	}
	for _, task := range []notes.Task{
		{ID: "t-open", Title: "Rappeler le couvreur", CreatedAt: notesNow},
		{ID: "t-done", Title: "Choisir les tuiles", Done: true, CreatedAt: notesNow},
	} {
		if err := db.CreateTask(f.ctx, task); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

// baseLinks : les rattachements tels qu'ils sont dans la base.
func (f *projectsFixture) baseLinks(t *testing.T) []projects.Link {
	t.Helper()
	l, err := f.base.For(tenancy.LocalScope()).ListLinks(context.Background(), projects.LinkQuery{ProjectID: f.project.ID})
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func (f *projectsFixture) attach(t *testing.T, kind projects.LinkKind, target string) {
	t.Helper()
	rec := do(f.s, http.MethodPost, "/projects/"+f.project.ID+"/links", url.Values{"kind": {string(kind)}, "target": {target}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("rattacher %s %s : %d %s", kind, target, rec.Code, rec.Body.String())
	}
}

func TestProjects_DisabledWithoutService(t *testing.T) {
	s, _ := newTestServer(t, &blockingRunner{})
	for _, path := range []string{"/projects", "/projects/abc"} {
		if rec := do(s, http.MethodGet, path, nil); rec.Code != http.StatusNotFound {
			t.Errorf("%s sans projets = %d", path, rec.Code)
		}
	}
	// Le bloc des fiches ne casse pas la page : rien à afficher.
	if rec := do(s, http.MethodGet, "/projects/for?kind=note&target=n1", nil); rec.Code != http.StatusNoContent {
		t.Errorf("/projects/for sans projets = %d", rec.Code)
	}
}

func TestProjects_ListCreateAndEscape(t *testing.T) {
	f := newProjectsServer(t, false)
	if _, err := f.s.Projects.Create(f.ctx, "<script>x</script>", "<b>gras</b>", ""); err != nil {
		t.Fatal(err)
	}
	rec := do(f.s, http.MethodGet, "/projects", nil)
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, "Maison") || !strings.Contains(body, `href="/projects/`+f.project.ID+`"`) {
		t.Fatalf("liste : %d", rec.Code)
	}
	if strings.Contains(body, "<script>x</script>") || !strings.Contains(body, "&lt;script&gt;") || strings.Contains(body, "<b>gras</b>") {
		t.Error("nom ou description non échappés")
	}
	if !strings.Contains(body, `href="/projects"`) {
		t.Error("onglet Projets absent de la navigation")
	}

	rec = do(f.s, http.MethodPost, "/projects", url.Values{"name": {"Assurances"}, "description": {"Contrats"}, "instructions": {"Cite le contrat."}})
	loc := rec.Header().Get("Location")
	if rec.Code != http.StatusSeeOther || !strings.HasPrefix(loc, "/projects/") {
		t.Fatalf("création : %d %q", rec.Code, loc)
	}
	p, ok, _ := f.s.Projects.Get(f.ctx, strings.TrimPrefix(loc, "/projects/"))
	if !ok || p.Name != "Assurances" || p.Instructions != "Cite le contrat." {
		t.Errorf("projet créé = %+v", p)
	}
	rec = do(f.s, http.MethodPost, "/projects", url.Values{"name": {"  "}, "description": {"ma saisie"}})
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "ma saisie") {
		t.Errorf("nom vide : %d, saisie rendue ? %v", rec.Code, strings.Contains(rec.Body.String(), "ma saisie"))
	}
}

func TestProjects_PageShowsWhatIsAttached(t *testing.T) {
	f := newProjectsServer(t, false)
	folder, err := f.s.Jobs.EnsureFolderPath(f.ctx, "/Maison/Toiture")
	if err != nil {
		t.Fatal(err)
	}
	f.attach(t, projects.KindFolder, folder)
	f.attach(t, projects.KindNote, "n1")
	f.attach(t, projects.KindTask, "t-open")
	f.attach(t, projects.KindTask, "t-done")
	f.attach(t, projects.KindEmail, "m-facture")
	f.attach(t, projects.KindEmail, "m-alice")

	body := do(f.s, http.MethodGet, "/projects/"+f.project.ID, nil).Body.String()
	for _, want := range []string{
		"Maison", "Travaux de la toiture", "Cite toujours l&#39;artisan.",
		"/Maison/Toiture", `href="/documents?folder=` + folder + `"`,
		"Couvreur Dubois", `href="/notes/n1"`,
		"Rappeler le couvreur", `href="/notes#a-faire"`,
		"Votre facture n° 42", "Dîner samedi ?", `href="/emails/m-facture"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("fiche sans %q", want)
		}
	}
	if strings.Contains(body, "Choisir les tuiles") {
		t.Error("une tâche faite est affichée parmi les tâches ouvertes")
	}
	// Derniers emails : du plus récent au plus ancien.
	if strings.Index(body, "Votre facture n° 42") > strings.Index(body, "Dîner samedi ?") {
		t.Error("emails : le plus récent d'abord")
	}

	// Un élément supprimé depuis reste affiché avec son libellé, détachable.
	if err := f.s.Notes.DB(f.ctx).DeleteNote(f.ctx, "n1"); err != nil {
		t.Fatal(err)
	}
	body = do(f.s, http.MethodGet, "/projects/"+f.project.ID, nil).Body.String()
	if !strings.Contains(body, "Couvreur Dubois") || !strings.Contains(body, "supprimé") {
		t.Error("élément supprimé non signalé")
	}
}

func TestProjects_AttachUnknownTargetOrKind(t *testing.T) {
	f := newProjectsServer(t, false)
	if rec := do(f.s, http.MethodPost, "/projects/"+f.project.ID+"/links", url.Values{"kind": {"note"}, "target": {"absente"}}); rec.Code != http.StatusNotFound {
		t.Errorf("note inconnue : %d", rec.Code)
	}
	if rec := do(f.s, http.MethodPost, "/projects/"+f.project.ID+"/links", url.Values{"kind": {"document"}, "target": {"n1"}}); rec.Code != http.StatusBadRequest {
		t.Errorf("genre inconnu : %d", rec.Code)
	}
	if rec := do(f.s, http.MethodPost, "/projects/absent/links", url.Values{"kind": {"note"}, "target": {"n1"}}); rec.Code != http.StatusNotFound {
		t.Errorf("projet inconnu : %d", rec.Code)
	}
	if l := f.baseLinks(t); len(l) != 0 {
		t.Errorf("rattachements = %+v", l)
	}
	// Retour : un chemin local seulement.
	rec := do(f.s, http.MethodPost, "/projects/"+f.project.ID+"/links", url.Values{"kind": {"note"}, "target": {"n1"}, "back": {"//evil.example/x"}})
	if loc := rec.Header().Get("Location"); loc != "/projects/"+f.project.ID {
		t.Errorf("redirection ouverte : %q", loc)
	}
	rec = do(f.s, http.MethodPost, "/projects/"+f.project.ID+"/links/remove", url.Values{"kind": {"note"}, "target": {"n1"}, "back": {"/notes/n1"}})
	if loc := rec.Header().Get("Location"); rec.Code != http.StatusSeeOther || loc != "/notes/n1" {
		t.Errorf("détacher : %d %q", rec.Code, loc)
	}
	if l := f.baseLinks(t); len(l) != 0 {
		t.Errorf("détaché, toujours là : %+v", l)
	}
}

// Rattacher est une modification humaine : elle attend dans le changeset,
// visible de son auteur seul, jusqu'au commit.
func TestProjects_AttachGoesThroughChangeset(t *testing.T) {
	f := newProjectsServer(t, true)
	f.attach(t, projects.KindNote, "n1")
	if l := f.baseLinks(t); len(l) != 0 {
		t.Fatalf("la base a déjà le rattachement : %+v", l)
	}
	if body := do(f.s, http.MethodGet, "/projects/"+f.project.ID, nil).Body.String(); !strings.Contains(body, "Couvreur Dubois") {
		t.Error("l'auteur ne voit pas son rattachement en attente")
	}
	page := do(f.s, http.MethodGet, "/changes", nil).Body.String()
	if !strings.Contains(page, "rattachement") || !strings.Contains(page, "Maison") {
		t.Error("l'onglet Changements ne montre pas le rattachement")
	}
	if rec := do(f.s, http.MethodPost, "/changes/commit", url.Values{}); rec.Code >= 400 {
		t.Fatalf("commit : %d", rec.Code)
	}
	if l := f.baseLinks(t); len(l) != 1 || l[0].Label != "Couvreur Dubois" {
		t.Errorf("base après commit = %+v", l)
	}

	// Détacher aussi.
	if rec := do(f.s, http.MethodPost, "/projects/"+f.project.ID+"/links/remove", url.Values{"kind": {"note"}, "target": {"n1"}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("détacher : %d", rec.Code)
	}
	if l := f.baseLinks(t); len(l) != 1 {
		t.Error("détaché avant le commit")
	}
	do(f.s, http.MethodPost, "/changes/commit", url.Values{})
	if l := f.baseLinks(t); len(l) != 0 {
		t.Errorf("base après le second commit = %+v", l)
	}

	// Modifier les consignes : en attente aussi.
	rec := do(f.s, http.MethodPost, "/projects/"+f.project.ID, url.Values{"name": {"Maison"}, "description": {"Travaux de la toiture"}, "instructions": {"Nouvelle consigne"}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("enregistrer : %d %s", rec.Code, rec.Body.String())
	}
	if p, _, _ := f.base.For(tenancy.LocalScope()).GetProject(context.Background(), f.project.ID); p.Instructions != "Cite toujours l'artisan." {
		t.Errorf("base modifiée avant le commit : %q", p.Instructions)
	}
	if body := do(f.s, http.MethodGet, "/projects/"+f.project.ID, nil).Body.String(); !strings.Contains(body, "Nouvelle consigne") {
		t.Error("l'auteur ne voit pas sa consigne en attente")
	}
}

func TestProjects_ForFragmentAndInclusions(t *testing.T) {
	f := newProjectsServer(t, false)
	other, _ := f.s.Projects.Create(f.ctx, "Assurances", "", "")
	f.attach(t, projects.KindEmail, "m-facture")
	frag := do(f.s, http.MethodGet, "/projects/for?kind=email&target=m-facture&back=/emails/m-facture", nil).Body.String()
	if !strings.Contains(frag, "Maison") || !strings.Contains(frag, "/projects/"+f.project.ID+"/links/remove") {
		t.Error("le fragment ne liste pas le projet de l'élément, avec Détacher")
	}
	if !strings.Contains(frag, `value="`+other.ID+`"`) || !strings.Contains(frag, "Rattacher") {
		t.Error("le fragment ne propose pas les autres projets")
	}
	if rec := do(f.s, http.MethodGet, "/projects/for?kind=inconnu&target=x", nil); rec.Code != http.StatusBadRequest {
		t.Errorf("genre inconnu : %d", rec.Code)
	}

	// Notes et tâches n'ont plus de fiche : le bloc est sur la page des
	// notes, replié, chargé à l'ouverture.
	for path, wants := range map[string][]string{
		"/notes":            {"/projects/for?kind=note&amp;target=n1", "/projects/for?kind=task&amp;target=t-open"},
		"/emails/m-facture": {"/projects/for?kind=email&amp;target=m-facture"},
	} {
		body := do(f.s, http.MethodGet, path, nil).Body.String()
		for _, want := range wants {
			if !strings.Contains(body, want) {
				t.Errorf("%s ne charge pas le bloc Projets (%s)", path, want)
			}
		}
	}
	folder, _ := f.s.Jobs.EnsureFolderPath(f.ctx, "/Maison")
	if body := do(f.s, http.MethodGet, "/documents?folder="+folder, nil).Body.String(); !strings.Contains(body, "/projects/for?kind=folder&amp;target="+folder) {
		t.Error("la vue d'un dossier ne charge pas le bloc Projets")
	}
}

func TestProjects_DeleteKeepsElements(t *testing.T) {
	f := newProjectsServer(t, false)
	f.attach(t, projects.KindNote, "n1")
	rec := do(f.s, http.MethodPost, "/projects/"+f.project.ID+"/delete", url.Values{})
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/projects" {
		t.Fatalf("suppression : %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if _, ok, _ := f.s.Projects.Get(f.ctx, f.project.ID); ok {
		t.Error("projet toujours là")
	}
	if l := f.baseLinks(t); len(l) != 0 {
		t.Errorf("rattachements restants : %+v", l)
	}
	if _, ok, _ := f.notes.For(tenancy.LocalScope()).GetNote(context.Background(), "n1"); !ok {
		t.Error("la note a été supprimée avec le projet")
	}
}

// Un projet d'un autre environnement : 404 partout.
func TestProjects_OtherEnvironmentIsNotFound(t *testing.T) {
	f := newProjectsServer(t, false)
	ailleurs := tenancy.WithScope(context.Background(), tenancy.Scope{Env: "ailleurs", User: "x", Session: "s", Role: tenancy.RoleMember})
	p, err := f.s.Projects.Create(ailleurs, "Secret", "", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		method, path string
		form         url.Values
	}{
		{http.MethodGet, "/projects/" + p.ID, nil},
		{http.MethodPost, "/projects/" + p.ID, url.Values{"name": {"x"}}},
		{http.MethodPost, "/projects/" + p.ID + "/links", url.Values{"kind": {"note"}, "target": {"n1"}}},
		{http.MethodPost, "/projects/" + p.ID + "/links/remove", url.Values{"kind": {"note"}, "target": {"n1"}}},
		{http.MethodPost, "/projects/" + p.ID + "/delete", url.Values{}},
	} {
		if rec := do(f.s, c.method, c.path, c.form); rec.Code != http.StatusNotFound {
			t.Errorf("%s %s = %d, veut 404", c.method, c.path, rec.Code)
		}
	}
	if body := do(f.s, http.MethodGet, "/projects", nil).Body.String(); strings.Contains(body, "Secret") {
		t.Error("le projet d'un autre environnement est listé")
	}
}

// Une conversation ouverte dans un projet porte le projet ; un projet
// inconnu est refusé sans conversation créée.
func TestProjects_AssistantInProject(t *testing.T) {
	f := newProjectsServer(t, false)
	svc := &assistant.Service{
		Store: assistant.NewFakeStore(), DefaultScope: tenancy.LocalScope(), Projects: f.s.Projects,
		Runner: &scriptedModel{script: func(ctx context.Context, req assistant.Request) (assistant.Reply, error) {
			return assistant.Reply{Text: "ok"}, nil
		}},
	}
	f.s.Assistant = svc
	t.Cleanup(svc.Wait)

	if body := do(f.s, http.MethodGet, "/assistant", nil).Body.String(); !strings.Contains(body, `name="project_id"`) || !strings.Contains(body, `value="`+f.project.ID+`"`) {
		t.Error("le formulaire de l'assistant ne propose pas les projets")
	}
	if body := do(f.s, http.MethodGet, "/projects/"+f.project.ID, nil).Body.String(); !strings.Contains(body, `name="project_id"`) {
		t.Error("la fiche du projet ne propose pas de demander à l'assistant")
	}
	rec := do(f.s, http.MethodPost, "/assistant", url.Values{"text": {"Qui refait la toiture ?"}, "project_id": {f.project.ID}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("question : %d %s", rec.Code, rec.Body.String())
	}
	id := strings.TrimPrefix(rec.Header().Get("Location"), "/assistant/")
	svc.Wait()
	conv, ok, _ := svc.Get(f.ctx, id)
	if !ok || conv.ProjectID != f.project.ID {
		t.Fatalf("conversation = %+v", conv)
	}
	if body := do(f.s, http.MethodGet, "/assistant/"+id, nil).Body.String(); !strings.Contains(body, "Maison") || !strings.Contains(body, `href="/projects/`+f.project.ID+`"`) {
		t.Error("la conversation ne montre pas son projet")
	}
	if body := do(f.s, http.MethodGet, "/projects/"+f.project.ID, nil).Body.String(); !strings.Contains(body, `href="/assistant/`+id+`"`) {
		t.Error("la fiche du projet ne liste pas sa conversation")
	}

	rec = do(f.s, http.MethodPost, "/assistant", url.Values{"text": {"bonjour"}, "project_id": {"absent"}})
	if rec.Code != http.StatusNotFound {
		t.Errorf("projet inconnu : %d", rec.Code)
	}
	if list, _ := svc.List(f.ctx); len(list) != 1 {
		t.Errorf("conversations = %d", len(list))
	}
}

func TestActivity_ProjectLinkHref(t *testing.T) {
	op := changes.Op{Kind: changes.KindProjectLink, Target: projects.LinkID("p1", projects.KindNote, "n1"), Action: changes.Create}
	if got := entityHref(op); got != "/projects/p1" {
		t.Errorf("rattachement : %q", got)
	}
	op.Action = changes.Delete
	if got := entityHref(op); got != "/projects/p1" {
		t.Errorf("détachement : %q (le projet existe toujours)", got)
	}
	if got := entityHref(changes.Op{Kind: changes.KindProject, Target: "p1", Action: changes.Set}); got != "/projects/p1" {
		t.Errorf("projet : %q", got)
	}
	if got := describeOp(changes.Op{Kind: changes.KindProjectLink, Action: changes.Create}); got != "rattaché" {
		t.Errorf("description : %q", got)
	}
}

// Le bloc « Projets » d'une fiche rattache par /projects/links (projet
// dans le formulaire) et revient à la fiche.
func TestProjects_AttachFromItemBlock(t *testing.T) {
	f := newProjectsServer(t, false)
	rec := do(f.s, http.MethodPost, "/projects/links", url.Values{"project_id": {f.project.ID}, "kind": {"email"}, "target": {"m-facture"}, "back": {"/emails/m-facture"}})
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/emails/m-facture" {
		t.Fatalf("rattacher depuis la fiche : %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if l := f.baseLinks(t); len(l) != 1 || l[0].Kind != projects.KindEmail || l[0].Label != "Votre facture n° 42" {
		t.Errorf("rattachements = %+v", l)
	}
	// Rattacher deux fois : sans erreur, sans doublon.
	do(f.s, http.MethodPost, "/projects/links", url.Values{"project_id": {f.project.ID}, "kind": {"email"}, "target": {"m-facture"}})
	if l := f.baseLinks(t); len(l) != 1 {
		t.Errorf("doublon : %+v", l)
	}
	if rec := do(f.s, http.MethodPost, "/projects/links", url.Values{"project_id": {"absent"}, "kind": {"email"}, "target": {"m-facture"}}); rec.Code != http.StatusNotFound {
		t.Errorf("projet inconnu : %d", rec.Code)
	}
}

// Un projet inconnu avec un fichier joint : 404 avant tout import.
func TestProjects_AssistantUnknownProjectImportsNothing(t *testing.T) {
	s, _, store := newAttachServer(t, &blockingRunner{}, func(ctx context.Context, req assistant.Request) (assistant.Reply, error) {
		return assistant.Reply{Text: "ok"}, nil
	})
	s.Projects = &projects.Service{Store: projects.NewFakeStore(), DefaultScope: tenancy.LocalScope()}
	rec := serveReq(s, multipartRequest(t, "/assistant", [][2]string{{"text", "?"}, {"project_id", "absent"}}, []upload{{"file", "x.pdf", "%PDF x"}}))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("projet inconnu = %d, veut 404", rec.Code)
	}
	if n := countJobs(t, store); n != 0 {
		t.Errorf("%d documents créés, veut 0", n)
	}
}
